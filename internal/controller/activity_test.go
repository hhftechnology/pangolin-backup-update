package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func TestActivityFiltersAndPaginatesSQLiteHistory(t *testing.T) {
	t.Parallel()
	db := testHTTPState(t)
	for _, action := range []string{"host_added", "host_updated", "host_added", "host_deleted"} {
		if err := db.RecordAudit(t.Context(), action, "", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	endpoints := settingsEndpoints{db: db}
	read := func(query string) (int64, int64) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/activity?action=host_added&limit=1"+query, nil)
		res := httptest.NewRecorder()
		endpoints.activity(res, req)
		var page struct {
			Entries    []state.Entry `json:"entries"`
			NextBefore int64         `json:"nextBefore"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil || res.Code != http.StatusOK ||
			len(page.Entries) != 1 || page.Entries[0].Action != "host_added" {
			t.Fatalf("expected one host_added event, got %d %s", res.Code, res.Body)
		}
		return page.Entries[0].ID, page.NextBefore
	}

	newest, cursor := read("")
	if cursor == 0 || cursor != newest {
		t.Fatalf("expected cursor %d, got %d", newest, cursor)
	}
	older, end := read("&before=" + strconv.FormatInt(cursor, 10))
	if older >= newest || end != 0 {
		t.Fatalf("expected last page older than %d, got entry %d and cursor %d", newest, older, end)
	}
}
