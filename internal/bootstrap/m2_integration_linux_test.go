//go:build linux && integration

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type m2Mount struct {
	Kind    string
	Options string
}
type m2Device struct {
	Major, Minor uint64
	Mode         uint32
}
type m2Report struct {
	PID                                                               int
	Hostname, Cwd                                                     string
	Env                                                               []string
	PIDs                                                              []int
	PS                                                                string
	HostMarkerReadable, ProcHostVisible, CwdEscape, OldrootPresent    bool
	Mounts                                                            map[string]m2Mount
	TmpSticky, TmpWrite, NullOK, ZeroOK, FullOK, RandomOK, StdioLinks bool
	Devices                                                           map[string]m2Device
	Interfaces                                                        []string
	LoopbackUp, LoopbackOK, HostListenerReachable, ExternalReachable  bool
	LeakedDirectoryUsable                                             bool
}

func m2Project(t *testing.T) string {
	t.Helper()
	path, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(path, "toolchain.lock.json")); err == nil {
			return path
		}
		parent := filepath.Dir(path)
		if parent == path {
			t.Fatal("run integration from project checkout")
		}
		path = parent
	}
}

func m2Root(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "rootfs")
	for _, name := range []string{"", "bin", "proc", "dev", "tmp"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyFile := func(source, target string) {
		in, err := os.Open(source)
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(out, in)
		closeErr := out.Close()
		if err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
	}
	copyFile(filepath.Join(m2Project(t), "testdata/rootfs/bin/busybox"), filepath.Join(root, "bin/busybox"))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	copyFile(exe, filepath.Join(root, "test-helper"))
	for _, name := range []string{"sh", "echo", "cat", "sleep", "ps", "hostname", "ls"} {
		if err := os.Symlink("busybox", filepath.Join(root, "bin", name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "rootfs-marker"), []byte("rootfs-visible"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func m2Options(root string, args ...string) Options {
	return Options{Rootfs: root, Hostname: "m2-test", Args: append([]string{"/test-helper", "_m2-payload"}, args...), SetupTimeout: 3 * time.Second}
}

func m2FDAllowlist(pid int) error {
	files, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return err
	}
	var names []string
	for _, file := range files {
		names = append(names, file.Name())
	}
	if strings.Join(names, ",") != "0,1,2" {
		return fmt.Errorf("FDs at exec stop: %v", names)
	}
	return nil
}

func m2Payload() int {
	mode := os.Args[2]
	if mode == "marker" {
		if err := os.WriteFile("/payload-marker", []byte("started"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if mode == "wait" {
		time.Sleep(1500 * time.Millisecond)
		return 0
	}
	if mode == "exit7" {
		return 7
	}
	hostMarker, hostPID, hostAddress, leakFD := os.Args[3], os.Args[4], os.Args[5], os.Args[6]
	r := m2Report{PID: os.Getpid(), Env: os.Environ(), Devices: map[string]m2Device{}, Mounts: map[string]m2Mount{}}
	r.Hostname, _ = os.Hostname()
	r.Cwd, _ = os.Getwd()
	if _, err := os.ReadFile(hostMarker); err == nil {
		r.HostMarkerReadable = true
	}
	if _, err := os.Stat("/proc/" + hostPID); err == nil {
		r.ProcHostVisible = true
	}
	for _, path := range []string{"/.oldroot", "/oldroot"} {
		if _, err := os.Stat(path); err == nil {
			r.OldrootPresent = true
		}
	}
	for _, prefix := range []string{"/proc/self/root", "/proc/1/root", "/proc/self/cwd"} {
		if _, err := os.ReadFile(prefix + hostMarker); err == nil {
			r.CwdEscape = true
		}
	}
	_ = os.Chdir("../../../../")
	if _, err := os.ReadFile(strings.TrimPrefix(hostMarker, "/")); err == nil {
		r.CwdEscape = true
	}
	_ = os.Chdir("/")
	if fd, err := strconv.Atoi(leakFD); err == nil && fd > 2 {
		if err := syscall.Fchdir(fd); err == nil {
			r.LeakedDirectoryUsable = true
			_ = os.Chdir("/")
		}
	}
	entries, _ := os.ReadDir("/proc")
	for _, entry := range entries {
		if pid, err := strconv.Atoi(entry.Name()); err == nil {
			r.PIDs = append(r.PIDs, pid)
		}
	}
	ps, err := exec.Command("/bin/ps").CombinedOutput()
	if err == nil {
		r.PS = string(ps)
	}
	mounts, _ := os.ReadFile("/proc/self/mountinfo")
	for _, line := range strings.Split(string(mounts), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		for i, field := range fields {
			if field == "-" && i+1 < len(fields) {
				r.Mounts[fields[4]] = m2Mount{Kind: fields[i+1], Options: fields[5]}
				break
			}
		}
	}
	if info, err := os.Stat("/tmp"); err == nil {
		r.TmpSticky = info.Mode()&os.ModeSticky != 0 && info.Mode().Perm() == 0o777
	}
	r.TmpWrite = os.WriteFile("/tmp/m2-ephemeral", []byte("tmpfs"), 0o600) == nil
	for _, name := range []string{"null", "zero", "full", "random", "urandom"} {
		var st syscall.Stat_t
		if syscall.Stat("/dev/"+name, &st) == nil {
			r.Devices[name] = m2Device{Major: (st.Rdev >> 8) & 0xfff, Minor: st.Rdev & 0xff, Mode: st.Mode}
		}
	}
	if file, err := os.OpenFile("/dev/null", os.O_RDWR, 0); err == nil {
		_, werr := file.Write([]byte("x"))
		var b [1]byte
		_, rerr := file.Read(b[:])
		r.NullOK = werr == nil && rerr == io.EOF
		file.Close()
	}
	if file, err := os.Open("/dev/zero"); err == nil {
		var b [4]byte
		_, err = io.ReadFull(file, b[:])
		r.ZeroOK = err == nil && b == [4]byte{}
		file.Close()
	}
	if file, err := os.OpenFile("/dev/full", os.O_WRONLY, 0); err == nil {
		_, err = file.Write([]byte("x"))
		r.FullOK = errors.Is(err, syscall.ENOSPC)
		file.Close()
	}
	r.RandomOK = true
	for _, name := range []string{"random", "urandom"} {
		file, err := os.Open("/dev/" + name)
		if err != nil {
			r.RandomOK = false
			continue
		}
		var b [1]byte
		_, err = io.ReadFull(file, b[:])
		if err != nil {
			r.RandomOK = false
		}
		file.Close()
	}
	r.StdioLinks = true
	for _, link := range []struct{ name, target string }{{"fd", "/proc/self/fd"}, {"stdin", "/proc/self/fd/0"}, {"stdout", "/proc/self/fd/1"}, {"stderr", "/proc/self/fd/2"}} {
		value, err := os.Readlink("/dev/" + link.name)
		if err != nil || value != link.target {
			r.StdioLinks = false
		}
	}
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		r.Interfaces = append(r.Interfaces, iface.Name)
		if iface.Name == "lo" {
			r.LoopbackUp = iface.Flags&net.FlagUp != 0
		}
	}
	r.LoopbackOK = m2Loopback()
	if conn, err := net.DialTimeout("tcp4", hostAddress, 250*time.Millisecond); err == nil {
		r.HostListenerReachable = true
		conn.Close()
	}
	if conn, err := net.DialTimeout("tcp4", "192.0.2.1:80", 250*time.Millisecond); err == nil {
		r.ExternalReachable = true
		conn.Close()
	}
	if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
		return 1
	}
	return 0
}

func m2Loopback() bool {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return false
	}
	defer listener.Close()
	_ = listener.SetDeadline(time.Now().Add(time.Second))
	done := make(chan bool, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- false
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		var b [1]byte
		_, err = io.ReadFull(conn, b[:])
		if err == nil {
			_, err = conn.Write(b[:])
		}
		done <- err == nil
	}()
	conn, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
	ok := err == nil
	if err == nil {
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		_, err = conn.Write([]byte("x"))
		var b [1]byte
		if err == nil {
			_, err = io.ReadFull(conn, b[:])
		}
		ok = err == nil && b[0] == 'x'
		conn.Close()
	}
	listener.Close()
	serverOK := <-done
	return ok && serverOK
}

func TestM2RootfsProcDevicesAndNetwork(t *testing.T) {
	root := m2Root(t)
	marker, err := os.CreateTemp("/run", "gocontainer-host-marker-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(marker.Name())
	_, _ = marker.WriteString("host-only")
	marker.Close()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	beforeMounts, _ := os.ReadFile("/proc/self/mountinfo")
	hostname, _ := os.Hostname()
	opts := m2Options(root, "report", marker.Name(), strconv.Itoa(os.Getpid()), listener.Addr().String(), "-1")
	result, err, out, stderr := capture(t, opts, runHooks{exec: m2FDAllowlist, ready: func(pid int) error {
		for _, ns := range []string{"pid", "uts", "mnt", "ipc", "net"} {
			parent, e1 := os.Readlink("/proc/self/ns/" + ns)
			child, e2 := os.Readlink(fmt.Sprintf("/proc/%d/ns/%s", pid, ns))
			if e1 != nil || e2 != nil || parent == child {
				return fmt.Errorf("namespace %s not isolated", ns)
			}
		}
		return nil
	}})
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("rootfs run: %+v %v %s", result, err, stderr)
	}
	var report m2Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err, out)
	}
	if report.PID != 1 || report.Hostname != "m2-test" || report.Cwd != "/" || strings.Join(report.Env, "|") != "PATH=/usr/bin:/bin" {
		t.Fatalf("process contract: %+v", report)
	}
	if report.HostMarkerReadable || report.ProcHostVisible || report.CwdEscape || report.OldrootPresent || report.LeakedDirectoryUsable {
		t.Fatalf("host path escape: %+v", report)
	}
	if fmt.Sprint(report.PIDs) != "[1]" || !strings.Contains(report.PS, "test-helper") {
		t.Fatalf("proc view: %+v", report)
	}
	if len(report.Mounts) != 4 || report.Mounts["/proc"].Kind != "proc" || report.Mounts["/tmp"].Kind != "tmpfs" || report.Mounts["/dev"].Kind != "tmpfs" {
		t.Fatalf("mount inventory: %+v", report.Mounts)
	}
	for _, flag := range []string{"nosuid", "nodev", "noexec"} {
		if !strings.Contains(report.Mounts["/proc"].Options, flag) {
			t.Fatal("missing proc mount flag", flag)
		}
	}
	if !report.TmpSticky || !report.TmpWrite || !report.NullOK || !report.ZeroOK || !report.FullOK || !report.RandomOK || !report.StdioLinks {
		t.Fatalf("virtual filesystem contract: %+v", report)
	}
	for name, minor := range map[string]uint64{"null": 3, "zero": 5, "full": 7, "random": 8, "urandom": 9} {
		device := report.Devices[name]
		if device.Major != 1 || device.Minor != minor || device.Mode&syscall.S_IFMT != syscall.S_IFCHR || device.Mode&0o777 != 0o666 {
			t.Fatalf("device %s: %+v", name, device)
		}
	}
	if fmt.Sprint(report.Interfaces) != "[lo]" || !report.LoopbackUp || !report.LoopbackOK || report.HostListenerReachable || report.ExternalReachable {
		t.Fatalf("network none: %+v", report)
	}
	afterMounts, _ := os.ReadFile("/proc/self/mountinfo")
	afterHostname, _ := os.Hostname()
	if !bytes.Equal(beforeMounts, afterMounts) || hostname != afterHostname {
		t.Fatal("host mount/hostname changed")
	}
	for _, dir := range []string{"proc", "tmp", "dev"} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil || len(entries) != 0 {
			t.Fatalf("source %s changed: %v %v", dir, entries, err)
		}
	}
	if data, err := os.ReadFile(marker.Name()); err != nil || string(data) != "host-only" {
		t.Fatal("host marker changed")
	}
	t.Logf("rootfs report: %s", out)
}

