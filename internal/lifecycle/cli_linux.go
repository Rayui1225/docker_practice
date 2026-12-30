package lifecycle

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gocontainer/internal/bootstrap"
)

func checkHost() error {
	if runtime.GOARCH != "amd64" || os.Geteuid() != 0 {
		return fmt.Errorf("lifecycle requires linux/amd64 and euid 0")
	}
	return roots()
}

func signalNumber(s string) (int, error) {
	name := strings.TrimPrefix(strings.ToUpper(s), "SIG")
	names := strings.Fields("HUP INT QUIT ILL TRAP ABRT BUS FPE KILL USR1 SEGV USR2 PIPE ALRM TERM STKFLT CHLD CONT STOP TSTP TTIN TTOU URG XCPU XFSZ VTALRM PROF WINCH IO PWR SYS")
	for i, v := range names {
		if name == v {
			return i + 1, nil
		}
	}
	n, err := strconv.Atoi(name)
	if err != nil || n <= 0 || n > 64 {
		return 0, fmt.Errorf("invalid signal %q", s)
	}
	return n, nil
}

func list(stdout io.Writer) error {
	ids := map[string]bool{}
	for _, base := range []string{runtimeRoot, dataRoot} {
		entries, err := os.ReadDir(base)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() && validID(entry.Name()) {
				ids[entry.Name()] = true
			}
		}
	}
	states := []state{}
	for id := range ids {
		s, err := inspect(id)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		states = append(states, s)
	}
	sort.Slice(states, func(i, j int) bool { return states[i].ID < states[j].ID })
	return json.NewEncoder(stdout).Encode(states)
}

