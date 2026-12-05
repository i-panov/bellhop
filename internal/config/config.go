// Package config читает настройки Bellhop из переменных окружения.
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/metrics"
)

// Config — полный набор настроек сервиса.
type Config struct {
	Listen      string
	PublicURL   string
	DataDir     string
	ScriptRoots []string
	DockerHost  string
	PairTTL     time.Duration
	SessionTTL  time.Duration
	StepUpTTL   time.Duration
	RunLogMax   int64
	RunPath     string
	RunHome     string
	TrustProxy  bool
	// LocalMode включает локальный режим: публичный адрес задан по http на
	// loopback-хосте. Cookie сессии тогда идут без Secure, чтобы демонстрация
	// панели на этой же машине работала по plain HTTP. Валидация выставляет
	// флаг в Load; вручную его задавать не нужно.
	LocalMode bool
	// MetricsInterval — период опроса метрик: базовое значение по умолчанию,
	// пока из UI не выбрано другое (оно хранится в настройках базы).
	MetricsInterval time.Duration
	// Сроки хранения истории метрик по разрешениям.
	MetricsRetention10s time.Duration
	MetricsRetention1m  time.Duration
	MetricsRetention10m time.Duration
	MetricsRetention1h  time.Duration
	// SensorsEnabled включает сбор датчиков, сетевых скоростей и ping.
	SensorsEnabled bool
	// SMARTEnabled включает опрос smartctl (если он есть в PATH).
	SMARTEnabled bool
	// PingTargets — явные цели ping; пусто означает шлюз по умолчанию и
	// 1.1.1.1.
	PingTargets []string
}

const (
	// maxHostnameLen — предел длины DNS-имени.
	maxHostnameLen = 253
	// maxHostnameLabelLen — предел длины одного сегмента DNS-имени.
	maxHostnameLabelLen = 63
	defaultListen       = "127.0.0.1:8080"
	defaultDataDir      = "/var/lib/bellhop"
	defaultDockerHost   = "unix:///var/run/docker.sock"
	defaultRunPath      = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	defaultRunHome      = "/root"

	defaultMetricsInterval     = 5 * time.Second
	defaultMetricsRetention10s = 6 * time.Hour
	defaultMetricsRetention1m  = 168 * time.Hour
	defaultMetricsRetention10m = 1440 * time.Hour
	defaultMetricsRetention1h  = 17520 * time.Hour
)

