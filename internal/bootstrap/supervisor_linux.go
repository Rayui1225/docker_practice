package bootstrap

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// supervise stays PID 1. Only this thread calls wait4, including the initial
// exec stop and every adopted orphan. os.Process.Wait must never race it.
func supervise(config message, control *bufio.Reader, controlFile, status *os.File) int {
	fail := func(stage string, err error, code int) int {
		_ = writeMessage(status, message{Type: "ERROR", Stage: stage, Detail: err.Error(), Code: code})
		return code
	}
	signals := make(chan os.Signal, 32)
	signal.Notify(signals, syscall.SIGCHLD, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(signals)
	env := []string{"PATH=/usr/bin:/bin"}
	if config.Env != nil {
		env = *config.Env
	}
	if config.Cwd == "" {
		config.Cwd = "/"
	}
	proc, err := os.StartProcess(config.Args[0], config.Args, &os.ProcAttr{
		Dir: config.Cwd, Env: env,
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
		Sys:   &syscall.SysProcAttr{Setpgid: true, Ptrace: true},
	})
	if err != nil {
		code := 126
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			code = 127
		}
		return fail("exec", err, code)
	}
	defer proc.Release()
	// StartProcess uses Go's close-on-exec errno pipe. Also require the kernel
	// TRACEME exec trap, so early process death cannot masquerade as exec.
	var initial syscall.WaitStatus
	for {
		_, err = syscall.Wait4(proc.Pid, &initial, 0, nil)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil || !initial.Stopped() || initial.StopSignal() != syscall.SIGTRAP {
		return fail("exec-evidence", fmt.Errorf("missing payload exec trap: status=%d, error=%v", initial, err), 125)
	}
	if err := syscall.PtraceDetach(proc.Pid); err != nil {
		return fail("exec-evidence", err, 125)
	}
	if err := writeMessage(status, message{Type: "RUNNING"}); err != nil {
		return 125
	}
	commands := make(chan message, 1)
	controlDone := make(chan struct{})
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer close(commands)
		for {
			m, err := readMessage(control)
			if err != nil {
				return
			}
			select {
			case commands <- m:
			case <-controlDone:
				return
			}
		}
	}()
	defer func() { close(controlDone); controlFile.Close(); <-readerDone }()
	// SIGCHLD can coalesce; always drain wait4 until no child is waitable.
	// A low frequency sweep also covers notification queue overflow.
	sweep := time.NewTicker(100 * time.Millisecond)
	defer sweep.Stop()
	mainDone := false
	code, sig := 125, 0
	for {
		for {
			var ws syscall.WaitStatus
			pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
			if err == syscall.EINTR {
				continue
			}
			if err == syscall.ECHILD {
				if !mainDone {
					return fail("reap", fmt.Errorf("lost main workload status"), 125)
				}
				if err := writeMessage(status, message{Type: "EXIT", Code: code, Signal: sig}); err != nil {
					return 125
				}
				return code
			}
			if err != nil {
				return fail("reap", err, 125)
			}
			if pid == 0 {
				break
			}
			if pid == proc.Pid {
				mainDone = true
				code = ws.ExitStatus()
				if ws.Signaled() {
					sig = int(ws.Signal())
					code = 128 + sig
				}
				// Main exit defines container lifetime. Kill even setsid escapees,
				// then reap them before reporting EXIT. kill(-1) excludes PID 1.
				if err := syscall.Kill(-1, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
					return fail("cleanup", err, 125)
				}
			}
		}
		select {
		case event := <-signals:
			if event != syscall.SIGCHLD && !mainDone {
				if err := syscall.Kill(-proc.Pid, event.(syscall.Signal)); err != nil && err != syscall.ESRCH {
					return fail("signal", err, 125)
				}
			}
		case command, ok := <-commands:
			if !ok || !validSignalMessage(command) {
				return fail("control", fmt.Errorf("monitor disconnected or invalid signal message"), 125)
			}
			if !mainDone {
				if err := syscall.Kill(-proc.Pid, syscall.Signal(command.Signal)); err != nil && err != syscall.ESRCH {
					return fail("signal", err, 125)
				}
			}
		case <-sweep.C:
		}
	}
}

func validSignalMessage(m message) bool {
	sig := m.Signal
	m.Signal = 0
	return bareMessage(m, "SIGNAL") && sig > 0 && sig <= 64 && sig != int(syscall.SIGKILL)
}
