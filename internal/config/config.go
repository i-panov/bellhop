// Package config читает настройки Bellhop из YAML-файла.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"bellhop/internal/errs"
	"bellhop/internal/metrics"
)

// DefaultPath — конфиг по умолчанию для serve/pair.
const DefaultPath = "/etc/bellhop/config.yaml"

// Config — полный набор настроек сервиса.
type Config struct {
	Listen          string
	PublicURL       string
	DataDir         string
	ScriptsDir      string
	DockerHost      string
	PairTTL         time.Duration
	SessionTTL      time.Duration
	StepUpTTL       time.Duration
	RunLogMax       int64
	RunPath         string
	RunHome         string
	TrustProxy      bool
	LocalMode       bool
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
	// SMARTLabels — подписи накопителей по серийнику или пути устройства.
	SMARTLabels map[string]string
	// PingTargets — явные цели ping; пусто означает шлюз по умолчанию и
	// 1.1.1.1.
	PingTargets []string
	// KillableProcs — allowlist процессов, которым панель может послать
	// SIGTERM/SIGKILL. Пусто — управление процессами выключено.
	KillableProcs []string
}

const (
	maxHostnameLen             = 253
	maxHostnameLabelLen        = 63
	defaultListen              = "127.0.0.1:8080"
	defaultDataDir             = "/var/lib/bellhop"
	defaultDockerHost          = "unix:///var/run/docker.sock"
	defaultRunPath             = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	defaultRunHome             = "/root"
	defaultRunLogMax           = 10 << 20
	defaultPairTTL             = 10 * time.Minute
	defaultSessionTTL          = 720 * time.Hour
	defaultStepUpTTL           = 5 * time.Minute
	defaultMetricsInterval     = 5 * time.Second
	defaultMetricsRetention10s = 6 * time.Hour
	defaultMetricsRetention1m  = 168 * time.Hour
	defaultMetricsRetention10m = 1440 * time.Hour
	defaultMetricsRetention1h  = 17520 * time.Hour
)

// runFileConfig — секция run YAML-схемы: окружение запуска скриптов.
type runFileConfig struct {
	Path        *string `yaml:"path"`
	Home        *string `yaml:"home"`
	LogMaxBytes *int64  `yaml:"log_max_bytes"`
}

// authFileConfig — секция auth YAML-схемы: сроки жизни токенов.
type authFileConfig struct {
	PairTTL    *string `yaml:"pair_ttl"`
	SessionTTL *string `yaml:"session_ttl"`
	StepUpTTL  *string `yaml:"stepup_ttl"`
}

// metricsRetentionFileConfig — секция metrics.retention: сроки хранения
// истории метрик по разрешениям.
type metricsRetentionFileConfig struct {
	TenSeconds *string `yaml:"ten_seconds"`
	OneMinute  *string `yaml:"one_minute"`
	TenMinutes *string `yaml:"ten_minutes"`
	OneHour    *string `yaml:"one_hour"`
}

// metricsFileConfig — секция metrics YAML-схемы: интервал сбора и хранение.
type metricsFileConfig struct {
	Interval  *string                     `yaml:"interval"`
	Retention *metricsRetentionFileConfig `yaml:"retention"`
}

// smartFileConfig — секция sensors.smart: подписи накопителей.
type smartFileConfig struct {
	Labels map[string]string `yaml:"labels"`
}

// sensorsFileConfig — секция sensors YAML-схемы: сбор датчиков.
type sensorsFileConfig struct {
	Enabled      *bool            `yaml:"enabled"`
	SMARTEnabled *bool            `yaml:"smart_enabled"`
	PingTargets  []string         `yaml:"ping_targets"`
	Smart        *smartFileConfig `yaml:"smart"`
}

// processesFileConfig — секция processes YAML-схемы: управление процессами.
type processesFileConfig struct {
	Killable []string `yaml:"killable"`
}

// fileConfig — YAML-схема. Указатели позволяют отличить «не задано» от
// нулевого значения и подставить дефолт.
type fileConfig struct {
	Listen     *string `yaml:"listen"`
	PublicURL  *string `yaml:"public_url"`
	DataDir    *string `yaml:"data_dir"`
	ScriptsDir *string `yaml:"scripts_dir"`
	DockerHost *string `yaml:"docker_host"`
	TrustProxy *bool   `yaml:"trust_proxy"`

	Run       *runFileConfig       `yaml:"run"`
	Auth      *authFileConfig      `yaml:"auth"`
	Metrics   *metricsFileConfig   `yaml:"metrics"`
	Sensors   *sensorsFileConfig   `yaml:"sensors"`
	Processes *processesFileConfig `yaml:"processes"`
}

