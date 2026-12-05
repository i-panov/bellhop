package config_test

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bellhop/internal/config"
	"bellhop/internal/errs"
	"bellhop/internal/metrics"
)

// isolateEnv сбрасывает BELLHOP_* переменные, унаследованные от окружения,
// чтобы тесты не зависели от настроек машины. Изоляция опирается на правило
// «пустое значение означает unset». Вызывать до t.Setenv.
func isolateEnv(t *testing.T) string {
	t.Helper()

	for _, entry := range os.Environ() {
		key, _, found := strings.Cut(entry, "=")
		if found && strings.HasPrefix(key, "BELLHOP_") {
			t.Setenv(key, "")
		}
	}
	// Папка скриптов обязательна: тестам, которым она не важна, даём рабочий
	// каталог. Тесты про саму папку переопределяют переменную после хелпера.
	scriptsDir := t.TempDir()
	t.Setenv("BELLHOP_SCRIPTS_DIR", scriptsDir)

	return scriptsDir
}

func setPublicURL(t *testing.T) {
	t.Helper()

	t.Setenv("BELLHOP_PUBLIC_URL", "https://bellhop.example.com")
}

func TestLoadDefaults(t *testing.T) {
	scriptsDir := isolateEnv(t)
	setPublicURL(t)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Listen != "127.0.0.1:8080" {
		t.Errorf("Listen = %q, want 127.0.0.1:8080", cfg.Listen)
	}
	if cfg.PublicURL != "https://bellhop.example.com" {
		t.Errorf("PublicURL = %q, want https://bellhop.example.com", cfg.PublicURL)
	}
	if cfg.DataDir != "/var/lib/bellhop" {
		t.Errorf("DataDir = %q, want /var/lib/bellhop", cfg.DataDir)
	}
	if cfg.ScriptsDir != scriptsDir {
		t.Errorf("ScriptsDir = %q, want %q", cfg.ScriptsDir, scriptsDir)
	}
	if cfg.DockerHost != "unix:///var/run/docker.sock" {
		t.Errorf("DockerHost = %q, want unix:///var/run/docker.sock", cfg.DockerHost)
	}
	if cfg.PairTTL != 10*time.Minute {
		t.Errorf("PairTTL = %v, want 10m", cfg.PairTTL)
	}
	if cfg.SessionTTL != 720*time.Hour {
		t.Errorf("SessionTTL = %v, want 720h", cfg.SessionTTL)
	}
	if cfg.StepUpTTL != 5*time.Minute {
		t.Errorf("StepUpTTL = %v, want 5m", cfg.StepUpTTL)
	}
	if cfg.RunLogMax != 10<<20 {
		t.Errorf("RunLogMax = %d, want %d", cfg.RunLogMax, 10<<20)
	}
	if cfg.MetricsInterval != 5*time.Second {
		t.Errorf("MetricsInterval = %v, want 5s", cfg.MetricsInterval)
	}
	if cfg.RunPath != "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" {
		t.Errorf("RunPath = %q", cfg.RunPath)
	}
	if cfg.RunHome != "/root" {
		t.Errorf("RunHome = %q, want /root", cfg.RunHome)
	}
	if !cfg.TrustProxy {
		t.Error("TrustProxy = false, want true")
	}
	if cfg.LocalMode {
		t.Error("LocalMode = true for an https public url, want false")
	}
	if cfg.MetricsRetention10s != 6*time.Hour {
		t.Errorf("MetricsRetention10s = %v, want 6h", cfg.MetricsRetention10s)
	}
	if cfg.MetricsRetention1m != 168*time.Hour {
		t.Errorf("MetricsRetention1m = %v, want 168h", cfg.MetricsRetention1m)
	}
	if cfg.MetricsRetention10m != 1440*time.Hour {
		t.Errorf("MetricsRetention10m = %v, want 1440h", cfg.MetricsRetention10m)
	}
	if cfg.MetricsRetention1h != 17520*time.Hour {
		t.Errorf("MetricsRetention1h = %v, want 17520h", cfg.MetricsRetention1h)
	}
}

