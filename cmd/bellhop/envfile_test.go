package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyEnvFileKeepsExistingEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	content := "BELLHOP_TEST_KEEP=from-file\nBELLHOP_TEST_NEW=from-file\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	unsetEnv(t, "BELLHOP_TEST_KEEP", "BELLHOP_TEST_NEW")
	t.Setenv("BELLHOP_TEST_KEEP", "from-env")

	if err := applyEnvFile(path); err != nil {
		t.Fatalf("applyEnvFile() = %v, want nil", err)
	}
	if got := os.Getenv("BELLHOP_TEST_KEEP"); got != "from-env" {
		t.Errorf("BELLHOP_TEST_KEEP = %q, want existing value %q", got, "from-env")
	}
	if got := os.Getenv("BELLHOP_TEST_NEW"); got != "from-file" {
		t.Errorf("BELLHOP_TEST_NEW = %q, want %q", got, "from-file")
	}
}

func TestApplyEnvFileLastWinsAndQuotes(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	content := strings.Join([]string{
		"BELLHOP_TEST_DUP=first",
		"BELLHOP_TEST_KEEP=file-first",
		"BELLHOP_TEST_DUP=second",
		"BELLHOP_TEST_KEEP=file-second",
		`BELLHOP_TEST_QUOTED="a b"`,
		`BELLHOP_TEST_ESCAPED="a\tb"`,
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	unsetEnv(t, "BELLHOP_TEST_DUP", "BELLHOP_TEST_KEEP", "BELLHOP_TEST_QUOTED", "BELLHOP_TEST_ESCAPED")
	t.Setenv("BELLHOP_TEST_KEEP", "from-env")

	if err := applyEnvFile(path); err != nil {
		t.Fatalf("applyEnvFile() = %v, want nil", err)
	}
	if got := os.Getenv("BELLHOP_TEST_DUP"); got != "second" {
		t.Errorf("BELLHOP_TEST_DUP = %q, want last value %q", got, "second")
	}
	if got := os.Getenv("BELLHOP_TEST_KEEP"); got != "from-env" {
		t.Errorf("BELLHOP_TEST_KEEP = %q, want process value %q", got, "from-env")
	}
	if got := os.Getenv("BELLHOP_TEST_QUOTED"); got != "a b" {
		t.Errorf("BELLHOP_TEST_QUOTED = %q, want %q", got, "a b")
	}
	if got := os.Getenv("BELLHOP_TEST_ESCAPED"); got != "a\tb" {
		t.Errorf("BELLHOP_TEST_ESCAPED = %q, want %q", got, "a\tb")
	}
}

func TestApplyEnvFileStripsBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("\ufeffBELLHOP_TEST_BOM=yes\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	unsetEnv(t, "BELLHOP_TEST_BOM")

	if err := applyEnvFile(path); err != nil {
		t.Fatalf("applyEnvFile() = %v, want nil", err)
	}
	if got := os.Getenv("BELLHOP_TEST_BOM"); got != "yes" {
		t.Errorf("BELLHOP_TEST_BOM = %q, want %q", got, "yes")
	}
}

func TestResolveEnvFileExplicit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.env")
	if err := os.WriteFile(path, []byte("BELLHOP_TEST_LOADED=yes\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	unsetEnv(t, "BELLHOP_TEST_LOADED")

	loaded, err := resolveEnvFile(path)
	if err != nil {
		t.Fatalf("resolveEnvFile() = %v, want nil", err)
	}
	if loaded != path {
		t.Errorf("resolveEnvFile() path = %q, want %q", loaded, path)
	}
	if got := os.Getenv("BELLHOP_TEST_LOADED"); got != "yes" {
		t.Errorf("BELLHOP_TEST_LOADED = %q, want %q", got, "yes")
	}
}

func TestResolveEnvFileExplicitMissing(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "missing.env")
	_, err := resolveEnvFile(path)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("resolveEnvFile() error = %v, want fs.ErrNotExist", err)
	}
}

func TestApplyEnvFileIfExists(t *testing.T) {
	dir := t.TempDir()

	missing := filepath.Join(dir, "missing.env")
	loaded, err := applyEnvFileIfExists(missing)
	if err != nil {
		t.Fatalf("applyEnvFileIfExists(%q) = %v, want nil", missing, err)
	}
	if loaded {
		t.Fatalf("applyEnvFileIfExists(%q) = true, want false", missing)
	}

	loaded, err = applyEnvFileIfExists("")
	if err != nil {
		t.Fatalf("applyEnvFileIfExists(\"\") = %v, want nil", err)
	}
	if loaded {
		t.Fatal("applyEnvFileIfExists(\"\") = true, want false")
	}

	path := filepath.Join(dir, ".env")
	if err := os.WriteFile(path, []byte("BELLHOP_TEST_DEFAULT=yes\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	unsetEnv(t, "BELLHOP_TEST_DEFAULT")

	loaded, err = applyEnvFileIfExists(path)
	if err != nil {
		t.Fatalf("applyEnvFileIfExists(%q) = %v, want nil", path, err)
	}
	if !loaded {
		t.Fatalf("applyEnvFileIfExists(%q) = false, want true", path)
	}
	if got := os.Getenv("BELLHOP_TEST_DEFAULT"); got != "yes" {
		t.Errorf("BELLHOP_TEST_DEFAULT = %q, want %q", got, "yes")
	}
}

func TestApplyEnvFileIfExistsSkipsUnsafePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("BELLHOP_TEST_UNSAFE=yes\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatalf("chmod env file: %v", err)
	}
	unsetEnv(t, "BELLHOP_TEST_UNSAFE")

	loaded, err := applyEnvFileIfExists(path)
	if err != nil {
		t.Fatalf("applyEnvFileIfExists(%q) = %v, want nil", path, err)
	}
	if loaded {
		t.Fatalf("applyEnvFileIfExists(%q) = true, want false for world-writable file", path)
	}
	if _, exists := os.LookupEnv("BELLHOP_TEST_UNSAFE"); exists {
		t.Error("world-writable env file must not set variables")
	}
}

func TestApplyEnvFileIfExistsSkipsUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}

	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("BELLHOP_TEST_UNREADABLE=yes\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatalf("chmod env file: %v", err)
	}
	unsetEnv(t, "BELLHOP_TEST_UNREADABLE")

	loaded, err := applyEnvFileIfExists(path)
	if err != nil {
		t.Fatalf("applyEnvFileIfExists(%q) = %v, want nil", path, err)
	}
	if loaded {
		t.Fatalf("applyEnvFileIfExists(%q) = true, want false for unreadable file", path)
	}
}

