// Package dnsprovider reads exact A/AAAA records from a configured provider.
// A record match is not evidence of public resolution, zone delegation, service
// readiness, or origin reachability. No provider writes are implemented.
package dnsprovider

import (
	"context"
	"crypto/tls"
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	maxResponse = 128 << 10
	maxRecords  = 20
)

var (
	ErrInput       = errors.New("provider check requires an enrolled zone, exact address record, and matching credentials")
	ErrUnavailable = errors.New("provider check unavailable")
	ErrRejected    = errors.New("provider denied the read or credentials are not usable")
	ErrIncomplete  = errors.New("provider did not return a complete, valid record list")
)

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var cfZoneID = regexp.MustCompile(`^[a-f0-9]{32}$`)

type Query struct {
	Provider   string
	Zone       string // Canonical ASCII FQDN of the enrolled provider zone.
	ZoneID     string // Cloudflare zone ID. Leave empty for Porkbun.
	Name       string // Exact RR owner, including a Cloudflare wildcard A record.
	Type       string // A or AAAA, matching ExpectedIP.
	ExpectedIP netip.Addr
}

// Credentials must come from a trusted, provider/zone-bound server-side
// configuration. Never deserialize them from an HTTP request or return them.
type Credentials struct {
	CloudflareToken  string `json:"-"`
	PorkbunAPIKey    string `json:"-"`
	PorkbunSecretKey string `json:"-"`
}

type Observation struct {
	Status          string `json:"status"`          // match, different, not_found, multiple.
	Proxied         bool   `json:"proxied"`         // True if a returned Cloudflare RR is proxied.
	ProviderWarning bool   `json:"providerWarning"` // Provider warned; not proof of delegation.
}

var transport = &http.Transport{
	TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	TLSHandshakeTimeout:    3 * time.Second,
	ResponseHeaderTimeout:  4 * time.Second,
	MaxResponseHeaderBytes: 16 << 10,
	MaxIdleConns:           8,
	MaxIdleConnsPerHost:    4,
	MaxConnsPerHost:        8,
	IdleConnTimeout:        30 * time.Second,
	DisableCompression:     true,
}

// Check uses fixed official HTTPS endpoints and a bounded read. No custom
// transport, alternate server, proxy-from-environment, or redirect is accepted.
func Check(ctx context.Context, q Query, c Credentials) (Observation, error) {
	return check(ctx, transport, q, c)
}

type wireRecord struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
	Proxied *bool  `json:"proxied"`
}