func TestLoadRequiresScriptsDir(t *testing.T) {
	// Не параллельный: isolateEnv меняет переменные окружения процесса.
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_SCRIPTS_DIR", "")

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want a validation error for missing scripts dir")
	}
	if !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
	}
	if !strings.Contains(err.Error(), "BELLHOP_SCRIPTS_DIR is required") {
		t.Errorf("Load() error = %v, want it to mention BELLHOP_SCRIPTS_DIR", err)
	}
}

func TestLoadRejectsMissingScriptsDir(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_SCRIPTS_DIR", filepath.Join(t.TempDir(), "missing"))

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want a validation error for a missing scripts dir")
	}
	if !errors.Is(err, errs.ErrInvalid) || !strings.Contains(err.Error(), "BELLHOP_SCRIPTS_DIR") {
		t.Errorf("Load() error = %v, want ErrInvalid mentioning BELLHOP_SCRIPTS_DIR", err)
	}
}

func TestLoadRejectsScriptsDirFile(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	path := filepath.Join(t.TempDir(), "scripts")
	if err := os.WriteFile(path, []byte("not a dir"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	t.Setenv("BELLHOP_SCRIPTS_DIR", path)

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want a validation error for a file instead of dir")
	}
	if !strings.Contains(err.Error(), "is not a directory") {
		t.Errorf("Load() error = %v, want it to say the path is not a directory", err)
	}
}

func TestLoadRejectsNonHTTPSPublicURL(t *testing.T) {
	tests := []struct {
		name      string
		publicURL string
		wantErr   bool
	}{
		{name: "http ip", publicURL: "http://192.168.1.10:8080", wantErr: true},
		{name: "http domain", publicURL: "http://bellhop.example.com", wantErr: true},
		{name: "missing scheme", publicURL: "bellhop.example.com", wantErr: true},
		{name: "https without host", publicURL: "https://", wantErr: true},
		{name: "ftp", publicURL: "ftp://host", wantErr: true},
		{name: "https with base path", publicURL: "https://bellhop.example.com/base", wantErr: true},
		{name: "https with query", publicURL: "https://bellhop.example.com/?x=1", wantErr: true},
		{name: "https with fragment", publicURL: "https://bellhop.example.com/#t=1", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEnv(t)
			t.Setenv("BELLHOP_PUBLIC_URL", tt.publicURL)

			cfg, err := config.Load()
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("Load() error = %v, want nil", err)
				}
				if cfg.PublicURL != tt.publicURL {
					t.Errorf("PublicURL = %q, want %q", cfg.PublicURL, tt.publicURL)
				}
				return
			}

			if err == nil {
				t.Fatal("Load() error = nil, want validation error")
			}
			if !errors.Is(err, errs.ErrInvalid) {
				t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
			}
		})
	}
}

func TestLoadAllowsLoopbackHTTP(t *testing.T) {
	tests := []struct {
		name      string
		publicURL string
		wantLocal bool
	}{
		{name: "ipv4 with port", publicURL: "http://127.0.0.1:8090", wantLocal: true},
		{name: "localhost with port", publicURL: "http://localhost:8090", wantLocal: true},
		{name: "ipv6 with port", publicURL: "http://[::1]:8090", wantLocal: true},
		{name: "https domain", publicURL: "https://bellhop.example.com", wantLocal: false},
		{name: "https loopback", publicURL: "https://localhost:8090", wantLocal: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEnv(t)
			t.Setenv("BELLHOP_PUBLIC_URL", tt.publicURL)

			cfg, err := config.Load()
			if err != nil {
				t.Fatalf("Load() error = %v, want nil", err)
			}
			if cfg.LocalMode != tt.wantLocal {
				t.Errorf("LocalMode = %v, want %v for %q", cfg.LocalMode, tt.wantLocal, tt.publicURL)
			}
		})
	}
}

func TestLoadRejectsNonLoopbackHTTP(t *testing.T) {
	tests := []string{
		"http://192.168.1.10:8080",
		"http://example.com",
		"http://localhost.example.com:8090",
	}

	for _, publicURL := range tests {
		t.Run(publicURL, func(t *testing.T) {
			isolateEnv(t)
			t.Setenv("BELLHOP_PUBLIC_URL", publicURL)

			if _, err := config.Load(); err == nil {
				t.Fatalf("Load(%q) error = nil, want validation error", publicURL)
			} else if !errors.Is(err, errs.ErrInvalid) {
				t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
			}
		})
	}
}

