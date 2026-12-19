//go:build ignore

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/rescueproof"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: age-fixture <gen-age|gen-ed25519|make-sqlite|seed-retention> ...")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "gen-age":
		id, err := age.GenerateHybridIdentity()
		must(err)
		must(os.WriteFile(os.Args[2], []byte(id.Recipient().String()+"\n"), 0600))
		must(os.WriteFile(os.Args[3], []byte(id.String()+"\n"), 0600))
	case "gen-ed25519":
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		must(err)
		must(os.WriteFile(os.Args[2], []byte(hex.EncodeToString(pub)+"\n"), 0600))
		must(os.WriteFile(os.Args[3], []byte(hex.EncodeToString(priv)+"\n"), 0600))
	case "make-sqlite":
		dbPath := os.Args[2]
		must(os.MkdirAll(filepath.Dir(dbPath), 0700))
		db, err := sql.Open("sqlite", dbPath)
		must(err)
		_, err = db.Exec("CREATE TABLE test_data (value TEXT); INSERT INTO test_data VALUES ('fixture');")
		must(err)
		must(db.Close())
	case "seed-retention":
		fs := flag.NewFlagSet("seed-retention", flag.ExitOnError)
		statePath := fs.String("state", "", "")
		vaultDir := fs.String("vault", "", "")
		sqliteSource := fs.String("sqlite-source", "", "")
		stackStage := fs.String("stack-stage", "", "")
		scopeID := fs.String("scope-id", "", "")
		recipient := fs.String("recipient", "", "")
		verifierPubOut := fs.String("verifier-pub-out", "", "")
		must(fs.Parse(os.Args[2:]))

		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		must(err)
		must(os.WriteFile(*verifierPubOut, []byte(hex.EncodeToString(pub)+"\n"), 0600))

		verifierSum := sha256.Sum256(pub)
		verifierFP := hex.EncodeToString(verifierSum[:])
		scopeFields := []string{"pabu-retention-v1", *scopeID, *sqliteSource, *stackStage, *vaultDir, strings.TrimSpace(*recipient)}
		scopeSum := sha256.Sum256([]byte(strings.Join(scopeFields, "\x00")))
		scope := hex.EncodeToString(scopeSum[:])

		db, err := state.Open(*statePath)
		must(err)
		defer db.Close()

		ctx := context.Background()
		now := time.Now().UTC()
		// older-copy (oldest, unverified -> candidate for auto quarantine)
		// keeper (middle, recovery-verified -> preserved)
		// other-older-copy (newest old -> preserved within keep window)
		items := []struct {
			id string
			at time.Time
		}{
			{"older-copy", now.Add(-3 * time.Hour)},
			{"keeper", now.Add(-2 * time.Hour)},
			{"other-older-copy", now.Add(-1 * time.Hour)},
		}
		digests := make(map[string]string, len(items))
		for _, item := range items {
			data := []byte("fixture-archive-" + item.id)
			sum := sha256.Sum256(data)
			digests[item.id] = hex.EncodeToString(sum[:])
			must(os.WriteFile(filepath.Join(*vaultDir, item.id+".age"), data, 0600))
			must(db.ReserveScopedStageArchive(ctx, item.id, item.at, scope))
			must(db.FinishStageArchive(ctx, item.id, digests[item.id], item.at))
		}
		nonce := sha256.Sum256([]byte("smoke-retention-nonce"))
		challenge := rescueproof.Challenge{
			Nonce:         hex.EncodeToString(nonce[:]),
			Scope:         scope,
			ArchiveSHA256: digests["keeper"],
			IssuedAt:      now.Add(-time.Minute).Unix(),
			ExpiresAt:     now.Add(15 * time.Minute).Unix(),
		}
		proof, err := rescueproof.Sign(challenge, priv, now)
		must(err)
		must(db.IssueRecoveryChallenge(ctx, "keeper", verifierFP, challenge, now))
		must(db.RecordRecoveryReceipt(ctx, "keeper", verifierFP, proof, now))
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n", os.Args[1])
		os.Exit(2)
	}
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
