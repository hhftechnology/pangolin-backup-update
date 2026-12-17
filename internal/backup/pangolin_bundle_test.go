package backup

import "testing"

func TestCheckPreparedManifest(t *testing.T) {
	valid := []Entry{{Path: "compose.yaml", Size: 9}, {Path: "config/config.yml", Size: 11}, {Path: "config/crowdsec/db/crowdsec.db", Size: 40}}
	if err := checkPreparedManifest(Manifest{Entries: valid}); err != nil {
		t.Fatal(err)
	}
	for _, extra := range []Entry{
		{Path: "docker-compose.yml", Size: 1},
		{Path: "config/db", Directory: true},
		{Path: "config/db/db.sqlite", Size: 99},
		{Path: "config/crowdsec/db/crowdsec.db-wal", Size: 40},
		{Path: "config/crowdsec/db/crowdsec.db-shm", Size: 40},
		{Path: "config/crowdsec/db/crowdsec.db-journal", Size: 40},
	} {
		all := append(append([]Entry(nil), valid...), extra)
		if err := checkPreparedManifest(Manifest{Entries: all}); err == nil {
			t.Errorf("accepted %s", extra.Path)
		}
	}
	if err := checkPreparedManifest(Manifest{Entries: valid[:1]}); err == nil {
		t.Fatal("accepted absent config")
	}
}
