package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"gocontainer/internal/bootstrap"
	"gocontainer/internal/doctor"
	"gocontainer/internal/lifecycle"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "_monitor" {
		os.Exit(lifecycle.MonitorMain())
	}
	if len(os.Args) == 2 && os.Args[1] == "_bootstrap" {
		os.Exit(bootstrap.Child())
	}
	if len(os.Args) == 2 && os.Args[1] == "_doctor-probe" {
		os.Exit(doctor.Probe())
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: gocontainer doctor|run|create|start|state|ps|logs|wait|kill|stop|delete ...")
		return 2
	}
	if args[0] == "run" {
		return runCommand(args[1:], stdout, stderr)
	}
	if args[0] != "doctor" {
		code, err := lifecycle.Command(args, stdout, stderr)
		return finish(args[0], code, err, stderr)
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

func finish(op string, code int, err error, stderr io.Writer) int {
	if err != nil {
		fmt.Fprintf(stderr, "gocontainer %s: %v\n", op, err)
		if code == 0 {
			return 125
		}
	}
	return code
}

func runCommand(args []string, stdout, stderr io.Writer) int {
	id := ""
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		id, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var opts bootstrap.Options
	rm := flags.Bool("rm", false, "delete named container after exit")
	flags.StringVar(&opts.Rootfs, "rootfs", "", "dedicated rootfs directory (required)")
	flags.StringVar(&opts.Hostname, "hostname", "gocontainer", "single hostname label (1–63 ASCII characters)")
	flags.DurationVar(&opts.SetupTimeout, "setup-timeout", 5*time.Second, "bootstrap deadline, excluding payload execution")
	flags.DurationVar(&opts.StopTimeout, "stop-timeout", 3*time.Second, "grace period before killing the namespace")
	flags.StringVar(&opts.LogDir, "log-dir", "", "create a new directory for bounded stdout/stderr logs")
	flags.Int64Var(&opts.LogLimit, "log-limit", 1<<20, "maximum bytes per output stream (1–67108864)")
	separator := -1
	for i, arg := range args {
		if arg == "--" {
			separator = i
			break
		}
	}
	flagArgs := args
	if separator >= 0 {
		flagArgs = args[:separator]
		opts.Args = args[separator+1:]
	}
	if err := flags.Parse(flagArgs); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if separator < 0 || flags.NArg() != 0 || (*rm && id == "") {
		fmt.Fprintln(stderr, "usage: gocontainer run [ID [--rm]] --rootfs PATH [options] -- /absolute/command [args...]")
		return 2
	}
	if opts.Rootfs != "" {
		path, err := filepath.Abs(opts.Rootfs)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		opts.Rootfs = path
	}
	if opts.StopTimeout <= 0 || opts.LogLimit <= 0 {
		fmt.Fprintln(stderr, "stop-timeout and log-limit must be positive")
		return 2
	}
	if err := opts.Validate(); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	out, outOK := stdout.(*os.File)
	errOut, errOK := stderr.(*os.File)
	if !outOK || !errOK {
		fmt.Fprintln(stderr, "run requires direct stdout/stderr files")
		return 125
	}
	signals := make(chan os.Signal, 16)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(signals)
	opts.Signals = signals
	if id != "" {
		code, err := lifecycle.Run(id, opts, *rm, out, errOut)
		return finish("run", code, err, stderr)
	}
	result, err := bootstrap.Run(context.Background(), opts, out, errOut)
	if err != nil {
		fmt.Fprintln(stderr, "gocontainer run:", err)
	}
	return result.ExitCode
}
