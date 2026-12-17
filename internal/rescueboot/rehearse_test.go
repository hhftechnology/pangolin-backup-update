package rescueboot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
)

func TestRehearsalUsesSourceStateAndRestoresUntouchedBytes(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, mode := range []string{"success", "target failure", "wrong proof", "rollback failure"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			baseline := filepath.Join(root, "baseline")
			directory := filepath.Join(baseline, "config", "db")
			if err := os.MkdirAll(directory, 0700); err != nil {
				t.Fatal(err)
			}
			original := filepath.Join(directory, "db.sqlite")
			write := func(path, value string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			expect := func(path, want string) {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil || string(data) != want {
					t.Fatalf("bytes=%q err=%v, want %q", data, err, want)
				}
			}
			write(original, "archived baseline")
			calls := 0
			var source string
			report, err := rehearse(t.Context(), baseline, root, digest, func(_ context.Context, config, db, image string) (Report, error) {
				calls++
				current := digest
				switch calls {
				case 1:
					if image != previousImage {
						t.Fatal("wrong source image")
					}
					source = db
					expect(db, "archived baseline")
					write(db, "source state")
				case 2:
					if db != source || image != Image {
						t.Fatal("candidate did not boot same source DB")
					}
					expect(db, "source state")
					write(db, "candidate changed state")
					write(db+"-wal", "candidate sidecar")
					if mode == "target failure" {
						return Report{}, errors.New("target stopped")
					}
					if mode == "wrong proof" {
						current = strings.Repeat("b", 64)
					}
				case 3:
					if db == source || image != previousImage {
						t.Fatal("rollback used mutated DB or wrong image")
					}
					expect(db, "archived baseline")
					expect(original, "archived baseline")
					if _, err := os.Stat(db + "-wal"); !errors.Is(err, os.ErrNotExist) {
						t.Fatal("rollback inherited candidate sidecar")
					}
					if mode == "rollback failure" {
						return Report{}, errors.New("rollback stopped")
					}
				default:
					t.Fatal("unexpected additional boot")
				}
				return Report{ArchiveSHA256: current, Image: image, SetupComplete: true, AccountPresent: true}, nil
			})
			if calls != 3 {
				t.Fatalf("expected exactly three boot attempts, got %d", calls)
			}
			if mode == "success" {
				if err != nil || !report.SourceBoot || !report.TargetBoot || !report.RollbackBoot || !report.CandidateUsedWorkingDatabase || !report.RollbackUsedFreshSnapshot || report.CanApply {
					t.Fatalf("bad evidence: %+v %v", report, err)
				}
			} else if err == nil || !report.SourceBoot || !report.CandidateAttempted || !report.RollbackAttempted ||
				report.TargetBoot != (mode == "rollback failure") || report.CandidateUsedWorkingDatabase != report.TargetBoot ||
				report.RollbackBoot != (mode != "rollback failure") || report.RollbackUsedFreshSnapshot != report.RollbackBoot || report.CanApply {
				t.Fatalf("unverified evidence: %+v %v", report, err)
			}
		})
	}
}

func TestSQLiteScopeRequiresOneRunningPinnedSource(t *testing.T) {
	source := "sha256:" + strings.Repeat("a", 64)
	target := "sha256:" + strings.Repeat("b", 64)
	item := serviceinventory.Service{Container: "pangolin", ContainerID: strings.Repeat("c", 64), State: "running", ImageID: source}
	valid := serviceinventory.Report{Services: []serviceinventory.Service{item}}
	got, err := buildSQLiteScope(valid, source, target)
	if err != nil || got.SourceImage != previousImage || got.TargetImage != Image ||
		got.SourceImageID != source || got.TargetImageID != target || got.ContainerID != item.ContainerID {
		t.Fatalf("wrong scope: %+v, %v", got, err)
	}
	stopped := item
	stopped.State = "exited"
	for _, tc := range []struct {
		items []serviceinventory.Service
		from  string
		to    string
	}{
		{nil, source, target},
		{[]serviceinventory.Service{item, item}, source, target},
		{[]serviceinventory.Service{stopped}, source, target},
		{[]serviceinventory.Service{item}, target, source},
		{[]serviceinventory.Service{item}, source, source},
		{[]serviceinventory.Service{item}, source, "latest"},
	} {
		if _, err := buildSQLiteScope(serviceinventory.Report{Services: tc.items}, tc.from, tc.to); err == nil {
			t.Error("accepted unsupported source or target")
		}
	}
}
