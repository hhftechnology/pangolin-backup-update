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