func TestLoadRejectsMalformedPublicURL(t *testing.T) {
	isolateEnv(t)
	t.Setenv("BELLHOP_PUBLIC_URL", "https://exa mple.com")

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want validation error")
	}
	if !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
	}
	var parseErr *url.Error
	if !errors.As(err, &parseErr) {
		t.Fatalf("Load() error = %v, want a *url.Error cause", err)
	}
	if parseErr.Err == nil {
		t.Fatal("url.Error.Err = nil, want a non-nil parse cause")
	}
}

func TestLoadRejectsPublicURLCredentials(t *testing.T) {
	isolateEnv(t)
	t.Setenv("BELLHOP_PUBLIC_URL", "https://user:pass@bellhop.example.com")

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want validation error")
	}
	if !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
	}
	if !strings.Contains(err.Error(), "credentials") {
		t.Errorf("Load() error = %q, want it to mention credentials", err)
	}
}

func TestLoadRequiresPublicURL(t *testing.T) {
	isolateEnv(t)

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want validation error")
	}
	if !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
	}
	if !strings.Contains(err.Error(), "BELLHOP_PUBLIC_URL is required") {
		t.Errorf("Load() error = %q, want it to mention BELLHOP_PUBLIC_URL", err)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		value    string
		wantText string
	}{
		{name: "pair ttl", key: "BELLHOP_PAIR_TTL", value: "ten minutes"},
		{name: "session ttl", key: "BELLHOP_SESSION_TTL", value: "forever"},
		{name: "step-up ttl", key: "BELLHOP_STEPUP_TTL", value: "5 minutes"},
		{name: "run log max", key: "BELLHOP_RUN_LOG_MAX", value: "10MB", wantText: "number of bytes"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEnv(t)
			setPublicURL(t)
			t.Setenv(tt.key, tt.value)

			_, err := config.Load()
			if err == nil {
				t.Fatalf("Load() error = nil, want parsing error for %s", tt.key)
			}
			if !errors.Is(err, errs.ErrInvalid) {
				t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
			}
			if !strings.Contains(err.Error(), tt.key) {
				t.Errorf("Load() error = %q, want it to mention %s", err, tt.key)
			}
			if tt.wantText != "" && !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("Load() error = %q, want it to mention %q", err, tt.wantText)
			}
		})
	}
}

func TestLoadRejectsNonPositiveValues(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		value    string
		wantText string
	}{
		{name: "pair ttl zero", key: "BELLHOP_PAIR_TTL", value: "0s", wantText: "got 0s"},
		{name: "step-up ttl negative", key: "BELLHOP_STEPUP_TTL", value: "-1m", wantText: "got -1m0s"},
		{name: "run log max zero", key: "BELLHOP_RUN_LOG_MAX", value: "0", wantText: "got 0 bytes"},
		{name: "run log max negative", key: "BELLHOP_RUN_LOG_MAX", value: "-5", wantText: "got -5 bytes"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEnv(t)
			setPublicURL(t)
			t.Setenv(tt.key, tt.value)

			_, err := config.Load()
			if err == nil {
				t.Fatalf("Load() error = nil, want validation error for %s", tt.key)
			}
			if !errors.Is(err, errs.ErrInvalid) {
				t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
			}
			if !strings.Contains(err.Error(), tt.key) {
				t.Errorf("Load() error = %q, want it to mention %s", err, tt.key)
			}
			if !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("Load() error = %q, want it to mention %q", err, tt.wantText)
			}
		})
	}
}

