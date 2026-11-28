//go:build !windows

// cage-egress-probe checks Cage's planned egress protection on Windows; it
// does nothing elsewhere.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Println("cage-egress-probe only runs on Windows")
	os.Exit(2)
}