// Load собирает конфиг из окружения и проверяет его.
func Load() (Config, error) {
	cfg := Config{
		Listen:     env("BELLHOP_LISTEN", defaultListen),
		PublicURL:  env("BELLHOP_PUBLIC_URL", ""),
		DataDir:    env("BELLHOP_DATA_DIR", defaultDataDir),
		DockerHost: env("BELLHOP_DOCKER_HOST", defaultDockerHost),
		RunPath:    env("BELLHOP_RUN_PATH", defaultRunPath),
		RunHome:    env("BELLHOP_RUN_HOME", defaultRunHome),
	}

	var err error
	if cfg.TrustProxy, err = envBool("BELLHOP_TRUST_PROXY", true); err != nil {
		return Config{}, err
	}
	if cfg.ScriptRoots, err = splitList(env("BELLHOP_SCRIPT_ROOTS", "")); err != nil {
		return Config{}, err
	}
	if cfg.PairTTL, err = envDuration("BELLHOP_PAIR_TTL", 10*time.Minute); err != nil {
		return Config{}, err
	}
	if cfg.SessionTTL, err = envDuration("BELLHOP_SESSION_TTL", 720*time.Hour); err != nil {
		return Config{}, err
	}
	if cfg.StepUpTTL, err = envDuration("BELLHOP_STEPUP_TTL", 5*time.Minute); err != nil {
		return Config{}, err
	}
	if cfg.RunLogMax, err = envInt64("BELLHOP_RUN_LOG_MAX", 10<<20); err != nil {
		return Config{}, err
	}
	if cfg.MetricsInterval, err = envDuration("BELLHOP_METRICS_INTERVAL", defaultMetricsInterval); err != nil {
		return Config{}, err
	}
	if cfg.MetricsRetention10s, err = envDuration("BELLHOP_METRICS_RETENTION_10S", defaultMetricsRetention10s); err != nil {
		return Config{}, err
	}
	if cfg.MetricsRetention1m, err = envDuration("BELLHOP_METRICS_RETENTION_1M", defaultMetricsRetention1m); err != nil {
		return Config{}, err
	}
	if cfg.MetricsRetention10m, err = envDuration("BELLHOP_METRICS_RETENTION_10M", defaultMetricsRetention10m); err != nil {
		return Config{}, err
	}
	if cfg.MetricsRetention1h, err = envDuration("BELLHOP_METRICS_RETENTION_1H", defaultMetricsRetention1h); err != nil {
		return Config{}, err
	}
	if cfg.SensorsEnabled, err = envBool("BELLHOP_SENSORS_ENABLED", true); err != nil {
		return Config{}, err
	}
	if cfg.SMARTEnabled, err = envBool("BELLHOP_SMART_ENABLED", true); err != nil {
		return Config{}, err
	}
	cfg.PingTargets = envList("BELLHOP_PING_TARGETS")

	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// MetricsTiers возвращает разрешения истории с настроенными сроками хранения.
func (cfg *Config) MetricsTiers() []metrics.TierRetention {
	tiers := metrics.Tiers()
	retentions := make([]metrics.TierRetention, 0, len(tiers))
	for _, tier := range tiers {
		if _, retention := cfg.metricRetention(tier.Res); retention > 0 {
			retentions = append(retentions, metrics.TierRetention{Res: tier.Res, Retention: retention})
		}
	}

	return retentions
}

func (cfg *Config) validate() error {
	if cfg.PublicURL == "" {
		return fmt.Errorf("%w: BELLHOP_PUBLIC_URL is required", errs.ErrInvalid)
	}
	parsed, err := url.Parse(cfg.PublicURL)
	if err != nil {
		return fmt.Errorf("%w: BELLHOP_PUBLIC_URL: %w", errs.ErrInvalid, err)
	}
	if parsed.Host == "" {
		return fmt.Errorf("%w: BELLHOP_PUBLIC_URL %q has no host", errs.ErrInvalid, cfg.PublicURL)
	}
	if parsed.User != nil {
		return fmt.Errorf("%w: BELLHOP_PUBLIC_URL must not contain credentials", errs.ErrInvalid)
	}
	// Path сломал бы origin WebAuthn (браузер сравнивает его без пути), а
	// query/fragment — ссылку пейринга.
	if parsed.Path != "" && parsed.Path != "/" {
		return fmt.Errorf("%w: BELLHOP_PUBLIC_URL must not contain a path, got %q", errs.ErrInvalid, parsed.Path)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("%w: BELLHOP_PUBLIC_URL must not contain a query or fragment", errs.ErrInvalid)
	}
	// http допустим только для loopback: это локальный режим демонстрации, где
	// браузер считает такой origin защищённым и без TLS.
	if parsed.Scheme != "https" {
		if parsed.Scheme != "http" || !isLoopbackHost(parsed.Hostname()) {
			return fmt.Errorf("%w: BELLHOP_PUBLIC_URL must use https, got %q "+
				"(http is allowed only for loopback hosts: localhost, 127.0.0.1, ::1)",
				errs.ErrInvalid, parsed.Scheme)
		}
		cfg.LocalMode = true
	}
	if cfg.PairTTL <= 0 {
		return fmt.Errorf("%w: BELLHOP_PAIR_TTL must be positive, got %v", errs.ErrInvalid, cfg.PairTTL)
	}
	if cfg.SessionTTL < time.Hour {
		return fmt.Errorf("%w: BELLHOP_SESSION_TTL must be at least 1h", errs.ErrInvalid)
	}
	if cfg.StepUpTTL <= 0 {
		return fmt.Errorf("%w: BELLHOP_STEPUP_TTL must be positive, got %v", errs.ErrInvalid, cfg.StepUpTTL)
	}
	if cfg.RunLogMax <= 0 {
		return fmt.Errorf("%w: BELLHOP_RUN_LOG_MAX must be a positive number of bytes, got %d bytes", errs.ErrInvalid, cfg.RunLogMax)
	}
	if !metrics.ValidIntervalDuration(cfg.MetricsInterval) {
		return fmt.Errorf("%w: BELLHOP_METRICS_INTERVAL must be one of 2s, 5s, 10s, 30s, 60s, got %v",
			errs.ErrInvalid, cfg.MetricsInterval)
	}
	if err := cfg.validateMetricRetention(); err != nil {
		return err
	}
	if err := cfg.validatePingTargets(); err != nil {
		return err
	}
	if len(cfg.ScriptRoots) == 0 {
		return fmt.Errorf("%w: BELLHOP_SCRIPT_ROOTS is required", errs.ErrInvalid)
	}
	if err := requireAbs("BELLHOP_DATA_DIR", cfg.DataDir); err != nil {
		return err
	}
	if err := requireAbs("BELLHOP_RUN_HOME", cfg.RunHome); err != nil {
		return err
	}
	for _, root := range cfg.ScriptRoots {
		if err := requireAbs("BELLHOP_SCRIPT_ROOTS", root); err != nil {
			return err
		}
	}
	return nil
}

// envList читает список через запятую: пустые элементы пропускаются, а
// отсутствие переменной даёт nil.
func envList(key string) []string {
	raw, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	values := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		values = append(values, part)
	}

	return values
}

