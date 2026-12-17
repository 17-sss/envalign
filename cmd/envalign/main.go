package main

import (
	"os"

	"github.com/17-sss/envalign/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], cli.IO{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}))
}
