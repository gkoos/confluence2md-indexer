package main

import (
	"os"

	"github.com/gkoos/eris/internal/cli"
	// The document formats the command reads register themselves.
	_ "github.com/gkoos/eris/internal/extract/formats"
)

// version identifies the build. Release builds stamp it through
// -ldflags "-X main.version=<tag>", so a local build reports "dev".
var version = "dev"

func main() {
	app := cli.NewApp()
	app.Version = version
	os.Exit(app.Run(os.Args[1:]))
}
