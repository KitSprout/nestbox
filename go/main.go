// Command nestbox keeps a Claude Code Remote Control service running for each
// listed folder of a host. It is one executable with several roles; the
// app package chooses the role from the arguments.
package main

import (
	"os"

	"nestbox/internal/app"
)

func main() {
	os.Exit(app.Main(os.Args[1:], os.Stdout, os.Stderr))
}