func outputLogs(s state, stdout, stderr io.Writer) error {
	p := dirs(s.ID)
	if err := privateDir(p.data); err != nil {
		return err
	}
	for i, name := range []string{"stdout.log", "stderr.log"} {
		f, err := os.OpenFile(filepath.Join(p.data, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		current, e := readState(s.ID)
		if e != nil || !s.same(current) {
			f.Close()
			return fmt.Errorf("container changed while reading logs")
		}
		_, err = io.Copy([]io.Writer{stdout, stderr}[i], f)
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func exitCode(s state) (int, error) {
	if s.Exit == nil {
		return 125, fmt.Errorf("exit code unknown: %s", s.LastError)
	}
	return *s.Exit, nil
}

func shutdown(s state, force bool, grace time.Duration) (state, error) {
	if s.terminal() {
		if s.Status == "unknown" {
			return s, fmt.Errorf("cannot confirm stop: %s", s.LastError)
		}
		return s, nil
	}
	action := "stop"
	if force {
		action = "discard"
		grace = 0
	}
	_, err := rpc(request{Action: action, State: s, Grace: grace})
	if err != nil {
		latest, e := reconcile(s)
		if e == nil && s.same(latest) && latest.terminal() {
			return latest, nil
		}
		return s, err
	}
	if grace == 0 && !force {
		grace = s.StopTimeout
	}
	return wait(s, time.Now().Add(grace+5*time.Second), nil, 0)
}

// Command dispatches cross-invocation lifecycle operations.
func Command(args []string, stdout, stderr io.Writer) (int, error) {
	op := args[0]
	if op == "ps" && len(args) == 1 {
		if err := checkHost(); err != nil {
			return 125, err
		}
		return 0, list(stdout)
	}
	if len(args) < 2 || !validID(args[1]) {
		return 2, fmt.Errorf("expected a valid container ID (1–63 characters)")
	}
	id := args[1]
	flags := flag.NewFlagSet(op, flag.ContinueOnError)
	flags.SetOutput(stderr)
	var configPath, sig string
	var timeout time.Duration
	var force bool
	switch op {
	case "create":
		flags.StringVar(&configPath, "config", "", "JSON config file")
	case "kill":
		flags.StringVar(&sig, "signal", "TERM", "signal name or number")
	case "stop":
		flags.DurationVar(&timeout, "timeout", 0, "grace period (defaults to effective config)")
	case "delete":
		flags.BoolVar(&force, "force", false, "terminate the namespace first")
	case "state", "start", "logs", "wait":
	default:
		return 2, fmt.Errorf("unknown command or invalid arguments")
	}
	if err := flags.Parse(args[2:]); err != nil {
		return 2, err
	}
	if op == "kill" && flags.NArg() == 1 && !strings.HasPrefix(flags.Arg(0), "-") && flags.NFlag() == 0 {
		sig = flags.Arg(0)
	} else if flags.NArg() != 0 {
		return 2, fmt.Errorf("unexpected arguments")
	}
	if op == "stop" && flags.NFlag() != 0 && (timeout <= 0 || timeout > 24*time.Hour) {
		return 2, fmt.Errorf("timeout must be positive and at most 24h")
	}
	if err := checkHost(); err != nil {
		return 125, err
	}
	if op == "create" {
		if configPath == "" {
			return 2, fmt.Errorf("create requires --config PATH")
		}
		c, err := loadConfig(configPath)
		if err != nil {
			return 2, err
		}
		_, err = spawn(launch{ID: id, Config: c}, nil, nil, nil)
		return 0, err
	}
	s, err := inspect(id)
	if err != nil {
		return 125, err
	}
	switch op {
	case "state":
		return 0, json.NewEncoder(stdout).Encode(s)
	case "logs":
		return 0, outputLogs(s, stdout, stderr)
	case "wait":
		s, err = wait(s, time.Time{}, nil, 0)
		if err != nil {
			return 125, err
		}
		return exitCode(s)
	case "start":
		if s.Status != "created" {
			return 125, fmt.Errorf("start requires created, got %s", s.Status)
		}
		r, err := rpc(request{Action: "start", State: s})
		return r.Code, err
	case "kill":
		n, err := signalNumber(sig)
		if err != nil {
			return 2, err
		}
		if s.Status != "running" {
			return 125, fmt.Errorf("kill requires running")
		}
		_, err = rpc(request{Action: "kill", Signal: n, State: s})
		return 0, err
	case "stop":
		if s.Status == "created" {
			return 125, fmt.Errorf("not started, use delete")
		}
		_, err = shutdown(s, false, timeout)
		return 0, err
	case "delete":
		if s.Status == "running" && !force {
			return 125, fmt.Errorf("refuse to delete running container without --force")
		}
		if !s.terminal() {
			s, err = shutdown(s, true, 0)
			if err != nil {
				return 125, err
			}
		}
		return 0, removeContainer(s)
	}
	return 2, fmt.Errorf("unknown command")
}

// Run keeps the CLI attached to a named container while its independent
// monitor owns the namespace. The original input FD never enters the rootfs.
func Run(id string, opts bootstrap.Options, rm bool, stdout, stderr *os.File) (int, error) {
	if !validID(id) || opts.LogDir != "" {
		return 2, fmt.Errorf("invalid ID or --log-dir (named containers use managed logs)")
	}
	if err := checkHost(); err != nil {
		return 125, err
	}
	c := fromOptions(opts)
	if err := c.normalize(); err != nil {
		return 2, err
	}
	input, writer, err := os.Pipe()
	if err != nil {
		return 125, err
	}
	defer input.Close()
	defer writer.Close()
	s, err := spawn(launch{ID: id, Config: c, Attached: true}, input, stdout, stderr)
	if err != nil {
		if rm && s.ID == id && s.terminal() {
			err = errors.Join(err, removeContainer(s))
		}
		return 125, err
	}
	input.Close()
	r, err := rpc(request{Action: "start", State: s})
	if err != nil {
		if rm {
			if last, e := readState(id); e == nil && last.same(s) && last.terminal() {
				err = errors.Join(err, removeContainer(last))
			}
		}
		return r.Code, err
	}
	go func() { _, _ = io.Copy(writer, os.Stdin); writer.Close() }()
	s, err = wait(s, time.Time{}, opts.Signals, opts.StopTimeout)
	if err != nil {
		return 125, err
	}
	code, err := exitCode(s)
	if rm {
		if e := removeContainer(s); e != nil {
			return 125, errors.Join(err, e)
		}
	}
	return code, err
}
