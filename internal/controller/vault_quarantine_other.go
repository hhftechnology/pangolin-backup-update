//go:build !linux

package controller

import (
	"context"
	"errors"
)

func moveVaultArchive(context.Context, string, string, string, bool) error {
	return errors.New("reversible archive quarantine requires Linux")
}
