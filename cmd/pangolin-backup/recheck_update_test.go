package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
	"github.com/hhftechnology/pangolin-backup-update/internal/updateplan"
)

func TestRecheckUpdateRequiresFreshMatchingObservationAndNeverApplies(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("local Docker operator workflow is Linux-only")
	}
	dir := t.TempDir()
	manifest := filepath.Join(dir, "manifest.json")
	targets := filepath.Join(dir, "targets.json")
	const enrollment = `{"containers":["pangolin"]}`
	imageID := "sha256:" + strings.Repeat("1", 64)
	targetData := []byte(`{"targets":[{"container":"pangolin","expectedImageId":"` + imageID + `","targetImage":"fosrl/pangolin:1.28.4@sha256:` + strings.Repeat("2", 64) + `"}]}`)
	if err := os.WriteFile(manifest, []byte(enrollment), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targets, targetData, 0600); err != nil {
		t.Fatal(err)
	}
	report := serviceinventory.Report{Services: []serviceinventory.Service{{
		Container: "pangolin", ContainerID: strings.Repeat("3", 64), State: "running",
		ConfiguredImage: "fosrl/pangolin:1.28.3", ImageID: imageID,
	}}}
	initial, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	reviewed, err := updateplan.Build(initial, targetData)
	if err != nil || reviewed.PlanSHA256 == "" {
		t.Fatalf("initial plan: %+v %v", reviewed, err)
	}
	args := []string{"--local-docker", "--manifest", manifest, "--targets", targets, "--reviewed-sha256", reviewed.PlanSHA256}
	var out bytes.Buffer
	calls := 0
	observe := func(_ context.Context, enrolled []byte) (serviceinventory.Report, error) {
		calls++
		if string(enrolled) != enrollment {
			t.Fatal("unexpected enrollment")
		}
		return report, nil
	}
	if err := recheckUpdate(t.Context(), args[1:], &out, observe, nil); err == nil || calls != 0 || out.Len() != 0 {
		t.Fatalf("recheck without explicit permission: %s, %v", &out, err)
	}
	invalid := append([]string(nil), args...)
	invalid[len(invalid)-1] = strings.Repeat("G", 64)
	if err := recheckUpdate(t.Context(), invalid, &out, observe, nil); err == nil || calls != 0 || out.Len() != 0 {
		t.Fatalf("recheck accepted malformed fingerprint: %s, %v", &out, err)
	}
	for _, state := range []string{"running", "unavailable"} {
		report.Services[0].State = state
		report.Services[0].ContainerID = strings.Repeat("4", 64)
		if err := recheckUpdate(t.Context(), args, &out, observe, nil); err == nil || out.Len() != 0 {
			t.Fatalf("drift did not fail closed: %s, %v", &out, err)
		}
	}
	report.Services[0].State = "running"
	report.Services[0].ContainerID = strings.Repeat("3", 64)
	if err := recheckUpdate(t.Context(), args, &out, observe, nil); err != nil || calls != 3 {
		t.Fatalf("matching recheck failed: %s, %v", &out, err)
	}
	var result updateplan.Preview
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || !result.DryRun || result.CanApply || result.PlanSHA256 != reviewed.PlanSHA256 {
		t.Fatalf("unexpected result: %+v, %v", result, err)
	}
	out.Reset()
	required := append(args, "--require-local-targets")
	targetID := "sha256:" + strings.Repeat("5", 64)
	resolve := func(_ context.Context, images []string, official func(string) (string, bool)) ([]string, error) {
		if len(images) != 1 {
			t.Fatalf("wrong local targets: %v", images)
		}
		if repo, ok := official(images[0]); !ok || repo != "fosrl/pangolin" {
			t.Fatalf("target was not validated: %q", images[0])
		}
		return []string{targetID}, nil
	}
	fail := func(context.Context, []string, func(string) (string, bool)) ([]string, error) {
		return nil, errors.New("not locally available")
	}
	if err := recheckUpdate(t.Context(), required, &out, observe, fail); err == nil || out.Len() != 0 {
		t.Fatalf("missing target reported as confirmed: %s %v", &out, err)
	}
	drift := func(ctx context.Context, refs []string, official func(string) (string, bool)) ([]string, error) {
		report.Services[0].ContainerID = strings.Repeat("6", 64)
		return resolve(ctx, refs, official)
	}
	if err := recheckUpdate(t.Context(), required, &out, observe, drift); err == nil || out.Len() != 0 {
		t.Fatalf("intervening source drift reported as confirmed: %s %v", &out, err)
	}
	report.Services[0].ContainerID = strings.Repeat("3", 64)
	if err := recheckUpdate(t.Context(), required, &out, observe, resolve); err != nil ||
		!strings.Contains(out.String(), targetID) || !strings.Contains(out.String(), `"canApply":false`) {
		t.Fatalf("local target verification failed: %s %v", &out, err)
	}
}
