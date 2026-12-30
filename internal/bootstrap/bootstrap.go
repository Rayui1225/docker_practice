// Package bootstrap starts a trusted foreground payload in new namespaces.
package bootstrap

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Options is the foreground command contract with an explicit rootfs.
type Options struct {
	Rootfs       string
	Hostname     string
	Args         []string
	SetupTimeout time.Duration
	StopTimeout  time.Duration
	LogDir       string
	LogLimit     int64
	Signals      <-chan os.Signal
	Env          []string
	Cwd          string
	Stdin        *os.File
	Managed      *Session
}

// Session connects the per-container monitor to the init event loop.
// Ready suspends the setup deadline until Start releases the barrier.
type Session struct {
	Ready    func(int) error
	Running  func() error
	Start    <-chan struct{}
	Commands <-chan Command
	Logs     [2]*os.File
}

// Command targets the monitor's own init handle. A positive grace period
// requests escalation, while a plain signal never arms the stop timer.
type Command struct {
	Signal int
	Grace  time.Duration
	Reply  chan error
}

// Validate checks input before any process or namespace is created.
func (o Options) Validate() error {
	if o.Rootfs == "" || !filepath.IsAbs(o.Rootfs) || filepath.Clean(o.Rootfs) == string(filepath.Separator) {
		return fmt.Errorf("run requires a dedicated --rootfs directory, not the host root")
	}
	return o.validateProcess()
}

func (o Options) validateProcess() error {
	if o.StopTimeout < 0 || o.LogLimit < 0 || o.LogLimit > 64<<20 {
		return fmt.Errorf("stop-timeout must be non-negative; log-limit must be between 0 and 67108864 bytes")
	}
	if len(o.Hostname) == 0 || len(o.Hostname) > 63 {
		return fmt.Errorf("hostname must contain 1–63 ASCII letters, digits or hyphens")
	}
	for i, c := range []byte(o.Hostname) {
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (c != '-' || i == 0 || i == len(o.Hostname)-1) {
			return fmt.Errorf("invalid hostname %q; use one label with alphanumeric ends", o.Hostname)
		}
	}
	if len(o.Args) == 0 || !filepath.IsAbs(o.Args[0]) {
		return fmt.Errorf("run requires -- followed by an absolute command path")
	}
	for _, arg := range o.Args {
		for _, c := range []byte(arg) {
			if c == 0 {
				return fmt.Errorf("command arguments must not contain NUL")
			}
		}
	}
	if o.SetupTimeout <= 0 {
		return fmt.Errorf("setup-timeout must be positive")
	}
	return nil
}

// Result distinguishes an observed exec from a bootstrap failure.
type Result struct {
	ExitCode        int
	Signal          int
	ExecConfirmed   bool
	ExitKnown       bool
	StdoutTruncated bool
	StderrTruncated bool
	StdoutDropped   bool
	StderrDropped   bool
}

// Run supervises one payload. Unspecified stdin defaults to /dev/null.
func Run(ctx context.Context, opts Options, stdout, stderr *os.File) (Result, error) {
	if err := opts.Validate(); err != nil {
		return Result{ExitCode: 2}, err
	}
	return runPlatform(ctx, opts, stdout, stderr)
}
