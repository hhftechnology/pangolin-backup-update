package controller

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type moveDNS struct {
	client *http.Client
	token  string
}

type moveRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Type    string `json:"type"`
	Proxied *bool  `json:"proxied"`
}

func (c moveDNS) call(ctx context.Context, d state.Domain, id, target string, result any) bool {
	if !zoneIDPattern.MatchString(d.ZoneID) {
		return false
	}
	endpoint := "https://api.cloudflare.com/client/v4/zones/" + d.ZoneID + "/dns_records"
	method := http.MethodGet
	var body io.Reader
	if target == "" {
		endpoint += "?name=" + url.QueryEscape(d.Name) + "&per_page=100"
	} else {
		if !zoneIDPattern.MatchString(id) {
			return false
		}
		ip, err := netip.ParseAddr(target)
		if err != nil || !ip.Is4() || !publicAddress(ip) {
			return false
		}
		method = http.MethodPatch
		endpoint += "/" + id
		body = strings.NewReader(`{"content":"` + target + `"}`)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 131073))
	return err == nil && resp.StatusCode == 200 && len(b) <= 131072 && json.Unmarshal(b, result) == nil
}

func (c moveDNS) lookup(ctx context.Context, d state.Domain, expected string) string {
	var response struct {
		Success bool
		Result  []moveRecord
		Info    struct {
			Total int `json:"total_count"`
		} `json:"result_info"`
	}
	if !c.call(ctx, d, "", "", &response) || !response.Success || response.Info.Total != len(response.Result) {
		return ""
	}
	id := ""
	for _, v := range response.Result {
		if v.Name != d.Name || v.Type == "AAAA" || v.Type == "CNAME" {
			return ""
		}
		if v.Type != "A" {
			continue
		}
		if id != "" || v.Content != expected || v.Proxied == nil || *v.Proxied || !zoneIDPattern.MatchString(v.ID) {
			return ""
		}
		id = v.ID
	}
	return id
}
func (c moveDNS) change(ctx context.Context, d state.Domain, id, target string) bool {
	var reply struct {
		Success bool
		Result  moveRecord
	}
	return c.call(ctx, d, id, target, &reply) && reply.Success && reply.Result.ID == id && reply.Result.Content == target && c.lookup(ctx, d, target) == id
}

func newMoveDNS(token string) moveDNS {
	return moveDNS{&http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10},
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, token}
}
