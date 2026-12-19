package updateplan

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
)

func TestPreviewIsSelectiveAndNeverGrantsApply(t *testing.T) {
	hash := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
	source, next := "fosrl/pangolin:1.28.3@"+hash("a"), "docker.io/fosrl/pangolin:1.28.4@"+hash("b")
	observations := []serviceinventory.Service{
		{Container: "pg-web", State: "running", ConfiguredImage: source, ImageID: hash("c")},
		{Container: "pg-edge", State: "running", ConfiguredImage: "traefik:v3.8.2", ImageID: hash("d")},
	}
	encode := func(value any) []byte {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	report := encode(serviceinventory.Report{Services: observations})
	build := func(target Target) Preview {
		t.Helper()
		result, err := Build(report, encode(map[string][]Target{"targets": {target}}))
		if err != nil {
			t.Fatal(err)
		}
		if !result.DryRun || result.CanApply || len(result.Changes) != 1 || len(result.RequiredBeforeApply) < 3 {
			t.Fatalf("unsafe or unselected plan: %+v", result)
		}
		return result
	}
	target := Target{Container: "pg-web", ExpectedImageID: hash("c"), TargetImage: next}
	match := build(target)
	if match.Changes[0].Status != "review_required" || match.Changes[0].SourceImageID != hash("c") ||
		match.Changes[0].SourceImage != "docker.io/"+source || match.Changes[0].TargetImage != next {
		t.Fatalf("did not preserve exact reviewed identities: %+v", match.Changes)
	}
	target.TargetImage = "docker.io/" + source
	if got := build(target).Changes[0].Status; got != "unchanged" {
		t.Errorf("same pinned target: %s", got)
	}
	target.TargetImage = "traefik:v3.8.2@" + hash("b")
	if got := build(target).Changes[0].Status; got != "held_repository_changed" {
		t.Errorf("changed repository: %s", got)
	}
	target.ExpectedImageID = hash("e")
	if got := build(target).Changes[0].Status; got != "held_current_image_changed" {
		t.Errorf("drifted image: %s", got)
	}
	target.ExpectedImageID = hash("c")
	observations[0].State = "exited"
	report = encode(serviceinventory.Report{Services: observations})
	if got := build(target).Changes[0].Status; got != "held_incomplete_observation" {
		t.Errorf("non-running source: %s", got)
	}
	for _, invalid := range []Target{
		{Container: "unrelated", ExpectedImageID: hash("c"), TargetImage: next},
		{Container: "pg-web", ExpectedImageID: hash("c"), TargetImage: "fosrl/pangolin:1.28.4"},
		{Container: "pg-web", ExpectedImageID: hash("c"), TargetImage: "unapproved.test/fosrl/pangolin:1.28.4@" + hash("b")},
	} {
		if _, err := Build(report, encode(map[string][]Target{"targets": {invalid}})); err == nil {
			t.Errorf("accepted unreviewable target: %s", invalid.Container)
		}
	}
}

func TestPlanFingerprintBindsExactSelectionAndContainerInstance(t *testing.T) {
	id := func(ch string) string { return strings.Repeat(ch, 64) }
	current := "fosrl/pangolin:1.28.3@sha256:" + id("a")
	next := "fosrl/pangolin:1.28.4@sha256:" + id("b")
	a := serviceinventory.Service{Container: "pangolin-a", ContainerID: id("c"), State: "running", ConfiguredImage: current, ImageID: "sha256:" + id("e")}
	b := serviceinventory.Service{Container: "pangolin-b", ContainerID: id("d"), State: "running", ConfiguredImage: current, ImageID: "sha256:" + id("e")}
	ta := Target{Container: a.Container, ExpectedImageID: a.ImageID, TargetImage: next}
	tb := Target{Container: b.Container, ExpectedImageID: b.ImageID, TargetImage: current}
	fingerprint := func(services []serviceinventory.Service, targets ...Target) string {
		t.Helper()
		inventory, err := json.Marshal(serviceinventory.Report{Services: services})
		if err != nil {
			t.Fatal(err)
		}
		selection, err := json.Marshal(map[string][]Target{"targets": targets})
		if err != nil {
			t.Fatal(err)
		}
		preview, err := Build(inventory, selection)
		if err != nil || preview.CanApply || !preview.DryRun {
			t.Fatalf("invalid preview: %+v; %v", preview, err)
		}
		return preview.PlanSHA256
	}
	base := fingerprint([]serviceinventory.Service{a, b}, ta, tb)
	if !digestPattern.MatchString("sha256:"+base) || base != fingerprint([]serviceinventory.Service{b, a}, tb, ta) {
		t.Fatal("review fingerprint missing or sensitive to ordering")
	}
	ta.TargetImage = "docker.io/" + next
	if base != fingerprint([]serviceinventory.Service{a, b}, ta, tb) {
		t.Fatal("canonical alias changed fingerprint")
	}
	ta.TargetImage = "fosrl/pangolin:1.28.5@sha256:" + id("f")
	if base == fingerprint([]serviceinventory.Service{a, b}, ta, tb) {
		t.Fatal("changed target retained fingerprint")
	}
	ta.TargetImage = next
	if base == fingerprint([]serviceinventory.Service{a, b}, ta) {
		t.Fatal("changed selection retained fingerprint")
	}
	a.ContainerID = id("a")
	if base == fingerprint([]serviceinventory.Service{a, b}, ta, tb) {
		t.Fatal("same-name container replacement retained fingerprint")
	}
	for _, missing := range []string{"", "abc123", b.ContainerID} {
		a.ContainerID = missing
		if fingerprint([]serviceinventory.Service{a, b}, ta, tb) != "" {
			t.Fatal("incomplete or repeated instance produced a fingerprint")
		}
	}
	a.ContainerID = id("c")
	a.ImageID = "sha256:" + id("f")
	if fingerprint([]serviceinventory.Service{a, b}, ta, tb) != "" {
		t.Fatal("drifted source produced a fingerprint")
	}
	ta.ExpectedImageID = a.ImageID
	if base == fingerprint([]serviceinventory.Service{a, b}, ta, tb) {
		t.Fatal("changed expected local image retained fingerprint")
	}
	if fingerprint([]serviceinventory.Service{a, b}, tb) != "" {
		t.Fatal("no-op proposal produced a fingerprint")
	}
}
