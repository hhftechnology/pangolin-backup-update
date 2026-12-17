//go:build !linux

package controller

import (
	"errors"
	"os"
)

func openVaultCopy(_ *os.Root, _ string) (*os.File, error) {
	return nil, errors.ErrUnsupported
}