func TestM2MountFailureCleanup(t *testing.T) {
	root := m2Root(t)
	before, _ := os.ReadFile("/proc/self/mountinfo")
	for _, stage := range []string{"workspace", "bind", "proc", "tmp", "dev", "pivot", "oldroot-detach"} {
		t.Run(stage, func(t *testing.T) {
			r, err, _, _ := capture(t, m2Options(root, "marker"), runHooks{env: []string{"M2_TEST_ROOTFS_FAIL_STAGE=" + stage}})
			if err == nil || r.ExitCode != 125 || r.ExecConfirmed {
				t.Fatalf("failure %s: %+v %v", stage, r, err)
			}
			if _, err := os.Stat(filepath.Join(root, "payload-marker")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("payload ran after setup failure")
			}
			after, _ := os.ReadFile("/proc/self/mountinfo")
			if !bytes.Equal(before, after) {
				t.Fatal("host mount remains after failure")
			}
		})
	}
}

func TestM2RootfsLockAndIdentity(t *testing.T) {
	root := m2Root(t)
	ready := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		r, err, _, _ := capture(t, m2Options(root, "marker"), runHooks{ready: func(int) error { ready <- struct{}{}; <-release; return nil }})
		if err == nil && r.ExitCode != 0 {
			err = fmt.Errorf("exit %d", r.ExitCode)
		}
		done <- err
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("no READY")
	}
	r, err, _, _ := capture(t, m2Options(root, "marker"), runHooks{})
	if err == nil || r.ExitCode != 125 || !strings.Contains(err.Error(), "locked") {
		t.Error("concurrent rootfs accepted", r, err)
	}
	if _, err := os.Stat(filepath.Join(root, "payload-marker")); !errors.Is(err, os.ErrNotExist) {
		t.Error("payload executed before START")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	r, err, _, _ = capture(t, m2Options(root, "marker"), runHooks{})
	if err != nil || r.ExitCode != 0 {
		t.Fatal("rootfs lock not released", r, err)
	}
	if _, err := os.Stat(filepath.Join(root, "payload-marker")); err != nil {
		t.Fatal("user rootfs not preserved", err)
	}
	other := m2Root(t)
	moved := filepath.Join(filepath.Dir(other), "moved")
	r, err, _, _ = capture(t, m2Options(other, "marker"), runHooks{started: func(int) error {
		if err := os.Rename(other, moved); err != nil {
			return err
		}
		return os.Mkdir(other, 0o755)
	}})
	if err == nil || r.ExitCode != 125 || !strings.Contains(err.Error(), "identity changed") {
		t.Fatal("rootfs pathname replacement accepted", r, err)
	}
}

