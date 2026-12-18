package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
)

func TestEncryptedArchiveExportRequiresCurrentEnrollmentAndExactBytes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("encrypted export requires Linux")
	}
	root := t.TempDir()
	stage, source, vault := filepath.Join(root, "stage"), filepath.Join(root, "source"), filepath.Join(root, "vault")
	for _, dir := range []string{stage, source, vault} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	opts := InventoryOptions{StageArchive: StageArchiveOptions{
		ID: "fixture", StageDirectory: stage, VaultDirectory: vault, Recipient: key.Recipient().String(),
		SQLiteSourceDirectory: source, RetentionScopeID: "fixture-scope",
	}}
	off, _ := inventoryFixture(t, opts)
	const route = "/staged-archives/fixture/export"
	call := func(handler http.Handler, url, digest, origin string, authorized bool) *httpResult {
		t.Helper()
		response := inventoryRequest(t, handler, http.MethodPost, url, map[string]string{"ciphertextSHA256": digest}, origin, authorized)
		return &httpResult{code: response.Code, header: response.Header(), body: response.Body.String()}
	}
	const blob = "fixture bytes representing encrypted content"
	sum := sha256.Sum256([]byte(blob))
	digest := hex.EncodeToString(sum[:])
	if got := call(off, route, digest, inventoryOrigin, true); got.code != http.StatusNotFound {
		t.Fatalf("export was not disabled by default: %+v", got)
	}
	opts.StageArchive.AllowEncryptedExport = "1"
	h, endpoints := inventoryFixture(t, opts)
	db, scope := endpoints.archive.db, endpoints.archive.scope
	now := time.Now()
	for id, enrolled := range map[string]string{"fixture": scope, "foreign": strings.Repeat("a", 64), "interrupted": scope} {
		if err := db.ReserveScopedStageArchive(t.Context(), id, now, enrolled); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(vault, id+".age"), []byte(blob), 0600); err != nil {
			t.Fatal(err)
		}
		if id != "interrupted" {
			if err := db.FinishStageArchive(t.Context(), id, digest, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		path, digest, origin string
		authorized           bool
		want                 int
	}{
		{route, digest, inventoryOrigin, false, http.StatusUnauthorized},
		{route, digest, "https://another.example.test", true, http.StatusForbidden},
		{route, "bad", inventoryOrigin, true, http.StatusBadRequest},
		{route, strings.Repeat("b", 64), inventoryOrigin, true, http.StatusConflict},
		{"/staged-archives/foreign/export", digest, inventoryOrigin, true, http.StatusConflict},
		{"/staged-archives/interrupted/export", digest, inventoryOrigin, true, http.StatusConflict},
	} {
		got := call(h, c.path, c.digest, c.origin, c.authorized)
		if got.code != c.want || strings.Contains(got.body, blob) || got.header.Get("Content-Disposition") != "" {
			t.Fatalf("export should be rejected: %+v, got %+v", c, got)
		}
	}
	got := call(h, route, digest, inventoryOrigin, true)
	if got.code != http.StatusOK || got.body != blob || got.header.Get("Content-Disposition") != "attachment; filename=fixture.age" ||
		got.header.Get("Content-Type") != "application/octet-stream" || got.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("wrong attachment: %+v", got)
	}

	// Check deadline ordering on the handler itself, rather than relying on
	// ResponseRecorder (which does not implement SetWriteDeadline).
	var writeDeadlines []time.Time
	streamWriter := &exportDeadlineRecorder{ResponseRecorder: httptest.NewRecorder(), deadlines: &writeDeadlines}
	streamWriter.onWrite = func() {
		if len(writeDeadlines) != 2 {
			t.Fatalf("expected separate preflight and streaming deadlines, got %v", writeDeadlines)
		}
		select {
		case endpoints.archive.slot <- struct{}{}:
			<-endpoints.archive.slot
		default:
			t.Fatal("a verified download still blocks backup and vault operations")
		}
		if got := call(h, route, digest, inventoryOrigin, true); got.code != http.StatusConflict {
			t.Fatalf("parallel download was not bounded: %+v", got)
		}
	}
	start := time.Now()
	r := httptest.NewRequest(http.MethodPost, inventoryOrigin+"/api/v1"+route,
		strings.NewReader(`{"ciphertextSHA256":"`+digest+`"}`))
	r.Header.Set("Origin", inventoryOrigin)
	r.Header.Set("Content-Type", "application/json")
	r.SetBasicAuth("operator", inventoryToken)
	h.ServeHTTP(streamWriter, r)
	if streamWriter.Code != http.StatusOK || streamWriter.Body.String() != blob ||
		len(writeDeadlines) != 2 || !writeDeadlines[0].After(start.Add(15*time.Second)) ||
		!writeDeadlines[1].After(start.Add(time.Minute)) {
		t.Fatalf("unexpected export deadlines or response: %v, status %d", writeDeadlines, streamWriter.Code)
	}

	archive := filepath.Join(vault, "fixture.age")
	if err := os.WriteFile(archive, []byte("different encrypted bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := call(h, route, digest, inventoryOrigin, true); got.code != http.StatusConflict || strings.Contains(got.body, "different encrypted bytes") {
		t.Fatalf("changed archive exported: %+v", got)
	}
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	if got := call(h, route, digest, inventoryOrigin, true); got.code != http.StatusConflict || got.header.Get("Content-Disposition") != "" {
		t.Fatalf("missing archive reported available: %+v", got)
	}
	if err := os.Symlink("foreign.age", archive); err != nil {
		t.Fatal(err)
	}
	if got := call(h, route, digest, inventoryOrigin, true); got.code != http.StatusServiceUnavailable || strings.Contains(got.body, blob) {
		t.Fatalf("linked archive exported: %+v", got)
	}
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	quarantine := filepath.Join(vault, quarantineDir)
	if err := os.Mkdir(quarantine, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(quarantine, "fixture.age"), []byte(blob), 0600); err != nil {
		t.Fatal(err)
	}
	if got := call(h, route, digest, inventoryOrigin, true); got.code != http.StatusConflict || got.header.Get("Content-Disposition") != "" {
		t.Fatalf("quarantined archive exported: %+v", got)
	}
}

type httpResult struct {
	code   int
	header http.Header
	body   string
}

type exportDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines *[]time.Time
	onWrite   func()
}

func (r *exportDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	*r.deadlines = append(*r.deadlines, deadline)
	return nil
}

func (r *exportDeadlineRecorder) Write(p []byte) (int, error) {
	r.onWrite()
	return r.ResponseRecorder.Write(p)
}
