//go:build linux

package controller

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"
)

func cadenceArchiveOptions(t *testing.T) StageArchiveOptions {
	t.Helper()
	root := t.TempDir()
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := StageArchiveOptions{
		ID: "manual", StageDirectory: filepath.Join(root, "work"), VaultDirectory: filepath.Join(root, "vault"),
		SQLiteSourceDirectory: filepath.Join(root, "source"), Recipient: key.Recipient().String(),
	}
	for _, path := range []string{opts.StageDirectory, opts.VaultDirectory, filepath.Join(opts.SQLiteSourceDirectory, "config", "db")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return opts
}

func TestScheduleCadenceAPIEditsTheEnrolledSchedule(t *testing.T) {
	const path = "/backup-schedule/cadence"
	opts := cadenceArchiveOptions(t)

	fixed, err := NewBackupSchedule(BackupScheduleOptions{Time: "02:15", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	h, _ := inventoryFixture(t, InventoryOptions{StageArchive: opts, BackupSchedule: fixed})
	good := map[string]any{"revision": 0, "atLocal": "08:30", "timezone": "Asia/Kolkata", "weekdays": []string{"Monday", "Friday"}}
	if code := inventoryRequest(t, h, http.MethodPut, path, good, inventoryOrigin, true).Code; code != http.StatusConflict {
		t.Fatalf("schedule without edit enrollment returned %d", code)
	}

	editable, err := NewBackupSchedule(BackupScheduleOptions{Time: "02:15", Timezone: "UTC", AllowEdit: true, AllowPause: true})
	if err != nil {
		t.Fatal(err)
	}
	h, _ = inventoryFixture(t, InventoryOptions{StageArchive: opts, BackupSchedule: editable})
	if code := inventoryRequest(t, h, http.MethodPut, path, good, inventoryOrigin, false).Code; code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated edit returned %d", code)
	}
	if code := inventoryRequest(t, h, http.MethodPut, path, good, "https://other.example.test", true).Code; code != http.StatusForbidden {
		t.Fatalf("cross-origin edit returned %d", code)
	}
	for name, body := range map[string]any{
		"no revision":      map[string]any{"atLocal": "08:30", "timezone": "UTC"},
		"negative":         map[string]any{"revision": -1, "atLocal": "08:30", "timezone": "UTC"},
		"too many days":    map[string]any{"revision": 0, "atLocal": "08:30", "timezone": "UTC", "weekdays": []string{"Monday", "Monday", "Monday", "Monday", "Monday", "Monday", "Monday", "Monday"}},
		"short day":        map[string]any{"revision": 0, "atLocal": "08:30", "timezone": "UTC", "weekdays": []string{"Mon"}},
		"comma day":        map[string]any{"revision": 0, "atLocal": "08:30", "timezone": "UTC", "weekdays": []string{"Monday,Friday"}},
		"padded day":       map[string]any{"revision": 0, "atLocal": "08:30", "timezone": "UTC", "weekdays": []string{" Monday"}},
		"bad time":         map[string]any{"revision": 0, "atLocal": "8:30", "timezone": "UTC"},
		"bad zone":         map[string]any{"revision": 0, "atLocal": "08:30", "timezone": "Mars/Base"},
		"unknown weekday":  map[string]any{"revision": 0, "atLocal": "08:30", "timezone": "UTC", "weekdays": []string{"Funday"}},
		"unknown property": map[string]any{"revision": 0, "atLocal": "08:30", "timezone": "UTC", "extra": true},
	} {
		if code := inventoryRequest(t, h, http.MethodPut, path, body, inventoryOrigin, true).Code; code != http.StatusBadRequest {
			t.Fatalf("%s: returned %d", name, code)
		}
	}

	snapshot := assertDecoded[struct {
		CanEdit bool     `json:"canEdit"`
		AtLocal string   `json:"atLocal"`
		Zone    string   `json:"timezone"`
		Days    []string `json:"weekdays"`
	}](t, inventoryRequest(t, h, http.MethodPut, path, good, inventoryOrigin, true), http.StatusOK)
	if !snapshot.CanEdit || snapshot.AtLocal != "08:30" || snapshot.Zone != "Asia/Kolkata" ||
		len(snapshot.Days) != 2 || snapshot.Days[0] != "Monday" || snapshot.Days[1] != "Friday" {
		t.Fatalf("saved cadence not reflected: %+v", snapshot)
	}
	if code := inventoryRequest(t, h, http.MethodPut, path, good, inventoryOrigin, true).Code; code != http.StatusPreconditionFailed {
		t.Fatalf("stale revision returned %d", code)
	}

	// A restarted controller reads the saved cadence instead of the enrolled default.
	effective, control, err := editable.effective(t.Context())
	if err != nil || control.Cadence == nil || effective.location.String() != "Asia/Kolkata" || effective.at.Format("15:04") != "08:30" {
		t.Fatalf("effective schedule = %v %+v %v", effective.at, control.Cadence, err)
	}
}
