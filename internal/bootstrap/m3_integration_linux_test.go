//go:build linux && integration

package bootstrap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func m3Payload() int {
	mode := os.Args[2]
	startWorker := func(worker string, setsid bool) (*os.Process, error) {
		return os.StartProcess("/test-helper", []string{"/test-helper", "_m3-payload", worker}, &os.ProcAttr{
			Dir: "/", Env: []string{"PATH=/usr/bin:/bin"}, Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
			Sys: &syscall.SysProcAttr{Setsid: setsid},
		})
	}
	marker := func(name string) { _ = os.WriteFile("/"+name, []byte(strconv.Itoa(os.Getpid())), 0o600) }
	waitFile := func(name string) bool {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat("/" + name); err == nil {
				return true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return false
	}
	switch mode {
	case "report":
		fmt.Printf("pid=%d ppid=%d pgid=%d\n", os.Getpid(), os.Getppid(), syscall.Getpgrp())
		for _, fd := range []int{3, 4, 200} {
			if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0); errno == 0 && fd == 200 {
				return 9
			}
		}
		return 7
	case "signals", "signal-worker":
		ch := make(chan os.Signal, 8)
		signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT)
		if mode == "signal-worker" {
			marker("worker-ready")
			for sig := range ch {
				marker("worker-" + strconv.Itoa(int(sig.(syscall.Signal))))
				if sig != syscall.SIGHUP {
					return 0
				}
			}
		}
		worker, err := startWorker("signal-worker", false)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 10
		}
		defer worker.Release()
		if !waitFile("worker-ready") {
			return 11
		}
		marker("ready")
		for sig := range ch {
			n := int(sig.(syscall.Signal))
			if !waitFile("worker-" + strconv.Itoa(n)) {
				return 12
			}
			marker("main-" + strconv.Itoa(n))
			if sig != syscall.SIGHUP {
				return 20 + n
			}
		}
	case "ignore", "ignore-worker":
		signal.Ignore(syscall.SIGTERM, syscall.SIGINT)
		if mode == "ignore" {
			worker, err := startWorker("ignore-worker", true)
			if err != nil {
				return 10
			}
			defer worker.Release()
			if !waitFile("worker-ready") {
				return 11
			}
			marker("ready")
		} else {
			marker("worker-ready")
		}
		for {
			time.Sleep(time.Hour)
		}
	case "orphan":
		worker, err := startWorker("orphan-parent", false)
		if err != nil {
			return 10
		}
		if _, err := worker.Wait(); err != nil {
			return 11
		}
		if !waitFile("orphan-adopted") {
			return 12
		}
		raw, err := os.ReadFile("/orphan-pid")
		if err != nil {
			return 13
		}
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat("/proc/" + string(raw)); errors.Is(err, os.ErrNotExist) {
				fmt.Println("orphan adopted and reaped")
				return 0
			}
			time.Sleep(5 * time.Millisecond)
		}
		return 14
	case "orphan-parent":
		worker, err := startWorker("orphan-child", false)
		if err != nil {
			return 10
		}
		_ = os.WriteFile("/orphan-pid", []byte(strconv.Itoa(worker.Pid)), 0o600)
		_ = worker.Release() // Deliberately exit without waiting.
		return 0
	case "orphan-child":
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if os.Getppid() == 1 {
				marker("orphan-adopted")
				return 0
			}
			time.Sleep(5 * time.Millisecond)
		}
		return 15
	case "leave-tree":
		worker, err := startWorker("ignore-worker", true)
		if err != nil {
			return 10
		}
		_ = worker.Release()
		if !waitFile("worker-ready") {
			return 11
		}
		return 7
	case "flood":
		block := bytes.Repeat([]byte("x"), 32*1024)
		for range 1024 {
			if _, err := os.Stdout.Write(block); err != nil {
				return 10
			}
			if _, err := os.Stderr.Write(block); err != nil {
				return 11
			}
		}
		return 7
	case "self-term":
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		time.Sleep(time.Second)
		return 10
	case "wait":
		time.Sleep(300 * time.Millisecond)
		return 0
	}
	return 125
}

func m3Options(root, mode string) Options {
	return Options{Rootfs: root, Hostname: "m3-test", Args: []string{"/test-helper", "_m3-payload", mode}, SetupTimeout: 3 * time.Second, StopTimeout: 250 * time.Millisecond}
}

func m3Capture(t *testing.T, opts Options, hooks runHooks) (Result, error, string, string) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	errOut, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer errOut.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	result, runErr := monitorRun(ctx, opts, out, errOut, hooks)
	stdout, _ := os.ReadFile(out.Name())
	stderr, _ := os.ReadFile(errOut.Name())
	return result, runErr, string(stdout), string(stderr)
}

func m3WaitFile(path string) error {
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return fmt.Errorf("marker timeout: %s", path)
}

