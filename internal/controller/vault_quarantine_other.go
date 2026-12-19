//go:build !linux

package controller

import (
	"context"
	"errors"
)

func moveVaultArchive(context.Context, string, string, string, bool) error {
	return errors.New("reversible archive quarantine requires Linux")
}

func moveVaultArchiveWithLimit(context.Context, string, string, string, bool, int64) error {
	return errors.New("reversible archive quarantine requires Linux")
}

func deleteQuarantinedVaultArchive(context.Context, string, string, string, int64) error {
	return errors.New("reversible archive quarantine requires Linux")
}
