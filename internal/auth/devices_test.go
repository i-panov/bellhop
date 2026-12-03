package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"bellhop/internal/errs"
)

func TestRenameDevicePersists(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	token, session := pairDevice(t, mgr, "iPhone")
	otherToken, other := pairDevice(t, mgr, "Pixel")

	if err := mgr.RenameDevice(t.Context(), other.DeviceID, "  Кухня  "); err != nil {
		t.Fatalf("RenameDevice() error = %v", err)
	}
	devices, err := mgr.ListDevices(t.Context())
	if err != nil {
		t.Fatalf("ListDevices() error = %v", err)
	}
	if len(devices) != 2 {
		t.Fatalf("ListDevices() = %+v, want two devices", devices)
	}
	for _, device := range devices {
		switch device.ID {
		case other.DeviceID:
			if device.Name != "Кухня" {
				t.Errorf("renamed device Name = %q, want Кухня", device.Name)
			}
		case session.DeviceID:
			if device.Name != "iPhone" {
				t.Errorf("untouched device Name = %q, want iPhone", device.Name)
			}
		}
	}
	// Сессия читает имя из базы при каждой аутентификации, поэтому после
	// переименования оно обновляется и в GET /api/session.
	renamed, err := mgr.Authenticate(t.Context(), otherToken)
	if err != nil {
		t.Fatalf("Authenticate(other) error = %v", err)
	}
	if renamed.DeviceName != "Кухня" {
		t.Errorf("Authenticate(other).DeviceName = %q, want Кухня", renamed.DeviceName)
	}
	if current, err := mgr.Authenticate(t.Context(), token); err != nil || current.DeviceName != "iPhone" {
		t.Errorf("Authenticate(current) = %+v, %v, want the untouched iPhone", current, err)
	}
}

func TestRenameDeviceValidatesName(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	_, session := pairDevice(t, mgr, "iPhone")
	tests := []struct {
		name  string
		value string
	}{
		{name: "empty", value: ""},
		{name: "blank", value: "   "},
		{name: "too long", value: strings.Repeat("я", maxDeviceNameRunes+1)},
		{name: "nul", value: "\x00"},
		{name: "bell", value: "Ку\u0007ня"},
		{name: "inner newline", value: "Кухня\nЗал"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := mgr.RenameDevice(t.Context(), session.DeviceID, tt.value); !errors.Is(err, errs.ErrInvalid) {
				t.Errorf("RenameDevice(%q) error = %v, want errs.ErrInvalid", tt.value, err)
			}
		})
	}
	if err := mgr.RenameDevice(t.Context(), session.DeviceID, strings.Repeat("я", maxDeviceNameRunes)); err != nil {
		t.Errorf("RenameDevice(64 runes) error = %v, want success", err)
	}
}

func TestRenameDeviceUnknownAndRevoked(t *testing.T) {
	t.Parallel()

	mgr, _ := newTestManager(t, 10*time.Minute, testSessionTTL)
	_, session := pairDevice(t, mgr, "iPhone")
	if err := mgr.RenameDevice(t.Context(), 404, "Кухня"); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("RenameDevice(404) error = %v, want errs.ErrNotFound", err)
	}
	if err := mgr.RenameDevice(t.Context(), 0, "Кухня"); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("RenameDevice(0) error = %v, want errs.ErrInvalid", err)
	}
	if err := mgr.RevokeDevice(t.Context(), session.DeviceID); err != nil {
		t.Fatalf("RevokeDevice() error = %v", err)
	}
	if err := mgr.RenameDevice(t.Context(), session.DeviceID, "Кухня"); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("RenameDevice(revoked) error = %v, want errs.ErrNotFound", err)
	}
}

func TestRevokeOthersKeepsCurrentSession(t *testing.T) {
	t.Parallel()

	mgr, st := newTestManager(t, 10*time.Minute, testSessionTTL)
	ctx := t.Context()
	currentToken, current := pairDevice(t, mgr, "Pixel")
	phoneToken, phone := pairDevice(t, mgr, "iPhone")
	pairDevice(t, mgr, "Laptop")
	if err := st.SavePushSubscription(ctx, phone.DeviceID, "https://push.example/phone", "p256dh", "auth"); err != nil {
		t.Fatalf("SavePushSubscription() error = %v", err)
	}

	revoked, err := mgr.RevokeOthers(ctx, current.DeviceID)
	if err != nil {
		t.Fatalf("RevokeOthers() error = %v", err)
	}
	if revoked != 2 {
		t.Errorf("RevokeOthers() = %d, want 2", revoked)
	}
	devices, err := mgr.ListDevices(ctx)
	if err != nil {
		t.Fatalf("ListDevices() error = %v", err)
	}
	if len(devices) != 1 || devices[0].ID != current.DeviceID {
		t.Errorf("ListDevices() = %+v, want only the current device", devices)
	}
	if _, err := mgr.Authenticate(ctx, currentToken); err != nil {
		t.Errorf("Authenticate(current) error = %v, want the kept session", err)
	}
	if _, err := mgr.Authenticate(ctx, phoneToken); !errors.Is(err, errs.ErrUnauthorized) {
		t.Errorf("Authenticate(phone) error = %v, want errs.ErrUnauthorized", err)
	}
	subs, err := st.PushSubscriptions(ctx)
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	if len(subs) != 0 {
		t.Errorf("PushSubscriptions() = %+v, want the revoked device subscriptions removed", subs)
	}

	again, err := mgr.RevokeOthers(ctx, current.DeviceID)
	if err != nil {
		t.Fatalf("second RevokeOthers() error = %v", err)
	}
	if again != 0 {
		t.Errorf("second RevokeOthers() = %d, want 0", again)
	}
	if _, err := mgr.RevokeOthers(ctx, 0); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("RevokeOthers(0) error = %v, want errs.ErrInvalid", err)
	}
}