func env(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok && value != "" {
		return value
	}
	return fallback
}

func splitList(raw string) ([]string, error) {
	parts := strings.Split(raw, ":")
	roots := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		cleaned := filepath.Clean(part)
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return nil, fmt.Errorf("%w: BELLHOP_SCRIPT_ROOTS entry %q must not escape the filesystem root", errs.ErrInvalid, part)
		}
		roots = append(roots, cleaned)
	}
	return roots, nil
}

// metricRetention возвращает env-ключ и настроенный срок хранения разрешения.
func (cfg *Config) metricRetention(res int64) (string, time.Duration) {
	switch res {
	case metrics.Res10s:
		return "BELLHOP_METRICS_RETENTION_10S", cfg.MetricsRetention10s
	case metrics.Res1m:
		return "BELLHOP_METRICS_RETENTION_1M", cfg.MetricsRetention1m
	case metrics.Res10m:
		return "BELLHOP_METRICS_RETENTION_10M", cfg.MetricsRetention10m
	case metrics.Res1h:
		return "BELLHOP_METRICS_RETENTION_1H", cfg.MetricsRetention1h
	default:
		return "", 0
	}
}

// validateMetricRetention сверяет сроки хранения с таблицей разрешений:
// каждый срок обязан покрывать самый длинный диапазон своего разрешения.
func (cfg *Config) validateMetricRetention() error {
	for _, tier := range metrics.Tiers() {
		key, retention := cfg.metricRetention(tier.Res)
		if key == "" {
			continue
		}
		if retention <= 0 {
			return fmt.Errorf("%w: %s must be positive, got %v", errs.ErrInvalid, key, retention)
		}
		if retention < tier.MinRetention {
			return fmt.Errorf("%w: %s must be at least %v (the longest range of res=%ds), got %v",
				errs.ErrInvalid, key, tier.MinRetention, tier.Res, retention)
		}
	}

	return nil
}

// validatePingTargets проверяет, что целей ping не больше предела и каждая
// задана именем хоста или IP-адресом.
func (cfg *Config) validatePingTargets() error {
	if len(cfg.PingTargets) > metrics.MaxPingTargets {
		return fmt.Errorf("%w: BELLHOP_PING_TARGETS has %d targets, at most %d are allowed",
			errs.ErrInvalid, len(cfg.PingTargets), metrics.MaxPingTargets)
	}
	for _, target := range cfg.PingTargets {
		if !validPingTarget(target) {
			return fmt.Errorf("%w: BELLHOP_PING_TARGETS entry %q is not an IPv4 address or hostname "+
				"(ICMPv6 is not supported)", errs.ErrInvalid, target)
		}
	}

	return nil
}

// validPingTarget допускает IP-адрес или DNS-имя из букв, цифр, дефисов и
// точек; порт и путь здесь запрещены.
func validPingTarget(target string) bool {
	if ip := net.ParseIP(target); ip != nil {
		// Опрос ICMP реализован только для IPv4: IPv6-литерал прошёл бы
		// валидацию, но цель вечно показывала бы «нет ответа».
		return ip.To4() != nil
	}
	if target == "" || len(target) > maxHostnameLen {
		return false
	}
	for label := range strings.SplitSeq(target, ".") {
		if !validHostnameLabel(label) {
			return false
		}
	}

	return true
}

// validHostnameLabel проверяет один сегмент DNS-имени.
func validHostnameLabel(label string) bool {
	if label == "" || len(label) > maxHostnameLabelLen {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, symbol := range label {
		isLetter := symbol >= 'a' && symbol <= 'z' || symbol >= 'A' && symbol <= 'Z'
		isDigit := symbol >= '0' && symbol <= '9'
		if !isLetter && !isDigit && symbol != '-' {
			return false
		}
	}

	return true
}

// isLoopbackHost сообщает, что хост публичного адреса указывает на эту же
// машину: только для них http разрешён (локальный режим демонстрации).
func isLoopbackHost(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

func requireAbs(key, value string) error {
	if !filepath.IsAbs(value) {
		return fmt.Errorf("%w: %s %q must be absolute", errs.ErrInvalid, key, value)
	}
	return nil
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	duration, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%w: %s: %w", errs.ErrInvalid, key, err)
	}
	return duration, nil
}

func envInt64(key string, fallback int64) (int64, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	number, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %s: %q must be an integer number of bytes: %w", errs.ErrInvalid, key, raw, err)
	}
	return number, nil
}

func envBool(key string, fallback bool) (bool, error) {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%w: %s: %w", errs.ErrInvalid, key, err)
	}
	return value, nil
}
