package bootstrap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"gocontainer/internal/rootfs"
)

type statusEvent struct {
	message message
	err     error
}

type initExit struct {
	state *os.ProcessState
	err   error
}

// Hooks are integration-only seams; public Run supplies an empty value.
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
	return monitor(ctx, opts, stdout, stderr)
}

// monitor owns init's wait. PID 1 exclusively owns all workload waits.
func monitor(ctx context.Context, opts Options, stdout, stderr *os.File) (result Result, resultErr error) {
	return monitorRun(ctx, opts, stdout, stderr, runHooks{})
}

func monitorRun(ctx context.Context, opts Options, stdout, stderr *os.File, hooks runHooks) (result Result, resultErr error) {
	result.ExitCode = 125
	if runtime.GOARCH != "amd64" || os.Geteuid() != 0 {
		return result, fmt.Errorf("bootstrap requires linux/amd64 and euid 0")
	}
	for _, file := range []*os.File{stdout, stderr} {
		if file == nil {
			return result, fmt.Errorf("monitor requires stdout/stderr files")
		}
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
	stopTimeout, logLimit := opts.StopTimeout, opts.LogLimit
	if stopTimeout == 0 {
		stopTimeout = 3 * time.Second
	}
	if logLimit == 0 {
		logLimit = 1 << 20
	}
	fs, err := rootfs.Prepare(opts.Rootfs)
	if err != nil {
		return result, err
	}
	defer func() {
		if err := fs.Close(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("rootfs cleanup: %w", err))
			result.ExitCode = 125
		}
	}()
	if opts.LogDir != "" {
		// Exclusive creation prevents overwriting caller data or following links.
		if err := os.Mkdir(opts.LogDir, 0o700); err != nil {
			return result, fmt.Errorf("create log-dir (must not exist): %w", err)
		}
	}
	var files []*os.File
	defer func() {
		for _, file := range files {
			_ = file.Close()
		}
	}()
	pipe := func() (*os.File, *os.File, error) {
		r, w, err := os.Pipe()
		if err == nil {
			files = append(files, r, w)
		}
		return r, w, err
	}
	controlR, controlW, err := pipe()
	if err != nil {
		return result, err
	}
	statusR, statusW, err := pipe()
	if err != nil {
		return result, err
	}
	outR, outW, err := pipe()
	if err != nil {
		return result, err
	}
	errR, errW, err := pipe()
	if err != nil {
		return result, err
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		return result, err
	}
	defer null.Close()
	stdin := opts.Stdin
	if stdin == nil {
		stdin = null
	}
	if info, err := stdin.Stat(); err != nil || info.IsDir() {
		return result, fmt.Errorf("invalid stdin")
	}
	// Pdeathsig is tied to the creating Linux thread, not the Go goroutine.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	proc, err := os.StartProcess("/proc/self/exe", []string{"gocontainer", "_bootstrap"}, &os.ProcAttr{
		Dir: "/", Env: append([]string{"PATH=/usr/bin:/bin", "GOMAXPROCS=2"}, hooks.env...),
		Files: []*os.File{stdin, outW, errW, controlR, statusW, fs.Source},
		Sys: &syscall.SysProcAttr{
			Cloneflags: syscall.CLONE_NEWPID | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNS | syscall.CLONE_NEWIPC | syscall.CLONE_NEWNET,
			Pdeathsig:  syscall.SIGKILL,
		},
	})
	if err != nil {
		return result, fmt.Errorf("namespace init start: %w", err)
	}
	controlR.Close()
	statusW.Close()
	outW.Close()
	errW.Close()
	waitDone := make(chan initExit, 1)
	go func() { state, err := proc.Wait(); waitDone <- initExit{state, err} }()
	waited := false
	logPath := func(name string) string {
		if opts.LogDir == "" {
			return ""
		}
		return filepath.Join(opts.LogDir, name)
	}
	outDone, errDone := make(chan streamLog, 1), make(chan streamLog, 1)
	var logs [2]*os.File
	var commands <-chan Command
	var start <-chan struct{}
	if opts.Managed != nil {
		logs, commands = opts.Managed.Logs, opts.Managed.Commands
	}
	go func() { outDone <- drainStream(outR, stdout, logLimit, logPath("stdout.log"), logs[0]) }()
	go func() { errDone <- drainStream(errR, stderr, logLimit, logPath("stderr.log"), logs[1]) }()
	// Kill and wait before joining drains, so descendants cannot hold pipes open.
	defer func() {
		if !waited {
			_ = proc.Kill()
			<-waitDone
			waited = true
		}
		out, errOut := <-outDone, <-errDone
		result.StdoutTruncated, result.StderrTruncated = out.truncated, errOut.truncated
		result.StdoutDropped, result.StderrDropped = out.dropped, errOut.dropped
		for _, log := range []streamLog{out, errOut} {
			if log.err != nil {
				resultErr = errors.Join(resultErr, fmt.Errorf("logging (payload exit %d): %w", result.ExitCode, log.err))
				result.ExitCode = 125
			}
		}
	}()
	if hooks.started != nil {
		if err := hooks.started(proc.Pid); err != nil {
			return result, err
		}
	}
	deadline := time.Now().Add(opts.SetupTimeout)
	_ = controlW.SetWriteDeadline(deadline)
	events := make(chan statusEvent, 1)
	readerDone := make(chan struct{})
	readerStop := make(chan struct{})
	go func() {
		defer close(readerDone)
		reader := bufio.NewReaderSize(statusR, maxFrame)
		for {
			m, err := readMessage(reader)
			select {
			case events <- statusEvent{m, err}:
			case <-readerStop:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() { close(readerStop); statusR.Close(); <-readerDone }()
	config := message{Type: "CONFIG", Supervise: true, Rootfs: opts.Rootfs, Hostname: opts.Hostname, Args: opts.Args, Cwd: opts.Cwd}
	if opts.Env != nil {
		config.Env = &opts.Env
	}
	if err := writeMessage(controlW, config); err != nil {
		return result, err
	}
	setup := time.NewTimer(time.Until(deadline))
	defer setup.Stop()
	var stopTimer *time.Timer
	var stopC <-chan time.Time
	defer func() {
		if stopTimer != nil {
			stopTimer.Stop()
		}
	}()
	ctxDone := ctx.Done()
	signals := opts.Signals
	phase := "ready"
	eof, forced := false, false
	var terminal *message
	var exit initExit
	var stageErr error
	sendSignal := func(sig syscall.Signal, grace time.Duration) error {
		_ = controlW.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
		if err := writeMessage(controlW, message{Type: "SIGNAL", Signal: int(sig)}); err != nil {
			if errors.Is(err, syscall.EPIPE) {
				return nil
			} // EXIT may already be in flight.
			return err
		}
		if sig != syscall.SIGHUP && grace > 0 && stopTimer == nil {
			stopTimer = time.NewTimer(grace)
			stopC = stopTimer.C
		}
		return nil
	}
	for !waited || !eof {
		select {
		case <-start:
			start = nil
			phase = "exec"
			deadline = time.Now().Add(opts.SetupTimeout)
			setup.Reset(opts.SetupTimeout)
			_ = controlW.SetWriteDeadline(deadline)
			if err := writeMessage(controlW, message{Type: "START"}); err != nil {
				return result, err
			}
		case cmd := <-commands:
			var err error
			switch {
			case waited || eof || phase == "exited":
				err = os.ErrProcessDone
			case cmd.Signal == int(syscall.SIGKILL):
				err = proc.Kill()
				forced = forced || err == nil
			case phase != "running" || !validSignalMessage(message{Type: "SIGNAL", Signal: cmd.Signal}):
				err = fmt.Errorf("invalid signal or workload is not running")
			default:
				err = sendSignal(syscall.Signal(cmd.Signal), cmd.Grace)
			}
			cmd.Reply <- err
		case event := <-events:
			if event.err != nil {
				if event.err != io.EOF {
					return result, fmt.Errorf("init status: %w", event.err)
				}
				eof = true
				continue
			}
			m := event.message
			switch {
			case m.Type == "ERROR":
				stageErr = messageError(m)
			case phase == "ready" && bareMessage(m, "READY"):
				if hooks.ready != nil {
					if err := hooks.ready(proc.Pid); err != nil {
						return result, err
					}
				}
				if opts.Managed != nil {
					setup.Stop()
					phase = "created"
					if err := opts.Managed.Ready(proc.Pid); err != nil {
						return result, err
					}
					start = opts.Managed.Start
				} else {
					phase = "exec"
					if err := writeMessage(controlW, message{Type: "START"}); err != nil {
						return result, err
					}
				}
			case phase == "exec" && bareMessage(m, "RUNNING"):
				phase = "running"
				result.ExecConfirmed = true
				setup.Stop()
				if opts.Managed != nil {
					if err := opts.Managed.Running(); err != nil {
						return result, err
					}
				}
				if hooks.running != nil {
					if err := hooks.running(proc.Pid); err != nil {
						return result, err
					}
				}
			case phase == "running" && validExitMessage(m):
				phase = "exited"
				terminal = &m
			default:
				return result, fmt.Errorf("unexpected init message %q in phase %s", m.Type, phase)
			}
		case exit = <-waitDone:
			waited = true
			waitDone = nil
		case <-setup.C:
			if !result.ExecConfirmed {
				return result, fmt.Errorf("bootstrap setup timeout after %s", opts.SetupTimeout)
			}
		case event, ok := <-signals:
			if !ok {
				signals = nil
				continue
			}
			if sig, ok := event.(syscall.Signal); ok && phase != "exited" && !eof && !waited {
				if err := sendSignal(sig, stopTimeout); err != nil {
					return result, fmt.Errorf("forward signal: %w", err)
				}
			}
		case <-ctxDone:
			ctxDone = nil
			if !result.ExecConfirmed {
				return result, ctx.Err()
			}
			if phase != "exited" && !eof && !waited {
				if err := sendSignal(syscall.SIGTERM, stopTimeout); err != nil {
					return result, err
				}
			}
		case <-stopC:
			stopC = nil
			forced = true
			_ = proc.Kill() // Kernel kills every member when namespace PID 1 dies.
		}
	}
	if exit.err != nil {
		return result, exit.err
	}
	if stageErr != nil {
		var stage *stageError
		if errors.As(stageErr, &stage) {
			result.ExitCode = stage.code
		}
		return result, stageErr
	}
	if forced && exit.state.Sys().(syscall.WaitStatus).Signal() == syscall.SIGKILL {
		result.ExitKnown = result.ExecConfirmed
		result.ExitCode, result.Signal = 137, int(syscall.SIGKILL)
		return result, nil
	}
	if terminal == nil || exit.state.ExitCode() != terminal.Code {
		return result, fmt.Errorf("init exited without a matching workload EXIT record: %s", exit.state)
	}
	result.ExitCode, result.Signal = terminal.Code, terminal.Signal
	result.ExitKnown = true
	return result, nil
}

func validExitMessage(m message) bool {
	code, sig := m.Code, m.Signal
	m.Code, m.Signal = 0, 0
	return bareMessage(m, "EXIT") && code >= 0 && code <= 255 && sig >= 0 && sig <= 64 && (sig == 0 || code == 128+sig)
}
