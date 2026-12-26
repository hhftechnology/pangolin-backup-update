package hostops

import (
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
)

// The pre-update snapshot and the host probe judge CrowdSec's links with the
// same Python block, so a host that the check passes is one the update can
// snapshot.
func TestUpgradeSharesTheProbeStockLinkRule(t *testing.T) {
	block := func(s string) string {
		begin, end := strings.Index(s, "# stock-links:begin"), strings.Index(s, "# stock-links:end")
		if begin < 0 || end < begin {
			t.Fatal("no stock-links block")
		}
		return s[begin:end]
	}
	if block(UpgradeScript) != block(hostcheck.StockConfigLinksProgram) {
		t.Fatal("upgrade.py and the probe have different stock-links blocks")
	}
}
