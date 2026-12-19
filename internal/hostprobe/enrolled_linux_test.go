//go:build linux

package hostprobe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnrolledReportRefusesUnsafeEnrollment(t *testing.T) {
	if _, err := EnrolledReport("something else"); err == nil {
		t.Fatal("unsupported request accepted")
	}
	if _, err := os.Stat(EnrollmentPath); os.IsNotExist(err) {
		if _, err := EnrolledReport(Protocol); err == nil || !strings.Contains(err.Error(), "open host enrollment") {
			t.Fatalf("missing enrollment: %v", err)
		}
	}
	own := filepath.Join(t.TempDir(), "pabu-host.json")
	if err := os.WriteFile(own, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(own)
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if _, err := enrolledReport(f); err == nil || !strings.Contains(err.Error(), "root-owned") {
			t.Fatalf("enrollment owned by the operator: %v", err)
		}
	} else {
		_ = f.Close()
	}
	// /etc/passwd is root-owned and not writable by others, but it is not an
	// enrollment document.
	passwd, err := os.Open("/etc/passwd")
	if err != nil {
		t.Skip("no /etc/passwd")
	}
	if _, err := enrolledReport(passwd); err == nil || !strings.Contains(err.Error(), "enrollment") {
		t.Fatalf("non-enrollment file accepted: %v", err)
	}
}
