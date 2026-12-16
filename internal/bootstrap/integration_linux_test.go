//go:build linux && integration

package bootstrap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == "_security-before" {
		runtime.LockOSThread()
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "_bootstrap":
			os.Exit(childMain(faultHooks()))
		case "_payload":
			os.Exit(payload())
		case "_m2-payload":
			os.Exit(m2Payload())
		case "_m3-payload":
			os.Exit(m3Payload())
		case "_m3-harness":
			os.Exit(m3ParentHarness())
		case "_m2-harness":
			os.Exit(m2ParentHarness())
		case "_harness":
			os.Exit(parentHarness())
		case "_deny-ptrace":
			os.Exit(denyPtraceHarness())
		case "_security-before", "_security-after":
			os.Exit(securitySpike())
		}
	}
	if os.Geteuid() != 0 || runtime.GOARCH != "amd64" {
		fmt.Fprintln(os.Stderr, "M1 integration requires Linux amd64 root; refusing to skip")
		os.Exit(125)
	}
	// Test-only ownership of orphaned grandchildren, so parent-death cases can
	// wait them deterministically without depending on the host init reaper.
	if _, _, err := syscall.Syscall6(syscall.SYS_PRCTL, 36, 1, 0, 0, 0, 0); err != 0 {
		fmt.Fprintln(os.Stderr, "test subreaper:", err)
		os.Exit(125)
	}
	os.Exit(m.Run())
}

func faultHooks() childHooks {
	h := childHooks{allowHost: true}
	if raw := os.Getenv("M2_TEST_LEAKFD"); raw != "" {
		h.beforeSetup = func() error {
			fd, err := strconv.Atoi(raw)
			if err != nil {
				return err
			}
			var st syscall.Stat_t
			if err := syscall.Fstat(fd, &st); err != nil {
				return fmt.Errorf("test did not inherit directory FD: %w", err)
			}
			if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
				return fmt.Errorf("test FD is not a directory")
			}
			return nil
		}
	}
	if failStage := os.Getenv("M2_TEST_ROOTFS_FAIL_STAGE"); failStage != "" {
		h.rootfsStage = func(stage string) error {
			if stage == failStage {
				return fmt.Errorf("injected rootfs failure after %s", stage)
			}
			return nil
		}
	}
	switch os.Getenv("M1_TEST_FAULT") {
	case "setup-error":
		h.beforeSetup = func() error { return errors.New("injected setup failure") }
	case "early-exit":
		h.beforeReady = func(*os.File, *os.File) error { os.Exit(0); return nil }
	case "ready-stall":
		h.beforeReady = func(control, _ *os.File) error { _, err := io.Copy(io.Discard, control); return err }
	case "exec-stall":
		h.beforeExec = func(control, _ *os.File) error { _, err := io.Copy(io.Discard, control); return err }
	case "exec-exit-zero":
		h.beforeExec = func(*os.File, *os.File) error { os.Exit(0); return nil }
	case "ready-version", "ready-truncated", "ready-oversized", "ready-order":
		h.beforeReady = func(_, status *os.File) error {
			data := "{\"version\":2,\"type\":\"READY\"}\n"
			switch os.Getenv("M1_TEST_FAULT") {
			case "ready-truncated":
				data = "{\"version\":1"
			case "ready-oversized":
				data = strings.Repeat("x", maxFrame+1) + "\n"
			case "ready-order":
				data = "{\"version\":1,\"type\":\"EXECING\"}\n"
			}
			_, _ = status.Write([]byte(data))
			os.Exit(0)
			return nil
		}
	}
	if target := os.Getenv("M1_TEST_MOUNT"); target != "" {
		h.beforeReady = func(*os.File, *os.File) error {
			if err := syscall.Mount("tmpfs", target, "tmpfs", 0, "size=1m"); err != nil {
				return err
			}
			if os.Getenv("M1_TEST_FAULT") == "mount-error" {
				return errors.New("injected failure after tmpfs mount")
			}
			return os.WriteFile(filepath.Join(target, "child-only"), []byte("isolated"), 0o600)
		}
	}
	return h
}

type payloadReport struct {
	PID      int      `json:"pid"`
	Hostname string   `json:"hostname"`
	Cwd      string   `json:"cwd"`
	Env      []string `json:"env"`
	FDs      []int    `json:"fds"`
	StdinEOF bool     `json:"stdinEOF"`
}