func TestM3SupervisorAndExit(t *testing.T) {
	root := m2Root(t)
	r, err, out, stderr := m3Capture(t, m3Options(root, "report"), runHooks{})
	var pid, ppid, pgid int
	_, scanErr := fmt.Sscanf(out, "pid=%d ppid=%d pgid=%d", &pid, &ppid, &pgid)
	if err != nil || scanErr != nil || pid <= 1 || ppid != 1 || pgid != pid || !r.ExecConfirmed || r.ExitCode != 7 {
		t.Fatalf("result=%+v err=%v out=%q stderr=%q", r, err, out, stderr)
	}
	for _, tc := range []struct {
		args []string
		code int
		exec bool
	}{
		{[]string{"/missing"}, 127, false}, {[]string{"/rootfs-marker"}, 126, false},
		{[]string{"/test-helper", "_m3-payload", "self-term"}, 143, true},
		{[]string{"/test-helper", "_m3-payload", "leave-tree"}, 7, true},
	} {
		opts := m3Options(root, "")
		opts.Args = tc.args
		r, err, _, _ := m3Capture(t, opts, runHooks{})
		if r.ExitCode != tc.code || r.ExecConfirmed != tc.exec || (err != nil) == tc.exec {
			t.Fatalf("args=%v result=%+v err=%v", tc.args, r, err)
		}
	}
}

func TestM3RootfsBoundaries(t *testing.T) {
	root := m2Root(t)
	marker, err := os.CreateTemp("/run", "gocontainer-m3-host-")
	if err != nil {
		t.Fatal(err)
	}
	marker.Close()
	defer os.Remove(marker.Name())
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	opts := m2Options(root, "report", marker.Name(), strconv.Itoa(os.Getpid()), listener.Addr().String(), "-1")
	r, err, out, stderr := m3Capture(t, opts, runHooks{ready: func(pid int) error {
		for _, ns := range []string{"pid", "mnt", "uts", "ipc", "net"} {
			host, e1 := os.Readlink("/proc/self/ns/" + ns)
			child, e2 := os.Readlink(fmt.Sprintf("/proc/%d/ns/%s", pid, ns))
			if e1 != nil || e2 != nil || host == child {
				return fmt.Errorf("namespace %s not isolated", ns)
			}
		}
		return nil
	}})
	if err != nil || r.ExitCode != 0 {
		t.Fatalf("result=%+v err=%v stderr=%s", r, err, stderr)
	}
	var report m2Report
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err, out)
	}
	if report.PID <= 1 || fmt.Sprint(report.PIDs) != fmt.Sprintf("[1 %d]", report.PID) || report.Cwd != "/" || strings.Join(report.Env, "|") != "PATH=/usr/bin:/bin" {
		t.Fatalf("supervised process contract: %+v", report)
	}
	if report.HostMarkerReadable || report.ProcHostVisible || report.CwdEscape || report.OldrootPresent || report.LeakedDirectoryUsable || len(report.Mounts) != 4 {
		t.Fatalf("mount or FD boundary failed: %+v", report)
	}
	if !report.TmpSticky || !report.TmpWrite || !report.NullOK || !report.ZeroOK || !report.FullOK || !report.RandomOK || !report.StdioLinks {
		t.Fatalf("virtual filesystems failed: %+v", report)
	}
	if fmt.Sprint(report.Interfaces) != "[lo]" || !report.LoopbackUp || !report.LoopbackOK || report.HostListenerReachable || report.ExternalReachable {
		t.Fatalf("network isolation failed: %+v", report)
	}
	t.Logf("supervised rootfs report: %s", out)
}

func TestM3SignalsReachProcessGroup(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT} {
		t.Run(sig.String(), func(t *testing.T) {
			root := m2Root(t)
			opts := m3Options(root, "signals")
			opts.StopTimeout = 2 * time.Second
			ch := make(chan os.Signal, 2)
			opts.Signals = ch
			senderDone := make(chan error, 1)
			var initPID int
			hooks := runHooks{running: func(pid int) error {
				if err := m3WaitFile(filepath.Join(root, "ready")); err != nil {
					return err
				}
				initPID = pid
				ch <- syscall.SIGHUP
				go func() {
					err := m3WaitFile(filepath.Join(root, "main-1"))
					if err == nil {
						ch <- sig
					}
					senderDone <- err
				}()
				return nil
			}}
			r, err, out, stderr := m3Capture(t, opts, hooks)
			if initPID != 0 {
				if err := <-senderDone; err != nil {
					t.Fatal(err)
				}
			}
			if err != nil || r.ExitCode != 20+int(sig) || !r.ExecConfirmed {
				t.Fatalf("result=%+v err=%v out=%s stderr=%s", r, err, out, stderr)
			}
			if _, err := os.Stat(fmt.Sprintf("/proc/%d", initPID)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("init remains: %v", err)
			}
		})
	}
}

