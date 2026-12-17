package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/hhftechnology/pangolin-backup-update/internal/updateplan"
)

func planUpdate(ctx context.Context, args []string, out io.Writer) error {
	f := flagsFor("plan-update")
	inventory := f.String("inventory", "", "private JSON output from the enrolled service-inventory command")
	targets := f.String("targets", "", "private JSON with reviewed service names, image IDs and pinned target images")
	if err := f.Parse(args); err != nil || f.NArg() != 0 || *inventory == "" || *targets == "" {
		return errors.New("use plan-update --inventory PRIVATE_JSON --targets PRIVATE_JSON")
	}
	observed, err := readBounded(*inventory, true, updateplan.MaxInventoryBytes)
	if err != nil {
		return err
	}
	proposed, err := readBounded(*targets, true, updateplan.MaxTargetsBytes)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	result, err := updateplan.Build(observed, proposed)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
