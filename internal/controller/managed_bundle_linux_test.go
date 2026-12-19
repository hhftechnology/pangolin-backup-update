//go:build linux

package controller

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"testing"
)

// SSH backups hold the whole stack, so an enrolled recovery verifier now
// applies to them without a prepared stack stage.
func TestManagedArchivesAcceptTheRecoveryVerifier(t *testing.T) {
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	opts, db, settings := stageArchiveBase(t)
	opts.StackStageDirectory = ""
	opts.RetentionScopeID = "vps-bundle"
	opts.RecoveryVerifier = hex.EncodeToString(public)
	if _, err := configureStageArchive(settings, db, opts); err == nil {
		t.Fatal("a database-only archive accepted a recovery verifier")
	}
	opts.remote = &remoteSource{}
	e, err := configureStageArchive(settings, db, opts)
	if err != nil || e.verifier == nil || !e.config.fullStack() {
		t.Fatalf("SSH backup verifier: %v", err)
	}
}