// Load читает YAML-конфиг и проверяет его. Пустой path означает DefaultPath.
// Неизвестные поля — ошибка: опечатка не должна молча игнорироваться.
func Load(path string) (Config, error) {
	if path == "" {
		path = DefaultPath
	}
	data, err := os.ReadFile(path) //nolint:gosec // путь задаёт оператор флагом --config или раскладка установки.
	if err != nil {
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var raw fileConfig
	if err := decoder.Decode(&raw); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("%w: parse config %q: %w", errs.ErrInvalid, path, err)
	}

	cfg := Config{
		Listen:              defaultListen,
		DataDir:             defaultDataDir,
		DockerHost:          defaultDockerHost,
		RunPath:             defaultRunPath,
		RunHome:             defaultRunHome,
		RunLogMax:           defaultRunLogMax,
		TrustProxy:          true,
		PairTTL:             defaultPairTTL,
		SessionTTL:          defaultSessionTTL,
		StepUpTTL:           defaultStepUpTTL,
		MetricsInterval:     defaultMetricsInterval,
		MetricsRetention10s: defaultMetricsRetention10s,
		MetricsRetention1m:  defaultMetricsRetention1m,
		MetricsRetention10m: defaultMetricsRetention10m,
		MetricsRetention1h:  defaultMetricsRetention1h,
		SensorsEnabled:      true,
		SMARTEnabled:        true,
	}

	overrideString(&cfg.Listen, raw.Listen)
	overrideString(&cfg.PublicURL, raw.PublicURL)
	overrideString(&cfg.DataDir, raw.DataDir)
	overrideString(&cfg.ScriptsDir, raw.ScriptsDir)
	overrideString(&cfg.DockerHost, raw.DockerHost)
	overrideBool(&cfg.TrustProxy, raw.TrustProxy)

	applyRun(&cfg, raw.Run)
	if err := applyAuth(&cfg, raw.Auth); err != nil {
		return Config{}, err
	}
	if err := applyMetrics(&cfg, raw.Metrics); err != nil {
		return Config{}, err
	}
	applySensors(&cfg, raw.Sensors)
	applyProcesses(&cfg, raw.Processes)

	if err := cfg.validate(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// applyRun переносит секцию run YAML-схемы в готовый конфиг.
func applyRun(cfg *Config, section *runFileConfig) {
	if section == nil {
		return
	}
	overrideString(&cfg.RunPath, section.Path)
	overrideString(&cfg.RunHome, section.Home)
	if section.LogMaxBytes != nil {
		cfg.RunLogMax = *section.LogMaxBytes
	}
}

// applyAuth переносит секцию auth YAML-схемы в готовый конфиг.
func applyAuth(cfg *Config, section *authFileConfig) error {
	if section == nil {
		return nil
	}
	if err := overrideDuration(&cfg.PairTTL, section.PairTTL, "auth.pair_ttl"); err != nil {
		return err
	}
	if err := overrideDuration(&cfg.SessionTTL, section.SessionTTL, "auth.session_ttl"); err != nil {
		return err
	}
	return overrideDuration(&cfg.StepUpTTL, section.StepUpTTL, "auth.stepup_ttl")
}

// applyMetrics переносит секцию metrics YAML-схемы в готовый конфиг.
func applyMetrics(cfg *Config, section *metricsFileConfig) error {
	if section == nil {
		return nil
	}
	if err := overrideDuration(&cfg.MetricsInterval, section.Interval, "metrics.interval"); err != nil {
		return err
	}

	return applyMetricsRetention(cfg, section.Retention)
}

// applyMetricsRetention переносит сроки хранения истории метрик в готовый конфиг.
func applyMetricsRetention(cfg *Config, retention *metricsRetentionFileConfig) error {
	if retention == nil {
		return nil
	}
	if err := overrideDuration(&cfg.MetricsRetention10s, retention.TenSeconds, "metrics.retention.ten_seconds"); err != nil {
		return err
	}
	if err := overrideDuration(&cfg.MetricsRetention1m, retention.OneMinute, "metrics.retention.one_minute"); err != nil {
		return err
	}
	if err := overrideDuration(&cfg.MetricsRetention10m, retention.TenMinutes, "metrics.retention.ten_minutes"); err != nil {
		return err
	}
	return overrideDuration(&cfg.MetricsRetention1h, retention.OneHour, "metrics.retention.one_hour")
}

// applySensors переносит секцию sensors YAML-схемы в готовый конфиг.
func applySensors(cfg *Config, section *sensorsFileConfig) {
	if section == nil {
		return
	}
	overrideBool(&cfg.SensorsEnabled, section.Enabled)
	overrideBool(&cfg.SMARTEnabled, section.SMARTEnabled)
	cfg.PingTargets = append([]string(nil), section.PingTargets...)
	if section.Smart != nil {
		cfg.SMARTLabels = make(map[string]string, len(section.Smart.Labels))
		maps.Copy(cfg.SMARTLabels, section.Smart.Labels)
	}
}

// applyProcesses переносит секцию processes YAML-схемы в готовый конфиг.
func applyProcesses(cfg *Config, section *processesFileConfig) {
	if section == nil {
		return
	}
	cfg.KillableProcs = append([]string(nil), section.Killable...)
}

func overrideString(target, value *string) {
	if value != nil {
		*target = *value
	}
}

func overrideBool(target, value *bool) {
	if value != nil {
		*target = *value
	}
}

func overrideDuration(target *time.Duration, value *string, key string) error {
	if value == nil || *value == "" {
		return nil
	}
	duration, err := time.ParseDuration(*value)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", errs.ErrInvalid, key, err)
	}
	*target = duration

	return nil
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
	if err := cfg.validatePublicURL(); err != nil {
		return err
	}
	if err := cfg.validateAuth(); err != nil {
		return err
	}
	if err := cfg.validateRun(); err != nil {
		return err
	}
	if err := cfg.validateMetrics(); err != nil {
		return err
	}
	if err := cfg.validatePingTargets(); err != nil {
		return err
	}
	if err := cfg.validateDirs(); err != nil {
		return err
	}
	if err := cfg.validateSMARTLabels(); err != nil {
		return err
	}

	return cfg.validateKillableProcs()
}

// validatePublicURL проверяет публичный адрес панели и включает локальный
// режим для loopback-хостов по http.
func (cfg *Config) validatePublicURL() error {
	if cfg.PublicURL == "" {
		return fmt.Errorf("%w: public_url is required", errs.ErrInvalid)
	}
	parsed, err := url.Parse(cfg.PublicURL)
	if err != nil {
		return fmt.Errorf("%w: public_url: %w", errs.ErrInvalid, err)
	}
	if parsed.Host == "" {
		return fmt.Errorf("%w: public_url %q has no host", errs.ErrInvalid, cfg.PublicURL)
	}
	if parsed.User != nil {
		return fmt.Errorf("%w: public_url must not contain credentials", errs.ErrInvalid)
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return fmt.Errorf("%w: public_url must not contain a path, got %q", errs.ErrInvalid, parsed.Path)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("%w: public_url must not contain a query or fragment", errs.ErrInvalid)
	}
	if parsed.Scheme != "https" {
		if parsed.Scheme != "http" || !isLoopbackHost(parsed.Hostname()) {
			return fmt.Errorf("%w: public_url must use https, got %q "+
				"(http is allowed only for loopback hosts: localhost, 127.0.0.0/8, ::1)",
				errs.ErrInvalid, parsed.Scheme)
		}
		cfg.LocalMode = true
	}

	return nil
}

// validateAuth проверяет сроки жизни токенов пейринга, сессии и step-up окна.
func (cfg *Config) validateAuth() error {
	if cfg.PairTTL <= 0 {
		return fmt.Errorf("%w: auth.pair_ttl must be positive, got %v", errs.ErrInvalid, cfg.PairTTL)
	}
	if cfg.SessionTTL < time.Hour {
		return fmt.Errorf("%w: auth.session_ttl must be at least 1h", errs.ErrInvalid)
	}
	if cfg.StepUpTTL <= 0 {
		return fmt.Errorf("%w: auth.stepup_ttl must be positive, got %v", errs.ErrInvalid, cfg.StepUpTTL)
	}

	return nil
}

// validateRun проверяет лимит размера лога запуска скриптов.
func (cfg *Config) validateRun() error {
	if cfg.RunLogMax <= 0 {
		return fmt.Errorf("%w: run.log_max_bytes must be a positive number of bytes, got %d", errs.ErrInvalid, cfg.RunLogMax)
	}

	return nil
}

// validateMetrics проверяет интервал сбора и сроки хранения истории метрик.
func (cfg *Config) validateMetrics() error {
	if !metrics.ValidIntervalDuration(cfg.MetricsInterval) {
		return fmt.Errorf("%w: metrics.interval must be one of 2s, 5s, 10s, 30s, 60s, got %v",
			errs.ErrInvalid, cfg.MetricsInterval)
	}

	return cfg.validateMetricRetention()
}

// validateDirs проверяет каталог скриптов, каталог данных и домашний каталог запусков.
func (cfg *Config) validateDirs() error {
	if cfg.ScriptsDir == "" {
		return fmt.Errorf("%w: scripts_dir is required", errs.ErrInvalid)
	}
	if err := requireAbs("scripts_dir", cfg.ScriptsDir); err != nil {
		return err
	}
	if err := requireDir("scripts_dir", cfg.ScriptsDir); err != nil {
		return err
	}
	if err := requireAbs("data_dir", cfg.DataDir); err != nil {
		return err
	}

	return requireAbs("run.home", cfg.RunHome)
}

// validateSMARTLabels проверяет подписи накопителей: ключи непустые и без
// NUL, значения непустые.
func (cfg *Config) validateSMARTLabels() error {
	for key, label := range cfg.SMARTLabels {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("%w: sensors.smart.labels has an empty device key", errs.ErrInvalid)
		}
		if strings.ContainsRune(key, 0) {
			return fmt.Errorf("%w: sensors.smart.labels key %q contains NUL", errs.ErrInvalid, key)
		}
		if strings.TrimSpace(label) == "" {
			return fmt.Errorf("%w: sensors.smart.labels[%q] is empty", errs.ErrInvalid, key)
		}
	}

	return nil
}

