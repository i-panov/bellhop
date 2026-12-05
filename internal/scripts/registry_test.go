package scripts_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"bellhop/internal/errs"
	"bellhop/internal/scripts"
)

// writeExecutable создаёт исполняемый файл с непустым содержимым.
func writeExecutable(t *testing.T, dir, name, content string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatalf("chmod %s: %v", name, err)
	}

	return path
}

// newFixture создаёт временную папку скриптов с одним исполняемым файлом.
func newFixture(t *testing.T) (string, string, *scripts.Registry) {
	t.Helper()

	dir := t.TempDir()
	path := writeExecutable(t, dir, "backup.sh", "#!/bin/sh\ntrue\n")

	return dir, path, scripts.NewRegistry(dir)
}

// assertInvalid проверяет, что ошибка валидации оборачивает errs.ErrInvalid.
func assertInvalid(t *testing.T, err error) {
	t.Helper()

	if !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("Validate() error = %v, want errors.Is(_, ErrInvalid)", err)
	}
}

func TestValidateErrorIsUserFacing(t *testing.T) {
	t.Parallel()

	_, _, registry := newFixture(t)
	_, err := registry.Validate(scripts.Script{
		Name: "  ", Kind: scripts.KindPath, Path: "backup.sh",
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

	dir, path, registry := newFixture(t)
	other := t.TempDir()
	outside := writeExecutable(t, other, "outside.sh", "#!/bin/sh\ntrue\n")

	subdir := filepath.Join(dir, "daily")
	if err := os.Mkdir(subdir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	nested := writeExecutable(t, subdir, "nested.sh", "#!/bin/sh\ntrue\n")

	empty := filepath.Join(dir, "empty.sh")
	if err := os.WriteFile(empty, nil, 0o755); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	nonExec := filepath.Join(dir, "plain.sh")
	if err := os.WriteFile(nonExec, []byte("true\n"), 0o644); err != nil {
		t.Fatalf("write plain: %v", err)
	}

	symlink := filepath.Join(dir, "linked.sh")
	if err := os.Symlink(outside, symlink); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	dirLink := filepath.Join(dir, "dir-link")
	if err := os.Symlink(other, dirLink); err != nil {
		t.Fatalf("dir symlink: %v", err)
	}
	broken := filepath.Join(dir, "broken.sh")
	if err := os.Symlink(filepath.Join(other, "missing.sh"), broken); err != nil {
		t.Fatalf("broken symlink: %v", err)
	}

	tests := []struct {
		name    string
		path    string
		want    string
		wantErr bool
	}{
		{name: "accepts executable file", path: path, want: path},
		{name: "accepts symlink to outside file", path: symlink, want: symlink},
		{name: "normalizes dot segments", path: dir + "/./backup.sh", want: path},
		{name: "rejects outside path", path: outside, wantErr: true},
		{name: "rejects relative path", path: "backup.sh", wantErr: true},
		{name: "rejects traversal", path: dir + "/../../etc/passwd", wantErr: true},
		{name: "rejects directory itself", path: dir, wantErr: true},
		{name: "rejects nested file", path: nested, wantErr: true},
		{name: "rejects subdirectory symlink", path: dirLink, wantErr: true},
		{name: "rejects broken symlink", path: broken, wantErr: true},
		{name: "rejects empty file", path: empty, wantErr: true},
		{name: "rejects non-executable file", path: nonExec, wantErr: true},
		{name: "rejects NUL in path", path: dir + "/back\x00up.sh", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: tt.path}
			got, err := registry.Validate(in)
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

func TestRegistryRejectsInline(t *testing.T) {
	t.Parallel()

	_, _, registry := newFixture(t)
	_, err := registry.Validate(scripts.Script{
		Name: "inline", Kind: scripts.KindInline, Inline: "uptime",
	})
	assertInvalid(t, err)
	if err.Error() != "Inline-скрипты отключены: выберите файл из папки скриптов" {
		t.Errorf("Validate() message = %q, want the inline-disabled text", err)
	}
}

func TestRegistryValidateNameAndKind(t *testing.T) {
	t.Parallel()

	_, path, registry := newFixture(t)

	tests := []struct {
		name    string
		script  scripts.Script
		want    string
		wantErr bool
	}{
		{
			name:   "trims name",
			script: scripts.Script{Name: "  backup  ", Kind: scripts.KindPath, Path: path},
			want:   "backup",
		},
		{
			name:    "rejects blank name",
			script:  scripts.Script{Name: "   ", Kind: scripts.KindPath, Path: path},
			wantErr: true,
		},
		{
			name:    "rejects unknown kind",
			script:  scripts.Script{Name: "backup", Kind: "shell", Path: path},
			wantErr: true,
		},
		{
			name:    "rejects empty kind",
			script:  scripts.Script{Name: "backup", Path: path},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := registry.Validate(tt.script)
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

	_, path, registry := newFixture(t)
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

			in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: path, TimeoutSec: tt.timeout}
			got, err := registry.Validate(in)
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

	_, path, registry := newFixture(t)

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

			in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: path, Args: tt.args}
			_, err := registry.Validate(in)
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

	_, path, registry := newFixture(t)
	args := []string{"--verbose", "--target=/srv"}
	in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: path, Args: args}

	got, err := registry.Validate(in)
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

	dir, path, registry := newFixture(t)

	tests := []struct {
		name    string
		workdir string
		want    string
		wantErr bool
	}{
		{name: "empty workdir is allowed"},
		{name: "accepts absolute workdir", workdir: dir, want: dir},
		{name: "cleans workdir", workdir: dir + "/./daily", want: dir + "/daily"},
		{name: "rejects relative workdir", workdir: "scripts", wantErr: true},
		{name: "rejects traversal workdir", workdir: dir + "/../../etc", wantErr: true},
		{name: "rejects NUL in workdir", workdir: dir + "/\x00daily", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			in := scripts.Script{Name: "backup", Kind: scripts.KindPath, Path: path, Workdir: tt.workdir}
			got, err := registry.Validate(in)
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

func TestRegistryListFiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeExecutable(t, dir, "b.sh", "#!/bin/sh\ntrue\n")
	writeExecutable(t, dir, "a.sh", "#!/bin/sh\ntrue\n")
	writeExecutable(t, dir, ".hidden.sh", "#!/bin/sh\ntrue\n")

	empty := filepath.Join(dir, "empty.sh")
	if err := os.WriteFile(empty, nil, 0o755); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	nonExec := filepath.Join(dir, "plain.sh")
	if err := os.WriteFile(nonExec, []byte("true\n"), 0o644); err != nil {
		t.Fatalf("write plain: %v", err)
	}

	subdir := filepath.Join(dir, "daily")
	if err := os.Mkdir(subdir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeExecutable(t, subdir, "nested.sh", "#!/bin/sh\ntrue\n")

	other := t.TempDir()
	outside := writeExecutable(t, other, "outside.sh", "#!/bin/sh\ntrue\n")
	if err := os.Symlink(outside, filepath.Join(dir, "linked.sh")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Symlink(other, filepath.Join(dir, "dir-link")); err != nil {
		t.Fatalf("dir symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(other, "missing.sh"), filepath.Join(dir, "broken.sh")); err != nil {
		t.Fatalf("broken symlink: %v", err)
	}

	list, err := scripts.NewRegistry(dir).ListFiles()
	if err != nil {
		t.Fatalf("ListFiles() error = %v", err)
	}
	if list.Dir != dir {
		t.Errorf("Dir = %q, want %q", list.Dir, dir)
	}

	names := make([]string, 0, len(list.Files))
	for _, file := range list.Files {
		names = append(names, file.Name)
	}
	want := []string{"a.sh", "b.sh", "linked.sh"}
	if len(names) != len(want) {
		t.Fatalf("files = %v, want %v", names, want)
	}
	for index, name := range want {
		if names[index] != name {
			t.Errorf("files[%d] = %q, want %q", index, names[index], name)
		}
	}
	if list.Files[2].Target != outside {
		t.Errorf("symlink target = %q, want %q", list.Files[2].Target, outside)
	}
}
