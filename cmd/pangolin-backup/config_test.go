package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// F01: check-config and startup share one validator. Every malformed value
// below must stop both, and none may fall back to a default such as
// "writable".
func TestCheckConfigMatchesStartup(t *testing.T) {
	cases := map[string][][2]string{
		"read-only true":            {{"PABU_READ_ONLY", "true"}},
		"read-only yes":             {{"PABU_READ_ONLY", "yes"}},
		"read-only 2":               {{"PABU_READ_ONLY", "2"}},
		"read-only padded":          {{"PABU_READ_ONLY", " 1"}},
		"read-only off":             {{"PABU_READ_ONLY", "off"}},
		"private bind true":         {{"PABU_ALLOW_PRIVATE_BIND", "true"}},
		"generate token yes":        {{"PABU_GENERATE_OPERATOR_TOKEN", "yes"}},
		"catch-up true":             {{"PABU_BACKUP_CATCHUP", "true"}},
		"pause switch on":           {{"PABU_BACKUP_ALLOW_OPERATOR_PAUSE", "on"}},
		"schedule switch Y":         {{"PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE", "Y"}},
		"notification dns true":     {{"PABU_NOTIFICATION_ALLOW_DNS", "true"}},
		"release check maybe":       {{"PABU_CONTROLLER_RELEASE_CHECK", "maybe"}},
		"move modes":                {{"PABU_MOVE_MODES", "automatic,teleport"}},
		"move checks":               {{"PABU_MOVE_CHECKS", "{not json"}},
		"move checks no routes":     {{"PABU_MOVE_CHECKS", `{"dashboard":"pangolin.example.com","routes":[]}`}},
		"ssh enrollments":           {{"PABU_SSH_ENROLLMENTS", "{broken"}},
		"ssh secret dir":            {{"PABU_SSH_SECRET_DIR", "relative/dir"}},
		"dns enrollments":           {{"PABU_DNS_READ_ENROLLMENTS", `[{"zone":"x"}]`}},
		"capture timeout":           {{"PABU_CAPTURE_TIMEOUT", "1s"}},
		"archive size":              {{"PABU_MAX_ARCHIVE_MB", "lots"}},
		"stage without vault":       {{"PABU_ARCHIVE_STAGE_ID", "manual"}},
		"auto update version":       {{"PABU_AUTO_UPDATE_INSTALLED_VERSION", "latest"}},
		"update snapshot":           {{"PABU_UPDATE_SNAPSHOT", "relative.json"}},
		"notification plain http":   {{"PABU_NOTIFICATION_HTTPS_URL", "http://hooks.example.com/x"}, {"PABU_NOTIFICATION_ALLOW_DNS", "1"}},
		"notification no pin":       {{"PABU_NOTIFICATION_HTTPS_URL", "https://hooks.example.com/x"}},
		"notification bad preset":   {{"PABU_NOTIFICATION_HTTPS_URL", "https://hooks.example.com/x"}, {"PABU_NOTIFICATION_ALLOW_DNS", "1"}, {"PABU_NOTIFICATION_PRESET", "pager"}},
		"notification egress":       {{"PABU_NOTIFICATION_HTTPS_URL", "https://hooks.example.com/x"}, {"PABU_NOTIFICATION_ALLOW_DNS", "1"}, {"PABU_EGRESS_PROXY", "http://proxy:3128"}},
		"auto quarantine yes":       {{"PABU_ARCHIVE_AUTO_QUARANTINE", "yes"}},
		"audit retention":           {{"PABU_AUDIT_RETENTION", "many"}},
		"trusted proxies unbounded": {{"PABU_TRUSTED_PROXIES", "0.0.0.0/0"}},
		"backup schedule weekdays":  {{"PABU_BACKUP_TIME", "02:00"}, {"PABU_BACKUP_TIMEZONE", "UTC"}, {"PABU_BACKUP_WEEKDAYS", "Funday"}},
		"audit retention too small": {{"PABU_AUDIT_RETENTION", "1"}},
		"audit retention too large": {{"PABU_AUDIT_RETENTION", "20000"}},
		"ui directory missing":      {{"PABU_UI_DIRECTORY", "/nonexistent/pabu-ui"}},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			controllerEnv(t)
			for _, kv := range env {
				t.Setenv(kv[0], kv[1])
			}
			var out bytes.Buffer
			checkErr := checkConfigCommand(&out)
			if checkErr == nil || strings.Contains(out.String(), "Configuration valid") {
				t.Fatalf("check-config accepted %v: %q", env, out.String())
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			runErr := run(ctx)
			if runErr == nil {
				t.Fatalf("controller started with %v", env)
			}
			if !strings.Contains(runErr.Error(), checkErr.Error()) {
				t.Fatalf("startup and check-config disagree:\n run: %v\n check: %v", runErr, checkErr)
			}
		})
	}
}

