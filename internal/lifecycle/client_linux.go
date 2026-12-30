package lifecycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func spawn(l launch, stdin, stdout, stderr *os.File) (state, error) {
	var s state
	r, w, err := os.Pipe()
	if err != nil {
		return s, err
	}
	defer r.Close()
	defer w.Close()
	ack, notify, err := os.Pipe()
	if err != nil {
		return s, err
	}
	defer ack.Close()
	defer notify.Close()
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return s, err
	}
	defer null.Close()
	if !l.Attached {
		stdin, stdout, stderr = null, null, null
	}
	proc, err := os.StartProcess("/proc/self/exe", []string{"gocontainer", "_monitor"}, &os.ProcAttr{
		Dir: "/", Env: []string{"PATH=/usr/bin:/bin", "GOMAXPROCS=2"},
		Files: []*os.File{stdin, stdout, stderr, r, notify}, Sys: &syscall.SysProcAttr{Setsid: true},
	})
	if err != nil {
		return s, err
	}
	defer proc.Release()
	r.Close()
	notify.Close()
	deadline := time.Now().Add(l.Config.Setup + 5*time.Second)
	w.SetWriteDeadline(deadline)
	ack.SetReadDeadline(deadline)
	if err := json.NewEncoder(w).Encode(l); err != nil {
		return s, err
	}
	w.Close()
	var response reply
	if err := json.NewDecoder(ack).Decode(&response); err != nil {
		_ = proc.Kill()
		return s, fmt.Errorf("monitor startup: %w", err)
	}
	if response.Error != "" {
		return response.State, errors.New(response.Error)
	}
	s = response.State
	if s.Status != "created" || s.ID != l.ID || s.Monitor.PID != proc.Pid {
		return s, fmt.Errorf("invalid monitor startup response")
	}
	return s, nil
}

func rpc(q request) (reply, error) {
	s := q.State
	if err := s.live(); err != nil {
		return reply{}, err
	}
	c, err := net.DialTimeout("unix", dirs(s.ID).socket(), time.Second)
	if err != nil {
		return reply{}, err
	}
	defer c.Close()
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return reply{}, err
	}
	var peer *syscall.Ucred
	var peerErr error
	if err := raw.Control(func(fd uintptr) {
		peer, peerErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return reply{}, err
	}
	if peerErr != nil || peer.Uid != 0 || int(peer.Pid) != s.Monitor.PID {
		return reply{}, fmt.Errorf("monitor socket identity mismatch")
	}
	limit := 2 * time.Second
	if q.Action == "start" {
		limit = 65 * time.Second
	}
	c.SetDeadline(time.Now().Add(limit))
	if err := json.NewEncoder(c).Encode(q); err != nil {
		return reply{}, err
	}
	var response reply
	if err := json.NewDecoder(io.LimitReader(c, 65536)).Decode(&response); err != nil {
		return reply{}, err
	}
	if !s.same(response.State) {
		return reply{}, fmt.Errorf("monitor response identity mismatch")
	}
	if response.Error != "" {
		return response, errors.New(response.Error)
	}
	return response, nil
}

// Check both the live monitor and the durable result. A fast exit may close
// the socket between reading the snapshot and connecting.
func inspect(id string) (state, error) {
	s, err := readState(id)
	if err != nil || s.terminal() {
		return s, err
	}
	if s.Status != "creating" {
		r, err := rpc(request{Action: "state", State: s})
		if err == nil {
			return r.State, nil
		}
	}
	return reconcile(s)
}

// During log sync init is gone but the monitor still holds its lock. Give
// the writer time to publish EXIT without treating a busy lock as a crash.
func reconcile(s state) (state, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		latest, err := readState(s.ID)
		if err != nil {
			return s, err
		}
		if latest.Generation != s.Generation {
			return s, fmt.Errorf("ID reused")
		}
		if latest.terminal() || latest.Status == "creating" && latest.liveMonitor() {
			return latest, nil
		}
		if latest.Status != s.Status && latest.live() == nil {
			r, e := rpc(request{Action: "state", State: latest})
			if e == nil {
				return r.State, nil
			}
		}
		next, e := recoverState(latest)
		if e == nil {
			return next, nil
		}
		if time.Now().After(deadline) || (!errors.Is(e, syscall.EWOULDBLOCK) && !errors.Is(e, errStillAlive)) {
			return s, e
		}
		// A live init plus a live owner but failed authentication is not an exit.
		if got, err := process(latest.Init.PID); err == nil && got == latest.Init && latest.liveMonitor() {
			return s, e
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s state) liveMonitor() bool {
	boot, err := bootID()
	if err != nil || boot != s.Boot {
		return false
	}
	m, err := process(s.Monitor.PID)
	return err == nil && m == s.Monitor
}

// No lock is held by a waiter. Other invocations must be able to stop or
// start the container. The generation pins the wait across delete/recreate.
func wait(s state, deadline time.Time, signals <-chan os.Signal, grace time.Duration) (state, error) {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for !s.terminal() {
		if !deadline.IsZero() && time.Now().After(deadline) {
			return s, fmt.Errorf("timed out waiting for container shutdown")
		}
		select {
		case sig := <-signals:
			if sig != nil {
				_, err := rpc(request{Action: "kill", State: s, Signal: int(sig.(syscall.Signal)), Grace: grace})
				if err != nil && !errors.Is(err, os.ErrProcessDone) {
					return s, err
				}
			}
		case <-tick.C:
		}
		next, err := readState(s.ID)
		if err != nil {
			return s, err
		}
		if s.Generation != next.Generation || (s.Status != "creating" && !s.same(next)) {
			return s, fmt.Errorf("container identity changed during wait")
		}
		if !next.terminal() && !next.liveMonitor() {
			next, err = reconcile(next)
			if err != nil {
				return s, err
			}
		}
		s = next
	}
	return s, nil
}

func removeContainer(s state) error {
	p := dirs(s.ID)
	dir := p.run
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		dir = p.data
	}
	deadline := time.Now().Add(2 * time.Second)
	var lock *os.File
	for {
		f, err := lockDir(dir)
		if err == nil {
			lock = f
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer lock.Close()
	current, err := readState(s.ID)
	if err != nil {
		return err
	}
	if !current.same(s) || !current.terminal() {
		return fmt.Errorf("refuse to delete changed or live container")
	}
	if err := privateDir(p.data); err != nil {
		return err
	}
	// Refuse unexpected entries before removing metadata. No recursive removal
	// and no cleanup paths derived from user configuration or the resource list.
	for _, base := range []string{p.run, p.data} {
		entries, err := os.ReadDir(base)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			allowed := name == "state.json" || base == p.run && (name == "config.json" || name == "control.sock") || base == p.data && (name == "stdout.log" || name == "stderr.log")
			if !allowed || entry.IsDir() {
				current.Pending = true
				current.LastError = "cleanup: unexpected entry " + name
				if dir == p.run {
					err = p.save(current)
				} else {
					err = atomicJSON(p.data, "state.json", current)
				}
				return errors.Join(errors.New(current.LastError), err)
			}
		}
	}
	for _, path := range []string{p.socket(), filepath.Join(p.run, "config.json"), filepath.Join(p.data, "stdout.log"), filepath.Join(p.data, "stderr.log"), filepath.Join(p.data, "state.json"), p.data, filepath.Join(p.run, "state.json"), p.run} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return syncDir(dataRoot)
}
