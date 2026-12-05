package config_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bellhop/internal/config"
	"bellhop/internal/errs"
)

// writeConfig создаёт временный YAML-конфиг и возвращает путь.
func writeConfig(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	return path
}

// baseConfig возвращает минимальный валидный конфиг с указанным scripts_dir.
func baseConfig(t *testing.T, extra string) string {
	t.Helper()

	return fmt.Sprintf("public_url: https://bellhop.example.com\nscripts_dir: %s\n%s",
		t.TempDir(), extra)
}

func TestLoadDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(writeConfig(t, baseConfig(t, "")))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Listen != "127.0.0.1:8080" {
		t.Errorf("Listen = %q", cfg.Listen)
	}
	if cfg.DataDir != "/var/lib/bellhop" {
		t.Errorf("DataDir = %q", cfg.DataDir)
	}
	if cfg.RunLogMax != 10<<20 {
		t.Errorf("RunLogMax = %d", cfg.RunLogMax)
	}
	if cfg.RunPath != "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" {
		t.Errorf("RunPath = %q", cfg.RunPath)
	}
	if cfg.RunHome != "/root" {
		t.Errorf("RunHome = %q", cfg.RunHome)
	}
	if cfg.PairTTL != 10*time.Minute || cfg.SessionTTL != 720*time.Hour || cfg.StepUpTTL != 5*time.Minute {
		t.Errorf("TTL = %v/%v/%v", cfg.PairTTL, cfg.SessionTTL, cfg.StepUpTTL)
	}
	if cfg.MetricsInterval != 5*time.Second {
		t.Errorf("MetricsInterval = %v", cfg.MetricsInterval)
	}
	if !cfg.SensorsEnabled || !cfg.SMARTEnabled || !cfg.TrustProxy {
		t.Error("defaults for sensors/smart/trust_proxy must be true")
	}
	if len(cfg.PingTargets) != 0 || len(cfg.KillableProcs) != 0 {
		t.Errorf("lists = %v/%v, want empty", cfg.PingTargets, cfg.KillableProcs)
	}
}

func TestLoadFullConfig(t *testing.T) {
	t.Parallel()

	scriptsDir := t.TempDir()
	body := fmt.Sprintf(`listen: 127.0.0.1:8098
public_url: https://panel.example.com
data_dir: /srv/bellhop
scripts_dir: %s
docker_host: unix:///var/run/docker.sock
trust_proxy: false

run:
  path: /bin
  home: /srv/home
  log_max_bytes: 2048

auth:
  pair_ttl: 90s
  session_ttl: 48h
  stepup_ttl: 2m

metrics:
  interval: 10s
  retention:
    ten_seconds: 2h
    one_minute: 48h
    ten_minutes: 720h
    one_hour: 8760h

sensors:
  enabled: false
  smart_enabled: false
  ping_targets: [1.1.1.1, example.com]

processes:
  killable:
    - sleep
    - /usr/bin/make
`, scriptsDir)

	cfg, err := config.Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Listen != "127.0.0.1:8098" || cfg.DataDir != "/srv/bellhop" || cfg.ScriptsDir != scriptsDir {
		t.Errorf("paths = %q/%q/%q", cfg.Listen, cfg.DataDir, cfg.ScriptsDir)
	}
	if cfg.RunPath != "/bin" || cfg.RunHome != "/srv/home" || cfg.RunLogMax != 2048 {
		t.Errorf("run = %q/%q/%d", cfg.RunPath, cfg.RunHome, cfg.RunLogMax)
	}
	if cfg.PairTTL != 90*time.Second || cfg.SessionTTL != 48*time.Hour || cfg.StepUpTTL != 2*time.Minute {
		t.Errorf("TTL = %v/%v/%v", cfg.PairTTL, cfg.SessionTTL, cfg.StepUpTTL)
	}
	if cfg.MetricsInterval != 10*time.Second || cfg.MetricsRetention10s != 2*time.Hour {
		t.Errorf("metrics = %v/%v", cfg.MetricsInterval, cfg.MetricsRetention10s)
	}
	if cfg.SensorsEnabled || cfg.SMARTEnabled || cfg.TrustProxy {
		t.Error("booleans must be false from config")
	}
	if len(cfg.PingTargets) != 2 || cfg.PingTargets[0] != "1.1.1.1" {
		t.Errorf("PingTargets = %v", cfg.PingTargets)
	}
	if len(cfg.KillableProcs) != 2 || cfg.KillableProcs[1] != "/usr/bin/make" {
		t.Errorf("KillableProcs = %v", cfg.KillableProcs)
	}
}

