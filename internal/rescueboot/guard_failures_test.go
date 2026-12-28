package rescueboot

import (
	"context"
	"errors"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

// guardFixture models the isolated guard: the archived ban, an optional fresh
// ban on the unlisted client, and a paused decision stream. broken names a
// command or behaviour that misbehaves.
type guardFixture struct {
	marker        string
	fresh, paused bool
	broken        string
}

func (g *guardFixture) compose(_ context.Context, _ time.Duration, _ io.Reader, args ...string) ([]byte, error) {
	action := strings.Join(args, " ")
	if g.broken != "" && strings.Contains(action, g.broken) {
		return nil, errors.New("command failed")
	}
	switch {
	case slices.Contains(args, "curl"):
		client, status := args[2], slices.Contains(args, "%{http_code}")
		return g.probe(context.Background(), client, status)
	case strings.Contains(action, "decisions add"):
		g.fresh = true
	case strings.Contains(action, "decisions delete"):
		if g.broken != "sticky-ban" {
			g.fresh = false
		}
	case args[0] == "pause":
		g.paused = true
	case args[0] == "unpause":
		g.paused = false
	}
	return nil, nil
}

func (g *guardFixture) probe(_ context.Context, client string, status bool) ([]byte, error) {
	if g.broken == "no-marker" {
		return nil, errors.New("no route")
	}
	denied := client == "guard-denied" && g.broken != "open-denied"
	fresh := g.fresh && client == "guard-unlisted" && g.broken != "ignores-fresh"
	stale := g.paused && g.broken != "fails-open"
	if denied || fresh || stale {
		if status {
			return []byte("403"), nil
		}
		return nil, errors.New("HTTP 403")
	}
	if status {
		return []byte("200"), nil
	}
	return []byte(g.marker), nil
}

func TestGuardLifecycleReportsEachFailure(t *testing.T) {
	for broken, want := range map[string]string{
		"no-marker":        "did not serve the marker",
		"open-denied":      "did not deny the archived banned client",
		"machines add":     "enroll the temporary local decision writer",
		"decisions add":    "add a fresh ban",
		"ignores-fresh":    "did not enforce the fresh ban",
		"decisions delete": "remove the temporary ban",
		"sticky-ban":       "did not retract only the fresh ban",
		"pause crowdsec":   "pause the isolated CrowdSec API",
		"unpause":          "resume the isolated CrowdSec API",
		"fails-open":       "did not fail closed",
	} {
		t.Run(broken, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer cancel()
			g := &guardFixture{marker: "tunnel-marker", broken: broken}
			err := verifyGuardLifecycle(ctx, g.compose, g.probe, g.marker)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
			if g.paused && broken != "unpause" {
				t.Fatal("left the isolated CrowdSec API paused")
			}
		})
	}
}

func TestVerifyGuardProbesThroughTheGuard(t *testing.T) {
	g := &guardFixture{marker: "tunnel-marker"}
	var calls []string
	compose := func(ctx context.Context, d time.Duration, in io.Reader, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return g.compose(ctx, d, in, args...)
	}
	if err := verifyGuard(t.Context(), compose, "https://pangolin.fixture.test:8443", "sha256//pin", g.marker); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(calls, "\n")
	for _, want := range []string{"--connect-to pangolin.fixture.test:8443:guard:8443", "--pinnedpubkey sha256//pin", "--cacert /tmp/pabu-guard-ca.pem"} {
		if !strings.Contains(joined, want) {
			t.Errorf("guard probe missing %q", want)
		}
	}
	// F10: a standard 443 origin, named or not, reaches the guard the same way.
	for origin, want := range map[string]string{
		"https://pangolin.fixture.test":     "--connect-to pangolin.fixture.test:443:guard:8443",
		"https://pangolin.fixture.test:443": "--connect-to pangolin.fixture.test:443:guard:8443",
	} {
		calls = nil
		g = &guardFixture{marker: "tunnel-marker"}
		if err := verifyGuard(t.Context(), compose, origin, "sha256//pin", g.marker); err != nil {
			t.Fatalf("%s: %v", origin, err)
		}
		if joined := strings.Join(calls, "\n"); !strings.Contains(joined, want) || !strings.Contains(joined, origin+backup.RescueMarkerPath) {
			t.Fatalf("%s probed %s", origin, joined)
		}
	}
	if err := verifyGuard(t.Context(), compose, "://bad", "pin", g.marker); err == nil {
		t.Fatal("probed a malformed origin")
	}
}
