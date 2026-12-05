package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bellhop/internal/config"
	"bellhop/internal/errs"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

const (
	// testSessionTTL — срок сессии в тестах.
	testSessionTTL = 24 * time.Hour
	// testStepUpTTL — окно step-up в тестах.
	testStepUpTTL = 5 * time.Minute
)

// newTestManager открывает временную базу и создаёт менеджер доступа.
func newTestManager(t *testing.T, pairTTL, sessionTTL time.Duration) (*Manager, *store.Store) {
	t.Helper()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "auth.db"))
	cfg := config.Config{PairTTL: pairTTL, SessionTTL: sessionTTL, StepUpTTL: testStepUpTTL}

	return NewManager(st, cfg, nil), st
}

// pairDevice создаёт токен пейринга и обменивает его на сессию.
func pairDevice(t *testing.T, mgr *Manager, name string) (string, *Session) {
	t.Helper()

	ctx := t.Context()
	token, err := mgr.NewPairToken(ctx)
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	sessionToken, session, err := mgr.Exchange(ctx, token, name)
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}

	return sessionToken, session
}

func TestNewPairTokenFormat(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	token, err := mgr.NewPairToken(t.Context())
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	if len(token) != 43 {
		t.Errorf("token length = %d, want 43 (32 bytes base64url)", len(token))
	}
	if strings.ContainsAny(token, "+/=") {
		t.Errorf("token %q is not raw base64url", token)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("decode token: %v", err)
	}
	if len(raw) != tokenBytes {
		t.Errorf("token bytes = %d, want %d", len(raw), tokenBytes)
	}
}

func TestPairTokenIsSingleUse(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	ctx := t.Context()
	token, err := mgr.NewPairToken(ctx)
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	if _, _, err := mgr.Exchange(ctx, token, "iPhone"); err != nil {
		t.Fatalf("first Exchange() error = %v", err)
	}
	if _, _, err := mgr.Exchange(ctx, token, "iPhone"); !errors.Is(err, errs.ErrUnauthorized) {
		t.Fatalf("second Exchange() error = %v, want errs.ErrUnauthorized", err)
	}
}

func TestExpiredPairTokenRejected(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, -time.Minute, testSessionTTL)
	ctx := t.Context()
	token, err := mgr.NewPairToken(ctx)
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	if _, _, err := mgr.Exchange(ctx, token, "iPhone"); !errors.Is(err, errs.ErrUnauthorized) {
		t.Fatalf("Exchange() error = %v, want errs.ErrUnauthorized", err)
	}
}

func TestExchangeRejectsEmptyToken(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	if _, _, err := mgr.Exchange(t.Context(), "", "iPhone"); !errors.Is(err, errs.ErrInvalid) {
		t.Fatalf("Exchange(\"\") error = %v, want errs.ErrInvalid", err)
	}
}

func TestExchangeSummarizesBrowserUA(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, ua, want string }{
		{
			name: "chrome linux",
			ua:   "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
			want: "Chrome · Linux",
		},
		{
			name: "safari ios",
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1",
			want: "Safari · iOS",
		},
		{
			name: "edge windows",
			ua:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36 Edg/120.0.0.0",
			want: "Edge · Windows",
		},
		{name: "curl", ua: "curl/8.5.0", want: "curl"},
		{name: "custom name", ua: "Pixel 8", want: "Pixel 8"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
			_, session := pairDevice(t, mgr, tt.ua)
			if session.DeviceName != tt.want {
				t.Errorf("DeviceName = %q, want %q", session.DeviceName, tt.want)
			}
		})
	}
}

func TestExchangeNamesDevice(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	_, session := pairDevice(t, mgr, "  iPhone 15 Pro  ")
	if session.DeviceName != "iPhone 15 Pro" {
		t.Errorf("DeviceName = %q, want the trimmed User-Agent", session.DeviceName)
	}
	if session.DeviceID <= 0 {
		t.Errorf("DeviceID = %d, want positive", session.DeviceID)
	}

	long, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	_, trimmed := pairDevice(t, long, strings.Repeat("я", 100))
	if got := len([]rune(trimmed.DeviceName)); got != maxDeviceNameRunes {
		t.Errorf("long DeviceName length = %d runes, want %d", got, maxDeviceNameRunes)
	}

	empty, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	_, named := pairDevice(t, empty, "")
	if named.DeviceName != defaultDeviceName {
		t.Errorf("DeviceName = %q, want %q", named.DeviceName, defaultDeviceName)
	}
}

func TestAuthenticateReturnsSession(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	sessionToken, created := pairDevice(t, mgr, "iPhone")
	session, err := mgr.Authenticate(t.Context(), sessionToken)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if session.DeviceID != created.DeviceID || session.DeviceName != "iPhone" {
		t.Errorf("session = %+v, want device %d iPhone", session, created.DeviceID)
	}
	if !session.StepUpUntil.IsZero() {
		t.Errorf("StepUpUntil = %v, want zero", session.StepUpUntil)
	}
}