func TestM3OrphanReaper(t *testing.T) {
	r, err, out, stderr := m3Capture(t, m3Options(m2Root(t), "orphan"), runHooks{})
	if err != nil || r.ExitCode != 0 || out != "orphan adopted and reaped\n" {
		t.Fatalf("result=%+v err=%v out=%q stderr=%q", r, err, out, stderr)
	}
}

func m3Descendants(pid int) ([]int, error) {
	all := []int{pid}
	for i := 0; i < len(all); i++ {
		threads, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", all[i]))
		if err != nil {
			return nil, err
		}
		for _, thread := range threads {
			data, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%s/children", all[i], thread.Name()))
			if err != nil {
				return nil, err
			}
			for _, raw := range strings.Fields(string(data)) {
				child, err := strconv.Atoi(raw)
				if err != nil {
					return nil, err
				}
				all = append(all, child)
			}
		}
	}
	return all, nil
}

func TestM3StopTimeoutKillsWholeNamespace(t *testing.T) {
	root := m2Root(t)
	opts := m3Options(root, "ignore")
	ch := make(chan os.Signal, 1)
	opts.Signals = ch
	var tree []int
	hooks := runHooks{running: func(pid int) error {
		if err := m3WaitFile(filepath.Join(root, "ready")); err != nil {
			return err
		}
		var err error
		tree, err = m3Descendants(pid)
		if err != nil {
			return err
		}
		if len(tree) != 3 {
			return fmt.Errorf("expected init, main, setsid worker; got %v", tree)
		}
		ch <- syscall.SIGTERM
		return nil
	}}
	start := time.Now()
	r, err, out, stderr := m3Capture(t, opts, hooks)
	if err != nil || r.ExitCode != 137 || r.Signal != 9 || time.Since(start) > 4*time.Second {
		t.Fatalf("result=%+v err=%v out=%s stderr=%s", r, err, out, stderr)
	}
	for _, pid := range tree {
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("tree process %d remains: %v", pid, err)
		}
	}
	// The source lock must also have been released after forceful shutdown.
	r, err, _, _ = m3Capture(t, m3Options(root, "report"), runHooks{})
	if err != nil || r.ExitCode != 7 {
		t.Fatalf("reuse result=%+v err=%v", r, err)
	}
}

func TestM3BoundedLogsAndUnreadOutput(t *testing.T) {
	for _, mode := range []string{"normal", "unread", "broken"} {
		t.Run(mode, func(t *testing.T) {
			opts := m3Options(m2Root(t), "flood")
			opts.LogDir = filepath.Join(t.TempDir(), "logs")
			opts.LogLimit = 1 << 20
			var out, errOut *os.File
			var originalFlags uintptr
			readFlags := func(file *os.File) uintptr {
				raw, err := file.SyscallConn()
				if err != nil {
					t.Fatal(err)
				}
				var flags uintptr
				if err := raw.Control(func(fd uintptr) { flags, _, _ = syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0) }); err != nil {
					t.Fatal(err)
				}
				return flags
			}
			if mode != "normal" {
				r, w, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				defer w.Close()
				if mode == "broken" {
					r.Close()
				}
				out, errOut = w, w
				originalFlags = readFlags(w)
			} else {
				var err error
				out, err = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer out.Close()
				errOut = out
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			r, err := monitor(ctx, opts, out, errOut)
			if err != nil || r.ExitCode != 7 || !r.StdoutTruncated || !r.StderrTruncated {
				t.Fatalf("result=%+v err=%v", r, err)
			}
			if mode != "normal" && (!r.StdoutDropped || !r.StderrDropped || readFlags(out) != originalFlags) {
				t.Fatalf("attach policy or caller flags changed: %+v", r)
			}
			for _, name := range []string{"stdout.log", "stderr.log"} {
				data, err := os.ReadFile(filepath.Join(opts.LogDir, name))
				if err != nil || len(data) != int(opts.LogLimit)+len(truncationMarker) || !bytes.HasSuffix(data, []byte(truncationMarker)) {
					t.Fatalf("%s length=%d err=%v", name, len(data), err)
				}
			}
		})
	}
}

