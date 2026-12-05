package scripts_test

import (
	"errors"
	"testing"

	"bellhop/internal/errs"
	"bellhop/internal/scripts"
)

const (
	// rootDir — разрешённый корень, который используют тесты.
	rootDir = "/home/ilya/scripts"
	// backupPath — скрипт внутри rootDir.
	backupPath = rootDir + "/backup.sh"
)

// assertInvalid проверяет, что ошибка валидации оборачивает errs.ErrInvalid.
func assertInvalid(t *testing.T, err error) {
	t.Helper()

	if !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("Validate() error = %v, want errors.Is(_, ErrInvalid)", err)
	}
}

func TestValidateErrorIsUserFacing(t *testing.T) {
	t.Parallel()

	registry := scripts.NewRegistry([]string{"/srv/scripts"})
	_, err := registry.Validate(scripts.Script{
		Name: "  ", Kind: scripts.KindInline, Inline: "true",
	})
	if !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("Validate() error = %v, want ErrInvalid", err)
	}
	if err.Error() != "Укажите имя" {
		t.Errorf("Validate() message = %q, want the Russian user-facing text", err)
	}
}

func TestRegistryValidatePath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		roots   []string
		path    string
		want    string
		wantErr bool
	}{
		{
			name:  "accepts file inside root",
			roots: []string{rootDir},
			path:  backupPath,
			want:  backupPath,
		},
		{
			name:  "accepts root with trailing slash",
			roots: []string{rootDir + "/"},
			path:  backupPath,
			want:  backupPath,
		},
		{
			name:  "accepts file in nested directory",
			roots: []string{"/srv", rootDir},
			path:  rootDir + "/daily/backup.sh",
			want:  rootDir + "/daily/backup.sh",
		},
		{
			name:    "rejects path outside roots",
			roots:   []string{rootDir},
			path:    "/etc/passwd",
			wantErr: true,
		},
		{
			name:    "rejects relative path",
			roots:   []string{rootDir},
			path:    "scripts/backup.sh",
			wantErr: true,
		},
		{
			name:    "rejects traversal",
			roots:   []string{rootDir},
			path:    rootDir + "/../../etc/passwd",
			wantErr: true,
		},
		{
			name:    "rejects root itself",
			roots:   []string{rootDir},
			path:    rootDir,
			wantErr: true,
		},
		{
			name:    "rejects root itself with trailing slash",
			roots:   []string{rootDir + "/"},
			path:    rootDir,
			wantErr: true,
		},
		{
			name:    "rejects sibling sharing prefix",
			roots:   []string{rootDir},
			path:    rootDir + "-evil/backup.sh",
			wantErr: true,
		},
		{
			name:    "rejects empty roots",
			roots:   nil,
			path:    backupPath,
			wantErr: true,
		},
		{
			name:    "rejects NUL in path",
			roots:   []string{rootDir},
			path:    rootDir + "/back\x00up.sh",
			wantErr: true,
		},
		{
			name:  "normalizes dot segments",
			roots: []string{rootDir},
			path:  rootDir + "/./backup.sh",
			want:  backupPath,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reg := scripts.NewRegistry(tt.roots)
			in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: tt.path}

			got, err := reg.Validate(in)
			if tt.wantErr {
				assertInvalid(t, err)

				return
			}

			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}

			if got.Path != tt.want {
				t.Errorf("Path = %q, want %q", got.Path, tt.want)
			}
		})
	}
}

func TestRegistryValidateInline(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		inline  string
		path    string
		wantErr bool
	}{
		{name: "accepts command", inline: "uptime"},
		{name: "accepts command with surrounding spaces", inline: "  systemctl restart nginx  "},
		{name: "ignores path outside roots", inline: "uptime", path: "/etc/passwd"},
		{name: "rejects empty command", inline: "   ", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reg := scripts.NewRegistry([]string{rootDir})
			in := scripts.Script{Name: "inline", Kind: scripts.KindInline, Inline: tt.inline, Path: tt.path}

			_, err := reg.Validate(in)
			if tt.wantErr {
				assertInvalid(t, err)

				return
			}

			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
		})
	}
}