func TestEnvFlagIsStrict(t *testing.T) {
	for value, want := range map[string]bool{"": false, "0": false, "1": true} {
		t.Setenv("PABU_TEST_FLAG", value)
		if got, err := envFlag("PABU_TEST_FLAG"); err != nil || got != want {
			t.Fatalf("%q: %v %v", value, got, err)
		}
	}
	for _, bad := range []string{"true", "false", "yes", "no", "on", "off", "TRUE", " 1", "1 ", "01", "-1"} {
		t.Setenv("PABU_TEST_FLAG", bad)
		if _, err := envFlag("PABU_TEST_FLAG"); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if err := os.Unsetenv("PABU_TEST_FLAG"); err != nil {
		t.Fatal(err)
	}
	if got, err := envFlag("PABU_TEST_FLAG"); err != nil || got {
		t.Fatalf("unset: %v %v", got, err)
	}
}

// A valid read-only switch is reported by check-config and starts a
// controller that reports read-only and refuses changes.
func TestReadOnlyStartsReadOnly(t *testing.T) {
	addr, _ := controllerEnv(t)
	t.Setenv("PABU_READ_ONLY", "1")
	var out bytes.Buffer
	if err := checkConfigCommand(&out); err != nil || out.String() != "Configuration valid\nMode: read-only\n" {
		t.Fatalf("check-config: %v %q", err, out.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("shutdown: %v", err)
		}
	}()
	client := &http.Client{Timeout: 3 * time.Second}
	request := func(method, path, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("operator", strings.Repeat("b", 48))
		req.Header.Set("Origin", "http://"+addr)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return nil
		}
		return res
	}
	deadline := time.Now().Add(10 * time.Second)
	var res *http.Response
	for {
		if res = request(http.MethodGet, "/api/v1/session", ""); res != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("controller did not start")
		}
		time.Sleep(25 * time.Millisecond)
	}
	var session struct {
		ReadOnly bool `json:"readOnly"`
	}
	err := json.NewDecoder(res.Body).Decode(&session)
	_ = res.Body.Close()
	if err != nil || res.StatusCode != http.StatusOK || !session.ReadOnly {
		t.Fatalf("session %d %+v %v", res.StatusCode, session, err)
	}
	put := request(http.MethodPut, "/api/v1/settings", `{"project":"other"}`)
	if put == nil {
		t.Fatal("settings request failed")
	}
	_ = put.Body.Close()
	if put.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only controller accepted a settings change: %d", put.StatusCode)
	}
}

func TestHTTPSOriginWithoutProxyWarning(t *testing.T) {
	for _, tc := range []struct {
		origin  string
		proxies int
		warn    bool
	}{
		{"https://192.168.1.10:8443", 0, true},
		{" HTTPS://backup.example.ts.net", 0, true},
		{"https://192.168.1.10:8443", 1, false},
		{"http://127.0.0.1:8088", 0, false},
		{"", 0, false},
	} {
		got := httpsOriginWithoutProxyWarning(tc.origin, tc.proxies)
		if (got != "") != tc.warn || tc.warn && !strings.Contains(got, "PABU_TRUSTED_PROXIES") {
			t.Errorf("origin %q with %d proxies: warning %q", tc.origin, tc.proxies, got)
		}
	}
}
