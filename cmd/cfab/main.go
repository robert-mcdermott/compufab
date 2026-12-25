// Command cfab is the CompuFab server, agent and command line in one program.
package main

import (
	"os"

	"compufab/internal/cli"
)

var version = "dev" // Set when a release is built.

func main() { os.Exit(cli.Main(version, os.Args[1:], os.Stdout, os.Stderr)) }
