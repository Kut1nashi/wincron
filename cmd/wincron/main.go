package main

import (
	"os"

	"github.com/Kut1nashi/wincron/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr, nil))
}
