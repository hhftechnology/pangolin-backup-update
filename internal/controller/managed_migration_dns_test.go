package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

const dnsZone = "0123456789abcdef0123456789abcdef"
const dnsRecordID = "fedcba9876543210fedcba9876543210"

// fakeCloudflare answers the two Cloudflare calls the move makes: listing the
// records for one name and patching one A record.
type fakeCloudflare struct {
	mu       sync.Mutex
	records  []map[string]any
	total    int
	status   int
	patchErr bool
	failDo   bool
	requests []*http.Request
	bodies   []string
}

func (f *fakeCloudflare) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	body := ""
	if req.Body != nil {
		raw, _ := io.ReadAll(req.Body)
		body = string(raw)
	}
	f.bodies = append(f.bodies, body)
	if f.failDo {
		return nil, errors.New("network down")
	}
	status := f.status
	if status == 0 {
		status = http.StatusOK
	}
	var payload any
	switch req.Method {
	case http.MethodGet:
		total := f.total
		if total < 0 {
			total = len(f.records)
		}
		payload = map[string]any{"success": true, "result": f.records, "result_info": map[string]int{"total_count": total}}
	case http.MethodPatch:
		var patch struct{ Content string }
		_ = json.Unmarshal([]byte(body), &patch)
		for _, r := range f.records {
			if r["id"] == strings.TrimPrefix(req.URL.Path[strings.LastIndex(req.URL.Path, "/"):], "/") {
				r["content"] = patch.Content
			}
		}
		result := map[string]any{"id": dnsRecordID, "content": patch.Content}
		if f.patchErr {
			result["content"] = "198.51.100.200"
		}
		payload = map[string]any{"success": true, "result": result}
	}
	raw, _ := json.Marshal(payload)
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(raw))), Header: http.Header{}}, nil
}

func dnsRecord(id, name, kind, content string, proxied *bool) map[string]any {
	r := map[string]any{"id": id, "name": name, "type": kind, "content": content}
	if proxied != nil {
		r["proxied"] = *proxied
	}
	return r
}

func testMoveDNS(f *fakeCloudflare) moveDNS {
	return moveDNS{client: &http.Client{Transport: f}, token: "cf-token"}
}

func TestMoveDNSLookupAndChange(t *testing.T) {
	off := false
	domain := state.Domain{Name: "app.example.com", ZoneID: dnsZone}
	f := &fakeCloudflare{total: -1, records: []map[string]any{
		dnsRecord(dnsRecordID, "app.example.com", "A", "203.0.113.10", &off),
		dnsRecord("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "app.example.com", "TXT", "hello", nil),
	}}
	dns := testMoveDNS(f)
	ctx := context.Background()
	if got := dns.lookup(ctx, domain, "203.0.113.10"); got != dnsRecordID {
		t.Fatalf("lookup = %q", got)
	}
	req := f.requests[0]
	if req.Header.Get("Authorization") != "Bearer cf-token" || req.URL.Host != "api.cloudflare.com" ||
		req.URL.Query().Get("name") != "app.example.com" || req.URL.Query().Get("per_page") != "100" {
		t.Fatalf("unexpected lookup request %v %v", req.URL, req.Header)
	}
	if !dns.change(ctx, domain, dnsRecordID, "93.184.216.34") {
		t.Fatal("change refused a valid public target")
	}
	if f.requests[1].Method != http.MethodPatch || f.bodies[1] != `{"content":"93.184.216.34"}` ||
		!strings.HasSuffix(f.requests[1].URL.Path, "/dns_records/"+dnsRecordID) {
		t.Fatalf("unexpected patch %s %s", f.requests[1].URL, f.bodies[1])
	}
	if got := dns.lookup(ctx, domain, "203.0.113.10"); got != "" {
		t.Fatalf("lookup after change should not match old address, got %q", got)
	}
}

func TestMoveDNSRefusesUnsafeAnswers(t *testing.T) {
	off, on := false, true
	domain := state.Domain{Name: "app.example.com", ZoneID: dnsZone}
	good := func() map[string]any { return dnsRecord(dnsRecordID, "app.example.com", "A", "203.0.113.10", &off) }
	cases := map[string]*fakeCloudflare{
		"aaaa present":    {total: -1, records: []map[string]any{good(), dnsRecord(dnsRecordID, "app.example.com", "AAAA", "2001:db8::1", &off)}},
		"cname present":   {total: -1, records: []map[string]any{dnsRecord(dnsRecordID, "app.example.com", "CNAME", "x.example.com", &off)}},
		"other name":      {total: -1, records: []map[string]any{dnsRecord(dnsRecordID, "other.example.com", "A", "203.0.113.10", &off)}},
		"proxied":         {total: -1, records: []map[string]any{dnsRecord(dnsRecordID, "app.example.com", "A", "203.0.113.10", &on)}},
		"proxied unknown": {total: -1, records: []map[string]any{dnsRecord(dnsRecordID, "app.example.com", "A", "203.0.113.10", nil)}},
		"wrong content":   {total: -1, records: []map[string]any{dnsRecord(dnsRecordID, "app.example.com", "A", "203.0.113.11", &off)}},
		"two a records":   {total: -1, records: []map[string]any{good(), good()}},
		"bad record id":   {total: -1, records: []map[string]any{dnsRecord("not-an-id", "app.example.com", "A", "203.0.113.10", &off)}},
		"truncated page":  {total: 5, records: []map[string]any{good()}},
		"http error":      {total: -1, status: http.StatusForbidden, records: []map[string]any{good()}},
		"network error":   {total: -1, failDo: true},
		"no a record":     {total: 0},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			if got := testMoveDNS(f).lookup(context.Background(), domain, "203.0.113.10"); got != "" {
				t.Fatalf("lookup accepted unsafe answer: %q", got)
			}
		})
	}
}

func TestMoveDNSRefusesBadInputs(t *testing.T) {
	off := false
	f := &fakeCloudflare{total: -1, records: []map[string]any{dnsRecord(dnsRecordID, "app.example.com", "A", "203.0.113.10", &off)}}
	dns := testMoveDNS(f)
	ctx := context.Background()
	if dns.lookup(ctx, state.Domain{Name: "app.example.com", ZoneID: "ZONE"}, "203.0.113.10") != "" {
		t.Fatal("bad zone id accepted")
	}
	domain := state.Domain{Name: "app.example.com", ZoneID: dnsZone}
	for _, target := range []string{"10.0.0.5", "2001:db8::1", "not-an-ip", "127.0.0.1", "100.64.0.1"} {
		if dns.change(ctx, domain, dnsRecordID, target) {
			t.Fatalf("change accepted target %q", target)
		}
	}
	if dns.change(ctx, domain, "bad-id", "93.184.216.34") {
		t.Fatal("change accepted a malformed record id")
	}
	if len(f.requests) != 0 {
		t.Fatalf("refused inputs must not reach the API, got %d requests", len(f.requests))
	}
	f.patchErr = true
	if dns.change(ctx, domain, dnsRecordID, "93.184.216.34") {
		t.Fatal("change trusted a reply with different content")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	real := moveDNS{client: &http.Client{Timeout: time.Second}, token: "t"}
	if real.lookup(cancelled, domain, "203.0.113.10") != "" {
		t.Fatal("cancelled lookup returned a record")
	}
}

func TestNewMoveDNSRefusesRedirects(t *testing.T) {
	dns := newMoveDNS("token")
	if dns.token != "token" || dns.client.Timeout != 10*time.Second {
		t.Fatalf("unexpected client %+v", dns)
	}
	if err := dns.client.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("redirects must not be followed, got %v", err)
	}
}
