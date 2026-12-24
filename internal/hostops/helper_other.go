//go:build !unix

package hostops

import (
	"fmt"
	"io"
)

// RunHelper is only available on Linux and other Unix systems.
func RunHelper(_ []string, _, stderr io.Writer) int {
	_, _ = fmt.Fprintln(stderr, "pabu-host root runs only on Linux")
	return 2
}
