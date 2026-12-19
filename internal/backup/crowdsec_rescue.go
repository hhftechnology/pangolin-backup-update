package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const CrowdSecRescueImage = "docker.io/crowdsecurity/crowdsec:v1.8.3@sha256:37c8e8120838a18e1e27e1cd175764018143121972f3934ae801129fcc3c3c42"
const CrowdSecRescueDB = "crowdsec.db"
const archivedCrowdSecDB = "crowdsec/data/" + CrowdSecRescueDB

func stageCrowdSecDB(ctx context.Context, extracted, project string, manifest Manifest) error {
	hasDB := false
	for _, entry := range manifest.Entries {
		switch entry.Path {
		case archivedCrowdSecDB:
			hasDB = !entry.Directory && entry.Size >= 100 && entry.Size <= 64<<20
		case archivedCrowdSecDB + "-wal", archivedCrowdSecDB + "-shm", archivedCrowdSecDB + "-journal":
			return errors.New("the CrowdSec rehearsal requires a clean standalone SQLite database")
		}
	}
	if !hasDB {
		return errors.New("the archive is missing a bounded CrowdSec SQLite database")
	}
	path := filepath.Join(extracted, filepath.FromSlash(archivedCrowdSecDB))
	if err := validateSQLiteSource(path); err != nil {
		return errors.New("the archived CrowdSec database is not a regular standalone SQLite file")
	}
	if err := checkSQLiteIntegrity(ctx, path); err != nil {
		return fmt.Errorf("verify archived CrowdSec SQLite: %w", err)
	}
	if err := os.Rename(path, filepath.Join(project, CrowdSecRescueDB)); err != nil {
		return fmt.Errorf("stage verified CrowdSec rehearsal database: %w", err)
	}
	return nil
}

func crowdSecRescueService() map[string]any {
	return map[string]any{
		"image": CrowdSecRescueImage, "pull_policy": "never", "user": "0:0",
		"logging":  map[string]string{"driver": "none"},
		"cap_drop": []string{"ALL"}, "security_opt": []string{"no-new-privileges:true"},
		"networks":   []string{"rehearsal"},
		"tmpfs":      []string{"/etc/crowdsec:rw,noexec,nosuid,nodev,mode=0700,size=64m", "/var/lib/crowdsec/data:rw,noexec,nosuid,nodev,mode=0700,size=128m"},
		"entrypoint": []string{"/bin/sh", "-ec"},
		"command": []string{`for attempt in $$(seq 1 60); do
  [ ! -s /var/lib/crowdsec/data/crowdsec.db ] || break
  sleep 1
done
[ -s /var/lib/crowdsec/data/crowdsec.db ]
umask 077
rsync -a /staging/etc/crowdsec/ /etc/crowdsec/
yq e -i 'del(.api.server.online_client) | .prometheus.enabled = false | .db_config.use_wal = false' /etc/crowdsec/config.yaml
exec crowdsec -c /etc/crowdsec/config.yaml -no-cs`},
	}
}