func payload() int {
	mode := os.Args[2]
	if mode == "exit7" {
		return 7
	}
	if mode == "wait" {
		time.Sleep(1500 * time.Millisecond)
		return 0
	}
	if len(os.Args) > 3 {
		if err := os.WriteFile(os.Args[3], []byte("started"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	hostname, _ := os.Hostname()
	cwd, _ := os.Getwd()
	r := payloadReport{PID: os.Getpid(), Hostname: hostname, Cwd: cwd, Env: os.Environ()}
	for fd := 0; fd < 128; fd++ {
		if _, _, err := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0); err == 0 {
			r.FDs = append(r.FDs, fd)
		}
	}
	var b [1]byte
	_, err := os.Stdin.Read(b[:])
	r.StdinEOF = err == io.EOF
	_ = json.NewEncoder(os.Stdout).Encode(r)
	return 0
}

func testOptions(t *testing.T, mode string, extra ...string) Options {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Options{Hostname: "m1-test", Args: append([]string{exe, "_payload", mode}, extra...), SetupTimeout: 2 * time.Second}
}

func capture(t *testing.T, opts Options, hooks runHooks) (Result, error, string, string) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	errOut, err := os.CreateTemp(t.TempDir(), "stderr-")
	if err != nil {
		t.Fatal(err)
	}
	defer errOut.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	result, runErr := run(ctx, opts, out, errOut, hooks)
	stdout, _ := os.ReadFile(out.Name())
	stderr, _ := os.ReadFile(errOut.Name())
	return result, runErr, string(stdout), string(stderr)
}

func TestM1NamespaceBarrierAndEnvironment(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	before, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	hostname, _ := os.Hostname()
	t.Setenv("M1_HOST_SENTINEL", "must-not-leak")
	ready := make(chan int, 1)
	release := make(chan struct{})
	type outcome struct {
		result         Result
		err            error
		stdout, stderr string
	}
	done := make(chan outcome, 1)
	opts := testOptions(t, "report", marker)
	go func() {
		r, e, out, errOut := capture(t, opts, runHooks{
			ready: func(pid int) error { ready <- pid; <-release; return nil },
			exec: func(pid int) error {
				files, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
				if err != nil {
					return err
				}
				var names []string
				for _, file := range files {
					names = append(names, file.Name())
				}
				if strings.Join(names, ",") != "0,1,2" {
					return fmt.Errorf("FD inheritance at exec stop: %v", names)
				}
				return nil
			},
		})
		done <- outcome{r, e, out, errOut}
	}()
	select {
	case pid := <-ready:
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Error("payload ran before START")
		}
		for _, ns := range []string{"pid", "uts", "mnt", "ipc"} {
			parent, e1 := os.Readlink("/proc/self/ns/" + ns)
			child, e2 := os.Readlink(fmt.Sprintf("/proc/%d/ns/%s", pid, ns))
			if e1 != nil || e2 != nil || parent == child {
				t.Errorf("%s: parent=%s child=%s errors=%v/%v", ns, parent, child, e1, e2)
			}
		}
	case <-time.After(5 * time.Second):
		t.Error("no READY handshake")
	}
	close(release)
	got := <-done
	if got.err != nil || got.result.ExitCode != 0 || !got.result.ExecConfirmed {
		t.Fatalf("result=%+v err=%v stderr=%s", got.result, got.err, got.stderr)
	}
	var report payloadReport
	if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
		t.Fatal(err, got.stdout)
	}
	if report.PID != 1 || report.Hostname != "m1-test" || report.Cwd != "/" || !report.StdinEOF || strings.Join(report.Env, "|") != "PATH=/usr/bin:/bin" {
		t.Fatalf("payload contract: %+v", report)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("marker missing after START", err)
	}
	after, _ := os.ReadFile("/proc/self/mountinfo")
	hostnameAfter, _ := os.Hostname()
	if string(before) != string(after) || hostname != hostnameAfter {
		t.Fatal("host environment changed")
	}
	t.Logf("payload report: %s", got.stdout)
}

