//go:build !linux

package backup

import "io/fs"

// Ownership is checked on Linux, where Pangolin runs.
func fileOwner(_ fs.FileInfo) (uint32, bool) { return 0, false }
