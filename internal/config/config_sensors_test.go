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
	isolateEnv(t)
	setPublicURL(t)

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.SensorsEnabled {
		t.Error("SensorsEnabled = false, want true by default")
	}
	if !cfg.SMARTEnabled {
		t.Error("SMARTEnabled = false, want true by default")
	}
	if len(cfg.PingTargets) != 0 {
		t.Errorf("PingTargets = %v, want empty (auto discovery)", cfg.PingTargets)
	}
}

func TestLoadPingTargets(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_PING_TARGETS", " 1.1.1.1 , 192.168.0.1,,example.com ")

	cfg, err := config.Load()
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
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_SENSORS_ENABLED", "false")
	t.Setenv("BELLHOP_SMART_ENABLED", "false")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.SensorsEnabled {
		t.Error("SensorsEnabled = true, want false from env")
	}
	if cfg.SMARTEnabled {
		t.Error("SMARTEnabled = true, want false from env")
	}
}

func TestLoadRejectsInvalidSensorSwitches(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_SENSORS_ENABLED", "maybe")

	if _, err := config.Load(); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("Load() error = %v, want errs.ErrInvalid", err)
	}
}

func TestLoadRejectsInvalidPingTargets(t *testing.T) {
	cases := []struct {
		name   string
		target string
	}{
		{name: "space", target: "bad target"},
		{name: "port", target: "1.1.1.1:8080"},
		{name: "empty label", target: "example..com"},
		{name: "leading hyphen", target: "-example.com"},
		{name: "too many", target: strings.Join(makeTargets(11), ",")},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			isolateEnv(t)
			setPublicURL(t)
			t.Setenv("BELLHOP_PING_TARGETS", testCase.target)

			if _, err := config.Load(); !errors.Is(err, errs.ErrInvalid) {
				t.Fatalf("Load() error = %v, want errs.ErrInvalid", err)
			}
		})
	}
}

func TestLoadAcceptsTenPingTargets(t *testing.T) {
	isolateEnv(t)
	setPublicURL(t)
	t.Setenv("BELLHOP_PING_TARGETS", strings.Join(makeTargets(10), ","))

	cfg, err := config.Load()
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
