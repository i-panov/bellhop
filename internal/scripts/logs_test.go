package scripts

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsPathInDir(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(string(filepath.Separator), "var", "lib", "bellhop", "runs")

	cases := []struct {
		name string
		path string
		want bool
	}{
		{name: "inside", path: filepath.Join(dir, "run-1.log"), want: true},
		{name: "nested", path: filepath.Join(dir, "sub", "run-1.log"), want: true},
		{name: "outside sibling", path: filepath.Join(string(filepath.Separator), "var", "lib", "bellhop", "other.log"), want: false},
		{name: "traversal", path: filepath.Join(dir, "..", "other.log"), want: false},
		{name: "parent", path: filepath.Join(string(filepath.Separator), "var", "lib", "bellhop"), want: false},
		{name: "dir itself", path: dir, want: false},
		{name: "relative", path: "run-1.log", want: false},
		{name: "empty", path: "", want: false},
		{name: "root", path: string(filepath.Separator), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := IsPathInDir(dir, tc.path); got != tc.want {
				t.Errorf("IsPathInDir(%q, %q) = %v, want %v", dir, tc.path, got, tc.want)
			}
		})
	}
}

func TestRemoveLogFilesSkipsOutsideDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	inside := filepath.Join(dir, "run-1.log")
	if err := os.WriteFile(inside, []byte("log"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "victim.log")
	if err := os.WriteFile(outside, []byte("precious"), 0o600); err != nil {
		t.Fatalf("write victim: %v", err)
	}

	err := RemoveLogFiles(dir, []string{inside, outside, filepath.Join(dir, "..", "nope.log"), ""})
	if err != nil {
		t.Fatalf("RemoveLogFiles() error = %v", err)
	}
	if _, statErr := os.Stat(inside); !os.IsNotExist(statErr) {
		t.Errorf("inside log still exists")
	}
	if _, statErr := os.Stat(outside); statErr != nil {
		t.Errorf("outside file was touched: %v", statErr)
	}
}