func TestLoadRejectsInvalidMetricsRetention(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		value    string
		wantText string
	}{
		{name: "10s zero", key: "BELLHOP_METRICS_RETENTION_10S", value: "0s", wantText: "must be positive"},
		{name: "1m negative", key: "BELLHOP_METRICS_RETENTION_1M", value: "-1h", wantText: "must be positive"},
		{name: "1m shorter than its range", key: "BELLHOP_METRICS_RETENTION_1M", value: "12h", wantText: "must be at least 24h0m0s"},
		{name: "10m shorter than its range", key: "BELLHOP_METRICS_RETENTION_10M", value: "168h", wantText: "must be at least 720h0m0s"},
		{name: "1h shorter than its range", key: "BELLHOP_METRICS_RETENTION_1H", value: "720h", wantText: "must be at least 8760h0m0s"},
		{name: "10s below its range", key: "BELLHOP_METRICS_RETENTION_10S", value: "30m", wantText: "must be at least 1h0m0s"},
		{name: "bad duration", key: "BELLHOP_METRICS_RETENTION_10S", value: "six hours"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEnv(t)
			setPublicURL(t)
			t.Setenv(tt.key, tt.value)

			_, err := config.Load()
			if err == nil {
				t.Fatalf("Load() error = nil, want validation error for %s", tt.key)
			}
			if !errors.Is(err, errs.ErrInvalid) {
				t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
			}
			if !strings.Contains(err.Error(), tt.key) {
				t.Errorf("Load() error = %q, want it to mention %s", err, tt.key)
			}
			if tt.wantText != "" && !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("Load() error = %q, want it to mention %q", err, tt.wantText)
			}
		})
	}
}

func TestLoadAcceptsCustomMetricsRetention(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_METRICS_RETENTION_10S", "12h")
	t.Setenv("BELLHOP_METRICS_RETENTION_1M", "24h")
	t.Setenv("BELLHOP_METRICS_RETENTION_1H", "8760h")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.MetricsRetention10s != 12*time.Hour {
		t.Errorf("MetricsRetention10s = %v, want 12h", cfg.MetricsRetention10s)
	}
	if cfg.MetricsRetention1h != 8760*time.Hour {
		t.Errorf("MetricsRetention1h = %v, want 8760h", cfg.MetricsRetention1h)
	}
}

func TestMetricsTiers(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := []metrics.TierRetention{
		{Res: metrics.Res10s, Retention: 6 * time.Hour},
		{Res: metrics.Res1m, Retention: 168 * time.Hour},
		{Res: metrics.Res10m, Retention: 1440 * time.Hour},
		{Res: metrics.Res1h, Retention: 17520 * time.Hour},
	}
	if got := cfg.MetricsTiers(); !slices.Equal(got, want) {
		t.Errorf("MetricsTiers() = %+v, want %+v", got, want)
	}
}

func TestLoadRejectsShortSessionTTL(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_SESSION_TTL", "30m")

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want validation error")
	}
	if !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
	}
	if !strings.Contains(err.Error(), "BELLHOP_SESSION_TTL") {
		t.Errorf("Load() error = %q, want it to mention BELLHOP_SESSION_TTL", err)
	}
}

func TestLoadRejectsNonAbsolutePaths(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		value    string
		wantText string
	}{
		{name: "data dir", key: "BELLHOP_DATA_DIR", value: "data", wantText: "data"},
		{name: "run home", key: "BELLHOP_RUN_HOME", value: "home", wantText: "home"},
		{
			name:     "scripts dir",
			key:      "BELLHOP_SCRIPTS_DIR",
			value:    "relative/dir",
			wantText: "relative/dir",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEnv(t)
			setPublicURL(t)
			t.Setenv(tt.key, tt.value)

			_, err := config.Load()
			if err == nil {
				t.Fatalf("Load() error = nil, want validation error for %s", tt.key)
			}
			if !errors.Is(err, errs.ErrInvalid) {
				t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
			}
			if !strings.Contains(err.Error(), tt.key) {
				t.Errorf("Load() error = %q, want it to mention %s", err, tt.key)
			}
			if !strings.Contains(err.Error(), tt.wantText) {
				t.Errorf("Load() error = %q, want it to mention %q", err, tt.wantText)
			}
		})
	}
}

