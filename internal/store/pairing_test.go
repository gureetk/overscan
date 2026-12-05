// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestHashSecret(t *testing.T) {
	h := HashSecret("secret")
	if len(h) != 64 || h != HashSecret("secret") || h == HashSecret("other") {
		t.Errorf("HashSecret = %q", h)
	}
}

// Approval by MAC address pairs nothing (D165): a request to pair waits
// for its code to be approved, whether the device is paired or not.
func TestApprovalByMACPairsNothing(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)

	// A new box asks to be paired; it is added as pending.
	d, err := s.RequestPairing(ctx, macA, "MAG322", "111111", HashSecret("first"), t0)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != DevicePending || d.Paired() || d.PairingCode != "111111" || d.PairingHash != HashSecret("first") ||
		!d.PairingAt.Equal(t0) || !d.LastSeen.Equal(t0) || d.Model != "MAG322" {
		t.Errorf("after the request: %+v", d)
	}

	// A new request replaces it.
	t1 := t0.Add(time.Minute)
	if d, err = s.RequestPairing(ctx, macA, "", "222222", HashSecret("second"), t1); err != nil {
		t.Fatal(err)
	}
	if d.PairingCode != "222222" || d.PairingHash != HashSecret("second") || d.Model != "MAG322" {
		t.Errorf("after a second request: %+v", d)
	}

	// Approving the device by its MAC address approves it, and the
	// request goes on waiting.
	if d, err = s.ApproveDevice(ctx, macA, 1, ""); err != nil {
		t.Fatal(err)
	}
	if d.State != DeviceApproved || d.AccountID != 1 || d.Paired() || !d.PairedAt.IsZero() ||
		d.PairingCode != "222222" || d.PairingHash != HashSecret("second") || !d.PairingAt.Equal(t1) {
		t.Errorf("after approval by MAC address: %+v", d)
	}

	// Its code pairs it.
	t2 := t1.Add(time.Minute)
	if d, err = s.ApprovePairing(ctx, "222222", 1, "", t2); err != nil {
		t.Fatal(err)
	}
	if d.SecretHash != HashSecret("second") || !d.PairedAt.Equal(t2) || d.PairingCode != "" {
		t.Errorf("after approval of the code: %+v", d)
	}

	// A paired box keeps its secret when approved again by MAC address,
	// and a new request waits for approval by its code.
	if _, err = s.RequestPairing(ctx, macA, "", "333333", HashSecret("third"), t2); err != nil {
		t.Fatal(err)
	}
	if d, err = s.ApproveDevice(ctx, macA, 1, "Living room"); err != nil {
		t.Fatal(err)
	}
	if d.SecretHash != HashSecret("second") || !d.PairedAt.Equal(t2) || d.PairingCode != "333333" || d.Label != "Living room" {
		t.Errorf("approved again: %+v", d)
	}
}

func TestApprovePairing(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	t0 := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	if _, err := s.RequestPairing(ctx, macA, "", "111111", HashSecret("first"), t0); err != nil {
		t.Fatal(err)
	}
	d, err := s.ApprovePairing(ctx, "111111", 1, "Bedroom", t0)
	if err != nil {
		t.Fatal(err)
	}
	if d.MAC != macA || d.State != DeviceApproved || d.AccountID != 1 || d.Label != "Bedroom" ||
		d.SecretHash != HashSecret("first") || d.PairingCode != "" {
		t.Errorf("approved: %+v", d)
	}

	// Approving a later request by its code replaces the secret.
	t1 := t0.Add(time.Hour)
	if _, err := s.RequestPairing(ctx, macA, "", "222222", HashSecret("second"), t1); err != nil {
		t.Fatal(err)
	}
	if d, err = s.ApprovePairing(ctx, "222222", 1, "", t1); err != nil {
		t.Fatal(err)
	}
	if d.SecretHash != HashSecret("second") || !d.PairedAt.Equal(t1) || d.Label != "Bedroom" {
		t.Errorf("paired again: %+v", d)
	}

	if _, err := s.ApprovePairing(ctx, "222222", 1, "", t1); !errors.Is(err, ErrNotFound) {
		t.Errorf("a used code: %v", err)
	}
	if _, err := s.RequestPairing(ctx, macA, "", "444444", HashSecret("x"), t1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApprovePairing(ctx, "444444", 42, "", t1); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing account: %v", err)
	}
}