func TestM3SetupFailureAndLogFailure(t *testing.T) {
	for _, fault := range []string{"setup-error", "ready-stall", "exec-stall", "exec-exit-zero"} {
		t.Run(fault, func(t *testing.T) {
			opts := m3Options(m2Root(t), "report")
			opts.SetupTimeout = 150 * time.Millisecond
			r, err, _, _ := m3Capture(t, opts, runHooks{env: []string{"M1_TEST_FAULT=" + fault}})
			if err == nil || r.ExitCode != 125 || r.ExecConfirmed {
				t.Fatalf("result=%+v err=%v", r, err)
			}
		})
	}
	opts := m3Options(m2Root(t), "report")
	opts.LogDir = filepath.Join(t.TempDir(), "logs")
	r, err, _, _ := m3Capture(t, opts, runHooks{ready: func(int) error { return os.Remove(opts.LogDir) }})
	if err == nil || r.ExitCode != 125 {
		t.Fatalf("log failure result=%+v err=%v", r, err)
	}
	opts.LogDir = filepath.Join(t.TempDir(), "exclusive-logs")
	protected := filepath.Join(t.TempDir(), "protected")
	if err := os.WriteFile(protected, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err, _, _ = m3Capture(t, opts, runHooks{ready: func(int) error {
		return os.Symlink(protected, filepath.Join(opts.LogDir, "stdout.log"))
	}})
	data, readErr := os.ReadFile(protected)
	if err == nil || r.ExitCode != 125 || readErr != nil || string(data) != "keep" {
		t.Fatalf("log symlink overwrite: %+v %v %q", r, err, data)
	}
	// Existing paths, including symlinks, are never overwritten.
	r, err, _, _ = m3Capture(t, opts, runHooks{})
	if err == nil || r.ExecConfirmed {
		t.Fatalf("existing log-dir accepted: %+v %v", r, err)
	}
}

func TestM3BarrierFDAndContext(t *testing.T) {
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
	if leaked != 200 {
		t.Fatalf("FD 200 unavailable: got %d", leaked)
	}
	r, err, _, _ := m3Capture(t, m3Options(root, "report"), runHooks{env: []string{"M2_TEST_LEAKFD=200"}})
	if err != nil || r.ExitCode != 7 {
		t.Fatalf("directory FD escaped: %+v %v", r, err)
	}
	opts := m3Options(root, "")
	opts.Args = []string{"/bin/sh", "-c", "echo started >/payload-marker"}
	r, err, _, _ = m3Capture(t, opts, runHooks{ready: func(int) error {
		if _, err := os.Stat(filepath.Join(root, "payload-marker")); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("workload ran before START: %v", err)
		}
		return nil
	}})
	if err != nil || r.ExitCode != 0 {
		t.Fatalf("barrier: %+v %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(root, "payload-marker")); err != nil {
		t.Fatal(err)
	}
	opts = m3Options(root, "wait")
	opts.SetupTimeout = 150 * time.Millisecond
	r, err, _, _ = m3Capture(t, opts, runHooks{})
	if err != nil || r.ExitCode != 0 {
		t.Fatalf("setup deadline killed running workload: %+v %v", r, err)
	}
	opts = m3Options(root, "signals")
	opts.StopTimeout = 2 * time.Second
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, err = monitorRun(ctx, opts, null, null, runHooks{running: func(int) error {
		if err := m3WaitFile(filepath.Join(root, "ready")); err != nil {
			return err
		}
		cancel()
		return nil
	}})
	if err != nil || r.ExitCode != 35 {
		t.Fatalf("context did not forward TERM: %+v %v", r, err)
	}
}

func m3ParentHarness() int {
	opts := m3Options(os.Args[2], "ignore")
	_, err := monitorRun(context.Background(), opts, os.Stdout, os.Stderr, runHooks{running: func(pid int) error {
		if err := m3WaitFile(filepath.Join(opts.Rootfs, "ready")); err != nil {
			return err
		}
		fmt.Println("INIT", pid)
		_, err := bufio.NewReader(os.Stdin).ReadString('\n')
		return err
	}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return 125
}

func TestM3MonitorDeathAndRepeatedRuns(t *testing.T) {
	root := m2Root(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "_m3-harness", root)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("harness: %v stderr=%s", err, &stderr)
	}
	var initPID int
	if _, err := fmt.Sscanf(line, "INIT %d", &initPID); err != nil {
		t.Fatal(line)
	}
	tree, err := m3Descendants(initPID)
	if err != nil {
		t.Fatal(err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	// TestMain is a subreaper, so it owns the orphan init after monitor death.
	var ws syscall.WaitStatus
	for {
		_, err = syscall.Wait4(initPID, &ws, 0, nil)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil || !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("init death: %v %v", ws, err)
	}
	for _, pid := range tree {
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("process %d remains: %v", pid, err)
		}
	}
	before, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		r, err, _, _ := m3Capture(t, m3Options(root, "leave-tree"), runHooks{})
		if err != nil || r.ExitCode != 7 {
			t.Fatalf("repeat result=%+v err=%v", r, err)
		}
	}
	after, _ := os.ReadFile("/proc/self/mountinfo")
	if !bytes.Equal(before, after) {
		t.Fatal("host mounts changed")
	}
	var status syscall.WaitStatus
	if pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil); pid != -1 || err != syscall.ECHILD {
		t.Fatalf("unexpected child pid=%d err=%v", pid, err)
	}
}
