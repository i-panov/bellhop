package store_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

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
	deviceID, err := st.CreateDevice(ctx, "iPhone")
	if err != nil {
		t.Fatalf("CreateDevice() error = %v", err)
	}
	saved := store.Credential{
		DeviceID:       deviceID,
		CredentialID:   []byte("credential-1"),
		PublicKey:      []byte("public-key"),
		SignCount:      3,
		BackupEligible: true,
		BackupState:    true,
		Transports:     []string{"usb", "internal"},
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
	if !loaded.BackupEligible || !loaded.BackupState {
		t.Errorf("Backup flags = (%v, %v), want (true, true)",
			loaded.BackupEligible, loaded.BackupState)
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
	if has, err := st.HasCredentials(ctx, deviceID); err != nil || !has {
		t.Errorf("HasCredentials() = %v, %v; want true", has, err)
	}
	if has, err := st.HasCredentials(ctx, deviceID+100); err != nil || has {
		t.Errorf("HasCredentials(missing) = %v, %v; want false", has, err)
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
func TestMigrateAddsCredentialBackupFlags(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open old db: %v", err)
	}
	_, err = db.ExecContext(t.Context(), `CREATE TABLE webauthn_credentials (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		device_id INTEGER NOT NULL,
		credential_id BLOB NOT NULL UNIQUE,
		public_key BLOB NOT NULL,
		sign_count INTEGER NOT NULL DEFAULT 0,
		transports TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		_ = db.Close()
		t.Fatalf("create old table: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close old db: %v", err)
	}

	st := storetest.Open(t, path)
	ctx := t.Context()
	deviceID, err := st.CreateDevice(ctx, "Phone")
	if err != nil {
		t.Fatalf("CreateDevice() error = %v", err)
	}
	cred := store.Credential{
		DeviceID:       deviceID,
		CredentialID:   []byte("old-credential"),
		PublicKey:      []byte("public-key"),
		BackupEligible: true,
		BackupState:    true,
	}
	if err := st.SaveCredential(ctx, cred); err != nil {
		t.Fatalf("SaveCredential() error = %v", err)
	}

	loaded, err := st.CredentialByID(ctx, []byte("old-credential"))
	if err != nil {
		t.Fatalf("CredentialByID() error = %v", err)
	}
	if !loaded.BackupEligible || !loaded.BackupState {
		t.Errorf("Backup flags = (%v, %v), want (true, true)",
			loaded.BackupEligible, loaded.BackupState)
	}
}
