package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/gkoos/confluence2md-indexer/internal/config"
	"github.com/gkoos/confluence2md-indexer/internal/service"
)

// documentOutputSchemaVersion versions the document payload on its own, as every command's
// JSON contract is versioned separately.
const documentOutputSchemaVersion = "1"

func (a *App) runDocument(args []string) int {
	fs := flag.NewFlagSet("document", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	dbPathFlag := fs.String("db", defaultDBFileName, "Path to SQLite DB file")
	configPath := registerConfigFlag(fs)
	documentID := fs.String("id", "", "Document id, as a query result's documentId")
	sectionIndex := fs.Int("section", -1, "Read only this section, as a query result's sectionIndex")
	jsonOutput := fs.Bool("json", false, "Emit machine-readable JSON")

	if err := fs.Parse(args); err != nil {
		return exitCodeInvalidUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "document does not accept positional arguments")
		return exitCodeInvalidUsage
	}
	if strings.TrimSpace(*documentID) == "" {
		fmt.Fprintln(os.Stderr, "document requires --id")
		return exitCodeInvalidUsage
	}
	visited := flagNamesVisited(fs)
	if visited["section"] && *sectionIndex < 0 {
		fmt.Fprintln(os.Stderr, "document: --section must be >= 0")
		return exitCodeInvalidUsage
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "document: %v\n", err)
		return exitCodeInvalidUsage
	}
	dbPath := resolveQueryDBPath(*dbPathFlag, visited, cfg.File)

	ctx := context.Background()
	if visited["section"] {
		section, err := service.GetSection(ctx, dbPath, *documentID, *sectionIndex)
		if err != nil {
			fmt.Fprintf(os.Stderr, "document: %v\n", err)
			return exitCodeInvalidUsage
		}
		if *jsonOutput {
			printDocumentJSON(dbPath, "section", section)
			return exitCodeOK
		}
		fmt.Printf("document: %s\ntitle: %s\nsection: %d %s\nchars: %d\n\n%s\n",
			section.Document.ID, section.Document.Title, section.Index, section.Breadcrumb, section.Chars, section.Text)
		return exitCodeOK
	}

	document, err := service.GetDocument(ctx, dbPath, *documentID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "document: %v\n", err)
		return exitCodeInvalidUsage
	}
	if *jsonOutput {
		printDocumentJSON(dbPath, "document", document)
		return exitCodeOK
	}
	fmt.Printf("document: %s\ntitle: %s\nchars: %d\n", document.ID, document.Title, document.Chars)
	for _, section := range document.Sections {
		fmt.Printf("section %d: %s (%d chars)\n", section.Index, section.Breadcrumb, section.Chars)
	}
	fmt.Printf("\n%s\n", document.Content)
	return exitCodeOK
}

func printDocumentJSON(dbPath string, key string, value any) {
	payload := map[string]any{
		"schemaVersion": documentOutputSchemaVersion,
		"command":       "document",
		"dbPath":        dbPath,
		key:             value,
	}
	b, _ := json.MarshalIndent(payload, "", "  ")
	fmt.Println(string(b))
}