func TestAuthenticateRejectsUnknownAndEmptyToken(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	if _, err := mgr.Authenticate(t.Context(), "unknown-token"); !errors.Is(err, errs.ErrUnauthorized) {
		t.Errorf("Authenticate(unknown) error = %v, want errs.ErrUnauthorized", err)
	}
	if _, err := mgr.Authenticate(t.Context(), ""); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("Authenticate(\"\") error = %v, want errs.ErrInvalid", err)
	}
}

func TestAuthenticateRejectsExpiredSession(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, -time.Minute)
	sessionToken, _ := pairDevice(t, mgr, "iPhone")
	if _, err := mgr.Authenticate(t.Context(), sessionToken); !errors.Is(err, errs.ErrUnauthorized) {
		t.Fatalf("Authenticate() error = %v, want errs.ErrUnauthorized", err)
	}
}

func TestAuthenticateRejectsRevokedDevice(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	sessionToken, session := pairDevice(t, mgr, "iPhone")
	if err := mgr.RevokeDevice(t.Context(), session.DeviceID); err != nil {
		t.Fatalf("RevokeDevice() error = %v", err)
	}
	if _, err := mgr.Authenticate(t.Context(), sessionToken); !errors.Is(err, errs.ErrUnauthorized) {
		t.Fatalf("Authenticate() error = %v, want errs.ErrUnauthorized", err)
	}
	devices, err := mgr.ListDevices(t.Context())
	if err != nil {
		t.Fatalf("ListDevices() error = %v", err)
	}
	if len(devices) != 0 {
		t.Errorf("ListDevices() = %+v, want revoked device hidden", devices)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	sessionToken, _ := pairDevice(t, mgr, "iPhone")
	if err := mgr.Logout(t.Context(), sessionToken); err != nil {
		t.Fatalf("Logout() error = %v", err)
	}
	if _, err := mgr.Authenticate(t.Context(), sessionToken); !errors.Is(err, errs.ErrUnauthorized) {
		t.Fatalf("Authenticate() after Logout error = %v, want errs.ErrUnauthorized", err)
	}
}

func TestStepUpVisibleInSession(t *testing.T) {
	t.Parallel()

	mgr, st := newTestManager(t, 10*time.Minute, testSessionTTL)
	ctx := t.Context()
	sessionToken, _ := pairDevice(t, mgr, "iPhone")
	until := time.Now().Add(testStepUpTTL)
	if err := st.SetStepUp(ctx, hashToken(sessionToken), until); err != nil {
		t.Fatalf("SetStepUp() error = %v", err)
	}
	session, err := mgr.Authenticate(ctx, sessionToken)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if !session.StepUpUntil.Equal(until) {
		t.Errorf("StepUpUntil = %v, want %v", session.StepUpUntil, until)
	}
	if err := st.SetStepUp(ctx, hashToken("unknown"), until); !errors.Is(err, errs.ErrUnauthorized) {
		t.Errorf("SetStepUp(unknown) error = %v, want errs.ErrUnauthorized", err)
	}
}

func TestListDevicesReturnsPairedDevices(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	pairDevice(t, mgr, "iPhone")
	pairDevice(t, mgr, "Pixel")
	devices, err := mgr.ListDevices(t.Context())
	if err != nil {
		t.Fatalf("ListDevices() error = %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("ListDevices() = %+v, want 2 devices", devices)
	}
	names := make(map[string]bool, len(devices))
	for _, device := range devices {
		names[device.Name] = true
		if device.LastSeen.IsZero() {
			t.Errorf("device %+v has zero LastSeen", device)
		}
	}
	if !names["iPhone"] || !names["Pixel"] {
		t.Errorf("names = %v, want iPhone and Pixel", names)
	}
}

func TestRevokeUnknownDevice(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	if err := mgr.RevokeDevice(t.Context(), 404); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("RevokeDevice(404) error = %v, want errs.ErrNotFound", err)
	}
	if err := mgr.RevokeDevice(t.Context(), 0); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("RevokeDevice(0) error = %v, want errs.ErrInvalid", err)
	}
}

func TestAuthFailuresDoNotLeakRawTokens(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	ctx := context.Background()
	token, err := mgr.NewPairToken(ctx)
	if err != nil {
		t.Fatalf("NewPairToken() error = %v", err)
	}
	if _, _, err := mgr.Exchange(ctx, token, "iPhone"); err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	_, _, err = mgr.Exchange(ctx, token, "iPhone")
	if err == nil {
		t.Fatal("reused Exchange() error = nil, want rejection")
	}
	if strings.Contains(err.Error(), token) {
		t.Errorf("error %q leaks the raw pair token", err)
	}
}
