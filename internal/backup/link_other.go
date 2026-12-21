//go:build !linux

package backup

import "io/fs"

// The staging producer is responsible for supplying independent regular
// copies on platforms where this package does not verify inode link counts.
func checkLinkCount(_ fs.FileInfo) error { return nil }
