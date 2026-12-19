package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

func serviceInventory(ctx context.Context, args []string, out io.Writer) error {
	f := flagsFor("service-inventory")
	manifest := f.String("manifest", "", "private JSON manifest containing exact local container names")
	local := f.Bool("local-docker", false, "explicitly allow read-only observation through this machine's local Docker socket")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *manifest == "" || !*local {
		return errors.New("use service-inventory --local-docker --manifest PATH")
	}
	if runtime.GOOS != "linux" {
		return errors.New("local Docker inventory is available only on Linux")
	}
	data, err := readBounded(*manifest, true, serviceinventory.MaxManifestBytes)
	if err != nil {
		return err
	}
	result, err := serviceinventory.RunLocal(ctx, data)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

// The operator runs this on the host with the explicitly selected read-only
// Docker projection. The controller never needs the Docker socket.
func discoverUpdates(ctx context.Context, args []string, out io.Writer,
	probe func(context.Context, []byte, bool) (serviceinventory.Report, error),
	compare func(context.Context, serviceinventory.Report) upstream.ServiceReport,
) error {
	f := flagsFor("discover-updates")
	manifest := f.String("manifest", "", "private JSON manifest containing exact local container names")
	local := f.Bool("local-docker", false, "allow read-only observation through this machine's local Docker socket")
	pins := f.Bool("verify-image-pins", false, "verify configured stable registry pins against local Docker image identities")
	snapshot := f.String("snapshot-output", "", "atomically publish observations to an absolute path in a dedicated mode-0700 directory")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *manifest == "" || !*local ||
		(*snapshot != "" && !upstream.ValidSnapshotPath(*snapshot)) {
		return errors.New("use discover-updates --local-docker --manifest PATH [--verify-image-pins] [--snapshot-output ABSOLUTE_PATH]")
	}
	if runtime.GOOS != "linux" {
		return errors.New("local service discovery is available only on Linux")
	}
	data, err := readBounded(*manifest, true, serviceinventory.MaxManifestBytes)
	if err != nil {
		return err
	}
	inventory, err := probe(ctx, data, *pins)
	if err != nil {
		return err
	}
	report := compare(ctx, inventory)
	if err := ctx.Err(); err != nil {
		return err
	}
	if *snapshot != "" {
		if err := upstream.PublishSnapshot(*snapshot, report); err != nil {
			return err
		}
	}
	return json.NewEncoder(out).Encode(report)
}

func observeUpdateServices(ctx context.Context, manifest []byte, pins bool) (serviceinventory.Report, error) {
	if pins {
		return serviceinventory.RunLocalWithPins(ctx, manifest, upstream.OfficialStableRepository)
	}
	return serviceinventory.RunLocal(ctx, manifest)
}