func TestM1MountPropagation(t *testing.T) {
	target := t.TempDir()
	parentBefore, _ := os.ReadFile("/proc/self/mountinfo")
	r, err, _, stderr := capture(t, testOptions(t, "report"), runHooks{
		env: []string{"M1_TEST_MOUNT=" + target},
		ready: func(pid int) error {
			if _, err := os.Stat(filepath.Join(target, "child-only")); !errors.Is(err, os.ErrNotExist) {
				return errors.New("child mount visible on host")
			}
			childMounts, err := os.ReadFile(fmt.Sprintf("/proc/%d/mountinfo", pid))
			if err != nil || !strings.Contains(string(childMounts), target) {
				return fmt.Errorf("child mount absent: %v", err)
			}
			return nil
		},
	})
	if err != nil || r.ExitCode != 0 {
		t.Fatalf("%+v %v %s", r, err, stderr)
	}
	after, _ := os.ReadFile("/proc/self/mountinfo")
	if string(parentBefore) != string(after) {
		t.Fatal("host mount table changed")
	}
	if _, err := os.Stat(filepath.Join(target, "child-only")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("mount remains after exit")
	}
	r, err, _, _ = capture(t, testOptions(t, "report"), runHooks{env: []string{"M1_TEST_MOUNT=" + target, "M1_TEST_FAULT=mount-error"}})
	if err == nil || r.ExitCode != 125 || r.ExecConfirmed {
		t.Fatalf("mount setup failure: %+v %v", r, err)
	}
	after, _ = os.ReadFile("/proc/self/mountinfo")
	if string(parentBefore) != string(after) {
		t.Fatal("failed setup left a host mount")
	}
}

func TestM1ExitAndExecEvidence(t *testing.T) {
	for _, mode := range []string{"report", "exit7"} {
		r, err, _, stderr := capture(t, testOptions(t, mode), runHooks{})
		want := 0
		if mode == "exit7" {
			want = 7
		}
		if err != nil || r.ExitCode != want || !r.ExecConfirmed {
			t.Fatalf("%s: %+v %v %s", mode, r, err, stderr)
		}
	}
	notExec := filepath.Join(t.TempDir(), "not-executable")
	if err := os.WriteFile(notExec, []byte("no"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		path string
		code int
	}{{"/m1-missing-binary", 127}, {notExec + "/not-a-directory", 127}, {notExec, 126}} {
		opts := testOptions(t, "report")
		opts.Args = []string{tt.path}
		r, err, _, _ := capture(t, opts, runHooks{})
		if err == nil || r.ExitCode != tt.code || r.ExecConfirmed {
			t.Fatalf("exec failure: %+v %v", r, err)
		}
	}
	// A clean exit after EXECING and pipe EOF must not be confused with exec.
	r, err, _, _ := capture(t, testOptions(t, "report"), runHooks{env: []string{"M1_TEST_FAULT=exec-exit-zero"}})
	if err == nil || r.ExitCode != 125 || r.ExecConfirmed {
		t.Fatalf("false exec success: %+v %v", r, err)
	}
}

func TestM1SetupAndProtocolFailures(t *testing.T) {
	for _, fault := range []string{"setup-error", "early-exit", "ready-version", "ready-truncated", "ready-oversized", "ready-order"} {
		t.Run(fault, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "marker")
			r, err, _, _ := capture(t, testOptions(t, "report", marker), runHooks{env: []string{"M1_TEST_FAULT=" + fault}})
			if err == nil || r.ExitCode != 125 || r.ExecConfirmed {
				t.Fatalf("%+v %v", r, err)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("payload executed after bootstrap failure")
			}
		})
	}
	frames := [][]byte{
		[]byte("{\"version\":1,\"type\":\"READY\"}\n"),
		[]byte("{\"version\":2,\"type\":\"START\"}\n"),
		[]byte("{\"version\":1,\"type\":\"START\",\"extra\":true}\n"),
		[]byte("{\"version\":1,\"type\":\"START\"}\n{}\n"),
	}
	for i, frame := range frames {
		r, err, _, _ := capture(t, testOptions(t, "report"), runHooks{startFrame: frame})
		if err == nil || r.ExitCode != 125 || r.ExecConfirmed {
			t.Fatalf("frame %d: %+v %v", i, r, err)
		}
	}
	for _, frame := range [][]byte{nil, []byte("{\"version\":1"), []byte(strings.Repeat("x", maxFrame+1) + "\n")} {
		r, err, _, _ := capture(t, testOptions(t, "report"), runHooks{startFrame: frame, closeStart: true})
		if err == nil || r.ExitCode != 125 || r.ExecConfirmed {
			t.Fatalf("control EOF/invalid frame accepted: %+v %v", r, err)
		}
	}
}

