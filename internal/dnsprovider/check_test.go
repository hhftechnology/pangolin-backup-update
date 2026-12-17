package dnsprovider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), ContentLength: int64(len(body))}
}

const zoneID = "0123456789abcdef0123456789abcdef"

func TestCloudflare(t *testing.T) {
	q := Query{"cloudflare", "example.com", zoneID, "app.example.com", "A", netip.MustParseAddr("192.0.2.42")}
	c := Credentials{CloudflareToken: "synthetic-token"}
	const matching = `{"name":"APP.EXAMPLE.COM.","type":"A","content":"192.0.2.42","proxied":true}`
	for _, tc := range []struct {
		label, body, status string
		proxy               bool
		want                error
	}{
		{"exact origin with proxy", `{"success":true,"result_info":{"count":1,"page":1,"total_count":1,"total_pages":1},"result":[` + matching + `]}`, "match", true, nil},
		{"different", `{"success":true,"result_info":{"count":1,"page":1,"total_count":1,"total_pages":1},"result":[{"name":"app.example.com","type":"A","content":"192.0.2.43","proxied":false}]}`, "different", false, nil},
		{"empty", `{"success":true,"result_info":{"count":0,"page":1,"total_count":0,"total_pages":0},"result":[]}`, "not_found", false, nil},
		{"multiple", `{"success":true,"result_info":{"count":2,"page":1,"total_count":2,"total_pages":1},"result":[` + matching + `,` + matching + `]}`, "multiple", true, nil},
		{"partial", `{"success":true,"result_info":{"count":1,"page":1,"total_count":2,"total_pages":2},"result":[` + matching + `]}`, "", false, ErrIncomplete},
		{"incorrect query result", `{"success":true,"result_info":{"count":1,"page":1,"total_count":1,"total_pages":1},"result":[{"name":"elsewhere.example.com","type":"A","content":"192.0.2.42","proxied":false}]}`, "", false, ErrIncomplete},
		{"no paging metadata", `{"success":true,"result":[` + matching + `]}`, "", false, ErrIncomplete},
		{"duplicate authority marker", `{"success":true,"success":false,"result":[]}`, "", false, ErrIncomplete},
		{"redacted provider rejection", `{"success":false,"errors":[{"message":"synthetic-token"}]}`, "", false, ErrRejected},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.Scheme != "https" || r.URL.Host != "api.cloudflare.com" || r.URL.Path != "/client/v4/zones/"+zoneID+"/dns_records" || r.URL.Query().Get("name.exact") != q.Name || r.URL.Query().Get("type") != q.Type || r.Header.Get("Authorization") != "Bearer "+c.CloudflareToken || r.Body != nil {
					t.Fatal("invalid read request")
				}
				if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 6*time.Second {
					t.Fatal("missing bound")
				}
				return reply(http.StatusOK, tc.body), nil
			})
			got, err := check(t.Context(), f, q, c)
			if !errors.Is(err, tc.want) || got.Status != tc.status || got.Proxied != tc.proxy || got.ProviderWarning {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestPorkbun(t *testing.T) {
	const payload = `{"status":"SUCCESS","records":[{"name":"%s","type":"AAAA","content":"2001:0db8::42"}],"warnings":["opaque warning"]}`
	c := Credentials{PorkbunAPIKey: "synthetic-key", PorkbunSecretKey: "synthetic-secret"}
	for _, tc := range []struct{ name, path string }{
		{"example.com", "/api/json/v3/dns/retrieveByNameType/example.com/AAAA"},
		{"host.edge.example.com", "/api/json/v3/dns/retrieveByNameType/example.com/AAAA/host.edge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := Query{"porkbun", "example.com", "", tc.name, "AAAA", netip.MustParseAddr("2001:db8::42")}
			f := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.Scheme != "https" || r.URL.Host != "api.porkbun.com" ||
					r.URL.Path != tc.path || r.URL.RawQuery != "" || r.Body != nil || r.Header.Get("X-API-Key") != c.PorkbunAPIKey ||
					r.Header.Get("X-Secret-API-Key") != c.PorkbunSecretKey || r.Header.Get("Authorization") != "" {
					t.Fatal("invalid read request")
				}
				return reply(http.StatusOK, strings.Replace(payload, "%s", tc.name, 1)), nil
			})
			got, err := check(t.Context(), f, q, c)
			if err != nil || got.Status != "match" || !got.ProviderWarning || got.Proxied {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestRejectBeforeSending(t *testing.T) {
	valid := Query{"porkbun", "example.com", "", "app.example.com", "A", netip.MustParseAddr("192.0.2.42")}
	validCredentials := Credentials{PorkbunAPIKey: "synthetic-key", PorkbunSecretKey: "synthetic-secret"}
	f := roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, ErrInput })
	for _, change := range []func(*Query, *Credentials){
		func(q *Query, _ *Credentials) { q.Name = "evil-example.com" },
		func(q *Query, _ *Credentials) { q.Name = "example.com/records" },
		func(q *Query, _ *Credentials) { q.Zone = "https://example.com" },
		func(q *Query, _ *Credentials) { q.ZoneID = "external" },
		func(q *Query, _ *Credentials) { q.Type = "CNAME" },
		func(q *Query, _ *Credentials) { q.Type = "AAAA" },
		func(q *Query, _ *Credentials) { q.ExpectedIP = netip.MustParseAddr("::ffff:192.0.2.42") },
		func(_ *Query, c *Credentials) { c.CloudflareToken = "scope-error" },
		func(_ *Query, c *Credentials) { c.PorkbunAPIKey = "bad\r\nheader" },
	} {
		q, c := valid, validCredentials
		change(&q, &c)
		if _, err := check(t.Context(), f, q, c); !errors.Is(err, ErrInput) {
			t.Fatalf("got %v", err)
		}
	}
}

func TestNoRedirectOrErrorExposure(t *testing.T) {
	q := Query{"cloudflare", "example.com", zoneID, "app.example.com", "A", netip.MustParseAddr("192.0.2.42")}
	c := Credentials{CloudflareToken: "synthetic-token"}
	for _, status := range []int{http.StatusMovedPermanently, http.StatusTemporaryRedirect, http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		calls := 0
		f := roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls++
			r := reply(status, "synthetic-token")
			r.Header.Set("Location", "https://other.example.net/")
			return r, nil
		})
		want := ErrUnavailable
		if status == http.StatusUnauthorized {
			want = ErrRejected
		}
		if _, err := check(t.Context(), f, q, c); calls != 1 || !errors.Is(err, want) || strings.Contains(err.Error(), c.CloudflareToken) {
			t.Fatalf("wrong status or follow-up count: %v, %d", err, calls)
		}
	}
	f := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New(c.CloudflareToken) })
	if _, err := check(t.Context(), f, q, c); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), c.CloudflareToken) {
		t.Fatalf("wrong error: %v", err)
	}
}

