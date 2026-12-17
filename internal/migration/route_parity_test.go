package migration

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRouteParityValidatesEntireRosterBeforeAnyRequest(t *testing.T) {
	from, to := netip.MustParseAddrPort("127.0.0.1:8443"), netip.MustParseAddrPort("127.0.0.1:9443")
	good := `{"hostname":"app.example.test","path":"/marker","sha256":"` + strings.Repeat("a", 64) + `"}`
	for _, bad := range []string{
		strings.Replace(good, "app.example.test", "notexample.test", 1),
		strings.Replace(good, "app.example.test", "*.example.test", 1),
		strings.Replace(good, "/marker", "/marker?next=anything", 1),
		strings.Replace(good, "/marker", "/marker/../other", 1),
		strings.Replace(good, "sha256", "authorization", 1),
		good,
	} {
		roster := `{"routes":[` + good + "," + bad + "]}"
		_, err := verifyRouteParity(t.Context(), from, to, "example.test", []byte(roster), nil,
			func(context.Context, StagedHTTPSCheck) error {
				t.Error("attempted a request before validating the whole roster")
				return nil
			})
		if err == nil {
			t.Fatalf("accepted invalid roster: %s", roster)
		}
	}
}

func TestRouteParityKeepsSourceAndDestinationResultsSeparate(t *testing.T) {
	from, to := netip.MustParseAddrPort("127.0.0.1:8443"), netip.MustParseAddrPort("127.0.0.1:9443")
	raw := []byte(`{"routes":[{"hostname":"example.test","path":"/marker","sha256":"` + strings.Repeat("a", 64) +
		`"},{"hostname":"app.example.test","path":"/marker","sha256":"` + strings.Repeat("b", 64) + `"}]}`)
	var requests atomic.Int32
	report, err := verifyRouteParity(t.Context(), from, to, "example.test", raw, nil,
		func(_ context.Context, check StagedHTTPSCheck) error {
			requests.Add(1)
			if check.Endpoint == to && check.Hostname == "app.example.test" {
				return errors.New("not ready")
			}
			return nil
		})
	if err != nil || report.CanCutOver || report.AllListedMarkersVerified || report.CompletedAt.IsZero() ||
		report.Results[0].Source != "verified" || report.Results[0].Destination != "verified" ||
		report.Results[1].Source != "verified" || report.Results[1].Destination != "not_verified" || requests.Load() != 4 {
		t.Fatalf("wrong independent results: %+v error %v; requests %d", report, err, requests.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := verifyRouteParity(ctx, from, to, "example.test", raw, nil,
		func(context.Context, StagedHTTPSCheck) error {
			t.Error("initiated a check with canceled context")
			return nil
		}); err != nil || got.AllListedMarkersVerified || got.Results[0].Destination != "not_checked" {
		t.Fatalf("wrong canceled result: %+v %v", got, err)
	}
}
