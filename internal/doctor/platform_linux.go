package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const cgroup2Magic = 0x63677270

func runPlatform(ctx context.Context, opts Options, r *Report) {
	if !r.add("root", requireRoot(), "euid=0") {
		r.info("not-run", "privileged probes require root")
		return
	}
	if !r.add("proc", checkProc(), "/proc/self/status and /proc/self/exe available") {
		r.info("not-run", "namespace and cgroup probes require /proc")
		return
	}
	kernel, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if opts.Scope == "core" && err == nil {
		err = checkKernel(strings.TrimSpace(string(kernel)))
	}
	r.add("kernel", err, strings.TrimSpace(string(kernel)))
	err = namespaceProbe(ctx, opts.ProbeTimeout)
	r.add("namespaces", err, "new pid/uts/mnt/ipc/net namespaces; private propagation; host identities unchanged")
	if opts.Scope == "bootstrap" {
		r.info("not-covered", "cgroup, controllers, swap, rootfs and security policy are not checked by bootstrap scope")
	} else {
		err = checkCgroupParent(opts.Parent)
		if r.add("cgroup-parent", err, filepath.Clean(opts.Parent)+"; cgroup2, unified hierarchy and cpu/memory/pids enabled") {
			swap, probeErr := cgroupProbe(ctx, opts)
			r.add("cgroup-leaf", probeErr, "created leaf; wrote/read limits; moved own helper; waited helper; removed leaf")
			if swap {
				r.add("swap", nil, "memory.swap.max=0 verified")
			} else {
				r.info("swap", "memory.swap.max unavailable or probe did not reach swap verification; not claimed as supported")
			}
		}
	}
	if err := ctx.Err(); err != nil {
		r.add("deadline", err, "")
	}
}

func requireRoot() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("euid=%d; rerun privileged checks with sudo", os.Geteuid())
	}
	return nil
}

func checkProc() error {
	if _, err := os.ReadFile("/proc/self/status"); err != nil {
		return fmt.Errorf("read /proc/self/status: %w", err)
	}
	_, err := os.Readlink("/proc/self/exe")
	return err
}

func checkKernel(release string) error {
	var major, minor int
	if _, err := fmt.Sscanf(release, "%d.%d", &major, &minor); err != nil || major < 6 || (major == 6 && minor < 8) {
		return fmt.Errorf("kernel %q does not meet project core baseline >=6.8", release)
	}
	return nil
}

type probeConfig struct {
	Kind string `json:"kind"`
}

// Probe is an internal re-exec entry point. FD 3 must carry the bounded setup
// message. It never runs user commands or accepts arbitrary filesystem paths.
func Probe() int {
	f := os.NewFile(3, "doctor-control")
	if f == nil {
		return 125
	}
	defer f.Close()
	var cfg probeConfig
	dec := json.NewDecoder(io.LimitReader(f, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		fmt.Fprintln(os.Stderr, "internal probe: missing or invalid control message:", err)
		return 125
	}
	if cfg.Kind == "cgroup" {
		return 0
	}
	if cfg.Kind != "namespaces" {
		return 125
	}
	if os.Getpid() != 1 {
		fmt.Fprintln(os.Stderr, "probe must be PID 1 in a new namespace")
		return 125
	}
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		fmt.Fprintln(os.Stderr, "private propagation:", err)
		return 125
	}
	if err := syscall.Sethostname([]byte("gocontainer-probe")); err != nil {
		fmt.Fprintln(os.Stderr, "set child hostname:", err)
		return 125
	}
	// Parent inspects namespace identities while this child is alive.
	fmt.Fprintln(os.Stdout, "ready")
	var end [1]byte
	if _, err := f.Read(end[:]); err != io.EOF {
		return 125
	}
	return 0
}

type child struct {
	cmd    *exec.Cmd
	input  *os.File
	output *os.File
	stderr bytes.Buffer
}

func newChild(ctx context.Context, namespaces bool) (*child, error) {
	in, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	read, out, err := os.Pipe()
	if err != nil {
		in.Close()
		write.Close()
		return nil, err
	}
	c := &child{input: write, output: read}
	c.cmd = exec.CommandContext(ctx, "/proc/self/exe", "_doctor-probe")
	c.cmd.Env = []string{"PATH=/usr/bin:/bin", "GOMAXPROCS=2"}
	c.cmd.Stdin = nil
	c.cmd.Stdout = out
	c.cmd.Stderr = &c.stderr
	c.cmd.ExtraFiles = []*os.File{in}
	c.cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if namespaces {
		c.cmd.SysProcAttr.Cloneflags = syscall.CLONE_NEWPID | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNS | syscall.CLONE_NEWIPC | syscall.CLONE_NEWNET
	}
	err = c.cmd.Start()
	in.Close()
	out.Close()
	if err != nil {
		write.Close()
		read.Close()
		return nil, fmt.Errorf("start probe: %w", err)
	}
	return c, nil
}

func (c *child) finish(kill bool) error {
	c.input.Close()
	if kill {
		_ = c.cmd.Process.Kill()
	}
	err := c.cmd.Wait()
	c.output.Close()
	if err != nil {
		return fmt.Errorf("probe wait: %w: %s", err, strings.TrimSpace(c.stderr.String()))
	}
	return nil
}

