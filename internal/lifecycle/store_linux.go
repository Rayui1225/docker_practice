package lifecycle

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const runtimeRoot = "/run/gocontainer"
const dataRoot = "/var/lib/gocontainer"

var errStillAlive = errors.New("monitor unavailable while recorded process is alive")

type identity struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"startTime"`
}

type state struct {
	Version     int           `json:"schemaVersion"`
	ID          string        `json:"id"`
	Generation  string        `json:"generation"`
	Status      string        `json:"status"`
	StopTimeout time.Duration `json:"stopTimeoutNs"`
	Boot        string        `json:"bootId"`
	Monitor     identity      `json:"monitor"`
	Init        identity      `json:"init"`
	Created     time.Time     `json:"createdAt"`
	Started     *time.Time    `json:"startedAt"`
	Finished    *time.Time    `json:"finishedAt"`
	Exit        *int          `json:"exitCode"`
	Signal      *int          `json:"signal"`
	OOM         *bool         `json:"oomKilled"`
	LastError   string        `json:"lastError"`
	Pending     bool          `json:"cleanupPending"`
	Owned       []string      `json:"ownedResources"`
}

type paths struct{ run, data string }

func dirs(id string) paths     { return paths{filepath.Join(runtimeRoot, id), filepath.Join(dataRoot, id)} }
func (p paths) socket() string { return filepath.Join(p.run, "control.sock") }

func privateDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != 0 {
		return fmt.Errorf("expected private root-owned directory %s", path)
	}
	return nil
}

func roots() error {
	for _, path := range []string{runtimeRoot, dataRoot} {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := privateDir(path); err != nil {
			return err
		}
	}
	return nil
}

func bootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(b)), err
}

func process(pid int) (identity, error) {
	if pid <= 0 {
		return identity{}, fmt.Errorf("invalid pid")
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return identity{}, err
	}
	// comm can contain spaces and ')' characters. Field 22 is starttime.
	fields := strings.Fields(string(data[strings.LastIndexByte(string(data), ')')+1:]))
	if len(fields) < 20 {
		return identity{}, fmt.Errorf("malformed proc stat")
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return identity{}, os.ErrNotExist
	}
	start, err := strconv.ParseUint(fields[19], 10, 64)
	return identity{pid, start}, err
}

func (s state) live() error {
	boot, err := bootID()
	if err != nil {
		return err
	}
	if s.Boot != boot {
		return fmt.Errorf("boot identity mismatch")
	}
	for _, want := range []identity{s.Monitor, s.Init} {
		got, err := process(want.PID)
		if err != nil || got != want {
			return fmt.Errorf("process identity mismatch for PID %d", want.PID)
		}
	}
	return nil
}

func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// Each new snapshot replaces the previous one in a single rename.
func atomicJSON(dir, name string, value any) error {
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	return syncDir(dir)
}

func (p paths) save(s state) error {
	if err := atomicJSON(p.data, "state.json", s); err != nil {
		return err
	}
	return atomicJSON(p.run, "state.json", s)
}

func readState(id string) (state, error) {
	var s state
	p := dirs(id)
	dir := p.run
	if err := privateDir(dir); errors.Is(err, os.ErrNotExist) {
		dir = p.data
	} else if err != nil {
		return s, err
	}
	if err := privateDir(dir); err != nil {
		return s, err
	}
	f, err := os.Open(filepath.Join(dir, "state.json"))
	if err != nil {
		return s, err
	}
	defer f.Close()
	if err := decode(f, &s); err != nil {
		return s, err
	}
	if s.ID != id || s.Version != 1 || s.Generation == "" {
		return s, fmt.Errorf("invalid state identity")
	}
	return s, nil
}

// The monitor holds the directory flock from creation through final log sync.
// Recovery and deletion take the same lock and recheck the generation.
func lockDir(dir string) (*os.File, error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	actual, err := os.Stat(dir)
	held, statErr := f.Stat()
	if err != nil || statErr != nil || !os.SameFile(actual, held) {
		f.Close()
		return nil, fmt.Errorf("container directory changed")
	}
	return f, nil
}

func (p paths) reserve() (*os.File, error) {
	if err := os.Mkdir(p.run, 0700); err != nil {
		return nil, fmt.Errorf("reserve ID: %w", err)
	}
	lock, err := lockDir(p.run)
	if err != nil {
		os.Remove(p.run)
		return nil, err
	}
	if err := os.Mkdir(p.data, 0700); err != nil {
		lock.Close()
		os.Remove(p.run)
		return nil, fmt.Errorf("reserve persistent ID: %w", err)
	}
	return lock, nil
}

func (s state) same(other state) bool {
	return s.ID == other.ID && s.Generation == other.Generation && s.Boot == other.Boot && s.Init == other.Init && s.Monitor == other.Monitor
}

func (s state) terminal() bool { return s.Status == "stopped" || s.Status == "unknown" }

// Never use a PID from disk as the target of a signal. If the owner vanished,
// keep the exit unknown unless the durable snapshot contains a terminal result.
func recoverState(old state) (state, error) {
	p := dirs(old.ID)
	dir := p.run
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		dir = p.data
	}
	lock, err := lockDir(dir)
	if err != nil {
		return old, fmt.Errorf("monitor unavailable or identity mismatch: %w", err)
	}
	defer lock.Close()
	s, err := readState(old.ID)
	if err != nil {
		return old, err
	}
	if !s.same(old) {
		return old, fmt.Errorf("container identity changed")
	}
	if s.terminal() && !s.Pending {
		return s, nil
	}
	boot, err := bootID()
	if err != nil {
		return s, err
	}
	if boot == s.Boot {
		for _, who := range []identity{s.Monitor, s.Init} {
			if who.PID == 0 {
				continue
			}
			got, e := process(who.PID)
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				return s, e
			}
			if e == nil && got == who {
				return s, errStillAlive
			}
		}
	}
	var durable state
	if b, e := os.ReadFile(filepath.Join(p.data, "state.json")); e == nil && json.Unmarshal(b, &durable) == nil && s.same(durable) && durable.terminal() {
		s = durable
	} else {
		s.Status = "unknown"
		s.Exit, s.Signal = nil, nil
		s.LastError = "monitor lost without a verified exit record"
	}
	if dir == p.run {
		if err := os.Remove(p.socket()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return s, err
		}
		return s, p.save(s)
	}
	return s, atomicJSON(p.data, "state.json", s)
}
