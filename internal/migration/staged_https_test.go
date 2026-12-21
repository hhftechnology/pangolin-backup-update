//go:build linux

package migration

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

func TestStagedHTTPSRequiresTrustedHostnameAndRestoredMarker(t *testing.T) {
	const hostname = "pangolin.fixture.test"
	const marker = "restored marker from a disposable fixture"
	source, target := t.TempDir(), filepath.Join(t.TempDir(), "restored")
	if err := os.WriteFile(filepath.Join(source, "marker"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	var encrypted bytes.Buffer
	if _, err := backup.CreateEncrypted(&encrypted, source, backup.DefaultLimits(), identity.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.RestoreEncrypted(&encrypted, target, backup.DefaultLimits(), identity.String()); err != nil {
		t.Fatal(err)
	}
	var unplannedRequests atomic.Int64
	var needsSetup atomic.Bool
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.TLS.ServerName != hostname || !strings.HasPrefix(r.Host, hostname+":") ||
			r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/marker":
			http.ServeFile(w, r, filepath.Join(target, "marker"))
		case "/api/v1/":
			if _, err := io.WriteString(w, `{"message":"Healthy"}`); err != nil {
				t.Error(err)
			}
		case "/api/v1/auth/initial-setup-complete":
			reply := `{"success":true,"data":{"complete":true}}`
			if needsSetup.Load() {
				reply = `{"success":true,"data":{"complete":false}}`
			}
			if _, err := io.WriteString(w, reply); err != nil {
				t.Error(err)
			}
		case "/first-run":
			if _, err := io.WriteString(w, "initial setup"); err != nil {
				t.Error(err)
			}
		case "/redirect":
			http.Redirect(w, r, "/not-planned", http.StatusFound)
		case "/large":
			w.Header().Set("Content-Length", strconv.Itoa(maxMarkerBytes+1))
			if _, err := io.WriteString(w, strings.Repeat("x", maxMarkerBytes+1)); err != nil {
				t.Error(err)
			}
		default:
			unplannedRequests.Add(1)
			http.NotFound(w, r)
		}
	}))
	signingKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{hostname},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, BasicConstraintsValid: true, IsCA: true,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, signingKey.Public(), signingKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: signingKey}}}
	srv.StartTLS()
	defer srv.Close()

	// These unusable proxy settings show that this check connects directly,
	// regardless of environment. The .test hostname is never resolved.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")
	digest := sha256.Sum256([]byte(marker))
	check := StagedHTTPSCheck{
		Hostname: hostname, Endpoint: netip.MustParseAddrPort(srv.Listener.Addr().String()),
		Path: "/marker", SHA256: hex.EncodeToString(digest[:]), Roots: roots,
	}
	if err := VerifyStagedHTTPS(t.Context(), check); err != nil {
		t.Fatalf("known staged HTTPS route did not verify: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*StagedHTTPSCheck)
	}{
		{"different hostname", func(c *StagedHTTPSCheck) { c.Hostname = "other.fixture.test" }},
		{"untrusted certificate", func(c *StagedHTTPSCheck) { c.Roots = x509.NewCertPool() }},
		{"first run response", func(c *StagedHTTPSCheck) { c.Path = "/first-run" }},
		{"HTTP redirect", func(c *StagedHTTPSCheck) { c.Path = "/redirect" }},
		{"oversized response", func(c *StagedHTTPSCheck) { c.Path = "/large" }},
		{"URL not hostname", func(c *StagedHTTPSCheck) { c.Hostname = "https://" + hostname }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := check
			tc.edit(&input)
			if err := VerifyStagedHTTPS(t.Context(), input); err == nil {
				t.Fatal("unsafe result accepted as staged proof")
			}
		})
	}
	if err := ProbeStagedPangolin(t.Context(), hostname, check.Endpoint, roots); err != nil {
		t.Fatalf("configured Pangolin probe failed: %v", err)
	}
	needsSetup.Store(true)
	if err := ProbeStagedPangolin(t.Context(), hostname, check.Endpoint, roots); err == nil {
		t.Fatal("healthy first-run Pangolin accepted as prepared")
	}
	if err := ProbeStagedPangolin(t.Context(), "other.fixture.test", check.Endpoint, roots); err == nil {
		t.Fatal("Pangolin probe accepted the wrong hostname")
	}
	if n := unplannedRequests.Load(); n != 0 {
		t.Fatalf("contacted %d unplanned routes", n)
	}
}