func TestM1TimeoutAndPayloadLifetime(t *testing.T) {
	for _, fault := range []string{"ready-stall", "exec-stall"} {
		opts := testOptions(t, "report")
		opts.SetupTimeout = 150 * time.Millisecond
		start := time.Now()
		r, err, _, _ := capture(t, opts, runHooks{env: []string{"M1_TEST_FAULT=" + fault}})
		if err == nil || r.ExitCode != 125 || time.Since(start) > 3*time.Second || !strings.Contains(err.Error(), "timeout") {
			t.Fatalf("%s %+v %v", fault, r, err)
		}
	}
	opts := testOptions(t, "wait")
	opts.SetupTimeout = time.Second
	r, err, _, _ := capture(t, opts, runHooks{})
	if err != nil || r.ExitCode != 0 || !r.ExecConfirmed {
		t.Fatalf("setup timeout affected running payload: %+v %v", r, err)
	}
}

func parentHarness() int {
	stage, marker := os.Args[2], os.Args[3]
	exe, _ := os.Executable()
	opts := Options{Hostname: "m1-parent-death", Args: []string{exe, "_payload", "report", marker}, SetupTimeout: 5 * time.Second}
	pause := func(pid int) error {
		fmt.Fprintln(os.Stdout, pid)
		var b [1]byte
		_, err := os.Stdin.Read(b[:])
		return err
	}
	hooks := runHooks{}
	if stage == "before-config" {
		hooks.started = pause
	} else {
		hooks.ready = pause
	}
	null, _ := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	defer null.Close()
	r, err := run(context.Background(), opts, null, os.Stderr, hooks)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return r.ExitCode
}

func TestM1ParentDeath(t *testing.T) {
	for _, stage := range []string{"before-config", "ready"} {
		t.Run(stage, func(t *testing.T) {
			exe, _ := os.Executable()
			marker := filepath.Join(t.TempDir(), "marker")
			cmd := exec.Command(exe, "_harness", stage, marker)
			stdin, _ := cmd.StdinPipe()
			defer stdin.Close()
			stdout, _ := cmd.StdoutPipe()
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			scanner := bufio.NewScanner(stdout)
			if !scanner.Scan() {
				cmd.Wait()
				t.Fatal("harness did not reach barrier")
			}
			pid, err := strconv.Atoi(scanner.Text())
			if err != nil {
				t.Fatal(err)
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
				t.Fatalf("parent death did not remove child: %v", err)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("payload ran after parent death")
			}
		})
	}
}

func TestM1RepeatAndSignalResult(t *testing.T) {
	baselineMounts, _ := os.ReadFile("/proc/self/mountinfo")
	r, err, _, _ := capture(t, testOptions(t, "wait"), runHooks{running: func(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }})
	if err != nil || r.ExitCode != 137 || r.Signal != 9 || !r.ExecConfirmed {
		t.Fatalf("signal result %+v %v", r, err)
	}
	for i := 0; i < 20; i++ {
		hooks := runHooks{}
		if i%2 == 1 {
			hooks.env = []string{"M1_TEST_FAULT=setup-error"}
		}
		r, err, _, _ := capture(t, testOptions(t, "report"), hooks)
		if i%2 == 0 && (err != nil || r.ExitCode != 0) {
			t.Fatalf("iteration %d: %+v %v", i, r, err)
		}
		if i%2 == 1 && (err == nil || r.ExitCode != 125) {
			t.Fatalf("iteration %d: %+v %v", i, r, err)
		}
	}
	var status syscall.WaitStatus
	if pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil); err != syscall.ECHILD || pid > 0 {
		t.Fatalf("unreaped child remains pid=%d err=%v", pid, err)
	}
	afterMounts, _ := os.ReadFile("/proc/self/mountinfo")
	if string(baselineMounts) != string(afterMounts) {
		t.Fatal("mounts accumulated across repeated runs")
	}
}

func denyPtraceHarness() int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	filter := []syscall.SockFilter{
		{Code: 0x20, K: 0},
		{Code: 0x15, K: uint32(syscall.SYS_PTRACE), Jf: 1},
		{Code: 0x06, K: 0x00050000 | uint32(syscall.EPERM)},
		{Code: 0x06, K: 0x7fff0000},
	}
	program := syscall.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	if _, _, err := syscall.Syscall6(syscall.SYS_PRCTL, 38, 1, 0, 0, 0, 0); err != 0 {
		return 1
	}
	if _, _, err := syscall.Syscall6(syscall.SYS_PRCTL, 22, 2, uintptr(unsafe.Pointer(&program)), 0, 0, 0); err != 0 {
		return 1
	}
	exe, _ := os.Executable()
	r, err := run(context.Background(), Options{Hostname: "ptrace-denied", Args: []string{exe, "_payload", "report", os.Args[2]}, SetupTimeout: time.Second}, os.Stdout, os.Stderr, runHooks{})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return r.ExitCode
}

