//go:build !linux

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "pabu-host only supports Linux hosts")
	os.Exit(1)
}
