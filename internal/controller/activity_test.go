package controller

import (
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type activityPage struct {
	Entries    []state.Entry `json:"entries"`
	NextBefore int64         `json:"nextBefore"`
}

func TestActivityPagingAndFilters(t *testing.T) {
	h, e := inventoryFixture(t, InventoryOptions{})
	store := e.db.(*state.Store)
	for i := range 5 {
		action := "backup_stale"
		if i%2 == 0 {
			action = "migration_started"
		}
		if err := store.RecordAudit(t.Context(), action, "", time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(query string) *activityPage {
		t.Helper()
		page := assertDecoded[activityPage](t, inventoryRequest(t, h, "GET", "/activity"+query, nil, "", true), http.StatusOK)
		return &page
	}
	all := get("")
	if len(all.Entries) < 5 || all.NextBefore != 0 {
		t.Fatalf("unpaged activity %+v", all)
	}
	first := get("?limit=2")
	if len(first.Entries) != 2 || first.NextBefore == 0 {
		t.Fatalf("first page %+v", first)
	}
	second := get("?limit=2&before=" + strconv.FormatInt(first.NextBefore, 10))
	if len(second.Entries) != 2 || second.Entries[0].ID >= first.NextBefore {
		t.Fatalf("second page %+v", second)
	}
	filtered := get("?action=migration_started")
	if len(filtered.Entries) != 3 {
		t.Fatalf("filtered page %+v", filtered)
	}
	if none := get("?action=unknown_action"); len(none.Entries) != 0 {
		t.Fatalf("unknown filter %+v", none)
	}
	for _, bad := range []string{"?limit=0", "?limit=201", "?limit=x", "?before=0", "?before=-4", "?before=x"} {
		if code := inventoryRequest(t, h, "GET", "/activity"+bad, nil, "", true).Code; code != http.StatusBadRequest {
			t.Errorf("%s returned %d", bad, code)
		}
	}
}

func TestWithSettingsRejectsBadOptions(t *testing.T) {
	web := fstest.MapFS{"index.html": {Data: []byte("x")}}
	db, err := state.Open(filepath.Join(t.TempDir(), "private", "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := WithSettings(web, Overview{}, inventoryToken, inventoryOrigin, nil); err == nil {
		t.Fatal("no store accepted")
	}
	if _, err := WithSettings(web, Overview{}, inventoryToken, "https://example.org/path", db); err == nil {
		t.Fatal("origin with a path accepted")
	}
	if _, err := WithSettings(web, Overview{}, inventoryToken, inventoryOrigin, db, InventoryOptions{}, InventoryOptions{}); err == nil {
		t.Fatal("two inventory options accepted")
	}
	if _, err := WithSettings(web, Overview{}, inventoryToken, inventoryOrigin, db, InventoryOptions{UpdateSnapshotPath: "relative.json"}); err == nil {
		t.Fatal("relative snapshot path accepted")
	}
	h, err := WithSettings(web, Overview{Project: "pangolin", BackupDirectory: "/data/backups"}, inventoryToken, inventoryOrigin, db, InventoryOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	overview := assertDecoded[Overview](t, inventoryRequest(t, h, "GET", "/overview", nil, "", true), http.StatusOK)
	if !overview.ReadOnly {
		t.Fatal("read-only mode not reported")
	}
	if code := inventoryRequest(t, h, "PUT", "/settings", map[string]string{"project": "other"}, inventoryOrigin, true).Code; code != http.StatusForbidden {
		t.Fatalf("write in read-only mode returned %d", code)
	}
}
