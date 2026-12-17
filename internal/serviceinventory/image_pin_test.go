package serviceinventory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestMatchesOnlyTheConfiguredPinAndRepository(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	want := "sha256:" + strings.Repeat("b", 64)
	diff := "sha256:" + strings.Repeat("c", 64)
	for _, c := range []struct {
		observedID string
		references []string
		status     string
	}{
		{id, []string{"private.example.com/library/traefik@" + want}, "not_confirmed"},
		{id, []string{"traefik@" + diff, "other/traefik@" + want}, "not_confirmed"},
		{id, []string{"traefik@" + diff, "docker.io/library/traefik@" + want}, "matched"},
		{diff, []string{"traefik@" + want}, "unavailable"},
		{id, []string{"limit-exceeded"}, "unavailable"},
	} {
		data, err := json.Marshal(map[string]any{"id": c.observedID, "repoDigests": c.references})
		if err != nil {
			t.Fatal(err)
		}
		got := matchLocalPin(data, id, "library/traefik", want)
		if got.State != c.status || (got.State == "matched" && got.Digest != want) || (got.State != "matched" && got.Digest != "") {
			t.Fatalf("wrong observed pin: %+v", got)
		}
	}
}

func TestObserveLocalPinRejectsRecreatedContainer(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	digest := "sha256:" + strings.Repeat("b", 64)
	container := Service{Container: "edge", ContainerID: strings.Repeat("c", 64), ImageID: id, ConfiguredImage: "traefik:3.8.2@" + digest, State: "running"}
	imageCalls := 0
	images := func(_ context.Context, observed string) ([]byte, error) {
		imageCalls++
		if observed != id {
			return nil, errors.New("not exact ID")
		}
		return []byte(`{"id":"` + id + `","repoDigests":["traefik@` + digest + `"]}`), nil
	}
	official := func(string) (string, bool) { return "library/traefik", true }
	report, err := addLocalPins(t.Context(), Report{Services: []Service{container}}, official, func(context.Context, string) ([]byte, error) {
		return []byte(`{"name":"/edge","containerId":"` + strings.Repeat("d", 64) + `","configuredImage":"` +
			container.ConfiguredImage + `","imageId":"` + id + `","state":"running"}`), nil
	}, images)
	if err != nil || report.Services[0].State != "unavailable" || report.Services[0].LocalPin.State != "observation_changed" ||
		report.Services[0].LocalPin.Digest != "" || report.Services[0].ConfiguredImage != "" {
		t.Fatalf("stale data was retained: %+v %v", report, err)
	}
	container.ConfiguredImage = "traefik:3.8.2"
	unpinned, err := addLocalPins(t.Context(), Report{Services: []Service{container}}, official, nil, images)
	if err != nil || unpinned.Services[0].LocalPin.State != "not_pinned" || imageCalls != 1 {
		t.Fatalf("probed or accepted an unpinned tag: %+v %v %d", unpinned, err, imageCalls)
	}
}
