package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"gocontainer/internal/doctor"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "_doctor-probe" {
		os.Exit(doctor.Probe())
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "doctor" {
		fmt.Fprintln(stderr, "usage: gocontainer doctor [--scope bootstrap|core] [--cgroup-parent PATH] [--format text|json]")
		return 2
	}
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var opts doctor.Options
	var format string
	flags.StringVar(&opts.Scope, "scope", "core", "bootstrap or core")
	flags.StringVar(&opts.Parent, "cgroup-parent", "", "provisioned project cgroup subtree (absolute path)")
	flags.DurationVar(&opts.ProbeTimeout, "probe-timeout", 5*time.Second, "maximum duration of each privileged probe")
	flags.DurationVar(&opts.Timeout, "timeout", 30*time.Second, "overall doctor timeout")
	flags.StringVar(&format, "format", "text", "text or json")
	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || (format != "text" && format != "json") {
		fmt.Fprintln(stderr, "unexpected arguments or unsupported format")
		return 2
	}
	if err := opts.Validate(); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signals, opts.Timeout)
	defer cancel()
	report := doctor.Run(ctx, opts)
	report.GoVersion = runtime.Version()
	if format == "json" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintln(stderr, err)
			return 125
		}
	} else {
		fmt.Fprintf(stdout, "doctor scope=%s platform=%s/%s go=%s\n", report.Scope, report.OS, report.Arch, report.GoVersion)
		for _, c := range report.Checks {
			fmt.Fprintf(stdout, "[%s] %s: %s\n", c.Status, c.Name, c.Detail)
		}
		fmt.Fprintf(stdout, "passed=%t\n", report.Passed)
	}
	if !report.Passed {
		return 125
	}
	return 0
}