func TestLoadCustomValues(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	scriptsDir := t.TempDir()
	t.Setenv("BELLHOP_LISTEN", "0.0.0.0:9000")
	t.Setenv("BELLHOP_DATA_DIR", "/srv/bellhop")
	t.Setenv("BELLHOP_SCRIPTS_DIR", scriptsDir)
	t.Setenv("BELLHOP_DOCKER_HOST", "tcp://127.0.0.1:2375")
	t.Setenv("BELLHOP_PAIR_TTL", "90s")
	t.Setenv("BELLHOP_SESSION_TTL", "48h")
	t.Setenv("BELLHOP_STEPUP_TTL", "2m")
	t.Setenv("BELLHOP_RUN_LOG_MAX", "2048")
	t.Setenv("BELLHOP_RUN_PATH", "/bin")
	t.Setenv("BELLHOP_RUN_HOME", "/srv/home")
	t.Setenv("BELLHOP_TRUST_PROXY", "false")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Listen != "0.0.0.0:9000" {
		t.Errorf("Listen = %q", cfg.Listen)
	}
	if cfg.DataDir != "/srv/bellhop" {
		t.Errorf("DataDir = %q", cfg.DataDir)
	}
	if cfg.ScriptsDir != scriptsDir {
		t.Errorf("ScriptsDir = %q, want %q", cfg.ScriptsDir, scriptsDir)
	}
	if cfg.DockerHost != "tcp://127.0.0.1:2375" {
		t.Errorf("DockerHost = %q", cfg.DockerHost)
	}
	if cfg.PairTTL != 90*time.Second {
		t.Errorf("PairTTL = %v, want 90s", cfg.PairTTL)
	}
	if cfg.SessionTTL != 48*time.Hour {
		t.Errorf("SessionTTL = %v, want 48h", cfg.SessionTTL)
	}
	if cfg.StepUpTTL != 2*time.Minute {
		t.Errorf("StepUpTTL = %v, want 2m", cfg.StepUpTTL)
	}
	if cfg.RunLogMax != 2048 {
		t.Errorf("RunLogMax = %d, want 2048", cfg.RunLogMax)
	}
	if cfg.RunPath != "/bin" {
		t.Errorf("RunPath = %q", cfg.RunPath)
	}
	if cfg.RunHome != "/srv/home" {
		t.Errorf("RunHome = %q", cfg.RunHome)
	}
	if cfg.TrustProxy {
		t.Error("TrustProxy = true, want false")
	}
}

func TestLoadTrustProxy(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    bool
		wantErr bool
	}{
		{name: "default", value: "", want: true},
		{name: "enabled", value: "true", want: true},
		{name: "disabled", value: "false", want: false},
		{name: "upper case", value: "TRUE", want: true},
		{name: "one", value: "1", want: true},
		{name: "short true", value: "t", want: true},
		{name: "zero", value: "0", want: false},
		{name: "invalid", value: "ture", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEnv(t)
			setPublicURL(t)
			if tt.value != "" {
				t.Setenv("BELLHOP_TRUST_PROXY", tt.value)
			}

			cfg, err := config.Load()
			if tt.wantErr {
				if err == nil {
					t.Fatal("Load() error = nil, want parsing error")
				}
				if !errors.Is(err, errs.ErrInvalid) {
					t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
				}
				if !strings.Contains(err.Error(), "BELLHOP_TRUST_PROXY") {
					t.Errorf("Load() error = %q, want it to mention BELLHOP_TRUST_PROXY", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.TrustProxy != tt.want {
				t.Errorf("TrustProxy = %v, want %v", cfg.TrustProxy, tt.want)
			}
		})
	}
}

// TestLoadMetricsInterval проверяет BELLHOP_METRICS_INTERVAL: значение из env
// становится базовым периодом опроса.
func TestLoadMetricsInterval(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_METRICS_INTERVAL", "30s")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.MetricsInterval != 30*time.Second {
		t.Errorf("MetricsInterval = %v, want 30s", cfg.MetricsInterval)
	}
}

// TestLoadRejectsInvalidMetricsInterval проверяет, что период вне набора UI
// отклоняется при старте: иначе настройка в базе не смогла бы его заменить.
func TestLoadRejectsInvalidMetricsInterval(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_METRICS_INTERVAL", "7s")

	_, err := config.Load()
	if err == nil {
		t.Fatal("Load() error = nil, want invalid interval error")
	}
	if !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("Load() error = %v, want errors.Is(_, ErrInvalid)", err)
	}
	if !strings.Contains(err.Error(), "BELLHOP_METRICS_INTERVAL") {
		t.Errorf("Load() error = %q, want it to mention BELLHOP_METRICS_INTERVAL", err)
	}
}