func TestM2DirectoryFDAndStdio(t *testing.T) {
	root := m2Root(t)
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		t.Fatal(err)
	}
	leaked, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_DUPFD, 200)
	_ = syscall.Close(fd)
	if errno != 0 {
		t.Fatal(errno)
	}
	defer syscall.Close(int(leaked))
	r, err, out, _ := capture(t, m2Options(root, "report", "/run/gocontainer-m2-absent-marker", strconv.Itoa(os.Getpid()), "127.0.0.1:1", strconv.Itoa(int(leaked))), runHooks{env: []string{fmt.Sprintf("M2_TEST_LEAKFD=%d", leaked)}, exec: m2FDAllowlist})
	if err != nil || r.ExitCode != 0 || !r.ExecConfirmed {
		t.Fatal("directory FD leaked", r, err)
	}
	var report m2Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err, out)
	}
	if report.LeakedDirectoryUsable {
		t.Fatal("payload could fchdir to an inherited host directory")
	}
	dir, err := os.Open("/")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	r, err = run(context.Background(), m2Options(root, "marker"), dir, os.Stderr, runHooks{})
	if err == nil || r.ExitCode != 125 {
		t.Fatal("directory stdout accepted", r, err)
	}
}

func TestM2InvalidRootfsAndExit(t *testing.T) {
	root := m2Root(t)
	link := filepath.Join(filepath.Dir(root), "symlink")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", link, filepath.Join(root, "missing")} {
		r, err, _, _ := capture(t, m2Options(path, "marker"), runHooks{})
		if err == nil || r.ExitCode != 125 || r.ExecConfirmed {
			t.Fatal("unsafe root accepted", path, r, err)
		}
	}
	if err := os.Remove(filepath.Join(root, "proc")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/proc", filepath.Join(root, "proc")); err != nil {
		t.Fatal(err)
	}
	r, err, _, _ := capture(t, m2Options(root, "marker"), runHooks{})
	if err == nil || r.ExitCode != 125 {
		t.Fatal("symlink mount target accepted", r, err)
	}
	root = m2Root(t)
	for _, tc := range []struct {
		args []string
		code int
	}{{[]string{"/bin/sh", "-c", "exit 7"}, 7}, {[]string{"/missing"}, 127}, {[]string{"/rootfs-marker"}, 126}} {
		opts := m2Options(root)
		opts.Args = tc.args
		r, err, _, _ := capture(t, opts, runHooks{})
		if r.ExitCode != tc.code || (tc.code == 7 && err != nil) {
			t.Fatal("exit contract", r, err)
		}
	}
}