// validateKillableProcs проверяет allowlist процессов: записи непустые, без
// NUL и шаблонов.
func (cfg *Config) validateKillableProcs() error {
	for _, proc := range cfg.KillableProcs {
		if strings.TrimSpace(proc) == "" {
			return fmt.Errorf("%w: processes.killable contains an empty entry", errs.ErrInvalid)
		}
		if strings.ContainsRune(proc, 0) {
			return fmt.Errorf("%w: processes.killable entry %q contains NUL", errs.ErrInvalid, proc)
		}
		if strings.ContainsAny(proc, "*?") {
			return fmt.Errorf("%w: processes.killable entry %q must not contain wildcards", errs.ErrInvalid, proc)
		}
	}

	return nil
}

// metricRetention возвращает ключ конфига и настроенный срок хранения разрешения.
func (cfg *Config) metricRetention(res int64) (string, time.Duration) {
	switch res {
	case metrics.Res10s:
		return "metrics.retention.ten_seconds", cfg.MetricsRetention10s
	case metrics.Res1m:
		return "metrics.retention.one_minute", cfg.MetricsRetention1m
	case metrics.Res10m:
		return "metrics.retention.ten_minutes", cfg.MetricsRetention10m
	case metrics.Res1h:
		return "metrics.retention.one_hour", cfg.MetricsRetention1h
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
		return fmt.Errorf("%w: sensors.ping_targets has %d targets, at most %d are allowed",
			errs.ErrInvalid, len(cfg.PingTargets), metrics.MaxPingTargets)
	}
	for _, target := range cfg.PingTargets {
		if !validPingTarget(target) {
			return fmt.Errorf("%w: sensors.ping_targets entry %q is not an IPv4 address or hostname "+
				"(ICMPv6 is not supported)", errs.ErrInvalid, target)
		}
	}

	return nil
}

// validPingTarget допускает IP-адрес или DNS-имя из букв, цифр, дефисов и
// точек; порт и путь здесь запрещены.
func validPingTarget(target string) bool {
	if ip := net.ParseIP(target); ip != nil {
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
// Покрываются localhost, весь 127.0.0.0/8, ::1 и mapped ::ffff:127.0.0.1.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.IsLoopback()
	}

	return false
}

func requireAbs(key, value string) error {
	if !filepath.IsAbs(value) {
		return fmt.Errorf("%w: %s %q must be absolute", errs.ErrInvalid, key, value)
	}
	return nil
}

// requireDir проверяет, что путь существует и является каталогом.
func requireDir(key, value string) error {
	info, err := os.Stat(value)
	if err != nil {
		return fmt.Errorf("%w: %s %q: %w", errs.ErrInvalid, key, value, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s %q is not a directory", errs.ErrInvalid, key, value)
	}

	return nil
}
