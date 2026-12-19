//go:build linux

package controller

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// gateSettings answers the migration gate's settings reads in order, so a
// test can fail or change one of them.
type gateSettings struct {
	SettingsStore
	calls   int
	fail    int
	changed int
}

func (g *gateSettings) Get(ctx context.Context) (state.Settings, error) {
	g.calls++
	saved, err := g.SettingsStore.Get(ctx)
	if g.calls == g.fail {
		return state.Settings{}, errors.New("settings unavailable")
	}
	if g.calls == g.changed {
		saved.Project = "another-project"
	}
	return saved, err
}

func TestMigrationGateRefusesUnreadableOrChangedProject(t *testing.T) {
	f := newMigrationFlow(t)
	real := f.e.settings.db
	for name, c := range map[string]struct {
		settings gateSettings
		status   int
	}{
		"first read fails":   {gateSettings{fail: 1}, 503},
		"second read fails":  {gateSettings{fail: 2}, 503},
		"project was edited": {gateSettings{changed: 2}, 409},
	} {
		t.Run(name, func(t *testing.T) {
			settings := c.settings
			settings.SettingsStore = real
			f.e.settings.db = &settings
			defer func() { f.e.settings.db = real }()
			readGate(t, f, c.status)
		})
	}
	readGate(t, f, 200)
}

func TestMigrationGateReportsAMissingVault(t *testing.T) {
	f := newMigrationFlow(t)
	vault := f.e.archive.config.VaultDirectory
	if err := os.Rename(vault, vault+".moved"); err != nil {
		t.Fatal(err)
	}
	readGate(t, f, 503)
	if err := os.Rename(vault+".moved", vault); err != nil {
		t.Fatal(err)
	}
	readGate(t, f, 200)
}
