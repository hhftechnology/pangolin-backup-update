//go:build !linux

package backup

import "errors"

func publishRestore(_, _ string) error { return errors.ErrUnsupported }
