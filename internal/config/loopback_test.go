package config_test

import (
	"testing"

	"bellhop/internal/config"
)

// TestLoadAllowsHTTPOnlyForLoopback проверяет, что plain HTTP разрешён только
// для loopback-хостов: localhost, весь 127.0.0.0/8, ::1 и mapped ::ffff:127.0.0.1.
func TestLoadAllowsHTTPOnlyForLoopback(t *testing.T) {
	t.Parallel()

	loopback := []string{
		"localhost",
		"LOCALHOST",
		"127.0.0.1",
		"127.0.0.2",
		"127.1.2.3",
		"127.255.255.255",
		"[::1]",
		"[::ffff:127.0.0.1]",
	}
	for _, host := range loopback {
		t.Run("allow/"+host, func(t *testing.T) {
			t.Parallel()

			cfg, err := config.Load(writeConfig(t,
				"public_url: http://"+host+"/\nscripts_dir: "+t.TempDir()+"\n"))
			if err != nil {
				t.Fatalf("Load(http://%s/) error = %v, want HTTP allowed for loopback", host, err)
			}
			if !cfg.LocalMode {
				t.Errorf("LocalMode = false for http://%s/, want true", host)
			}
		})
	}

	public := []string{
		"example.com",
		"192.168.1.1",
		"8.8.8.8",
		"[::ffff:192.168.0.1]",
		"[2001:db8::1]",
	}
	for _, host := range public {
		t.Run("deny/"+host, func(t *testing.T) {
			t.Parallel()

			if _, err := config.Load(writeConfig(t,
				"public_url: http://"+host+"/\nscripts_dir: "+t.TempDir()+"\n")); err == nil {
				t.Errorf("Load(http://%s/) = nil, want rejection of non-loopback HTTP", host)
			}
		})
	}
}
