package bootstrap

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"time"

	"gocontainer/internal/rootfs"
)

func init() {
	if len(os.Args) == 2 && os.Args[1] == "_bootstrap" {
		// Keep main on the startup thread. PID 1 owns payload ptrace and wait4;
		// integration-only direct exec also runs on this thread.
		runtime.LockOSThread()
	}
}

type childHooks struct {
	allowHost   bool
	rootfsStage func(string) error
	beforeSetup func() error
	beforeReady func(*os.File, *os.File) error
	beforeExec  func(*os.File, *os.File) error
}

// Child is the internal re-exec path. It is not a user-facing command.
func Child() int { return childMain(childHooks{}) }

func childMain(hooks childHooks) int {
	if runtime.GOARCH != "amd64" || os.Getpid() != 1 || syscall.Gettid() != os.Getpid() {
		fmt.Fprintln(os.Stderr, "bootstrap requires the startup thread of namespace PID 1 on linux/amd64")
		return 125
	}
	// NewFile can register a nonblocking pipe with Go's poller. This lets Close
	// interrupt the supervisor's control reader when the workload exits.
	if err := syscall.SetNonblock(3, true); err != nil {
		fmt.Fprintln(os.Stderr, "bootstrap control:", err)
		return 125
	}
	control := os.NewFile(3, "bootstrap-control")
	status := os.NewFile(4, "bootstrap-status")
	defer control.Close()
	defer status.Close()
	for _, fd := range []int{3, 4} {
		var st syscall.Stat_t
		if err := syscall.Fstat(fd, &st); err != nil || st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
			fmt.Fprintln(os.Stderr, "bootstrap requires valid pipe descriptors 3 and 4")
			return 125
		}
		syscall.CloseOnExec(fd)
	}
	fail := func(stage string, err error, code int) int {
		if writeErr := writeMessage(status, message{Type: "ERROR", Stage: stage, Detail: err.Error(), Code: code}); writeErr != nil {
			fmt.Fprintln(os.Stderr, "bootstrap error response:", writeErr)
		}
		return code
	}
	reader := bufio.NewReaderSize(control, maxFrame)
	config, err := readMessage(reader)
	if err != nil {
		return fail("config", err, 125)
	}
	if config.Type != "CONFIG" || config.Signal != 0 || config.Stage != "" || config.Detail != "" || config.Code != 0 {
		return fail("config", fmt.Errorf("expected CONFIG"), 125)
	}
	if !config.Supervise && !hooks.allowHost {
		return fail("config", fmt.Errorf("production bootstrap requires a PID 1 supervisor"), 125)
	}
	opts := Options{Rootfs: config.Rootfs, Hostname: config.Hostname, Args: config.Args, SetupTimeout: time.Second}
	validate := opts.Validate
	if hooks.allowHost && config.Rootfs == "" {
		validate = opts.validateProcess
	}
	if err := validate(); err != nil {
		return fail("config", err, 125)
	}
	if hooks.beforeSetup != nil {
		if err := hooks.beforeSetup(); err != nil {
			return fail("setup", err, 125)
		}
	}
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fail("mount-private", err, 125)
	}
	if err := syscall.Sethostname([]byte(config.Hostname)); err != nil {
		return fail("hostname", err, 125)
	}
	if config.Rootfs != "" {
		// Mark every accidental inherited FD, including host directory FDs,
		// CLOEXEC without closing descriptors owned by other Go threads.
		const sysCloseRange = 436 // Linux amd64; platform checked above.
		if _, _, errno := syscall.Syscall(sysCloseRange, 5, ^uintptr(0), 4); errno != 0 {
			return fail("fd-cloexec", errno, 125)
		}
		if err := enableLoopback(); err != nil {
			return fail("loopback", err, 125)
		}
		source := os.NewFile(5, "rootfs-source")
		if err := rootfs.Enter(source, config.Rootfs, hooks.rootfsStage); err != nil {
			return fail("rootfs", err, 125)
		}
	}
	if hooks.beforeReady != nil {
		if err := hooks.beforeReady(control, status); err != nil {
			return fail("setup", err, 125)
		}
	}
	if err := writeMessage(status, message{Type: "READY"}); err != nil {
		return 125
	}
	start, err := readMessage(reader)
	if err != nil {
		return fail("start", err, 125)
	}
	if !bareMessage(start, "START") {
		return fail("start", fmt.Errorf("expected START with no extra fields"), 125)
	}
	// Reject messages pipelined after START, rather than accidentally treating
	// malformed control data as a valid release of the barrier.
	if reader.Buffered() != 0 {
		return fail("start", fmt.Errorf("unexpected data after START"), 125)
	}
	if config.Supervise {
		if hooks.beforeExec != nil {
			if err := hooks.beforeExec(control, status); err != nil {
				return fail("exec-prepare", err, 125)
			}
		}
		return supervise(config, reader, control, status)
	}
	if err := writeMessage(status, message{Type: "EXECING"}); err != nil {
		return 125
	}
	if hooks.beforeExec != nil {
		if err := hooks.beforeExec(control, status); err != nil {
			return fail("exec-prepare", err, 125)
		}
	}
	control.Close()
	if err := os.Chdir("/"); err != nil {
		return fail("cwd", err, 125)
	}
	err = syscall.Exec(config.Args[0], config.Args, []string{"PATH=/usr/bin:/bin"})
	code := 126
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
		code = 127
	}
	return fail("exec", err, code)
}
