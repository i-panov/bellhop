//go:build docker

package dockerx

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveDaemon проверяет настоящий демон. Запускается только по тегу docker
// и переменной BELLHOP_TEST_DOCKER=1, поэтому обычный прогон её не требует.
func TestLiveDaemon(t *testing.T) {
	if os.Getenv("BELLHOP_TEST_DOCKER") != "1" {
		t.Skip("set BELLHOP_TEST_DOCKER=1 to test the live daemon")
	}
	host := os.Getenv("BELLHOP_DOCKER_HOST")
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	client, err := New(host)
	if err != nil {
		t.Fatalf("New(%q): %v", host, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if !client.Available(ctx) {
		t.Skipf("docker daemon %s is not reachable", host)
	}
	items, err := client.Containers(ctx)
	if err != nil {
		t.Fatalf("Containers(): %v", err)
	}
	t.Logf("docker daemon %s returned %d containers", host, len(items))
}