func TestReadLimitAndCancellation(t *testing.T) {
	q := Query{"porkbun", "example.com", "", "app.example.com", "A", netip.MustParseAddr("192.0.2.42")}
	c := Credentials{PorkbunAPIKey: "synthetic-key", PorkbunSecretKey: "synthetic-secret"}
	f := roundTripFunc(func(*http.Request) (*http.Response, error) {
		r := reply(http.StatusOK, strings.Repeat("x", maxResponse+1))
		r.ContentLength = -1
		return r, nil
	})
	if _, err := check(t.Context(), f, q, c); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("wrong error: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f = roundTripFunc(func(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() })
	if _, err := check(ctx, f, q, c); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("wrong error: %v", err)
	}
}

func TestCloudflareReadsOnlyExactWildcardOwner(t *testing.T) {
	q := Query{"cloudflare", "example.com", zoneID, "*.development.example.com", "A", netip.MustParseAddr("192.0.2.42")}
	creds := Credentials{CloudflareToken: "synthetic-cf-read"}
	var calls int
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		if request.Method != http.MethodGet || request.URL.Query().Get("name.exact") != q.Name ||
			request.URL.Query().Get("type") != "A" || request.Body != nil {
			t.Fatal("wildcard read did not use the literal owner and exact filter")
		}
		name := q.Name
		if calls == 2 {
			name = "child.development.example.com"
		}
		return reply(http.StatusOK, `{"success":true,"result_info":{"count":1,"page":1,"total_count":1,"total_pages":1},"result":[{"name":"`+
			name+`","type":"A","content":"192.0.2.42","proxied":false}]}`), nil
	})
	if got, err := check(t.Context(), transport, q, creds); err != nil || got.Status != "match" {
		t.Fatalf("exact wildcard owner was not observed: %+v %v", got, err)
	}
	if _, err := check(t.Context(), transport, q, creds); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("accepted a wildcard child as the record owner: %v", err)
	}
	q.Name = "*.other-example.com"
	if _, err := check(t.Context(), transport, q, creds); !errors.Is(err, ErrInput) || calls != 2 {
		t.Fatalf("issued a query outside the enrolled zone: %v", err)
	}
}
