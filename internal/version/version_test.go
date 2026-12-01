package version_test

import (
	"testing"

	"bellhop/internal/version"
)

func TestInfoHasVersionAndCommit(t *testing.T) {
	t.Parallel()

	if got := version.Info(); got != "dev+none" {
		t.Fatalf("Info() = %q, want %q", got, "dev+none")
	}
}

// TestInfoOverrides не может быть параллельным: он меняет переменные пакета.
func TestInfoOverrides(t *testing.T) {
	tests := []struct {
		name    string
		version string
		commit  string
		want    string
	}{
		{name: "release", version: "1.2.3", commit: "abc", want: "1.2.3+abc"},
		{name: "empty commit", version: "1.2.3", commit: "", want: "1.2.3"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origVersion, origCommit := version.Version, version.Commit
			t.Cleanup(func() {
				version.Version, version.Commit = origVersion, origCommit
			})

			version.Version, version.Commit = tt.version, tt.commit

			if got := version.Info(); got != tt.want {
				t.Fatalf("Info() = %q, want %q", got, tt.want)
			}
		})
	}
}
