package main

import (
	"os"

	"github.com/ignatij/spotpilot/cmd/spotpilot/commands"
)

func main() {
	bi := buildInfo()
	code := commands.Execute(commands.BuildInfo{
		Version:   bi.Version,
		Commit:    bi.Commit,
		BuildDate: bi.BuildDate,
	}, os.Args[1:], os.Stdout, os.Stderr)
	if code != 0 {
		os.Exit(code)
	}
}
