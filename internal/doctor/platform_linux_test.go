package doctor

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "_doctor-probe" {
		os.Exit(Probe())
	}
	os.Exit(m.Run())
}

func TestBlockedProbeCancelledAndReaped(t *testing.T) {
	// No message is sent: the real re-exec helper blocks on FD 3. Cancelling
	// must kill and wait it even without namespace privileges.
	ctx, cancel := context.WithCancel(context.Background())
	c, err := newChild(ctx, false)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	pid := c.cmd.Process.Pid
	cancel()
	if err := c.finish(false); err == nil {
		t.Fatal("cancelled helper unexpectedly succeeded")
	}
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatalf("helper %d was not reaped: %v", pid, err)
	}
}

func TestBlockedProbeTimesOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	c, err := newChild(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.input.Close()
	if err := c.cmd.Wait(); err == nil || ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("expected blocked helper deadline, wait=%v context=%v", err, ctx.Err())
	}
	c.output.Close()
	if err := syscall.Kill(c.cmd.Process.Pid, 0); err != syscall.ESRCH {
		t.Fatalf("timed out helper not reaped: %v", err)
	}
}

func TestRequiredControllers(t *testing.T) {
	for _, tt := range []struct {
		available, enabled string
		ok                 bool
	}{
		{"cpu memory pids", "memory pids cpu", true},
		{"cpu memory", "cpu memory", false},
		{"cpu memory pids", "cpu pids", false},
		{"cpuset memory pids", "cpuset memory pids", false},
		{"", "", false},
	} {
		if err := requiredControllers(tt.available, tt.enabled); (err == nil) != tt.ok {
			t.Errorf("available=%q enabled=%q err=%v", tt.available, tt.enabled, err)
		}
	}
}

func TestKernelBaseline(t *testing.T) {
	for _, tt := range []struct {
		release string
		ok      bool
	}{{"6.8.0-100-generic", true}, {"6.18.33.2-microsoft-standard-WSL2", true}, {"7.0.0", true}, {"6.7.99", false}, {"5.19.0", false}, {"invalid", false}} {
		if err := checkKernel(tt.release); (err == nil) != tt.ok {
			t.Errorf("%s: %v", tt.release, err)
		}
	}
}

func TestWriteReadFailures(t *testing.T) {
	path := filepath.Join(t.TempDir(), "limit")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeRead(path, "64"); err != nil {
		t.Fatal(err)
	}
	if err := writeRead(filepath.Join(path, "not-a-directory"), "64"); err == nil {
		t.Fatal("filesystem write failure ignored")
	}
	if err := checkCgroupParent(t.TempDir()); err == nil {
		t.Fatal("ordinary directory accepted as cgroup parent")
	}
}