func TestRegistryValidateNameAndKind(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		script  scripts.Script
		want    string
		wantErr bool
	}{
		{
			name:   "trims name",
			script: scripts.Script{Name: "  backup  ", Kind: scripts.KindPath, Path: backupPath},
			want:   "backup",
		},
		{
			name:    "rejects blank name",
			script:  scripts.Script{Name: "   ", Kind: scripts.KindPath, Path: backupPath},
			wantErr: true,
		},
		{
			name:    "rejects unknown kind",
			script:  scripts.Script{Name: "backup", Kind: "shell", Path: backupPath},
			wantErr: true,
		},
		{
			name:    "rejects empty kind",
			script:  scripts.Script{Name: "backup", Path: backupPath},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reg := scripts.NewRegistry([]string{rootDir})

			got, err := reg.Validate(tt.script)
			if tt.wantErr {
				assertInvalid(t, err)

				return
			}

			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}

			if got.Name != tt.want {
				t.Errorf("Name = %q, want %q", got.Name, tt.want)
			}
		})
	}
}

func TestRegistryValidateTimeout(t *testing.T) {
	t.Parallel()

	const day = 24 * 60 * 60

	tests := []struct {
		name    string
		timeout int
		want    int
		wantErr bool
	}{
		{name: "zero falls back to default", timeout: 0, want: 300},
		{name: "negative falls back to default", timeout: -5, want: 300},
		{name: "keeps explicit timeout", timeout: 60, want: 60},
		{name: "accepts one day", timeout: day, want: day},
		{name: "rejects above one day", timeout: 25 * 60 * 60, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reg := scripts.NewRegistry([]string{rootDir})
			in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: backupPath, TimeoutSec: tt.timeout}

			got, err := reg.Validate(in)
			if tt.wantErr {
				assertInvalid(t, err)

				return
			}

			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}

			if got.TimeoutSec != tt.want {
				t.Errorf("TimeoutSec = %d, want %d", got.TimeoutSec, tt.want)
			}
		})
	}
}

func TestRegistryValidateArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{name: "accepts nil args"},
		{name: "accepts plain args", args: []string{"--verbose", "--target=/srv"}},
		{name: "rejects NUL in arg", args: []string{"--target", "a\x00b"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reg := scripts.NewRegistry([]string{rootDir})
			in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: backupPath, Args: tt.args}

			_, err := reg.Validate(in)
			if tt.wantErr {
				assertInvalid(t, err)

				return
			}

			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
		})
	}
}

func TestRegistryValidateClonesArgs(t *testing.T) {
	t.Parallel()

	reg := scripts.NewRegistry([]string{rootDir})
	args := []string{"--verbose", "--target=/srv"}
	in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: backupPath, Args: args}

	got, err := reg.Validate(in)
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	if len(got.Args) != len(args) {
		t.Fatalf("Args len = %d, want %d", len(got.Args), len(args))
	}

	args[0] = "--mutated"
	if got.Args[0] != "--verbose" {
		t.Errorf("Args[0] = %q after mutating input, want --verbose", got.Args[0])
	}

	got.Args[1] = "--changed"
	if args[1] != "--target=/srv" {
		t.Errorf("input Args[1] = %q after mutating result, want --target=/srv", args[1])
	}
}

func TestRegistryValidateWorkdir(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		workdir string
		want    string
		wantErr bool
	}{
		{name: "empty workdir is allowed"},
		{name: "accepts absolute workdir", workdir: rootDir, want: rootDir},
		{name: "cleans workdir", workdir: rootDir + "/./daily", want: rootDir + "/daily"},
		{name: "rejects relative workdir", workdir: "scripts", wantErr: true},
		{name: "rejects traversal workdir", workdir: rootDir + "/../../etc", wantErr: true},
		{name: "rejects NUL in workdir", workdir: rootDir + "/\x00daily", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reg := scripts.NewRegistry([]string{rootDir})
			in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: backupPath, Workdir: tt.workdir}

			got, err := reg.Validate(in)
			if tt.wantErr {
				assertInvalid(t, err)

				return
			}

			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}

			if got.Workdir != tt.want {
				t.Errorf("Workdir = %q, want %q", got.Workdir, tt.want)
			}
		})
	}
}
