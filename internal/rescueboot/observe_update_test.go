//go:build linux

package rescueboot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeImageInspect answers "docker image inspect" for the two pinned images.
// source and target are the printed "{{.Id}} {{.Os}} {{.Architecture}}"
// lines; an empty one makes that image missing.
func fakeImageInspect(t *testing.T, source, target string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "docker")
	script := `#!/bin/sh
shift 3
for last; do :; done
case "$last" in
'` + previousImage + `') [ -n '` + source + `' ] || exit 1; echo '` + source + `' ;;
'` + Image + `') [ -n '` + target + `' ] || exit 1; echo '` + target + `' ;;
*) exit 2 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	useFakeDocker(t, bin)
}

func TestObserveSQLiteUpdateNeedsBothPinnedImages(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the rehearsal refuses root")
	}
	sourceID := "sha256:" + strings.Repeat("1", 64)
	targetID := "sha256:" + strings.Repeat("2", 64)
	enrollment := []byte(`{"containers":["pangolin"]}`)
	for name, images := range map[string][2]string{
		"no source image":   {"", targetID + " linux amd64"},
		"no target image":   {sourceID + " linux amd64", ""},
		"arm source image":  {sourceID + " linux arm64", targetID + " linux amd64"},
		"windows target":    {sourceID + " linux amd64", targetID + " windows amd64"},
		"unpinned image id": {"latest linux amd64", targetID + " linux amd64"},
		"extra fields":      {sourceID + " linux amd64 extra", targetID + " linux amd64"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeImageInspect(t, images[0], images[1])
			if _, err := ObserveSQLiteUpdate(t.Context(), enrollment); err == nil ||
				!strings.Contains(err.Error(), "pinned linux/amd64 image is unavailable") {
				t.Fatalf("observed an update without both pinned images: %v", err)
			}
		})
	}
	// With both images present the check moves on to the enrolled source,
	// which this host cannot read, so the observation still stops.
	fakeImageInspect(t, sourceID+" linux amd64", targetID+" linux amd64")
	if _, err := ObserveSQLiteUpdate(t.Context(), []byte(`{"containers":[]}`)); err == nil ||
		strings.Contains(err.Error(), "pinned linux/amd64 image") {
		t.Fatalf("observation did not stop at the enrolled source: %v", err)
	}
}
