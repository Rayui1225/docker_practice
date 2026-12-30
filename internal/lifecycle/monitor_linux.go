package lifecycle

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"gocontainer/internal/bootstrap"
)

type launch struct {
	ID       string
	Config   config
	Attached bool
}

type request struct {
	Action string
	State  state
	Signal int
	Grace  time.Duration
}

type reply struct {
	State state
	Error string
	Code  int
}

type call struct {
	conn net.Conn
	request
}

func respond(c net.Conn, s state, err error, code int) {
	if c == nil {
		return
	}
	defer c.Close()
	r := reply{State: s, Code: code}
	if err != nil {
		r.Error = err.Error()
	}
	c.SetWriteDeadline(time.Now().Add(time.Second))
	_ = json.NewEncoder(c).Encode(r)
}

func accept(listener net.Listener, calls chan<- call, stop <-chan struct{}) {
	defer close(calls)
	for {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		var q request
		line, err := bufio.NewReaderSize(c, 8192).ReadSlice('\n')
		if err != nil || json.Unmarshal(line, &q) != nil {
			c.Close()
			continue
		}
		select {
		case calls <- call{c, q}:
		case <-stop:
			c.Close()
			return
		}
	}
}

type outcome struct {
	result bootstrap.Result
	err    error
}

// daemon owns all state changes and serializes requests. Only the bootstrap
// loop owns init's process handle and its control pipe.
func daemon(l launch, notify *os.File) (retErr error) {
	if err := checkHost(); err != nil {
		return err
	}
	if !validID(l.ID) {
		return fmt.Errorf("invalid ID")
	}
	if err := l.Config.normalize(); err != nil {
		return err
	}
	s := state{
		ID: l.ID, Version: 1, Generation: rand.Text(), Status: "creating", Created: time.Now().UTC(),
		Owned:       []string{"state.json", "config.json", "control.sock", "stdout.log", "stderr.log"},
		StopTimeout: l.Config.Stop,
	}
	var err error
	s.Monitor, err = process(os.Getpid())
	if err != nil {
		return err
	}
	s.Boot, err = bootID()
	if err != nil {
		return err
	}
	p := dirs(l.ID)
	lock, err := p.reserve()
	if err != nil {
		return err
	}
	defer lock.Close()
	created := false
	var logs [2]*os.File
	var listener *net.UnixListener
	var pending net.Conn
	var out outcome
	defer func() {
		if listener != nil {
			listener.Close()
		}
		for _, f := range logs {
			if f != nil {
				retErr = errors.Join(retErr, f.Sync(), f.Close())
			}
		}
		now := time.Now().UTC()
		s.Finished = &now
		s.Status = "stopped"
		if retErr != nil {
			s.LastError = retErr.Error()
		}
		if out.result.ExitKnown || out.result.ExitCode == 126 || out.result.ExitCode == 127 {
			s.Exit = &out.result.ExitCode
			if out.result.Signal != 0 {
				s.Signal = &out.result.Signal
			}
		}
		if err := p.save(s); err != nil {
			retErr = errors.Join(retErr, err)
		}
		if !created && retErr != nil {
			_ = json.NewEncoder(notify).Encode(reply{State: s, Error: retErr.Error(), Code: 125})
			notify.Close()
		}
		if pending != nil {
			code := out.result.ExitCode
			if code != 126 && code != 127 {
				code = 125
			}
			if retErr == nil {
				retErr = fmt.Errorf("init exited before exec confirmation")
			}
			respond(pending, s, retErr, code)
		}
	}()
	if err := p.save(s); err != nil {
		return err
	}
	if err := syncDir(dataRoot); err != nil {
		return err
	}
	if err := atomicJSON(p.run, "config.json", l.Config); err != nil {
		return err
	}
	for i, name := range []string{"stdout.log", "stderr.log"} {
		logs[i], err = os.OpenFile(filepath.Join(p.data, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
	}
	listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: p.socket(), Net: "unix"})
	if err != nil {
		return err
	}
	calls := make(chan call)
	stop := make(chan struct{})
	defer close(stop)
	go accept(listener, calls, stop)

	ready := make(chan int)
	running := make(chan struct{})
	start := make(chan struct{})
	commands := make(chan bootstrap.Command)
	done := make(chan outcome, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := l.Config.options()
	if l.Attached {
		opts.Stdin = os.Stdin
	}
	opts.Managed = &bootstrap.Session{Start: start, Commands: commands, Logs: logs,
		Ready: func(pid int) error {
			select {
			case ready <- pid:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		Running: func() error {
			select {
			case running <- struct{}{}:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
	go func() {
		r, e := bootstrap.Run(ctx, opts, os.Stdout, os.Stderr)
		done <- outcome{r, e}
	}()
	// On publication failure, tear down the namespace before releasing the lock.
	abort := func(err error) error {
		cancel()
		out = <-done
		return err
	}
	var signalReply chan error
	var sender net.Conn
	for {
		select {
		case pid := <-ready:
			s.Init, err = process(pid)
			if err != nil {
				return abort(err)
			}
			s.Status = "created"
			if err := p.save(s); err != nil {
				return abort(err)
			}
			if err := json.NewEncoder(notify).Encode(reply{State: s}); err != nil {
				return abort(err)
			}
			notify.Close()
			created = true
		case <-running:
			now := time.Now().UTC()
			s.Started = &now
			s.Status = "running"
			if err := p.save(s); err != nil {
				return abort(err)
			}
			respond(pending, s, nil, 0)
			pending = nil
		case c, ok := <-calls:
			if !ok {
				return abort(fmt.Errorf("control listener closed"))
			}
			if !c.State.same(s) || s.live() != nil {
				respond(c.conn, s, fmt.Errorf("container identity mismatch"), 125)
				continue
			}
			if c.Action != "state" && c.State.Status != s.Status {
				respond(c.conn, s, fmt.Errorf("container changed status"), 125)
				continue
			}
			switch c.Action {
			case "state":
				respond(c.conn, s, nil, 0)
			case "start":
				if s.Status != "created" || pending != nil || sender != nil {
					respond(c.conn, s, fmt.Errorf("start requires a created container"), 125)
					continue
				}
				pending = c.conn
				close(start)
			case "kill", "stop", "discard":
				if pending != nil || sender != nil || (s.Status != "running" && !(s.Status == "created" && c.Action == "discard")) {
					respond(c.conn, s, fmt.Errorf("operation invalid during transition or before start"), 125)
					continue
				}
				if c.Action == "discard" {
					c.Signal = int(syscall.SIGKILL)
				}
				if c.Action == "stop" {
					c.Signal = int(syscall.SIGTERM)
					if c.Grace == 0 {
						c.Grace = l.Config.Stop
					}
				} else if c.Action != "kill" {
					c.Grace = 0
				}
				signalReply = make(chan error, 1)
				sender = c.conn
				select {
				case commands <- bootstrap.Command{Signal: c.Signal, Grace: c.Grace, Reply: signalReply}:
				case out = <-done:
					respond(sender, s, os.ErrProcessDone, 125)
					return out.err
				}
			default:
				respond(c.conn, s, fmt.Errorf("unknown operation"), 125)
			}
		case err := <-signalReply:
			respond(sender, s, err, 0)
			sender = nil
			signalReply = nil
		case out = <-done:
			if sender != nil {
				select {
				case err := <-signalReply:
					respond(sender, s, err, 0)
				default:
					respond(sender, s, os.ErrProcessDone, 125)
				}
			}
			return out.err
		}
	}
}

// MonitorMain is entered only by the detached re-exec with its private pipes.
func MonitorMain() int {
	cfg := os.NewFile(3, "launch")
	notify := os.NewFile(4, "created")
	for _, f := range []*os.File{cfg, notify} {
		if info, err := f.Stat(); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return 125
		}
		syscall.CloseOnExec(int(f.Fd()))
	}
	var l launch
	err := decode(cfg, &l)
	cfg.Close()
	if err == nil {
		err = daemon(l, notify)
	}
	if err != nil {
		_ = json.NewEncoder(notify).Encode(reply{Error: err.Error(), Code: 125})
		return 125
	}
	return 0
}
