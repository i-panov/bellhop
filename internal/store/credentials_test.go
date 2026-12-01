package store_test

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

// openStore открывает временную базу для тестов креденшелов и настроек.
func openStore(t *testing.T) *store.Store {
	t.Helper()

	return storetest.Open(t, filepath.Join(t.TempDir(), "store.db"))
}

func TestCredentialLifecycle(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx := t.Context()
	deviceID, err := st.CreateDevice(ctx, "iPhone", "10.0.0.2")
	if err != nil {
		t.Fatalf("CreateDevice() error = %v", err)
	}
	saved := store.Credential{
		DeviceID:     deviceID,
		CredentialID: []byte("credential-1"),
		PublicKey:    []byte("public-key"),
		SignCount:    3,
		Transports:   []string{"usb", "internal"},
	}
	if err := st.SaveCredential(ctx, saved); err != nil {
		t.Fatalf("SaveCredential() error = %v", err)
	}

	loaded, err := st.CredentialByID(ctx, []byte("credential-1"))
	if err != nil {
		t.Fatalf("CredentialByID() error = %v", err)
	}
	if loaded.DeviceID != deviceID || string(loaded.PublicKey) != "public-key" || loaded.SignCount != 3 {
		t.Fatalf("CredentialByID() = %+v, want the saved credential", loaded)
	}
	if len(loaded.Transports) != 2 || loaded.Transports[0] != "usb" {
		t.Errorf("Transports = %v, want usb and internal", loaded.Transports)
	}

	byDevice, err := st.CredentialsByDevice(ctx, deviceID)
	if err != nil {
		t.Fatalf("CredentialsByDevice() error = %v", err)
	}
	if len(byDevice) != 1 {
		t.Fatalf("CredentialsByDevice() = %+v, want one credential", byDevice)
	}

	if err := st.UpdateSignCount(ctx, []byte("credential-1"), 9); err != nil {
		t.Fatalf("UpdateSignCount() error = %v", err)
	}
	updated, err := st.CredentialByID(ctx, []byte("credential-1"))
	if err != nil {
		t.Fatalf("CredentialByID() error = %v", err)
	}
	if updated.SignCount != 9 {
		t.Errorf("SignCount = %d, want 9", updated.SignCount)
	}

	if err := st.SaveCredential(ctx, saved); !errors.Is(err, errs.ErrConflict) {
		t.Errorf("second SaveCredential() error = %v, want errs.ErrConflict", err)
	}
	if _, err := st.CredentialByID(ctx, []byte("missing")); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("CredentialByID(missing) error = %v, want errs.ErrNotFound", err)
	}
	if err := st.UpdateSignCount(ctx, []byte("missing"), 1); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("UpdateSignCount(missing) error = %v, want errs.ErrNotFound", err)
	}
}

func TestSettingsLifecycle(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx := t.Context()

	if _, found, err := st.Setting(ctx, "webauthn_challenge:1"); err != nil || found {
		t.Fatalf("Setting(missing) = found %v, error %v; want not found", found, err)
	}
	if err := st.SetSetting(ctx, "webauthn_challenge:1", `{"expires":"2030-01-01T00:00:00Z"}`); err != nil {
		t.Fatalf("SetSetting() error = %v", err)
	}
	if err := st.SetSetting(ctx, "webauthn_challenge:1", `{"expires":"2031-01-01T00:00:00Z"}`); err != nil {
		t.Fatalf("second SetSetting() error = %v", err)
	}
	value, found, err := st.Setting(ctx, "webauthn_challenge:1")
	if err != nil || !found {
		t.Fatalf("Setting() = %q, %v, %v; want the stored value", value, found, err)
	}
	if value != `{"expires":"2031-01-01T00:00:00Z"}` {
		t.Errorf("Setting() = %q, want the replaced value", value)
	}

	if err := st.DeleteSetting(ctx, "webauthn_challenge:1"); err != nil {
		t.Fatalf("DeleteSetting() error = %v", err)
	}
	if _, found, err := st.Setting(ctx, "webauthn_challenge:1"); err != nil || found {
		t.Fatalf("Setting(deleted) = found %v, error %v; want not found", found, err)
	}
	if err := st.DeleteSetting(ctx, "webauthn_challenge:1"); err != nil {
		t.Errorf("second DeleteSetting() error = %v, want nil", err)
	}
}

func TestDeleteExpiredSettings(t *testing.T) {
	t.Parallel()

	st := openStore(t)
	ctx := t.Context()
	now := time.Now()

	settings := map[string]string{
		"webauthn_challenge:1": `{"expires":"` + now.Add(-time.Minute).Format(time.RFC3339Nano) + `"}`,
		"webauthn_login:2":     `{"expires":"` + now.Add(time.Hour).Format(time.RFC3339Nano) + `"}`,
		"other":                "plain value",
	}
	for key, value := range settings {
		if err := st.SetSetting(ctx, key, value); err != nil {
			t.Fatalf("SetSetting(%q) error = %v", key, err)
		}
	}

	removed, err := st.DeleteExpiredSettings(ctx, now)
	if err != nil {
		t.Fatalf("DeleteExpiredSettings() error = %v", err)
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1", removed)
	}
	if _, found, err := st.Setting(ctx, "webauthn_challenge:1"); err != nil || found {
		t.Errorf("expired setting still present: found %v, error %v", found, err)
	}
	for _, key := range []string{"webauthn_login:2", "other"} {
		if _, found, err := st.Setting(ctx, key); err != nil || !found {
			t.Errorf("setting %q removed: found %v, error %v", key, found, err)
		}
	}
}