func namespaceProbe(ctx context.Context, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	before, err := hostIdentity()
	if err != nil {
		return err
	}
	c, err := newChild(ctx, true)
	if err != nil {
		return err
	}
	probeErr := json.NewEncoder(c.input).Encode(probeConfig{Kind: "namespaces"})
	if probeErr == nil {
		_ = c.output.SetReadDeadline(time.Now().Add(timeout))
		var ready [6]byte
		_, probeErr = io.ReadFull(c.output, ready[:])
		if probeErr == nil && string(ready[:]) != "ready\n" {
			probeErr = fmt.Errorf("invalid probe ready message")
		}
	}
	if probeErr == nil {
		for _, ns := range []string{"pid", "uts", "mnt", "ipc", "net"} {
			identity, e := os.Readlink(fmt.Sprintf("/proc/%d/ns/%s", c.cmd.Process.Pid, ns))
			if e != nil || identity == before[ns] {
				probeErr = fmt.Errorf("namespace %s not isolated: %s: %v", ns, identity, e)
				break
			}
		}
	}
	waitErr := c.finish(probeErr != nil)
	after, identityErr := hostIdentity()
	if identityErr == nil && !sameIdentity(before, after) {
		identityErr = fmt.Errorf("host namespace/hostname/mount state changed during probe")
	}
	return errors.Join(probeErr, waitErr, identityErr, ctx.Err())
}

func hostIdentity() (map[string]string, error) {
	result := make(map[string]string)
	for _, ns := range []string{"pid", "uts", "mnt", "ipc", "net"} {
		v, err := os.Readlink("/proc/self/ns/" + ns)
		if err != nil {
			return nil, err
		}
		result[ns] = v
	}
	for _, item := range []struct{ key, path string }{{"hostname", "/proc/sys/kernel/hostname"}, {"mountinfo", "/proc/self/mountinfo"}} {
		b, err := os.ReadFile(item.path)
		if err != nil {
			return nil, err
		}
		result[item.key] = string(b)
	}
	return result, nil
}

func sameIdentity(a, b map[string]string) bool {
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return len(a) == len(b)
}

func requiredControllers(available, enabled string) error {
	for _, name := range []string{"cpu", "memory", "pids"} {
		if !hasWord(available, name) || !hasWord(enabled, name) {
			return fmt.Errorf("controller %s missing or not enabled for children; provision the project parent first", name)
		}
	}
	return nil
}

func hasWord(s, want string) bool {
	for _, v := range strings.Fields(s) {
		if v == want {
			return true
		}
	}
	return false
}

func checkCgroupParent(parent string) error {
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return fmt.Errorf("resolve project parent %s: %w", parent, err)
	}
	// Never probe the hierarchy root, even via an alias/bind mount. Root cgroups
	// lack cgroup.max.depth, which is present on non-root cgroups.
	if _, err := os.Stat(filepath.Join(resolved, "cgroup.max.depth")); err != nil {
		return fmt.Errorf("%s is not a non-root project cgroup: %w", resolved, err)
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(resolved, &st); err != nil {
		return err
	}
	if st.Type != cgroup2Magic {
		return fmt.Errorf("%s is not on cgroup2 filesystem", resolved)
	}
	groups, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(groups)), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "0::") {
		return fmt.Errorf("requires cgroup v2 unified hierarchy, got %q", groups)
	}
	available, err := os.ReadFile(filepath.Join(resolved, "cgroup.controllers"))
	if err != nil {
		return err
	}
	enabled, err := os.ReadFile(filepath.Join(resolved, "cgroup.subtree_control"))
	if err != nil {
		return err
	}
	return requiredControllers(string(available), string(enabled))
}

func cgroupProbe(ctx context.Context, opts Options) (swap bool, result error) {
	ctx, cancel := context.WithTimeout(ctx, opts.ProbeTimeout)
	defer cancel()
	parent, err := filepath.EvalSymlinks(opts.Parent)
	if err != nil {
		return false, err
	}
	// MkdirTemp atomically claims an unpredictable leaf. Never recursively delete
	// a cgroup; Remove fails if it still contains processes or children.
	leaf, err := os.MkdirTemp(parent, "gocontainer-probe-")
	if err != nil {
		return false, fmt.Errorf("create leaf in %s: %w", parent, err)
	}
	defer func() {
		if err := os.Remove(leaf); err != nil {
			result = errors.Join(result, fmt.Errorf("cleanup pending %s: %w", leaf, err))
		}
		result = errors.Join(result, ctx.Err())
	}()
	limits := []struct{ name, value string }{{"cpu.max", "100000 100000"}, {"memory.max", "268435456"}, {"pids.max", "64"}}
	if _, err := os.Stat(filepath.Join(leaf, "memory.swap.max")); err == nil {
		limits = append(limits, struct{ name, value string }{"memory.swap.max", "0"})
		swap = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for _, limit := range limits {
		if err := writeRead(filepath.Join(leaf, limit.name), limit.value); err != nil {
			return false, err
		}
	}
	c, err := newChild(ctx, false)
	if err != nil {
		return false, err
	}
	pid := strconv.Itoa(c.cmd.Process.Pid)
	moveErr := os.WriteFile(filepath.Join(leaf, "cgroup.procs"), []byte(pid), 0)
	if moveErr == nil {
		var data []byte
		data, moveErr = os.ReadFile(filepath.Join(leaf, "cgroup.procs"))
		if moveErr == nil && !hasWord(string(data), pid) {
			moveErr = fmt.Errorf("helper %s absent from %s", pid, leaf)
		}
	}
	if moveErr == nil {
		moveErr = json.NewEncoder(c.input).Encode(probeConfig{Kind: "cgroup"})
	}
	waitErr := c.finish(moveErr != nil)
	return swap, errors.Join(moveErr, waitErr)
}

func writeRead(path, value string) error {
	if err := os.WriteFile(path, []byte(value), 0); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if strings.Join(strings.Fields(string(data)), " ") != value {
		return fmt.Errorf("%s readback %q differs from %q", path, data, value)
	}
	return nil
}
