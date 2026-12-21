package rescueboot

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

func TestStageAndVerifyCrowdSec(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, filepath.FromSlash(backup.CrowdSecRescueDB))
	if err := os.MkdirAll(filepath.Dir(db), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, []byte("crowdsec database"), 0600); err != nil {
		t.Fatal(err)
	}
	var staged string
	writeFails := false
	compose := func(_ context.Context, _ time.Duration, in io.Reader, args ...string) ([]byte, error) {
		data, _ := io.ReadAll(in)
		staged = string(data)
		if writeFails {
			return nil, errors.New("refused")
		}
		return nil, nil
	}
	if err := stageCrowdSec(context.Background(), root, compose); err != nil || staged != "crowdsec database" {
		t.Fatalf("stage: %v %q", err, staged)
	}
	writeFails = true
	if err := stageCrowdSec(context.Background(), root, compose); err == nil {
		t.Fatal("refused write reported success")
	}
	if err := stageCrowdSec(context.Background(), t.TempDir(), compose); err == nil {
		t.Fatal("missing database staged")
	}

	fixture := CrowdSecFixture{BouncerKey: strings.Repeat("k", 32), DeniedIP: "203.0.113.4", UnlistedIP: "203.0.113.5"}
	decisions := `{"new":[{"scope":"Ip","value":"203.0.113.4","type":"ban"}]}`
	reply := func(stream string, invalid string, streamErr error) func(context.Context, time.Duration, io.Reader, ...string) ([]byte, error) {
		return func(_ context.Context, _ time.Duration, in io.Reader, args ...string) ([]byte, error) {
			header, _ := io.ReadAll(in)
			if strings.Contains(string(header), invalidBouncerKey) {
				return []byte(invalid), nil
			}
			return []byte(stream), streamErr
		}
	}
	if err := verifyCrowdSec(context.Background(), fixture, reply(decisions, "403", nil)); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := verifyCrowdSec(context.Background(), fixture, reply(decisions, "200", nil)); err == nil {
		t.Fatal("API that accepts any key passed")
	}
	if err := verifyCrowdSec(context.Background(), fixture, reply(`{"new":[]}`, "403", nil)); err == nil {
		t.Fatal("empty decision list passed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	if err := verifyCrowdSec(ctx, fixture, reply("", "", errors.New("not ready"))); err == nil || !strings.Contains(err.Error(), "before the deadline") {
		t.Fatalf("unready API: %v", err)
	}
}

func TestCrowdSecDecisionChecks(t *testing.T) {
	fixture := CrowdSecFixture{BouncerKey: strings.Repeat("k", 32), DeniedIP: "203.0.113.4", UnlistedIP: "203.0.113.5"}
	for raw, want := range map[string]string{
		`not json`: "bounded archived decision list",
		`{"new":[{"scope":"ip","value":"203.0.113.5","type":"ban"}]}`:                                                     "has a CrowdSec decision",
		`{"new":[{"scope":"range","value":"203.0.113.0/24","type":"ban"}]}`:                                               "outside CrowdSec ranges",
		`{"new":[{"scope":"range","value":"bad","type":"ban"}]}`:                                                          "outside CrowdSec ranges",
		`{"new":[{"scope":"ip","value":"198.51.100.1","type":"ban"}]}`:                                                    "was not returned",
		`{"new":[{"scope":"ip","value":"203.0.113.4","type":"ban"},{"scope":"range","value":"10.0.0.0/8","type":"ban"}]}`: "",
	} {
		err := checkCrowdSecDecisions([]byte(raw), fixture)
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: got %v, want %q", raw, err, want)
		}
	}
	bad := fixture
	bad.UnlistedIP = "nope"
	if err := checkCrowdSecDecisions([]byte(`{"new":[{"scope":"ip","value":"203.0.113.4","type":"ban"}]}`), bad); err == nil {
		t.Fatal("invalid comparison address accepted")
	}
}
