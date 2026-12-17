package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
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
