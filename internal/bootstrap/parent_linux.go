package bootstrap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"gocontainer/internal/rootfs"
)

const ptraceSeize = 0x4206

// Hooks are private test seams. Production run has no fault flags or inherited
// environment switches. Only the test binary installs child fault behavior.
type runHooks struct {
	started    func(int) error
	ready      func(int) error
	exec       func(int) error
	running    func(int) error
	startFrame []byte
	closeStart bool
	env        []string
}

func runPlatform(ctx context.Context, opts Options, stdout, stderr *os.File) (Result, error) {
	return run(ctx, opts, stdout, stderr, runHooks{})
}

func run(ctx context.Context, opts Options, stdout, stderr *os.File, hooks runHooks) (result Result, resultErr error) {
	result.ExitCode = 125
	if runtime.GOARCH != "amd64" || os.Geteuid() != 0 {
		return result, fmt.Errorf("bootstrap requires linux/amd64 and euid 0")
	}
	if stdout == nil || stderr == nil {
		return result, fmt.Errorf("bootstrap requires stdout/stderr files")
	}
	for _, file := range []*os.File{stdout, stderr} {
		info, err := file.Stat()
		if err != nil {
			return result, err
		}
		if info.IsDir() {
			return result, fmt.Errorf("directory stdout/stderr is not allowed")
		}
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	deadline := time.Now().Add(opts.SetupTimeout)
	// Ptrace commands belong to the tracer thread. Keep the child creator alive
	// for Pdeathsig too, and retain one wait owner throughout the entire run.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var fs *rootfs.Resource
	if opts.Rootfs != "" {
		var err error
		fs, err = rootfs.Prepare(opts.Rootfs)
		if err != nil {
			return result, err
		}
		defer func() {
			if err := fs.Close(); err != nil {
				resultErr = errors.Join(resultErr, fmt.Errorf("rootfs cleanup (payload exit %d): %w", result.ExitCode, err))
				result.ExitCode = 125
			}
		}()
	}
	controlRead, controlWrite, err := os.Pipe()
	if err != nil {
		return result, err
	}
	defer controlRead.Close()
	defer controlWrite.Close()
	statusRead, statusWrite, err := os.Pipe()
	if err != nil {
		return result, err
	}
	defer statusRead.Close()
	defer statusWrite.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		return result, err
	}
	defer null.Close()
	files := []*os.File{null, stdout, stderr, controlRead, statusWrite}
	cloneflags := uintptr(syscall.CLONE_NEWPID | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNS | syscall.CLONE_NEWIPC)
	if fs != nil {
		files = append(files, fs.Source)
		cloneflags |= syscall.CLONE_NEWNET
	}
	proc, err := os.StartProcess("/proc/self/exe", []string{"gocontainer", "_bootstrap"}, &os.ProcAttr{
		Dir: "/", Env: append([]string{"PATH=/usr/bin:/bin", "GOMAXPROCS=2"}, hooks.env...),
		Files: files,
		Sys:   &syscall.SysProcAttr{Cloneflags: cloneflags, Pdeathsig: syscall.SIGKILL},
	})
	if err != nil {
		return result, fmt.Errorf("namespace child start: %w", err)
	}
	controlRead.Close()
	statusWrite.Close()
	reaped := false
	defer func() {
		if !reaped {
			_ = proc.Kill()
			_, err := waitTerminal(proc.Pid)
			if err != nil {
				result.ExitCode = 125
				resultErr = errors.Join(resultErr, fmt.Errorf("cleanup wait: %w", err))
			}
		}
		if err := proc.Release(); err != nil {
			result.ExitCode = 125
			resultErr = errors.Join(resultErr, fmt.Errorf("release child handle: %w", err))
		}
	}()
	var execConfirmed atomic.Bool
	var expired atomic.Bool
	setupDone := make(chan struct{})
	done := make(chan struct{})
	watchDone := make(chan struct{})
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	go func() {
		defer close(watchDone)
		select {
		case <-done:
			return
		case <-ctx.Done():
			_ = proc.Kill()
			return
		case <-timer.C:
			if !execConfirmed.Load() {
				expired.Store(true)
				_ = proc.Kill()
				return
			}
		case <-setupDone:
			timer.Stop()
		}
		select {
		case <-done:
		case <-ctx.Done():
			_ = proc.Kill()
		}
	}()
	defer func() {
		close(done)
		<-watchDone
		if expired.Load() {
			result.ExitCode = 125
			resultErr = errors.Join(resultErr, fmt.Errorf("bootstrap setup timeout after %s", opts.SetupTimeout))
		}
		if ctx.Err() != nil {
			result.ExitCode = 125
			resultErr = errors.Join(resultErr, ctx.Err())
		}
	}()
	if hooks.started != nil {
		if err := hooks.started(proc.Pid); err != nil {
			return result, err
		}
	}
	_ = statusRead.SetReadDeadline(deadline)
	_ = controlWrite.SetWriteDeadline(deadline)
	if err := writeMessage(controlWrite, message{Type: "CONFIG", Rootfs: opts.Rootfs, Hostname: opts.Hostname, Args: opts.Args}); err != nil {
		return result, fmt.Errorf("send config: %w", err)
	}
	reader := bufio.NewReaderSize(statusRead, maxFrame)
	ready, err := readMessage(reader)
	if err != nil {
		return result, fmt.Errorf("ready: %w", err)
	}
	if ready.Type == "ERROR" {
		return result, messageError(ready)
	}
	if !bareMessage(ready, "READY") {
		return result, fmt.Errorf("protocol: expected READY")
	}
	if hooks.ready != nil {
		if err := hooks.ready(proc.Pid); err != nil {
			return result, err
		}
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_PTRACE, ptraceSeize, uintptr(proc.Pid), 0, syscall.PTRACE_O_TRACEEXEC, 0, 0)
	if errno != 0 {
		return result, fmt.Errorf("exec evidence ptrace seize (START not released): %w", errno)
	}
	if hooks.startFrame != nil {
		_, err = controlWrite.Write(hooks.startFrame)
	} else if !hooks.closeStart {
		err = writeMessage(controlWrite, message{Type: "START"})
	}
	if hooks.closeStart {
		controlWrite.Close()
	}
	if err != nil {
		return result, fmt.Errorf("send start: %w", err)
	}
	statusDone := make(chan error, 1)
	go func() { statusDone <- execStatus(reader) }()
	statusJoined := false
	defer func() {
		if !statusJoined {
			statusRead.Close()
			<-statusDone
		}
	}()
	for {
		var status syscall.WaitStatus
		_, err := syscall.Wait4(proc.Pid, &status, 0, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return result, fmt.Errorf("wait child: %w", err)
		}
		if status.Stopped() {
			if status.StopSignal() == syscall.SIGTRAP && status.TrapCause() == syscall.PTRACE_EVENT_EXEC {
				err := <-statusDone
				statusJoined = true
				if err != nil {
					return result, err
				}
				if hooks.exec != nil {
					if err := hooks.exec(proc.Pid); err != nil {
						return result, err
					}
				}
				if time.Now().After(deadline) {
					expired.Store(true)
				}
				if expired.Load() || ctx.Err() != nil {
					return result, fmt.Errorf("setup cancelled before exec confirmation")
				}
				execConfirmed.Store(true)
				result.ExecConfirmed = true
				close(setupDone)
				if err := syscall.PtraceDetach(proc.Pid); err != nil {
					return result, fmt.Errorf("exec detach: %w", err)
				}
				if hooks.running != nil {
					if err := hooks.running(proc.Pid); err != nil {
						return result, err
					}
				}
				continue
			}
			if err := syscall.PtraceCont(proc.Pid, int(status.StopSignal())); err != nil {
				return result, fmt.Errorf("bootstrap signal stop: %w", err)
			}
			continue
		}
		reaped = true
		if !result.ExecConfirmed {
			err := <-statusDone
			statusJoined = true
			var stage *stageError
			if errors.As(err, &stage) && stage.stage == "exec" && (stage.code == 126 || stage.code == 127) {
				result.ExitCode = stage.code
				return result, err
			}
			return result, errors.Join(fmt.Errorf("bootstrap child exited without kernel exec evidence (wait status %d)", status), err)
		}
		if status.Signaled() {
			result.Signal = int(status.Signal())
			result.ExitCode = 128 + result.Signal
		} else {
			result.ExitCode = status.ExitStatus()
		}
		return result, nil
	}
}

func execStatus(reader *bufio.Reader) error {
	m, err := readMessage(reader)
	if err != nil {
		return fmt.Errorf("exec transition: %w", err)
	}
	if m.Type == "ERROR" {
		return messageError(m)
	}
	if !bareMessage(m, "EXECING") {
		return fmt.Errorf("protocol: expected EXECING")
	}
	m, err = readMessage(reader)
	if err == io.EOF {
		return nil // EOF alone is insufficient; caller also requires exec event.
	}
	if err != nil {
		return err
	}
	if m.Type == "ERROR" {
		return messageError(m)
	}
	return fmt.Errorf("protocol: unexpected message after EXECING")
}

func waitTerminal(pid int) (syscall.WaitStatus, error) {
	for {
		var status syscall.WaitStatus
		_, err := syscall.Wait4(pid, &status, 0, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || !status.Stopped() {
			return status, err
		}
		_ = syscall.PtraceCont(pid, int(syscall.SIGKILL))
	}
}
