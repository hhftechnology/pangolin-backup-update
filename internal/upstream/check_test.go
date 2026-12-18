package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(status int, h http.Header, body io.ReadCloser) *http.Response {
	return &http.Response{StatusCode: status, Header: h, Body: body}
}

func releaseBody(tag string, draft, prerelease bool) string {
	return fmt.Sprintf(`{"tag_name":%q,"draft":%t,"prerelease":%t,"html_url":"https://untrusted.example/release"}`, tag, draft, prerelease)
}

func clientFor(t *testing.T, status int, h http.Header, body io.ReadCloser) *http.Client {
	t.Helper()
	client := newClient()
	client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != releaseAPI || r.Method != http.MethodGet || r.Body != nil ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Accept") != "application/vnd.github+json" {
			t.Error("missing GitHub JSON Accept header")
		}
		return response(status, h, body), nil
	})
	return client
}

func TestStableReleaseComparison(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, installed, tag, normalizedInstalled, normalizedLatest string
		status                                                      Status
	}{
		{"patch update", "1.28.3", "1.28.4", "1.28.3", "1.28.4", UpdateAvailable},
		{"numeric minor update", "v1.9.10", "1.10.0", "1.9.10", "1.10.0", UpdateAvailable},
		{"numeric major update", "1.999.999", "v2.0.0", "1.999.999", "2.0.0", UpdateAvailable},
		{"different prefix", "1.28.4", "v1.28.4", "1.28.4", "1.28.4", Current},
		{"ahead of upstream", "v2.0.0", "1.28.4", "2.0.0", "1.28.4", InstalledAhead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := check(t.Context(), clientFor(t, http.StatusOK, nil, io.NopCloser(strings.NewReader(releaseBody(tc.tag, false, false)))), tc.installed)
			want := Report{Installed: tc.normalizedInstalled, Latest: tc.normalizedLatest, Tag: tc.tag, ReleaseURL: releasePage + tc.tag, Status: tc.status, SameMajor: got.SameMajor}
			if err != nil || got != want {
				t.Fatalf("check = %#v, %v; want %#v, nil", got, err, want)
			}
		})
	}
}

func TestInvalidInstalledDoesNotRequest(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid installed version triggered a network request")
		return nil, errors.New("unreachable")
	})}
	for _, version := range []string{
		"", "latest", "sha256:abcdef", "1.28", "v.1.0.0", "1.28.3-rc.1",
		"1.28.3+build.5", "1.1.01", "1.+2.3", "1.2.３", "v1.2.3 ",
		"1.2.18446744073709551616", strings.Repeat("1", 65),
	} {
		got, err := check(t.Context(), client, version)
		if !errors.Is(err, ErrInvalidInstalled) || got != (Report{}) {
			t.Errorf("check(%q) = %#v, %v", version, got, err)
		}
	}
}

func TestInvalidUpstreamMetadata(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"no tag":                  `{"draft":false,"prerelease":false}`,
		"missing published flags": `{"tag_name":"1.28.4"}`,
		"null published flag":     `{"tag_name":"1.28.4","draft":null,"prerelease":false}`,
		"wrong case prefix":       releaseBody("V1.28.4", false, false),
		"url in tag":              releaseBody("https://example.test", false, false),
		"noncanonical":            releaseBody("1.28.004", false, false),
		"prerelease tag":          releaseBody("1.28.4-rc.1", false, false),
		"draft":                   releaseBody("1.28.4", true, false),
		"prerelease flag":         releaseBody("1.28.4", false, true),
		"truncated json":          `{"tag_name":"1.28.4"`,
		"trailing data":           releaseBody("1.28.4", false, false) + "{}",
		"oversized":               releaseBody("1.28.4", false, false) + strings.Repeat(" ", maxReleaseBody),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := check(t.Context(), clientFor(t, http.StatusOK, nil, io.NopCloser(strings.NewReader(body))), "1.28.3")
			if !errors.Is(err, ErrInvalidRelease) || got != (Report{}) {
				t.Fatalf("check = %#v, %v; want invalid release", got, err)
			}
		})
	}
}