func TestEnvFileNear(t *testing.T) {
	t.Parallel()

	const executable = "/usr/local/bin/bellhop"
	const want = "/usr/local/bin/.env"

	if got := envFileNear(executable); got != want {
		t.Errorf("envFileNear(%q) = %q, want %q", executable, got, want)
	}
}

func TestRunPairWithEnvFile(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "bellhop.env")
	dataDir := filepath.Join(dir, "data")
	content := strings.Join([]string{
		"BELLHOP_PUBLIC_URL=http://127.0.0.1:8080",
		"BELLHOP_DATA_DIR=" + dataDir,
		"BELLHOP_SCRIPT_ROOTS=" + filepath.Join(dir, "scripts"),
		"",
	}, "\n")
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	unsetEnv(t, "BELLHOP_PUBLIC_URL", "BELLHOP_DATA_DIR", "BELLHOP_SCRIPT_ROOTS")

	var buf bytes.Buffer
	if err := run(context.Background(), []string{"pair", "--env-file", envPath}, &buf); err != nil {
		t.Fatalf("run(pair --env-file) = %v, want nil", err)
	}
	if !strings.Contains(buf.String(), "/pair#t=") {
		t.Fatalf("pair output has no pairing link:\n%s", buf.String())
	}
}

// unsetEnv убирает переменные на время теста и возвращает исходные значения
// после него.
func unsetEnv(t *testing.T, names ...string) {
	t.Helper()

	for _, name := range names {
		oldValue, existed := os.LookupEnv(name)
		t.Cleanup(func() {
			if existed {
				_ = os.Setenv(name, oldValue)
				return
			}
			_ = os.Unsetenv(name)
		})
		if err := os.Unsetenv(name); err != nil {
			t.Fatalf("unset %s: %v", name, err)
		}
	}
}
