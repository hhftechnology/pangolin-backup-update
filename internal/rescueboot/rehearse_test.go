package rescueboot

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestSQLiteRehearsalRestartsFromTheSameArchiveAndNeverApplies(t *testing.T) {
	expected, account := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, mode := range []string{"success", "failed target", "wrong proof"} {
		t.Run(mode, func(t *testing.T) {
			archive := strings.NewReader("one archive")
			var actual []string
			report, err := rehearse(t.Context(), archive, "private identity input", expected, account,
				func(_ context.Context, input io.Reader, _ string, gotDigest, gotAccount, image string) (Report, error) {
					actual = append(actual, image)
					raw, err := io.ReadAll(input)
					if err != nil || string(raw) != "one archive" || gotDigest != expected || gotAccount != account {
						t.Fatal("proof did not start at the original archive with bound digests")
					}
					if image == Image && mode == "failed target" {
						return Report{}, errors.New("target did not start")
					}
					if image == Image && mode == "wrong proof" {
						gotDigest = strings.Repeat("c", 64)
					}
					return Report{ArchiveSHA256: gotDigest, Image: image, SetupComplete: true, AccountPresent: true}, nil
				})
			if mode != "success" {
				if err == nil || report != (Rehearsal{}) || !slices.Equal(actual, []string{previousImage, Image}) {
					t.Fatalf("failure produced evidence or continued: %+v %v %v", report, err, actual)
				}
				return
			}
			if err != nil || !slices.Equal(actual, []string{previousImage, Image, previousImage}) ||
				report.ArchiveSHA256 != expected || report.SourceImage != previousImage || report.TargetImage != Image ||
				!report.SourceBoot || !report.TargetBoot || !report.RollbackBoot || report.CanApply {
				t.Fatalf("unexpected rehearsal result: %+v %v %v", report, err, actual)
			}
		})
	}
}
