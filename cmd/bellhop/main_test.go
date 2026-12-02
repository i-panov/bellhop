package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"bellhop/internal/version"
)

func TestRunVersion(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	if err := run(context.Background(), []string{"version"}, &buf); err != nil {
		t.Fatalf("run(version) = %v, want nil", err)
	}

	want := version.Info() + "\n"
	if got := buf.String(); got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestRunVersionRejectsExtraArgs(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	err := run(context.Background(), []string{"version", "extra"}, &buf)
	if err == nil {
		t.Fatal("run(version extra) = nil, want error")
	}

	want := `version: unexpected arguments ["extra"]`
	if err.Error() != want {
		t.Fatalf("run(version extra) = %q, want %q", err, want)
	}
	if !errors.Is(err, errUnexpectedArgs) {
		t.Errorf("run(version extra) = %v, want errors.Is(_, errUnexpectedArgs)", err)
	}
	if got := buf.String(); got != "" {
		t.Fatalf("stdout = %q, want empty", got)
	}
}

func TestPairLink(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		publicURL string
		token     string
		want      string
	}{
		{
			name:      "plain url",
			publicURL: "https://bellhop.example",
			token:     "tok",
			want:      "https://bellhop.example/pair#t=tok",
		},
		{
			name:      "trailing slash",
			publicURL: "https://bellhop.example/",
			token:     "tok",
			want:      "https://bellhop.example/pair#t=tok",
		},
		{
			name:      "subpath",
			publicURL: "https://example.com/bellhop",
			token:     "abc",
			want:      "https://example.com/bellhop/pair#t=abc",
		},
		{
			name:      "token stays in fragment",
			publicURL: "https://bellhop.example",
			token:     "secret",
			want:      "https://bellhop.example/pair#t=secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := pairLink(tt.publicURL, tt.token); got != tt.want {
				t.Errorf("pairLink(%q, %q) = %q, want %q", tt.publicURL, tt.token, got, tt.want)
			}
		})
	}
}

func TestRunRejectsMissingEnvFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "missing.env")
	err := run(context.Background(), []string{"pair", "--env-file", path}, io.Discard)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("run(pair --env-file missing) = %v, want fs.ErrNotExist", err)
	}
	if !strings.Contains(err.Error(), "pair: env file:") {
		t.Errorf("run(pair --env-file missing) = %q, want env file context", err)
	}
}

func TestRunRejectsEmptyEnvFileFlag(t *testing.T) {
	t.Parallel()

	err := run(context.Background(), []string{"serve", "--env-file="}, io.Discard)
	if !errors.Is(err, errEnvFileEmpty) {
		t.Fatalf("run(serve --env-file=) = %v, want errors.Is(_, errEnvFileEmpty)", err)
	}
}

func TestRunHelp(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	if err := run(context.Background(), []string{"serve", "--help"}, &buf); err != nil {
		t.Fatalf("run(serve --help) = %v, want nil", err)
	}
	if !strings.Contains(buf.String(), "--env-file") {
		t.Fatalf("usage has no --env-file flag:\n%s", buf.String())
	}
}

func TestRunErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		want    string
		wantErr error
	}{
		{
			name:    "serve rejects extra args",
			args:    []string{"serve", "extra"},
			want:    `serve: unexpected arguments ["extra"]`,
			wantErr: errUnexpectedArgs,
		},
		{
			name:    "unknown command",
			args:    []string{"bogus"},
			want:    `unknown command "bogus" (want version, serve, pair)`,
			wantErr: errUnknownCommand,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := run(context.Background(), tt.args, io.Discard)
			if err == nil {
				t.Fatalf("run(%v) = nil, want error", tt.args)
			}
			if err.Error() != tt.want {
				t.Fatalf("run(%v) = %q, want %q", tt.args, err, tt.want)
			}
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("run(%v) = %v, want errors.Is(_, %v)", tt.args, err, tt.wantErr)
			}
		})
	}
}
