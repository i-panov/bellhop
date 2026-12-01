package scripts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRedactorMasksLongValues(t *testing.T) {
	t.Parallel()

	redact := newRedactor([]string{"super-secret", "token-1234"})
	got := redact.redact("auth super-secret and token-1234")
	if want := "auth *** and ***"; got != want {
		t.Errorf("redact() = %q, want %q", got, want)
	}
}

func TestRedactorSkipsShortValues(t *testing.T) {
	t.Parallel()

	// Значения короче четырёх символов не маскируются: иначе «1», «on» и
	// прочие частые строки превращали бы обычный вывод в шум.
	redact := newRedactor([]string{"abc", "1", ""})
	if redact != nil {
		t.Fatalf("newRedactor(short values) = %v, want nil", redact)
	}
	if got := redact.redact("abc 1"); got != "abc 1" {
		t.Errorf("nil redactor changed line: %q", got)
	}
}

func TestRedactorPrefersLongestValue(t *testing.T) {
	t.Parallel()

	redact := newRedactor([]string{"secret-token-123", "token"})
	if got := redact.redact("secret-token-123"); got != "***" {
		t.Errorf("redact() = %q, want one full mask", got)
	}
}

func TestNewEnvFileRedactor(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "script.env")
	body := "# comment\nSECRET=very-secret-value\nSHORT=x\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	redact := newEnvFileRedactor(path)
	if got := redact.redact("value very-secret-value"); got != "value ***" {
		t.Errorf("redact() = %q, want masked env value", got)
	}
	if redact := newEnvFileRedactor(filepath.Join(t.TempDir(), "absent.env")); redact != nil {
		t.Errorf("newEnvFileRedactor(absent) = %v, want nil", redact)
	}
}
