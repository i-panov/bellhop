package store_test

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"bellhop/internal/errs"
	"bellhop/internal/store"
	"bellhop/internal/store/storetest"
)

func TestRenameDevice(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "devices.db"))
	ctx := t.Context()
	id, err := st.CreateDevice(ctx, "iPhone", "10.0.0.2")
	if err != nil {
		t.Fatalf("CreateDevice() error = %v", err)
	}
	if err := st.RenameDevice(ctx, id, "  Кухня  "); err != nil {
		t.Fatalf("RenameDevice() error = %v", err)
	}
	device, err := st.DeviceByID(ctx, id)
	if err != nil {
		t.Fatalf("DeviceByID() error = %v", err)
	}
	if device.Name != "Кухня" {
		t.Errorf("Name = %q, want the trimmed Кухня", device.Name)
	}

	if err := st.RenameDevice(ctx, 404, "Зал"); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("RenameDevice(404) error = %v, want errs.ErrNotFound", err)
	}
	if err := st.RenameDevice(ctx, id, "   "); !errors.Is(err, errs.ErrInvalid) {
		t.Errorf("RenameDevice(blank) error = %v, want errs.ErrInvalid", err)
	}

	if err := st.RevokeDevice(ctx, id); err != nil {
		t.Fatalf("RevokeDevice() error = %v", err)
	}
	if err := st.RenameDevice(ctx, id, "Зал"); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("RenameDevice(revoked) error = %v, want errs.ErrNotFound", err)
	}
}

func TestRevokeOthersKeepsCurrentAndCascadesChildren(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "devices.db"))
	ctx := t.Context()
	now := time.Now()
	keep, err := st.CreateDevice(ctx, "Pixel", "10.0.0.1")
	if err != nil {
		t.Fatalf("CreateDevice(keep) error = %v", err)
	}
	phone, err := st.CreateDevice(ctx, "iPhone", "10.0.0.2")
	if err != nil {
		t.Fatalf("CreateDevice(phone) error = %v", err)
	}
	laptop, err := st.CreateDevice(ctx, "Laptop", "10.0.0.3")
	if err != nil {
		t.Fatalf("CreateDevice(laptop) error = %v", err)
	}

	expires := now.Add(time.Hour)
	for hash, id := range map[string]int64{
		"keep-session":   keep,
		"phone-session":  phone,
		"laptop-session": laptop,
	} {
		if err := st.CreateSession(ctx, hash, id, expires); err != nil {
			t.Fatalf("CreateSession(%s) error = %v", hash, err)
		}
	}
	for endpoint, id := range map[string]int64{
		"https://push.example/keep":   keep,
		"https://push.example/phone":  phone,
		"https://push.example/laptop": laptop,
	} {
		if err := st.SavePushSubscription(ctx, id, endpoint, "p256dh", "auth"); err != nil {
			t.Fatalf("SavePushSubscription(%s) error = %v", endpoint, err)
		}
	}
	if err := st.SaveCredential(ctx, store.Credential{
		DeviceID:     phone,
		CredentialID: []byte("phone-credential"),
		PublicKey:    []byte("public-key"),
	}); err != nil {
		t.Fatalf("SaveCredential() error = %v", err)
	}

	revoked, err := st.RevokeOthers(ctx, keep)
	if err != nil {
		t.Fatalf("RevokeOthers() error = %v", err)
	}
	if revoked != 2 {
		t.Errorf("RevokeOthers() = %d, want 2", revoked)
	}

	devices, err := st.ListDevices(ctx)
	if err != nil {
		t.Fatalf("ListDevices() error = %v", err)
	}
	if len(devices) != 1 || devices[0].ID != keep {
		t.Errorf("ListDevices() = %+v, want only the kept device %d", devices, keep)
	}
	for _, id := range []int64{phone, laptop} {
		device, err := st.DeviceByID(ctx, id)
		if err != nil {
			t.Fatalf("DeviceByID(%d) error = %v", id, err)
		}
		if !device.Revoked {
			t.Errorf("device %d Revoked = false, want true", id)
		}
	}
	if _, err := st.SessionByHash(ctx, "keep-session"); err != nil {
		t.Errorf("kept session error = %v, want it to survive", err)
	}
	for _, hash := range []string{"phone-session", "laptop-session"} {
		if _, err := st.SessionByHash(ctx, hash); !errors.Is(err, errs.ErrUnauthorized) {
			t.Errorf("SessionByHash(%s) error = %v, want errs.ErrUnauthorized", hash, err)
		}
	}
	subs, err := st.PushSubscriptions(ctx)
	if err != nil {
		t.Fatalf("PushSubscriptions() error = %v", err)
	}
	endpoints := make([]string, 0, len(subs))
	for _, sub := range subs {
		endpoints = append(endpoints, sub.Endpoint)
	}
	if !slices.Equal(endpoints, []string{"https://push.example/keep"}) {
		t.Errorf("push endpoints = %v, want only the kept device subscription", endpoints)
	}
	credentials, err := st.CredentialsByDevice(ctx, phone)
	if err != nil {
		t.Fatalf("CredentialsByDevice() error = %v", err)
	}
	if len(credentials) != 0 {
		t.Errorf("CredentialsByDevice() = %+v, want none after the revoke", credentials)
	}
}

func TestRevokeOthersIsIdempotent(t *testing.T) {
	t.Parallel()

	st := storetest.Open(t, filepath.Join(t.TempDir(), "devices.db"))
	ctx := t.Context()
	keep, err := st.CreateDevice(ctx, "Pixel", "10.0.0.1")
	if err != nil {
		t.Fatalf("CreateDevice(keep) error = %v", err)
	}
	if _, err := st.CreateDevice(ctx, "iPhone", "10.0.0.2"); err != nil {
		t.Fatalf("CreateDevice(phone) error = %v", err)
	}

	revoked, err := st.RevokeOthers(ctx, keep)
	if err != nil {
		t.Fatalf("RevokeOthers() error = %v", err)
	}
	if revoked != 1 {
		t.Fatalf("RevokeOthers() = %d, want 1", revoked)
	}
	again, err := st.RevokeOthers(ctx, keep)
	if err != nil {
		t.Fatalf("second RevokeOthers() error = %v", err)
	}
	if again != 0 {
		t.Errorf("second RevokeOthers() = %d, want 0", again)
	}
}
