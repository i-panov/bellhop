package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAcquireInstanceLockTightensPermissions проверяет, что lock-файл,
// предсозданный с широкими правами, приводится к 0600: OpenFile не меняет
// права существующего файла.
func TestAcquireInstanceLockTightensPermissions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, instanceLockFile)
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("write lock file: %v", err)
	}
	lock, err := acquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("acquire instance lock: %v", err)
	}
	t.Cleanup(func() {
		if err := releaseInstanceLock(lock); err != nil {
			t.Errorf("release instance lock: %v", err)
		}
	})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat lock file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("lock file mode = %o, want 600", got)
	}
}

// TestAcquireInstanceLockCreatesPrivate проверяет, что свежий lock-файл
// создаётся без прав для группы и остальных при любой umask.
func TestAcquireInstanceLockCreatesPrivate(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	lock, err := acquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("acquire instance lock: %v", err)
	}
	t.Cleanup(func() {
		if err := releaseInstanceLock(lock); err != nil {
			t.Errorf("release instance lock: %v", err)
		}
	})
	info, err := os.Stat(filepath.Join(dir, instanceLockFile))
	if err != nil {
		t.Fatalf("stat lock file: %v", err)
	}
	if got := info.Mode().Perm(); got&0o077 != 0 {
		t.Errorf("lock file mode = %o, want no group/other bits", got)
	}
}