func TestPairingCodesAreUnique(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	if _, err := s.RequestPairing(ctx, macA, "", "111111", HashSecret("a"), time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestPairing(ctx, macB, "", "111111", HashSecret("b"), time.Unix(0, 0)); !errors.Is(err, ErrCodeTaken) {
		t.Errorf("a code in use: %v", err)
	}
	if _, err := s.Device(ctx, macB); !errors.Is(err, ErrNotFound) {
		t.Errorf("the refused request added its device: %v", err)
	}
}

// Unpairing forgets a box's secret, drops a request to pair that waits
// under its address, and leaves an approved device waiting for approval
// again, with its label and account. A blocked device stays blocked.
func TestUnpairDevice(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)

	if _, err := s.UnpairDevice(ctx, macB); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown device: %v", err)
	}
	if _, err := s.ApproveDevice(ctx, macB, 1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UnpairDevice(ctx, macB); !errors.Is(err, ErrNotFound) {
		t.Errorf("a device that is not paired: %v", err)
	}
	if _, err := s.UnpairDevice(ctx, "not a MAC"); !errors.Is(err, ErrInvalidMAC) {
		t.Errorf("a bad MAC address: %v", err)
	}

	if _, err := s.RequestPairing(ctx, macA, "MAG322", "111111", HashSecret("a"), t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApprovePairing(ctx, "111111", 1, "Living room", t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestPairing(ctx, macA, "", "222222", HashSecret("b"), t0); err != nil {
		t.Fatal(err)
	}
	d, err := s.UnpairDevice(ctx, macA)
	if err != nil {
		t.Fatal(err)
	}
	if d.Paired() || !d.PairedAt.IsZero() || d.State != DevicePending || d.AccountID != 1 || d.Label != "Living room" ||
		d.PairingCode != "" || d.PairingHash != "" || !d.PairingAt.IsZero() {
		t.Errorf("unpaired: %+v", d)
	}
	// A code that was dropped is free, and pairs nothing.
	if _, err := s.ApprovePairing(ctx, "222222", 1, "", t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("approving the dropped request's code: %v", err)
	}

	// A blocked box that is unpaired stays blocked.
	if _, err := s.RequestPairing(ctx, macA, "MAG322", "333333", HashSecret("c"), t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApprovePairing(ctx, "333333", 1, "", t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BlockDevice(ctx, macA); err != nil {
		t.Fatal(err)
	}
	if d, err = s.UnpairDevice(ctx, macA); err != nil || d.Paired() || d.State != DeviceBlocked || d.Label != "Living room" {
		t.Errorf("a blocked box, unpaired: %+v, %v", d, err)
	}
}

func TestBlockingDropsARequestToPair(t *testing.T) {
	s := openTest(t, newPath(t))
	ctx := context.Background()
	t0 := time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)
	if _, err := s.RequestPairing(ctx, macA, "", "111111", HashSecret("a"), t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApprovePairing(ctx, "111111", 1, "", t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestPairing(ctx, macA, "", "222222", HashSecret("b"), t0); err != nil {
		t.Fatal(err)
	}
	d, err := s.BlockDevice(ctx, macA)
	if err != nil {
		t.Fatal(err)
	}
	if d.State != DeviceBlocked || d.PairingCode != "" || d.PairingHash != "" || d.SecretHash != HashSecret("a") {
		t.Errorf("blocked: %+v", d)
	}
}
