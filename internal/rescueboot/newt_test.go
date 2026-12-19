package rescueboot

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNewtProofNeverStagesCredentialWhenDirectMarkerIsReachable(t *testing.T) {
	mock := func(_ context.Context, _ time.Duration, input io.Reader, args ...string) ([]byte, error) {
		if input != nil {
			t.Fatal("credential staged before isolation passed")
		}
		if slices.Contains(args, "origin-proof") || slices.Contains(args, "pangolin") {
			return []byte("expected-marker"), nil
		}
		t.Fatal("unexpected command during isolation proof")
		return nil, nil
	}
	if err := rehearseNewt(t.Context(), mock, NewtFixtureCredential{}, nil, "expected-marker", nil); err == nil ||
		!strings.Contains(err.Error(), "reachable outside") {
		t.Fatalf("did not reject a directly reachable marker: %v", err)
	}
}

func TestNewtMarkerProofRequiresExactBody(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	err := awaitNewtMarker(ctx, []byte("expected"), func(context.Context) ([]byte, error) {
		stop()
		return []byte("unexpected"), nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mismatched marker accepted: %v", err)
	}
}