func TestUpstreamHTTPStatusesAndRedirects(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		status  int
		headers http.Header
		want    error
	}{
		{"no release", 404, nil, ErrReleaseNotFound},
		{"rate limited", 429, nil, ErrRateLimited},
		{"primary limit", 403, http.Header{"X-Ratelimit-Remaining": {"0"}}, ErrRateLimited},
		{"secondary limit", 403, http.Header{"Retry-After": {"20"}}, ErrRateLimited},
		{"other forbidden", 403, nil, nil},
		{"github outage", 503, nil, nil},
		{"no redirect", 302, http.Header{"Location": {"https://untrusted.example/"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := &boundedBody{t: t}
			got, err := check(t.Context(), clientFor(t, tc.status, tc.headers, body), "1.28.3")
			if got != (Report{}) || !body.closed {
				t.Fatalf("unexpected report or body not closed: %#v, %v", got, body.closed)
			}
			if tc.want != nil {
				if !errors.Is(err, tc.want) {
					t.Fatalf("check returned %v, want %v", err, tc.want)
				}
				return
			}
			var httpErr *HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.status {
				t.Fatalf("check returned %v, want HTTPError %d", err, tc.status)
			}
		})
	}
}

type boundedBody struct {
	t      *testing.T
	closed bool
}

func (b *boundedBody) Read([]byte) (int, error) {
	b.t.Fatal("non-success response body was read")
	return 0, io.EOF
}

func (b *boundedBody) Close() error {
	b.closed = true
	return nil
}

func TestTransportAndBodyErrorsAreRedacted(t *testing.T) {
	t.Parallel()
	sourceErr := errors.New("internal transport detail")
	reqClient := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		return nil, sourceErr
	})}
	bodyClient := clientFor(t, http.StatusOK, nil, io.NopCloser(iotest.ErrReader(sourceErr)))
	for _, c := range []*http.Client{reqClient, bodyClient} {
		got, err := check(t.Context(), c, "1.28.3")
		if got != (Report{}) || !errors.Is(err, ErrRequestFailed) || strings.Contains(err.Error(), sourceErr.Error()) {
			t.Fatalf("unexpected request error: %#v, %v", got, err)
		}
	}
}

func TestClientDeadlineAndCallerCancellation(t *testing.T) {
	t.Parallel()
	client := newClient()
	if client.Timeout != 5*time.Second {
		t.Fatalf("timeout = %s", client.Timeout)
	}
	client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got, err := check(ctx, client, "1.28.3")
	if got != (Report{}) || !errors.Is(err, ErrRequestFailed) || !errors.Is(err, context.Canceled) {
		t.Fatalf("check = %#v, %v; want canceled request error", got, err)
	}
}

type measuredBody struct {
	io.Reader
	n        int
	closeErr error
}

func (b *measuredBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.n += n
	return n, err
}

func (b *measuredBody) Close() error { return b.closeErr }

func TestResponseReadStopsAtLimit(t *testing.T) {
	t.Parallel()
	body := &measuredBody{Reader: strings.NewReader(strings.Repeat(" ", maxReleaseBody+100))}
	got, err := check(t.Context(), clientFor(t, http.StatusOK, nil, body), "1.28.3")
	if got != (Report{}) || !errors.Is(err, ErrInvalidRelease) || body.n != maxReleaseBody+1 {
		t.Fatalf("check = %#v, %v with %d bytes read; want invalid response at %d bytes", got, err, body.n, maxReleaseBody+1)
	}
}

func TestSuccessfulBodyCloseErrorIsRedacted(t *testing.T) {
	t.Parallel()
	body := &measuredBody{
		Reader:   strings.NewReader(releaseBody("1.28.4", false, false)),
		closeErr: errors.New("internal close detail"),
	}
	got, err := check(t.Context(), clientFor(t, http.StatusOK, nil, body), "1.28.3")
	if got != (Report{}) || !errors.Is(err, ErrRequestFailed) || strings.Contains(err.Error(), "internal close detail") {
		t.Fatalf("check = %#v, %v; want redacted close error", got, err)
	}
}

func TestRequestDeadlineError(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})}
	got, err := check(t.Context(), client, "1.28.3")
	if got != (Report{}) || !errors.Is(err, ErrRequestFailed) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("check = %#v, %v; want deadline error", got, err)
	}
}