func m2ParentHarness() int {
	root := os.Args[2]
	null, _ := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	defer null.Close()
	pause := func(pid int) error {
		fmt.Fprintln(os.Stdout, pid)
		var b [1]byte
		_, err := os.Stdin.Read(b[:])
		return err
	}
	hooks := runHooks{ready: pause}
	if len(os.Args) > 3 && os.Args[3] == "before-config" {
		hooks = runHooks{started: pause}
	}
	r, err := run(context.Background(), m2Options(root, "marker"), null, os.Stderr, hooks)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return r.ExitCode
}

func TestM2TimeoutParentDeathAndRepeat(t *testing.T) {
	root := m2Root(t)
	before, _ := os.ReadFile("/proc/self/mountinfo")
	for _, fault := range []string{"ready-stall", "exec-stall"} {
		opts := m2Options(root, "marker")
		opts.SetupTimeout = 200 * time.Millisecond
		r, err, _, _ := capture(t, opts, runHooks{env: []string{"M1_TEST_FAULT=" + fault}})
		if err == nil || r.ExitCode != 125 {
			t.Fatal("timeout", r, err)
		}
	}
	exe, _ := os.Executable()
	for _, stage := range []string{"before-config", "ready"} {
		cmd := exec.Command(exe, "_m2-harness", root, stage)
		stdin, _ := cmd.StdinPipe()
		defer stdin.Close()
		stdout, _ := cmd.StdoutPipe()
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer cmd.Process.Kill()
		var pid int
		if _, err := fmt.Fscanln(stdout, &pid); err != nil {
			cmd.Wait()
			t.Fatal("parent did not reach READY", err)
		}
		child, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		defer child.Release()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		var forced atomic.Bool
		timer := time.AfterFunc(2*time.Second, func() { forced.Store(true); _ = child.Kill() })
		_, err = waitTerminal(pid)
		stopped := timer.Stop()
		if err != nil || !stopped || forced.Load() {
			t.Fatal("parent death cleanup", err)
		}
		if _, err := os.Stat(filepath.Join(root, "payload-marker")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("payload ran after parent death")
		}
	}
	waitOpts := m2Options(root, "wait")
	waitOpts.SetupTimeout = time.Second
	if r, err, _, _ := capture(t, waitOpts, runHooks{}); err != nil || r.ExitCode != 0 {
		t.Fatal("setup timeout affected rooted payload", r, err)
	}
	for i := 0; i < 20; i++ {
		hooks := runHooks{}
		if i%2 == 1 {
			hooks.env = []string{"M2_TEST_ROOTFS_FAIL_STAGE=pivot"}
		}
		r, err, _, _ := capture(t, m2Options(root, "marker"), hooks)
		if i%2 == 0 && (err != nil || r.ExitCode != 0) {
			t.Fatal(i, r, err)
		}
		if i%2 == 1 && (err == nil || r.ExitCode != 125) {
			t.Fatal(i, r, err)
		}
	}
	after, _ := os.ReadFile("/proc/self/mountinfo")
	if !bytes.Equal(before, after) {
		t.Fatal("host mounts accumulated")
	}
	var status syscall.WaitStatus
	if pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil); err != syscall.ECHILD || pid > 0 {
		t.Fatal("child remains", pid, err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal("rootfs source deleted", err)
	}
}