func TestLoadRequiresPublicURL(t *testing.T) {
	t.Parallel()

	_, err := config.Load(writeConfig(t, "scripts_dir: "+t.TempDir()+"\n"))
	if !errors.Is(err, errs.ErrInvalid) || !strings.Contains(err.Error(), "public_url is required") {
		t.Fatalf("Load() error = %v, want public_url is required", err)
	}
}

func TestLoadRequiresScriptsDir(t *testing.T) {
	t.Parallel()

	_, err := config.Load(writeConfig(t, "public_url: https://bellhop.example.com\n"))
	if !errors.Is(err, errs.ErrInvalid) || !strings.Contains(err.Error(), "scripts_dir is required") {
		t.Fatalf("Load() error = %v, want scripts_dir is required", err)
	}
}

func TestLoadRejectsMissingScriptsDir(t *testing.T) {
	t.Parallel()

	body := fmt.Sprintf("public_url: https://bellhop.example.com\nscripts_dir: %s\n",
		filepath.Join(t.TempDir(), "missing"))
	_, err := config.Load(writeConfig(t, body))
	if !errors.Is(err, errs.ErrInvalid) || !strings.Contains(err.Error(), "scripts_dir") {
		t.Fatalf("Load() error = %v, want scripts_dir error", err)
	}
}

func TestLoadRejectsScriptsDirFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "scripts")
	if err := os.WriteFile(path, []byte("not a dir"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	body := fmt.Sprintf("public_url: https://bellhop.example.com\nscripts_dir: %s\n", path)
	_, err := config.Load(writeConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "is not a directory") {
		t.Fatalf("Load() error = %v, want not a directory", err)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "unknown_key: 1\n")
	_, err := config.Load(writeConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "unknown_key") {
		t.Fatalf("Load() error = %v, want unknown field error", err)
	}
}

func TestLoadRejectsBadDuration(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "auth:\n  pair_ttl: soon\n")
	_, err := config.Load(writeConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "auth.pair_ttl") {
		t.Fatalf("Load() error = %v, want auth.pair_ttl error", err)
	}
}

func TestLoadRejectsBadPublicURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		publicURL string
		wantText  string
	}{
		{name: "http remote", publicURL: "http://bellhop.example.com", wantText: "must use https"},
		{name: "missing host", publicURL: "https:///path", wantText: "has no host"},
		{name: "credentials", publicURL: "https://user:pass@bellhop.example.com", wantText: "credentials"},
		{name: "path", publicURL: "https://bellhop.example.com/app", wantText: "must not contain a path"},
		{name: "query", publicURL: "https://bellhop.example.com/?a=1", wantText: "query"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			body := fmt.Sprintf("public_url: %s\nscripts_dir: %s\n", tt.publicURL, t.TempDir())
			_, err := config.Load(writeConfig(t, body))
			if err == nil || !strings.Contains(err.Error(), tt.wantText) {
				t.Fatalf("Load() error = %v, want %q", err, tt.wantText)
			}
		})
	}
}

func TestLoadRejectsRelativePaths(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "data_dir: data\n")
	_, err := config.Load(writeConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "data_dir") {
		t.Fatalf("Load() error = %v, want data_dir error", err)
	}
}

func TestLoadRejectsKillableWildcards(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "processes:\n  killable: ['sleep*']\n")
	_, err := config.Load(writeConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "wildcards") {
		t.Fatalf("Load() error = %v, want wildcard error", err)
	}
}

func TestLoadRejectsBadPingTarget(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "sensors:\n  ping_targets: ['not a host']\n")
	_, err := config.Load(writeConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "sensors.ping_targets") {
		t.Fatalf("Load() error = %v, want ping target error", err)
	}
}

func TestLoadRejectsShortsessionTTL(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "auth:\n  session_ttl: 30m\n")
	_, err := config.Load(writeConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "at least 1h") {
		t.Fatalf("Load() error = %v, want session TTL error", err)
	}
}

func TestLoadSMARTLabels(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "sensors:\n  smart:\n    labels:\n      SER-1: Система · SSD\n      /dev/sdb: Медиа · HDD\n")
	cfg, err := config.Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SMARTLabels["SER-1"] != "Система · SSD" || cfg.SMARTLabels["/dev/sdb"] != "Медиа · HDD" {
		t.Errorf("SMARTLabels = %v", cfg.SMARTLabels)
	}
}

func TestLoadRejectsEmptySMARTLabel(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "sensors:\n  smart:\n    labels:\n      SER-1: ''\n")
	_, err := config.Load(writeConfig(t, body))
	if err == nil {
		t.Fatal("Load() error = nil, want empty label error")
	}
}