func check(ctx context.Context, transport http.RoundTripper, q Query, c Credentials) (Observation, error) {
	if !validQuery(q) {
		return Observation{}, ErrInput
	}
	endpoint, headers, err := requestParameters(q, c)
	if err != nil {
		return Observation{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Observation{}, ErrInput
	}
	req.Header = headers
	req.Header.Set("Accept", "application/json")
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return Observation{}, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return Observation{}, ErrRejected
	case resp.StatusCode != http.StatusOK:
		return Observation{}, ErrUnavailable
	}
	if resp.ContentLength > maxResponse {
		return Observation{}, ErrIncomplete
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || ctx.Err() != nil {
		return Observation{}, ErrUnavailable
	}
	if len(body) > maxResponse {
		return Observation{}, ErrIncomplete
	}
	records, warn, err := decode(q.Provider, body)
	if err != nil {
		return Observation{}, err
	}
	return compare(q, records, warn)
}

func requestParameters(q Query, c Credentials) (string, http.Header, error) {
	h := make(http.Header)
	switch q.Provider {
	case "cloudflare":
		if !cfZoneID.MatchString(q.ZoneID) || !validCredential(c.CloudflareToken) || c.PorkbunAPIKey != "" || c.PorkbunSecretKey != "" {
			return "", nil, ErrInput
		}
		values := url.Values{"name.exact": {q.Name}, "type": {q.Type}, "match": {"all"}, "per_page": {"20"}, "page": {"1"}}
		h.Set("Authorization", "Bearer "+c.CloudflareToken)
		return "https://api.cloudflare.com/client/v4/zones/" + q.ZoneID + "/dns_records?" + values.Encode(), h, nil
	case "porkbun":
		if q.ZoneID != "" || c.CloudflareToken != "" || !validCredential(c.PorkbunAPIKey) || !validCredential(c.PorkbunSecretKey) {
			return "", nil, ErrInput
		}
		endpoint := "https://api.porkbun.com/api/json/v3/dns/retrieveByNameType/" + q.Zone + "/" + q.Type
		if q.Name != q.Zone {
			endpoint += "/" + strings.TrimSuffix(q.Name, "."+q.Zone)
		}
		h.Set("X-API-Key", c.PorkbunAPIKey)
		h.Set("X-Secret-API-Key", c.PorkbunSecretKey)
		return endpoint, h, nil
	default:
		return "", nil, ErrInput
	}
}

func decode(provider string, body []byte) ([]wireRecord, bool, error) {
	switch provider {
	case "cloudflare":
		var reply struct {
			Success *bool         `json:"success"`
			Result  *[]wireRecord `json:"result"`
			Info    *struct {
				Count      *int `json:"count"`
				Page       *int `json:"page"`
				TotalCount *int `json:"total_count"`
				TotalPages *int `json:"total_pages"`
			} `json:"result_info"`
		}
		if err := json.Unmarshal(body, &reply); err != nil || reply.Success == nil {
			return nil, false, ErrIncomplete
		}
		if !*reply.Success {
			return nil, false, ErrRejected
		}
		if reply.Result == nil || reply.Info == nil || reply.Info.Count == nil || reply.Info.Page == nil || reply.Info.TotalCount == nil || reply.Info.TotalPages == nil {
			return nil, false, ErrIncomplete
		}
		n := len(*reply.Result)
		if *reply.Info.Count != n || *reply.Info.Page != 1 || *reply.Info.TotalCount != n || *reply.Info.TotalPages < 0 || *reply.Info.TotalPages > 1 || n > 0 && *reply.Info.TotalPages != 1 {
			return nil, false, ErrIncomplete
		}
		return *reply.Result, false, nil
	case "porkbun":
		var reply struct {
			Status   string        `json:"status"`
			Records  *[]wireRecord `json:"records"`
			Warnings jsonValue     `json:"warnings"`
		}
		if err := json.Unmarshal(body, &reply); err != nil || reply.Status == "" {
			return nil, false, ErrIncomplete
		}
		if reply.Status != "SUCCESS" {
			return nil, false, ErrRejected
		}
		if reply.Records == nil {
			return nil, false, ErrIncomplete
		}
		return *reply.Records, reply.Warnings.present, nil
	default:
		return nil, false, ErrInput
	}
}

// The provider advertises warnings as text or an array. Keep only the presence
// bit; never return raw upstream warnings or copy them into an error.
type jsonValue struct{ present bool }

func (w *jsonValue) UnmarshalJSON(raw []byte) error {
	switch strings.TrimSpace(string(raw)) {
	case "null", `""`, "[]":
		w.present = false
	default:
		w.present = true
	}
	return nil
}

func compare(q Query, records []wireRecord, warn bool) (Observation, error) {
	if len(records) > maxRecords {
		return Observation{}, ErrIncomplete
	}
	out := Observation{ProviderWarning: warn}
	var match bool
	for _, record := range records {
		ip, err := netip.ParseAddr(record.Content)
		if err != nil || strings.TrimSuffix(strings.ToLower(record.Name), ".") != q.Name || record.Type != q.Type ||
			ip.Zone() != "" || ip.Is4In6() || ip.Is4() != q.ExpectedIP.Is4() || q.Provider == "cloudflare" && record.Proxied == nil {
			return Observation{}, ErrIncomplete
		}
		match = match || ip == q.ExpectedIP
		out.Proxied = out.Proxied || q.Provider == "cloudflare" && *record.Proxied
	}
	switch {
	case len(records) == 0:
		out.Status = "not_found"
	case len(records) > 1:
		out.Status = "multiple"
	case match:
		out.Status = "match"
	default:
		out.Status = "different"
	}
	return out, nil
}

func validQuery(q Query) bool {
	base := q.Name
	if q.Provider == "cloudflare" && q.Type == "A" && len(q.Name) <= 253 {
		base = strings.TrimPrefix(q.Name, "*.")
	}
	if !validName(q.Zone) || !validName(base) || q.Name != q.Zone && !strings.HasSuffix(q.Name, "."+q.Zone) {
		return false
	}
	ip := q.ExpectedIP
	if !ip.IsValid() || ip.Is4In6() || ip.Zone() != "" || !ip.IsGlobalUnicast() {
		return false
	}
	return q.Type == "A" && ip.Is4() || q.Type == "AAAA" && ip.Is6()
}

func validName(value string) bool {
	if len(value) > 253 || !strings.Contains(value, ".") {
		return false
	}
	if _, err := netip.ParseAddr(value); err == nil {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validCredential(value string) bool {
	if len(value) == 0 || len(value) > 512 {
		return false
	}
	for i := range len(value) {
		if value[i] < '!' || value[i] > '~' {
			return false
		}
	}
	return true
}
