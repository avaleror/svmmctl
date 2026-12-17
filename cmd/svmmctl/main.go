// Command svmmctl is a command line client for the SVMM REST API.
package main

import (
	"os"

	"github.com/virtmm/svmmctl/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}
