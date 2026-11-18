// Package doctor verifies the environment without changing host-wide settings.
package doctor

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"time"
)

// Options selects the environment contract to verify.
type Options struct {
	Scope        string
	Parent       string
	ProbeTimeout time.Duration
	Timeout      time.Duration
}

// Validate rejects ambiguous or unsupported requests before probing.
func (o Options) Validate() error {
	if o.Scope != "bootstrap" && o.Scope != "core" {
		return fmt.Errorf("unknown scope %q; use bootstrap or core", o.Scope)
	}
	if o.Scope == "core" && (o.Parent == "" || !filepath.IsAbs(o.Parent) || filepath.Clean(o.Parent) == string(filepath.Separator)) {
		return fmt.Errorf("core requires --cgroup-parent with an absolute project subtree path")
	}
	if o.Scope == "bootstrap" && o.Parent != "" {
		return fmt.Errorf("bootstrap does not accept --cgroup-parent")
	}
	if o.Timeout <= 0 || o.ProbeTimeout <= 0 {
		return fmt.Errorf("timeouts must be positive")
	}
	return nil
}

// Check is one observed capability or diagnostic.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// Report is the versioned doctor output contract.
type Report struct {
	SchemaVersion int     `json:"schemaVersion"`
	Scope         string  `json:"scope"`
	OS            string  `json:"os"`
	Arch          string  `json:"arch"`
	GoVersion     string  `json:"goVersion"`
	Passed        bool    `json:"passed"`
	Checks        []Check `json:"checks"`
}

func (r *Report) add(name string, err error, detail string) bool {
	status := "pass"
	if err != nil {
		status = "fail"
		detail = err.Error()
		r.Passed = false
	}
	r.Checks = append(r.Checks, Check{Name: name, Status: status, Detail: detail})
	return err == nil
}

func (r *Report) info(name, detail string) {
	r.Checks = append(r.Checks, Check{Name: name, Status: "info", Detail: detail})
}

// Run performs capability probes and always reports unsupported platforms.
func Run(ctx context.Context, opts Options) Report {
	r := Report{SchemaVersion: 1, Scope: opts.Scope, OS: runtime.GOOS, Arch: runtime.GOARCH, Passed: true}
	if err := opts.Validate(); err != nil {
		r.add("options", err, "")
		return r
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		r.add("platform", fmt.Errorf("unsupported platform %s/%s; requires linux/amd64; dependent probes not run", runtime.GOOS, runtime.GOARCH), "")
		return r
	}
	r.add("platform", nil, "linux/amd64")
	runPlatform(ctx, opts, &r)
	return r
}
