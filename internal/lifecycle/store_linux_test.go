package lifecycle

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func TestConfig(t *testing.T) {
	for _, id := range []string{"", "a..b", "../x", "-id", "a/b", "a b", strings.Repeat("a", 64)} {
		if validID(id) {
			t.Errorf("accepted ID %q", id)
		}
	}
	path := filepath.Join(t.TempDir(), "config.json")
	for _, bad := range []string{
		`{"schemaVersion":2,"rootfs":"/x","process":{"args":["/bin/true"]}}`,
		`{"schemaVersion":1,"rootfs":"/x","process":{"args":["/bin/true"],"uid":42}}`,
		`{"schemaVersion":1,"rootfs":"/x","process":{"args":["/bin/true"],"env":["A=1","A=2"]}}`,
		`{"schemaVersion":1,"rootfs":"/x","process":{"args":["/bin/true"],"cwd":"relative"}}`,
		`{"schemaVersion":1,"rootfs":"/x","process":{"args":["/bin/true"]}}{}`,
	} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(path); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	c, err := loadConfig("../../examples/busybox.json")
	if err != nil || !filepath.IsAbs(c.Rootfs) || c.Process.Cwd != "/" || c.Process.Env[0] != "PATH=/bin:/usr/bin" {
		t.Fatal(c, err)
	}
}

func TestAtomicPublication(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	publish := func(i int) error {
		return atomicJSON(dir, "state.json", state{ID: fmt.Sprint(i), Generation: strings.Repeat("a", 4000)})
	}
	if err := publish(0); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				b, err := os.ReadFile(path)
				var s state
				if err != nil || json.Unmarshal(b, &s) != nil || len(s.Generation) != 4000 || s.ID == "" {
					t.Errorf("torn snapshot: %v", err)
					return
				}
			}
		}()
	}
	for i := 1; i < 20; i++ {
		if err := publish(i); err != nil {
			t.Error(err)
		}
	}
	wg.Wait()
}

func TestMonitorIdentity(t *testing.T) {
	m, err := process(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	boot, err := bootID()
	if err != nil {
		t.Fatal(err)
	}
	s := state{Monitor: m, Init: m, Boot: boot}
	if err := s.live(); err != nil {
		t.Fatal(err)
	}
	old := s
	s.Init.Start++
	if s.same(old) || s.live() == nil {
		t.Fatal("accepted stale identity")
	}
	if _, err := process(0); err == nil {
		t.Fatal("accepted zero PID")
	}
	if n, err := signalNumber("SIGTERM"); err != nil || n != int(syscall.SIGTERM) {
		t.Fatal(n, err)
	}
	if _, err := signalNumber("0"); err == nil {
		t.Fatal("accepted signal 0")
	}
}