func TestM1PtraceDeniedBeforeStart(t *testing.T) {
	exe, _ := os.Executable()
	marker := filepath.Join(t.TempDir(), "marker")
	cmd := exec.Command(exe, "_deny-ptrace", marker)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 125 || !strings.Contains(string(out), "START not released") {
		t.Fatalf("ptrace denial: %v %s", err, out)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("payload ran despite denied exec evidence")
	}
}

type capHeader struct {
	Version uint32
	PID     int32
}
type capData struct{ Effective, Permitted, Inheritable uint32 }

func threadStatus() map[string]string {
	data, err := os.ReadFile("/proc/thread-self/status")
	if err != nil {
		panic(err)
	}
	result := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "Cap") || strings.HasPrefix(line, "NoNewPrivs:") {
			kv := strings.SplitN(line, ":", 2)
			result[kv[0]] = strings.TrimSpace(kv[1])
		}
	}
	return result
}

func securitySpike() int {
	target := os.Args[2]
	if os.Args[1] == "_security-after" {
		before := os.Getenv("M1_SPIKE_BEFORE")
		mountErr := syscall.Mount("tmpfs", target, "tmpfs", 0, "size=1m")
		if mountErr == nil {
			_ = syscall.Unmount(target, 0)
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"before": json.RawMessage(before), "afterExec": threadStatus(), "mountDenied": errors.Is(mountErr, syscall.EPERM)})
		if !errors.Is(mountErr, syscall.EPERM) {
			return 1
		}
		return 0
	}
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := syscall.Mount("tmpfs", target, "tmpfs", 0, "size=1m"); err != nil {
		fmt.Fprintln(os.Stderr, "positive mount", err)
		return 1
	}
	if err := syscall.Unmount(target, 0); err != nil {
		return 1
	}
	before := threadStatus()
	if _, _, err := syscall.Syscall6(syscall.SYS_PRCTL, 38, 1, 0, 0, 0, 0); err != 0 {
		return 1
	}
	if _, _, err := syscall.Syscall6(syscall.SYS_PRCTL, 24, 21, 0, 0, 0, 0); err != 0 {
		return 1
	}
	hdr := capHeader{Version: 0x20080522}
	var caps [2]capData
	if _, _, err := syscall.RawSyscall(syscall.SYS_CAPGET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&caps[0])), 0); err != 0 {
		return 1
	}
	caps[0].Effective &^= 1 << 21
	caps[0].Permitted &^= 1 << 21
	caps[0].Inheritable &^= 1 << 21
	if _, _, err := syscall.RawSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&caps[0])), 0); err != 0 {
		return 1
	}
	beforeJSON, _ := json.Marshal(map[string]any{"initial": before, "afterApply": threadStatus()})
	exe, _ := os.Executable()
	if err := syscall.Exec(exe, []string{exe, "_security-after", target}, []string{"M1_SPIKE_BEFORE=" + string(beforeJSON)}); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return 1
}

func TestM1SecuritySpike(t *testing.T) {
	exe, _ := os.Executable()
	target := t.TempDir()
	cmd := exec.Command(exe, "_security-before", target)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("security spike: %v %s", err, out)
	}
	var result struct {
		Before struct {
			Initial    map[string]string `json:"initial"`
			AfterApply map[string]string `json:"afterApply"`
		} `json:"before"`
		AfterExec   map[string]string `json:"afterExec"`
		MountDenied bool              `json:"mountDenied"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err, string(out))
	}
	capEff, err := strconv.ParseUint(result.AfterExec["CapEff"], 16, 64)
	if err != nil || capEff&(1<<21) != 0 || result.AfterExec["NoNewPrivs"] != "1" || !result.MountDenied {
		t.Fatalf("spike inheritance failed: %s", out)
	}
	for _, values := range []map[string]string{result.Before.AfterApply, result.AfterExec} {
		if values["NoNewPrivs"] != "1" {
			t.Fatalf("NNP not retained: %s", out)
		}
		for _, name := range []string{"CapEff", "CapPrm", "CapInh", "CapBnd", "CapAmb"} {
			value, err := strconv.ParseUint(values[name], 16, 64)
			if err != nil || value&(1<<21) != 0 {
				t.Fatalf("CAP_SYS_ADMIN retained in %s: %s", name, out)
			}
		}
	}
	t.Logf("untraced NNP/capability spike: %s", out)
}
