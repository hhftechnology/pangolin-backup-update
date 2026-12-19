package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
	"github.com/hhftechnology/pangolin-backup-update/internal/updateplan"
)

func TestRecheckUpdateRefusesEveryIncompleteStep(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("local Docker operator workflow is Linux-only")
	}
	dir := t.TempDir()
	write := func(name, data string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	imageID := "sha256:" + strings.Repeat("1", 64)
	targetData := `{"targets":[{"container":"pangolin","expectedImageId":"` + imageID + `","targetImage":"fosrl/pangolin:1.28.4@sha256:` + strings.Repeat("2", 64) + `"}]}`
	manifest, targets := write("manifest.json", `{"containers":["pangolin"]}`), write("targets.json", targetData)
	report := serviceinventory.Report{Services: []serviceinventory.Service{{
		Container: "pangolin", ContainerID: strings.Repeat("3", 64), State: "running",
		ConfiguredImage: "fosrl/pangolin:1.28.3", ImageID: imageID,
	}}}
	initial, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	reviewed, err := updateplan.Build(initial, []byte(targetData))
	if err != nil {
		t.Fatal(err)
	}
	args := func(manifest, targets string, extra ...string) []string {
		return append([]string{"--local-docker", "--manifest", manifest, "--targets", targets, "--reviewed-sha256", reviewed.PlanSHA256}, extra...)
	}
	observe := func(context.Context, []byte) (serviceinventory.Report, error) { return report, nil }
	resolved := func(context.Context, []string, func(string) (string, bool)) ([]string, error) {
		return []string{"sha256:" + strings.Repeat("5", 64)}, nil
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	cancelling, stop := context.WithCancel(t.Context())
	defer stop()
	second := func(fail func(int) (serviceinventory.Report, error)) func(context.Context, []byte) (serviceinventory.Report, error) {
		calls := 0
		return func(context.Context, []byte) (serviceinventory.Report, error) {
			calls++
			return fail(calls)
		}
	}
	for name, run := range map[string]func() error{
		"missing manifest": func() error {
			return recheckUpdate(t.Context(), args(filepath.Join(dir, "none"), targets), io.Discard, observe, nil)
		},
		"missing targets": func() error {
			return recheckUpdate(t.Context(), args(manifest, filepath.Join(dir, "none")), io.Discard, observe, nil)
		},
		"observation failed": func() error {
			return recheckUpdate(t.Context(), args(manifest, targets), io.Discard, func(context.Context, []byte) (serviceinventory.Report, error) {
				return serviceinventory.Report{}, errors.New("docker unavailable")
			}, nil)
		},
		"targets are not a plan": func() error {
			return recheckUpdate(t.Context(), args(manifest, write("bad.json", `{"targets":[]}`)), io.Discard, observe, nil)
		},
		"canceled": func() error {
			return recheckUpdate(canceled, args(manifest, targets), io.Discard, observe, nil)
		},
		"incomplete proof": func() error {
			return recheckUpdate(t.Context(), args(manifest, targets, "--require-local-targets"), io.Discard, observe,
				func(context.Context, []string, func(string) (string, bool)) ([]string, error) { return nil, nil })
		},
		"final observation failed": func() error {
			return recheckUpdate(t.Context(), args(manifest, targets, "--require-local-targets"), io.Discard,
				second(func(n int) (serviceinventory.Report, error) {
					if n == 2 {
						return serviceinventory.Report{}, errors.New("docker went away")
					}
					return report, nil
				}), resolved)
		},
		"final observation unusable": func() error {
			return recheckUpdate(t.Context(), args(manifest, targets, "--require-local-targets"), io.Discard,
				second(func(n int) (serviceinventory.Report, error) {
					if n == 2 {
						return serviceinventory.Report{}, nil
					}
					return report, nil
				}), resolved)
		},
		"canceled while resolving": func() error {
			return recheckUpdate(cancelling, args(manifest, targets, "--require-local-targets"), io.Discard, observe,
				func(ctx context.Context, refs []string, official func(string) (string, bool)) ([]string, error) {
					stop()
					return resolved(ctx, refs, official)
				})
		},
	} {
		if err := run(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
