package config_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"bellhop/internal/config"
	"bellhop/internal/errs"
)

func TestLoadSensorDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := config.Load(writeConfig(t, baseConfig(t, "")))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.SensorsEnabled || !cfg.SMARTEnabled {
		t.Error("sensors and smart must be enabled by default")
	}
	if len(cfg.PingTargets) != 0 {
		t.Errorf("PingTargets = %v, want empty", cfg.PingTargets)
	}
}

func TestLoadPingTargets(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "sensors:\n  ping_targets: [1.1.1.1, 192.168.0.1, example.com]\n")
	cfg, err := config.Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := []string{"1.1.1.1", "192.168.0.1", "example.com"}
	if len(cfg.PingTargets) != len(want) {
		t.Fatalf("PingTargets = %v, want %v", cfg.PingTargets, want)
	}
	for index, target := range cfg.PingTargets {
		if target != want[index] {
			t.Errorf("PingTargets[%d] = %q, want %q", index, target, want[index])
		}
	}
}

func TestLoadSensorSwitches(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "sensors:\n  enabled: false\n  smart_enabled: false\n")
	cfg, err := config.Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SensorsEnabled || cfg.SMARTEnabled {
		t.Error("sensors and smart must be false from config")
	}
}

func TestLoadRejectsInvalidPingTargets(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		target string
	}{
		{name: "space", target: "'bad target'"},
		{name: "port", target: "'1.1.1.1:8080'"},
		{name: "empty label", target: "'example..com'"},
		{name: "leading hyphen", target: "'-example.com'"},
		{name: "too many", target: strings.Join(makeTargets(11), ", ")},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			body := baseConfig(t, "sensors:\n  ping_targets: ["+testCase.target+"]\n")
			if _, err := config.Load(writeConfig(t, body)); !errors.Is(err, errs.ErrInvalid) {
				t.Fatalf("Load() error = %v, want errs.ErrInvalid", err)
			}
		})
	}
}

func TestLoadAcceptsTenPingTargets(t *testing.T) {
	t.Parallel()

	body := baseConfig(t, "sensors:\n  ping_targets: ["+strings.Join(makeTargets(10), ", ")+"]\n")
	cfg, err := config.Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.PingTargets) != 10 {
		t.Errorf("PingTargets = %v, want 10 entries", cfg.PingTargets)
	}
}

// makeTargets строит count валидных целей ping.
func makeTargets(count int) []string {
	targets := make([]string, count)
	for index := range count {
		targets[index] = fmt.Sprintf("192.0.2.%d", index+1)
	}

	return targets
}
