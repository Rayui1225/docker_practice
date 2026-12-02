package rootfs

import (
	"os"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T) string {
	t.Helper()
	path := t.TempDir()
	for _, name := range []string{"proc", "dev", "tmp"} {
		if err := os.Mkdir(filepath.Join(path, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestPrepareLockAndPreserveSource(t *testing.T) {
	path := fixture(t)
	first, err := Prepare(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(path); err == nil {
		t.Fatal("shared writable rootfs accepted")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal("Close is not idempotent", err)
	}
	second, err := Prepare(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("source was deleted", err)
	}
}

func TestRejectUnsafeRootsAndTargets(t *testing.T) {
	parent := t.TempDir()
	path := fixture(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/", link, filepath.Join(parent, "missing")} {
		if r, err := Prepare(name); err == nil {
			r.Close()
			t.Errorf("accepted unsafe root %s", name)
		}
	}
	if err := os.Remove(filepath.Join(path, "proc")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/proc", filepath.Join(path, "proc")); err != nil {
		t.Fatal(err)
	}
	if r, err := Prepare(path); err == nil {
		r.Close()
		t.Fatal("symlink mount target accepted")
	}
}

func TestCleanupPreservesCallerData(t *testing.T) {
	path := fixture(t)
	r, err := Prepare(path)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(path, "preserved")
	if err := os.WriteFile(marker, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("unexpected data deleted", err)
	}
}
