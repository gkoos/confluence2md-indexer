package main

import (
	"io"
	"os"
	"testing"

	"github.com/gkoos/confluence2md-indexer/internal/cli"
)

// run executes the command the way main does and returns what it printed.
func run(t *testing.T, args ...string) (int, string) {
	t.Helper()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	original := os.Stdout
	os.Stdout = writer

	exit := cli.NewApp().Run(args)

	os.Stdout = original
	_ = writer.Close()
	out, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}

	return exit, string(out)
}
