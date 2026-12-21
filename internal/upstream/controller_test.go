package upstream

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func controllerClient(t *testing.T, status int, body string, err error) *http.Client {
	t.Helper()
	client := newClient()
	client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != controllerReleaseAPI || r.Method != http.MethodGet {
			t.Errorf("unexpected controller release request: %s %s", r.Method, r.URL)
		}
		if err != nil {
			return nil, err
		}
		return response(status, nil, io.NopCloser(strings.NewReader(body))), nil
	})
	return client
}

func TestControllerRelease(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, installed string
		status          int
		body            string
		err             error
		want            ControllerRelease
	}{
		{"update", "v1.0.0", http.StatusOK, releaseBody("v1.1.0", false, false), nil,
			ControllerRelease{Installed: "1.0.0", Status: UpdateAvailable, Latest: "1.1.0", Tag: "v1.1.0", ReleaseURL: controllerReleasePage + "v1.1.0"}},
		{"current", "v1.1.0", http.StatusOK, releaseBody("v1.1.0", false, false), nil,
			ControllerRelease{Installed: "1.1.0", Status: Current, Latest: "1.1.0", Tag: "v1.1.0", ReleaseURL: controllerReleasePage + "v1.1.0"}},
		{"dev build", "dev-1e7ff3b76703", http.StatusOK, releaseBody("v1.1.0", false, false), nil,
			ControllerRelease{Installed: "dev-1e7ff3b76703", Status: Development, Latest: "1.1.0", Tag: "v1.1.0", ReleaseURL: controllerReleasePage + "v1.1.0"}},
		{"none published", "dev", http.StatusNotFound, "", nil, ControllerRelease{Installed: "dev", Status: NoRelease}},
		{"rate limited", "v1.0.0", http.StatusTooManyRequests, "", nil, ControllerRelease{Installed: "1.0.0", Status: Unavailable}},
		{"offline", "v1.0.0", 0, "", errors.New("offline"), ControllerRelease{Installed: "1.0.0", Status: Unavailable}},
		{"prerelease only", "v1.0.0", http.StatusOK, releaseBody("v1.1.0", false, true), nil, ControllerRelease{Installed: "1.0.0", Status: Unavailable}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := checkController(t.Context(), controllerClient(t, tc.status, tc.body, tc.err), tc.installed, controllerReleaseAPI)
			if got != tc.want {
				t.Fatalf("checkController = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestCheckControllerUsesOfficialEndpoint(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := CheckController(ctx, "v1.0.0"); got.Status != Unavailable || got.Installed != "1.0.0" {
		t.Fatalf("CheckController with a cancelled context = %#v", got)
	}
}
