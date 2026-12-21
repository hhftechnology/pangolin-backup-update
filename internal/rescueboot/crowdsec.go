package rescueboot

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

type CrowdSecFixture struct {
	BouncerKey string `json:"bouncerKey"`
	DeniedIP   string `json:"deniedIp"`
	UnlistedIP string `json:"unlistedIp"`
}

const invalidBouncerKey = "pabu-invalid-crowdsec-fixture-key"

var bouncerKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_+/=-]{16,128}$`)

func (f CrowdSecFixture) valid() bool {
	if !bouncerKeyPattern.MatchString(f.BouncerKey) || f.BouncerKey == invalidBouncerKey || f.DeniedIP == f.UnlistedIP {
		return false
	}
	for _, value := range []string{f.DeniedIP, f.UnlistedIP} {
		ip, err := netip.ParseAddr(value)
		if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.String() != value {
			return false
		}
	}
	return true
}

func stageCrowdSec(ctx context.Context, root string, compose composeCall) error {
	db, err := os.Open(filepath.Join(root, backup.CrowdSecRescueDB))
	if err != nil {
		return errors.New("could not open the verified local CrowdSec database")
	}
	_, writeErr := compose(ctx, 20*time.Second, db, "exec", "-T", "crowdsec", "sh", "-ec",
		"umask 077; cat > /var/lib/crowdsec/data/pabu.pending; mv /var/lib/crowdsec/data/pabu.pending /var/lib/crowdsec/data/crowdsec.db")
	if err := errors.Join(writeErr, db.Close()); err != nil {
		return errors.New("could not stage the verified CrowdSec database in container memory")
	}
	return nil
}

func verifyCrowdSec(ctx context.Context, fixture CrowdSecFixture, compose composeCall) error {
	const endpoint = "http://crowdsec:8080/v1/decisions/stream?startup=true"
	read := func(ctx context.Context, key string, statusOnly bool) ([]byte, error) {
		args := []string{"exec", "-T", "pangolin", "curl", "-qsS", "--max-time", "4", "--max-filesize", "16384",
			"--noproxy", "*", "--header", "@-"}
		if statusOnly {
			args = append(args, "-o", "/dev/null", "-w", "%{http_code}")
		} else {
			args = append(args, "-f")
		}
		return compose(ctx, 8*time.Second, strings.NewReader("X-Api-Key: "+key+"\n"), append(args, endpoint)...)
	}
	check, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	ticker := time.NewTicker(700 * time.Millisecond)
	defer ticker.Stop()
	for check.Err() == nil {
		raw, err := read(check, fixture.BouncerKey, false)
		if err == nil {
			if err := checkCrowdSecDecisions(raw, fixture); err != nil {
				return err
			}
			status, err := read(check, invalidBouncerKey, true)
			if err != nil || (string(status) != "401" && string(status) != "403") {
				return errors.New("the isolated CrowdSec API did not reject an invalid bouncer key")
			}
			return nil
		}
		select {
		case <-check.Done():
		case <-ticker.C:
		}
	}
	return errors.New("the isolated CrowdSec API did not accept the original bouncer key before the deadline")
}

func checkCrowdSecDecisions(raw []byte, fixture CrowdSecFixture) error {
	var result struct {
		New []struct{ Scope, Value, Type string }
	}
	if len(raw) > 16<<10 || json.Unmarshal(raw, &result) != nil || len(result.New) == 0 {
		return errors.New("the isolated CrowdSec API did not return a bounded archived decision list")
	}
	unlisted, err := netip.ParseAddr(fixture.UnlistedIP)
	if err != nil {
		return errors.New("the unlisted comparison address was invalid")
	}
	found := false
	for _, decision := range result.New {
		if strings.EqualFold(decision.Scope, "ip") && decision.Value == fixture.DeniedIP && decision.Type == "ban" {
			found = true
		}
		if decision.Value == fixture.UnlistedIP {
			return errors.New("the unlisted comparison address has a CrowdSec decision")
		}
		if strings.EqualFold(decision.Scope, "range") {
			prefix, err := netip.ParsePrefix(decision.Value)
			if err != nil || prefix.Contains(unlisted) {
				return errors.New("the unlisted comparison address cannot be confirmed outside CrowdSec ranges")
			}
		}
	}
	if !found {
		return errors.New("the expected archived CrowdSec ban was not returned")
	}
	return nil
}
