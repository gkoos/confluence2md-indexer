package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gkoos/confluence2md-indexer/internal/config"
	"github.com/gkoos/confluence2md-indexer/internal/db"
	"github.com/gkoos/confluence2md-indexer/internal/embedding"
	"github.com/gkoos/confluence2md-indexer/internal/indexer"
	"github.com/gkoos/confluence2md-indexer/internal/query"
	"github.com/gkoos/confluence2md-indexer/internal/service"
)

const (
	exitCodeOK           = 0
	exitCodeInvalidUsage = 2

	defaultDBFileName = "confluence2md-index.db"
	outputSchemaV1    = service.OutputSchemaVersion

	// indexOutputSchemaVersion is 2 because the index payload reports a list of sources
	// where version 1 reported one inputFolder and metadataPath. Query and stats keep 1.
	indexOutputSchemaVersion = "2"
)

// DefaultVersion is what a build the release pipeline did not stamp reports.
const DefaultVersion = "dev"

// App runs the command line interface.
type App struct {
	// Version is the build identity, reported by --version and logged on startup. An
	// empty value falls back to DefaultVersion.
	Version string
}

func NewApp() *App {
	return &App{Version: DefaultVersion}
}

// version returns the build identity, falling back for a zero-value App.
func (a *App) version() string {
	if trimmed := strings.TrimSpace(a.Version); trimmed != "" {
		return trimmed
	}

	return DefaultVersion
}

func (a *App) Run(args []string) int {
	if len(args) == 0 {
		a.printUsage(os.Stderr)
		return exitCodeInvalidUsage
	}

	switch args[0] {
	case "version", "-v", "--version":
		// A bare version keeps $(confluence2md-indexer --version) usable in scripts.
		_, _ = fmt.Fprintln(os.Stdout, a.version())
		return exitCodeOK
	case "help", "-h", "--help":
		a.printUsage(os.Stdout)
		return exitCodeOK
	}

	// Every real command reports which build is running, on stderr, so stdout stays a
	// clean data channel for text and JSON output.
	_, _ = fmt.Fprintf(os.Stderr, "confluence2md-indexer %s\n", a.version())

	switch args[0] {
	case "index":
		return a.runIndex(args[1:])
	case "query":
		return a.runQuery(args[1:])
	case "stats":
		return a.runStats(args[1:])
	case "document":
		return a.runDocument(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n\n", args[0])
		a.printUsage(os.Stderr)
		return exitCodeInvalidUsage
	}
}

func (a *App) runIndex(args []string) int {
	fs := flag.NewFlagSet("index", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	dbPathFlag := fs.String("db", "", "Path to the SQLite database file (defaults to the input folder)")
	configPath := registerConfigFlag(fs)
	rebuild := fs.Bool("rebuild", false, "Recreate the database file before indexing")
	jsonOutput := fs.Bool("json", false, "Emit machine-readable JSON output")
	failIfStale := fs.Bool("fail-if-stale", false, "Exit non-zero when the crawl completed after this run started")
	progress := fs.Bool("progress", false, "Write one JSON progress event per line to stderr while indexing")
	skipEmbeddings := fs.Bool("skip-embeddings", false, "Store no embeddings and leave the vector channel empty")
	var sourceSpecs stringListFlag
	fs.Var(&sourceSpecs, "source", "Source to index as id=folder or id:type=folder (type confluence or files, detected when omitted); repeatable. Replaces the folder argument and the sources in the configuration file")
	removeSource := fs.String("remove-source", "", "Remove every document of one source id from the index and exit; needs --db or db.path")
	embeddingValues := &embeddingFlags{}
	registerEmbeddingFlags(fs, embeddingValues)

	folders, err := parseInterspersed(fs, args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "index: %v\n", err)
		return exitCodeInvalidUsage
	}
	if len(folders) > 1 {
		fmt.Fprintln(os.Stderr, "index accepts at most one folder argument")
		return exitCodeInvalidUsage
	}

	flagOptions, err := embeddingValues.options()
	if err != nil {
		fmt.Fprintf(os.Stderr, "index: %v\n", err)
		return exitCodeInvalidUsage
	}
	if isProviderListRequest(flagOptions.Provider) {
		printProviderList(os.Stdout)
		return exitCodeOK
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "index: %v\n", err)
		return exitCodeInvalidUsage
	}

	// The flag counts as given even when its value is blank, so an empty variable in a
	// script is rejected here and cannot fall through to ordinary indexing, which with
	// --rebuild would recreate the whole index.
	if flagNamesVisited(fs)["remove-source"] {
		if strings.TrimSpace(*removeSource) == "" {
			fmt.Fprintln(os.Stderr, "index: --remove-source needs a source id")
			return exitCodeInvalidUsage
		}
		if len(folders) > 0 || len(sourceSpecs) > 0 || *rebuild {
			fmt.Fprintln(os.Stderr, "index: --remove-source cannot be combined with a folder, --source or --rebuild")
			return exitCodeInvalidUsage
		}
		return a.runRemoveSource(*removeSource, *dbPathFlag, cfg.File.DBPath(), *jsonOutput)
	}

	options, err := resolveEmbeddingOptions(flagOptions, embeddingValues.present(fs), cfg.File)
	if err != nil {
		fmt.Fprintf(os.Stderr, "index: %v\n", err)
		return exitCodeInvalidUsage
	}
	options.Skip = options.Skip || *skipEmbeddings

	sources, err := resolveIndexSources(folders, sourceSpecs, cfg.File.Sources)
	if err != nil {
		fmt.Fprintf(os.Stderr, "index: %v\n", err)
		return exitCodeInvalidUsage
	}

	dbPath, err := resolveIndexDBPath(sources, *dbPathFlag, cfg.File.DBPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "index: %v\n", err)
		return exitCodeInvalidUsage
	}

	ctx := context.Background()
	indexResp, err := service.Index(ctx, service.IndexRequest{
		Sources:   sources,
		Progress:  progressWriter(*progress),
		DBPath:    dbPath,
		Rebuild:   *rebuild,
		Embedding: options,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "index: %v\n", err)
		return exitCodeInvalidUsage
	}

	if *jsonOutput {
		payload := map[string]any{
			"schemaVersion": indexOutputSchemaVersion,
			"command":       "index",
			"status":        indexResp.Status,
			"incremental":   indexResp.Incremental,
			"rebuild":       indexResp.Rebuild,
			"dbPath":        indexResp.DBPath,
			"embedding": map[string]any{
				"provider":   indexResp.EmbeddingName,
				"source":     indexResp.EmbeddingSource,
				"written":    indexResp.EmbeddingWrites,
				"pruned":     indexResp.EmbeddingPruned,
				"dimension":  indexResp.EmbeddingDimension,
				"capability": indexResp.EmbeddingCapability,
			},
			"sources":      sourceResultsJSON(indexResp.Sources),
			"pageCount":    indexResp.PageCount,
			"checkedFiles": indexResp.CheckedFiles,
			"documents": map[string]any{
				"inserted": indexResp.Inserted,
				"updated":  indexResp.Updated,
				"metadata": indexResp.MetadataUpdates,
				"skipped":  indexResp.Skipped,
				"deleted":  indexResp.Deleted,
			},
			"chunkWrites": indexResp.ChunkWrites,
			"runId":       indexResp.RunID,
			"dbStats":     indexResp.DBStats,
		}
		b, _ := json.MarshalIndent(payload, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Printf("index preflight passed: %d pages, %d markdown files validated\n", indexResp.PageCount, indexResp.CheckedFiles)
		if len(indexResp.Sources) > 1 {
			for _, source := range indexResp.Sources {
				fmt.Printf("  source %s (%s): %d pages\n", source.ID, source.Type, source.PageCount)
			}
		}
		for _, source := range indexResp.Sources {
			if source.SkippedFiles > 0 {
				fmt.Printf("  source %s: %d files skipped (%s)\n", source.ID, source.SkippedFiles, skipReasonText(source.SkipReasons))
			}
			for _, partial := range source.PartialDocuments {
				if partial.Total > 0 {
					fmt.Printf("  source %s: %s was indexed in part (%s: %d of %d missing)\n", source.ID, partial.Path, partial.Reason, partial.Missing, partial.Total)
				} else {
					fmt.Printf("  source %s: %s was indexed in part (%s)\n", source.ID, partial.Path, partial.Reason)
				}
			}
		}
		fmt.Printf("db path: %s\n", indexResp.DBPath)
		fmt.Printf("run id: %s\n", indexResp.RunID)
		fmt.Printf("runs recorded: %d\n", indexResp.DBStats.Runs)
		fmt.Printf("documents inserted: %d\n", indexResp.Inserted)
		fmt.Printf("documents updated: %d\n", indexResp.Updated)
		fmt.Printf("documents skipped: %d\n", indexResp.Skipped)
		fmt.Printf("documents deleted: %d\n", indexResp.Deleted)
		fmt.Printf("chunks written: %d\n", indexResp.ChunkWrites)
		fmt.Printf("embeddings written: %d (%s; source=%s, capability=%s, dim=%d)\n",
			indexResp.EmbeddingWrites, indexResp.EmbeddingName, indexResp.EmbeddingSource,
			indexResp.EmbeddingCapability, indexResp.EmbeddingDimension)
		if indexResp.EmbeddingPruned != 0 {
			fmt.Printf("embeddings pruned: %d\n", indexResp.EmbeddingPruned)
		}
		if indexResp.MetadataUpdates != 0 {
			fmt.Printf("metadata refreshed: %d\n", indexResp.MetadataUpdates)
		}
		if *rebuild {
			fmt.Println("mode: full rebuild")
		} else {
			fmt.Println("mode: incremental (default)")
		}
	}

	return staleExit("index", indexResp.Corpus, *failIfStale, reindexHint(sources, dbPath, *configPath))
}

// embeddingFlags collects the shared embedding flag surface. Every flag maps to
// one embedding.Options field; environment variables and defaults are applied by
// embedding.Resolve.
type embeddingFlags struct {
	provider    string
	model       string
	baseURL     string
	path        string
	dimension   int
	apiKeyEnv   string
	authHeader  string
	authScheme  string
	headers     stringListFlag
	queryParams stringListFlag
	docPrefix   string
	queryPrefix string
	context     string
	batchSize   int
	timeout     time.Duration
	maxRetries  int
}

// stringListFlag collects repeatable flag values.
type stringListFlag []string

func (f *stringListFlag) String() string { return strings.Join(*f, ";") }

func (f *stringListFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

func registerEmbeddingFlags(fs *flag.FlagSet, values *embeddingFlags) {
	fs.StringVar(&values.provider, "embedding", "", "Embedding provider id; use \"list\" to enumerate providers")
	fs.StringVar(&values.model, "embedding-model", "", "Provider model name")
	fs.StringVar(&values.baseURL, "embedding-base-url", "", "Base URL for HTTP providers")
	fs.StringVar(&values.path, "embedding-path", "", "Embeddings path appended to the base URL")
	fs.IntVar(&values.dimension, "embedding-dim", 0, "Vector dimension when the model is not known locally")
	fs.StringVar(&values.apiKeyEnv, "embedding-api-key-env", "", "Name of the environment variable holding the API key")
	fs.StringVar(&values.authHeader, "embedding-auth-header", "", "Authentication header name (default Authorization)")
	fs.StringVar(&values.authScheme, "embedding-auth-scheme", "", "Authentication scheme prefix (default Bearer; use \"none\" for a raw key)")
	fs.Var(&values.headers, "embedding-header", "Extra request header in key=value form; repeatable")
	fs.Var(&values.queryParams, "embedding-query-param", "Extra query parameter in key=value form; repeatable")
	fs.StringVar(&values.docPrefix, "embedding-document-prefix", "", "Text prefix applied to indexed text")
	fs.StringVar(&values.queryPrefix, "embedding-query-prefix", "", "Text prefix applied to query text")
	fs.StringVar(&values.context, "embedding-context", "", "Document context header, comma separated: title, space, section")
	fs.IntVar(&values.batchSize, "embedding-batch-size", 0, "Inputs per embedding request")
	fs.DurationVar(&values.timeout, "embedding-timeout", 0, "Per-request timeout, for example 30s")
	fs.IntVar(&values.maxRetries, "embedding-max-retries", 0, "Retries after the first attempt; -1 disables retries")
}

// options converts parsed flags into embedding options.
func (values *embeddingFlags) options() (embedding.Options, error) {
	switch {
	case values.dimension < 0:
		return embedding.Options{}, errors.New("--embedding-dim must not be negative")
	case values.batchSize < 0:
		return embedding.Options{}, errors.New("--embedding-batch-size must not be negative")
	case values.timeout < 0:
		return embedding.Options{}, errors.New("--embedding-timeout must not be negative")
	case values.maxRetries < -1:
		return embedding.Options{}, errors.New("--embedding-max-retries must be -1, 0 or greater")
	}

	context, err := embedding.ParseContext(values.context)
	if err != nil {
		return embedding.Options{}, fmt.Errorf("--embedding-context: %w", err)
	}

	return embedding.Options{
		Provider:    values.provider,
		Model:       values.model,
		BaseURL:     values.baseURL,
		Path:        values.path,
		Dimension:   values.dimension,
		APIKeyEnv:   values.apiKeyEnv,
		AuthHeader:  values.authHeader,
		AuthScheme:  values.authScheme,
		Headers:     values.headers,
		QueryParams: values.queryParams,
		DocPrefix:   values.docPrefix,
		QueryPrefix: values.queryPrefix,
		Context:     context,
		BatchSize:   values.batchSize,
		Timeout:     values.timeout,
		MaxRetries:  values.maxRetries,
	}, nil
}

// present reports which embedding flags the user passed. Presence, not value,
// decides precedence: a flag that sets an empty value still overrides the
// environment and the configuration file.
func (values *embeddingFlags) present(fs *flag.FlagSet) embedding.Present {
	visited := flagNamesVisited(fs)

	var present embedding.Present
	present.Provider = visited["embedding"]
	present.Model = visited["embedding-model"]
	present.BaseURL = visited["embedding-base-url"]
	present.Path = visited["embedding-path"]
	present.Dimension = visited["embedding-dim"]
	present.APIKeyEnv = visited["embedding-api-key-env"]
	present.AuthHeader = visited["embedding-auth-header"]
	present.AuthScheme = visited["embedding-auth-scheme"]
	present.Headers = visited["embedding-header"]
	present.QueryParams = visited["embedding-query-param"]
	present.DocPrefix = visited["embedding-document-prefix"]
	present.QueryPrefix = visited["embedding-query-prefix"]
	present.Context = visited["embedding-context"]
	present.BatchSize = visited["embedding-batch-size"]
	present.Timeout = visited["embedding-timeout"]
	present.MaxRetries = visited["embedding-max-retries"]

	return present
}

// flagNamesVisited returns the names of the flags the user passed, which is how a
// value that is explicitly empty stays distinguishable from a default.
func flagNamesVisited(fs *flag.FlagSet) map[string]bool {
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})
	return visited
}

// registerConfigFlag declares --config on a subcommand. A missing default
// config.yaml is not an error, because the tool runs without a file.
func registerConfigFlag(fs *flag.FlagSet) *string {
	return fs.String(
		"config",
		"",
		fmt.Sprintf("Path to a YAML configuration file (defaults to %s when present)", config.DefaultFileName),
	)
}

// resolveEmbeddingOptions applies the embedding configuration layers in order:
// flags the user passed, environment variables that are set, keys the
// configuration file carries, then built-in defaults.
func resolveEmbeddingOptions(flagOptions embedding.Options, flagPresent embedding.Present, file config.File) (embedding.Options, error) {
	envOptions, envPresent, err := embedding.ReadEnv()
	if err != nil {
		return embedding.Options{}, err
	}

	return config.MergeEmbedding(
		embedding.Layer{Name: embedding.SourceFlag, Options: flagOptions, Present: flagPresent},
		embedding.Layer{Name: embedding.SourceEnv, Options: envOptions, Present: envPresent},
		file,
	), nil
}

// resolveQueryDBPath picks the database for query and stats: --db when the user
// passed it, then db.path from the configuration file, then the default name in
// the working directory.
func resolveQueryDBPath(dbPathFlag string, visited map[string]bool, file config.File) string {
	if visited["db"] {
		return dbPathFlag
	}
	if configured := file.DBPath(); configured != "" {
		return configured
	}
	return dbPathFlag
}

// parseInterspersed parses flags that may appear before or after positional
// arguments. The standard flag package stops at the first positional argument,
// which would reject the documented "index <folder> --rebuild --json" form.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	positional := make([]string, 0, 1)
	remaining := args

	for {
		if err := fs.Parse(remaining); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		positional = append(positional, rest[0])
		remaining = rest[1:]
	}
}

// isProviderListRequest reports whether the caller asked to enumerate providers
// using the "list" pseudo-provider.
func isProviderListRequest(provider string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), "list")
}

func printProviderList(out *os.File) {
	_, _ = fmt.Fprintf(out, "available embedding providers: %s\n", strings.Join(embedding.Available(), ", "))
}

func (a *App) runQuery(args []string) int {
	fs := flag.NewFlagSet("query", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	dbPathFlag := fs.String("db", defaultDBFileName, "Path to SQLite DB file")
	configPath := registerConfigFlag(fs)
	queryText := fs.String("q", "", "Query text")
	mode := fs.String("mode", query.DefaultMode, "Retrieval mode: hybrid|lexical|vector")
	fusion := fs.String("fusion", query.DefaultFusion, "Fusion mode: weighted|rrf")
	alpha := fs.Float64("alpha", query.DefaultAlpha, "Weighted fusion alpha (0..1)")
	rrfK := fs.Int("rrf-k", query.DefaultRRFK, "RRF k constant")
	topK := fs.Int("top-k", query.DefaultTopK, "Final result count")
	offset := fs.Int("offset", 0, "Result offset within ranked list")
	limit := fs.Int("limit", 0, "Result limit after offset (defaults to --top-k)")
	candidateK := fs.Int("candidate-k", query.DefaultCandidateK, "Candidate count per retrieval channel")
	spaceList := &stringListFlag{}
	fs.Var(spaceList, "space", "Filter by space_key; repeatable")
	sourceList := &stringListFlag{}
	fs.Var(sourceList, "source", "Filter by source id; repeatable")
	var sourceWeightSpecs stringListFlag
	fs.Var(&sourceWeightSpecs, "source-weight", "Scale the score of one source as id=weight, for example docs=1.5; repeatable, replaces a configured weight")
	author := fs.String("author", "", "Filter by creator or last modifier name")
	createdBy := fs.String("created-by", "", "Filter by creator name")
	modifiedBy := fs.String("modified-by", "", "Filter by last modifier name")
	host := fs.String("host", "", "Filter by crawled host")
	depthMin := fs.Int("depth-min", -1, "Minimum crawl depth; 1 excludes seeds")
	depthMax := fs.Int("depth-max", -1, "Maximum crawl depth")
	seedOnly := fs.Bool("seed-only", false, "Keep only the pages the crawl started from")
	hasAttachments := fs.Bool("has-attachments", false, "Keep only pages that carry an attachment")
	updatedSince := fs.String("updated-since", "", "Keep pages modified within an age such as 30d, 2w or 12h")
	priors := fs.String("priors", "", "Metadata ranking priors, comma separated: recency, authority, seed, depth, richness")
	priorStrength := fs.Float64("prior-strength", 0, "Maximum relative score adjustment from priors (0..1; unset means the default)")
	recencyHalfLife := fs.String("recency-half-life", "", "Age at which the recency prior falls to half, for example 180d or 6w")
	pageID := fs.String("page-id", "", "Filter by page_id")
	parent := fs.String("parent", "", "Filter by parent page id, keeping its direct children")
	fromDate := fs.String("from", "", "Lower bound for last_modified_at (YYYY-MM-DD)")
	toDate := fs.String("to", "", "Upper bound for last_modified_at (YYYY-MM-DD)")
	expand := fs.Int("expand", 0, "Adjacent chunk expansion count")
	maxPerPage := fs.Int("max-per-page", 0, "Cap chunks per document in the results (0 means unlimited)")
	group := fs.String("group", "", "Result granularity: document (one result per page); unset keeps chunks")
	facets := fs.String("facets", "", "Facet counts over the matching set, comma separated: space, author, source")
	jsonOutput := fs.Bool("json", false, "Emit machine-readable JSON results")
	explain := fs.Bool("explain", false, "Include score breakdown and diagnostics")
	lexicalOnly := fs.Bool("lexical-only", false, "Force lexical retrieval, requiring no embedding provider")
	embeddingValues := &embeddingFlags{}
	registerEmbeddingFlags(fs, embeddingValues)

	if err := fs.Parse(args); err != nil {
		return exitCodeInvalidUsage
	}

	visited := flagNamesVisited(fs)
	modeSet := visited["mode"]
	if *lexicalOnly {
		if modeSet && *mode != "lexical" {
			fmt.Fprintf(os.Stderr, "query --lexical-only conflicts with --mode %s\n", *mode)
			return exitCodeInvalidUsage
		}
		*mode = "lexical"
		// The flag decided the mode, so it must not be overridden by a file default.
		visited["mode"] = true
	}

	flagOptions, err := embeddingValues.options()
	if err != nil {
		fmt.Fprintf(os.Stderr, "query: %v\n", err)
		return exitCodeInvalidUsage
	}
	if isProviderListRequest(flagOptions.Provider) {
		printProviderList(os.Stdout)
		return exitCodeOK
	}

	if *queryText == "" {
		fmt.Fprintln(os.Stderr, "query requires --q")
		return exitCodeInvalidUsage
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query: %v\n", err)
		return exitCodeInvalidUsage
	}

	// The file supplies retrieval defaults for whatever the command line left alone. A
	// flag that was passed always wins, an empty one included, which is how a single
	// invocation overrides or clears a configured default.
	if fileQuery := cfg.File.Query; fileQuery != nil {
		if !visited["mode"] && fileQuery.Mode != nil {
			*mode = *fileQuery.Mode
		}
		if !visited["fusion"] && fileQuery.Fusion != nil {
			*fusion = *fileQuery.Fusion
		}
		if !visited["alpha"] && fileQuery.Alpha != nil {
			*alpha = *fileQuery.Alpha
		}
		if !visited["top-k"] && fileQuery.TopK != nil {
			*topK = *fileQuery.TopK
		}
		if !visited["candidate-k"] && fileQuery.CandidateK != nil {
			*candidateK = *fileQuery.CandidateK
		}
		if !visited["expand"] && fileQuery.Expand != nil {
			*expand = *fileQuery.Expand
		}
		if !visited["prior-strength"] && fileQuery.PriorStrength != nil {
			*priorStrength = *fileQuery.PriorStrength
		}
		if !visited["recency-half-life"] && fileQuery.RecencyHalfLife != nil {
			// The flag and the file share one age parser, so the text carries over.
			*recencyHalfLife = *fileQuery.RecencyHalfLife
		}
		if !visited["priors"] && fileQuery.Priors != nil {
			*priors = strings.Join(fileQuery.Priors, ",")
		}
	}

	embeddingOptions, err := resolveEmbeddingOptions(flagOptions, embeddingValues.present(fs), cfg.File)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query: %v\n", err)
		return exitCodeInvalidUsage
	}
	dbPath := resolveQueryDBPath(*dbPathFlag, visited, cfg.File)
	if strings.TrimSpace(dbPath) == "" {
		fmt.Fprintln(os.Stderr, "query requires a non-empty --db path")
		return exitCodeInvalidUsage
	}
	if !isOneOf(*mode, query.Modes...) {
		fmt.Fprintf(os.Stderr, "query --mode must be one of: %s\n", strings.Join(query.Modes, ", "))
		return exitCodeInvalidUsage
	}
	if !isOneOf(*fusion, query.Fusions...) {
		fmt.Fprintf(os.Stderr, "query --fusion must be one of: %s\n", strings.Join(query.Fusions, ", "))
		return exitCodeInvalidUsage
	}
	if *group != "" && !isOneOf(*group, query.Groups...) {
		fmt.Fprintf(os.Stderr, "query --group must be one of: %s\n", strings.Join(query.Groups, ", "))
		return exitCodeInvalidUsage
	}
	facetList, err := query.ParseFacets(*facets)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query: %v\n", err)
		return exitCodeInvalidUsage
	}
	if *alpha < 0 || *alpha > 1 {
		fmt.Fprintln(os.Stderr, "query --alpha must be between 0 and 1")
		return exitCodeInvalidUsage
	}
	if *rrfK <= 0 {
		fmt.Fprintln(os.Stderr, "query --rrf-k must be > 0")
		return exitCodeInvalidUsage
	}
	if *topK <= 0 {
		fmt.Fprintln(os.Stderr, "query --top-k must be > 0")
		return exitCodeInvalidUsage
	}
	if *offset < 0 {
		fmt.Fprintln(os.Stderr, "query --offset must be >= 0")
		return exitCodeInvalidUsage
	}
	if *limit < 0 {
		fmt.Fprintln(os.Stderr, "query --limit must be >= 0")
		return exitCodeInvalidUsage
	}
	if *candidateK <= 0 {
		fmt.Fprintln(os.Stderr, "query --candidate-k must be > 0")
		return exitCodeInvalidUsage
	}
	if *expand < 0 {
		fmt.Fprintln(os.Stderr, "query --expand must be >= 0")
		return exitCodeInvalidUsage
	}
	if *maxPerPage < 0 {
		fmt.Fprintln(os.Stderr, "query --max-per-page must be >= 0")
		return exitCodeInvalidUsage
	}
	if *depthMin < -1 || *depthMax < -1 {
		fmt.Fprintln(os.Stderr, "query --depth-min and --depth-max must be >= 0")
		return exitCodeInvalidUsage
	}
	if *depthMin >= 0 && *depthMax >= 0 && *depthMin > *depthMax {
		fmt.Fprintln(os.Stderr, "query --depth-min must not be greater than --depth-max")
		return exitCodeInvalidUsage
	}
	updatedSinceValue, err := parseUpdatedSince(*updatedSince, time.Now().UTC())
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return exitCodeInvalidUsage
	}
	priorList, err := query.ParsePriors(*priors)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query: %v\n", err)
		return exitCodeInvalidUsage
	}
	if *priorStrength < 0 || *priorStrength > 1 {
		fmt.Fprintln(os.Stderr, "query --prior-strength must be between 0 and 1")
		return exitCodeInvalidUsage
	}
	halfLife, err := query.ParseAge(*recencyHalfLife)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query --recency-half-life %v\n", err)
		return exitCodeInvalidUsage
	}
	if halfLife < 0 {
		fmt.Fprintln(os.Stderr, "query --recency-half-life must not be negative")
		return exitCodeInvalidUsage
	}
	if _, err := parseOptionalDate("--from", *fromDate); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return exitCodeInvalidUsage
	}
	if _, err := parseOptionalDate("--to", *toDate); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return exitCodeInvalidUsage
	}
	fromParsed, _ := parseOptionalDate("--from", *fromDate)
	toParsed, _ := parseOptionalDate("--to", *toDate)
	if !fromParsed.IsZero() && !toParsed.IsZero() && fromParsed.After(toParsed) {
		fmt.Fprintln(os.Stderr, "query date range invalid: --from must be <= --to")
		return exitCodeInvalidUsage
	}

	ctx := context.Background()
	sourceWeights, err := resolveSourceWeights(cfg.File.Query, sourceWeightSpecs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query: %v\n", err)
		return exitCodeInvalidUsage
	}

	req := query.Request{
		Text:          *queryText,
		Mode:          *mode,
		Fusion:        *fusion,
		Alpha:         *alpha,
		RRFK:          *rrfK,
		TopK:          *topK,
		Offset:        *offset,
		Limit:         *limit,
		CandidateK:    *candidateK,
		Expand:        *expand,
		MaxPerPage:    *maxPerPage,
		Group:         *group,
		Facets:        facetList,
		Embedding:     embeddingOptions,
		SourceWeights: sourceWeights,
		Filters: db.SearchFilters{
			SpaceKey:       firstSpace(*spaceList),
			Spaces:         []string(*spaceList),
			Sources:        []string(*sourceList),
			PageID:         *pageID,
			ParentID:       *parent,
			FromDate:       *fromDate,
			ToDate:         *toDate,
			Host:           *host,
			Author:         *author,
			CreatedBy:      *createdBy,
			ModifiedBy:     *modifiedBy,
			DepthMin:       optionalDepth(*depthMin),
			DepthMax:       optionalDepth(*depthMax),
			SeedOnly:       *seedOnly,
			HasAttachments: *hasAttachments,
			UpdatedSince:   updatedSinceValue,
		},
		Priors: query.PriorConfig{
			Priors:          priorList,
			Strength:        *priorStrength,
			RecencyHalfLife: halfLife,
			Now:             time.Now().UTC(),
		},
	}

	queryResp, err := service.Query(ctx, dbPath, req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query: %v\n", err)
		return exitCodeInvalidUsage
	}
	results := queryResp.Results
	total := queryResp.Total

	if *jsonOutput {
		payload := map[string]any{
			"schemaVersion": outputSchemaV1,
			"command":       "query",
			"dbPath":        dbPath,
			"request":       req,
			"count":         len(results),
			"total":         total,
			"results":       results,
		}
		payload["pagination"] = map[string]any{
			"offset": req.Offset,
			"limit":  req.Limit,
		}
		if len(queryResp.Facets) > 0 {
			payload["facets"] = queryResp.Facets
		}
		if *explain {
			payload["explain"] = buildExplainSummary(results, req)
		}
		b, _ := json.MarshalIndent(payload, "", "  ")
		fmt.Println(string(b))
		return exitCodeOK
	}

	if len(results) == 0 {
		fmt.Println("no results")
		// Facets describe the matching set, so an offset past the end of the results
		// cannot hide them: the JSON payload still carries them for the same reason.
		printFacetBlock(req.Facets, queryResp.Facets)
		return exitCodeOK
	}

	for _, res := range results {
		fmt.Printf("%d. [%s] %s (chunk %d)\n", res.Rank, res.PageID, res.Title, res.ChunkIndex)
		fmt.Printf("   score=%.4f lexical=%.4f vector=%.4f fusion=%s\n", res.Fused, res.Lexical, res.Vector, res.Fusion)
		if res.ContextChunkCount > 0 {
			fmt.Printf("   context-range=%d..%d (%d chunks)\n", res.ContextStartIndex, res.ContextEndIndex, res.ContextChunkCount)
		}
		fmt.Printf("   path=%s\n", res.LocalPath)
		fmt.Printf("   source=%s\n", res.SourceID)
		fmt.Printf("   text=%s\n", summarizeText(res.ChunkText, 240))
	}

	printFacetBlock(req.Facets, queryResp.Facets)

	if *explain {
		fmt.Println()
		fmt.Println("explain:")
		for _, line := range buildExplainSummary(results, req) {
			fmt.Printf("- %s\n", line)
		}
	}

	return exitCodeOK
}

// printFacetBlock writes the text facets block. The empty-page path and the normal path
// share it, so an offset past the end of the results cannot hide counts that the JSON
// payload still carries.
func printFacetBlock(dimensions []string, facets query.Facets) {
	if len(facets) == 0 {
		return
	}

	fmt.Println()
	fmt.Println("facets:")
	for _, dimension := range dimensions {
		buckets := facets.SortedBuckets(dimension)
		if len(buckets) == 0 {
			continue
		}
		parts := make([]string, 0, len(buckets))
		for _, bucket := range buckets {
			parts = append(parts, fmt.Sprintf("%s=%d", bucket.Bucket, bucket.Count))
		}
		fmt.Printf("- %s: %s\n", dimension, strings.Join(parts, ", "))
	}
}

func (a *App) runStats(args []string) int {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	dbPathFlag := fs.String("db", defaultDBFileName, "Path to SQLite DB file")
	configPath := registerConfigFlag(fs)
	jsonOutput := fs.Bool("json", false, "Emit machine-readable JSON stats")
	failIfStale := fs.Bool("fail-if-stale", false, "Exit non-zero when the crawl completed after the index run started")

	if err := fs.Parse(args); err != nil {
		return exitCodeInvalidUsage
	}

	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "stats does not accept positional arguments")
		return exitCodeInvalidUsage
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stats: %v\n", err)
		return exitCodeInvalidUsage
	}
	dbPath := resolveQueryDBPath(*dbPathFlag, flagNamesVisited(fs), cfg.File)
	if strings.TrimSpace(dbPath) == "" {
		fmt.Fprintln(os.Stderr, "stats requires a non-empty --db path")
		return exitCodeInvalidUsage
	}

	ctx := context.Background()
	statsResp, err := service.Stats(ctx, dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stats: %v\n", err)
		return exitCodeInvalidUsage
	}
	stats := statsResp.Stats

	if *jsonOutput {
		// The response is the payload, so the API and the command cannot drift apart.
		b, _ := json.MarshalIndent(statsResp, "", "  ")
		fmt.Println(string(b))
		return staleExit("stats", stats.Corpus, *failIfStale, reindexHint(sourcesFromConfig(cfg.File.Sources), dbPath, *configPath))
	}

	fmt.Printf("db path: %s\n", statsResp.DBPath)
	fmt.Printf("runs: %d\n", stats.Runs)
	fmt.Printf("documents: %d\n", stats.Documents)
	fmt.Printf("chunks: %d\n", stats.Chunks)
	fmt.Printf("embeddings: %d\n", stats.Embeddings)
	fmt.Printf("vector ready: %t\n", stats.VectorReady)
	if stats.VectorName != "" {
		fmt.Printf("embedding identity: %s\n", stats.VectorName)
	}
	if stats.VectorCapability != "" {
		fmt.Printf("vector capability: %s\n", stats.VectorCapability)
	}
	for _, source := range stats.Sources {
		fmt.Printf("source %s (%s): documents=%d chunks=%d\n", source.ID, source.Type, source.Documents, source.Chunks)
	}
	if stats.Metadata != nil {
		fmt.Printf(
			"metadata: authors=%d links=%d attachments=%d comments=%d seeds=%d nested=%d hosts=%d\n",
			stats.Metadata.WithAuthors,
			stats.Metadata.WithLinks,
			stats.Metadata.WithAttachments,
			stats.Metadata.WithComments,
			stats.Metadata.Seeds,
			stats.Metadata.Nested,
			stats.Metadata.Hosts,
		)
	}
	if stats.Corpus != nil {
		parts := make([]string, 0, 6)
		if stats.Corpus.Mode != "" {
			parts = append(parts, "mode="+stats.Corpus.Mode)
		}
		parts = append(parts,
			fmt.Sprintf("pages=%d", stats.Corpus.PageCount),
			fmt.Sprintf("seeds=%d", stats.Corpus.SeedCount),
		)
		if stats.Corpus.IndexedAt != "" {
			parts = append(parts, "indexed "+stats.Corpus.IndexedAt)
		}
		if stats.Corpus.CompletedAt != "" {
			parts = append(parts, "crawl completed "+stats.Corpus.CompletedAt)
		}
		if stats.Corpus.SucceededAt != "" {
			parts = append(parts, "last successful crawl "+stats.Corpus.SucceededAt)
		}
		fmt.Printf("corpus: %s\n", strings.Join(parts, " "))
	}

	return staleExit("stats", stats.Corpus, *failIfStale, reindexHint(sourcesFromConfig(cfg.File.Sources), dbPath, *configPath))
}

// staleExit reports a stale index and returns the exit code the command should use. A
// timestamp that cannot be read is reported the same way: a corrupt record must not pass a
// CI gate by looking fresh.
func staleExit(command string, snapshot *db.CorpusSnapshot, enabled bool, reindex string) int {
	if !enabled {
		return exitCodeOK
	}

	if err := service.StaleError(snapshot, reindex); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", command, err)
		return exitCodeInvalidUsage
	}

	return exitCodeOK
}

// reindexHint renders the command that refreshes the database this process checked. The
// database is always named: the default database lives inside the indexed folder, so a bare
// "index <folder>" can update a different file. The sources stay a placeholder when the
// command only knew the database, and a --config the user passed is repeated because the
// embedding settings have to match the stored identity.
func reindexHint(sources []indexer.Source, dbPath, configPath string) string {
	parts := make([]string, 0, 7)
	parts = append(parts, "confluence2md-indexer", "index")

	switch {
	case len(sources) == 0:
		parts = append(parts, "<folder>")
	case len(sources) == 1 && sources[0].ID == indexer.DefaultSourceID:
		parts = append(parts, shellQuote(sources[0].Folder))
	default:
		for _, source := range sources {
			parts = append(parts, "--source", shellQuote(source.ID+"="+source.Folder))
		}
	}
	parts = append(parts, "--db", shellQuote(dbPath))

	if configPath = strings.TrimSpace(configPath); configPath != "" {
		parts = append(parts, "--config", shellQuote(configPath))
	}

	return strings.Join(parts, " ")
}

// resolveIndexSources picks what to index: --source flags, then a folder argument, then
// the sources in the configuration file, then the working directory. The first two
// cannot be combined, because they would silently drop one or the other.
func resolveIndexSources(folders, specs []string, configured []config.Source) ([]indexer.Source, error) {
	if len(specs) > 0 {
		if len(folders) > 0 {
			return nil, errors.New("give either a folder argument or --source flags, not both")
		}

		sources := make([]indexer.Source, 0, len(specs))
		for _, spec := range specs {
			source, err := indexer.ParseSourceSpec(spec)
			if err != nil {
				return nil, fmt.Errorf("--source: %w", err)
			}
			sources = append(sources, source)
		}
		return normalizeSources(sources)
	}

	if len(folders) == 1 {
		return normalizeSources(indexer.SingleSource(folders[0]))
	}

	if len(configured) > 0 {
		sources := make([]indexer.Source, 0, len(configured))
		for _, source := range configured {
			sources = append(sources, indexer.Source{ID: source.ID, Type: source.Type, Folder: source.Path})
		}
		return normalizeSources(sources)
	}

	return normalizeSources(indexer.SingleSource("."))
}

// sourcesFromConfig turns the configured sources into the list a re-index command
// repeats. A hint that left them out would let the folder the user fills in replace
// the configured list with a single default source, which removes the others' documents.
func sourcesFromConfig(configured []config.Source) []indexer.Source {
	sources := make([]indexer.Source, 0, len(configured))
	for _, source := range configured {
		sources = append(sources, indexer.Source{ID: source.ID, Type: source.Type, Folder: source.Path})
	}
	return sources
}

func normalizeSources(sources []indexer.Source) ([]indexer.Source, error) {
	normalized, err := indexer.NormalizeSources(sources)
	if err != nil {
		return nil, fmt.Errorf("sources: %w", err)
	}
	return normalized, nil
}

// resolveIndexDBPath keeps the default database inside the indexed folder only when
// there is one folder to put it in; several sources need an explicit location.
func resolveIndexDBPath(sources []indexer.Source, dbPathFlag string, configuredPath string) (string, error) {
	if len(sources) > 1 && strings.TrimSpace(dbPathFlag) == "" && strings.TrimSpace(configuredPath) == "" {
		return "", errors.New("indexing several sources needs --db or db.path, because there is no single folder to hold the database")
	}

	return resolveDBPath(sources[0].Folder, dbPathFlag, configuredPath)
}

// runRemoveSource drops one source's documents from an existing index. There is no folder
// to put a default database in, so the database has to be named.
func (a *App) runRemoveSource(sourceID, dbPathFlag, configuredPath string, jsonOutput bool) int {
	if strings.TrimSpace(dbPathFlag) == "" && strings.TrimSpace(configuredPath) == "" {
		fmt.Fprintln(os.Stderr, "index: --remove-source needs --db or db.path")
		return exitCodeInvalidUsage
	}
	dbPath, err := filepath.Abs(firstNonBlank(dbPathFlag, configuredPath))
	if err != nil {
		fmt.Fprintf(os.Stderr, "index: resolve db path: %v\n", err)
		return exitCodeInvalidUsage
	}

	resp, err := service.RemoveSource(context.Background(), dbPath, sourceID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "index: %v\n", err)
		return exitCodeInvalidUsage
	}

	if jsonOutput {
		b, _ := json.MarshalIndent(map[string]any{
			"schemaVersion":      outputSchemaV1,
			"command":            "remove-source",
			"dbPath":             resp.DBPath,
			"sourceId":           resp.SourceID,
			"deleted":            resp.Deleted,
			"remainingDocuments": resp.RemainingDocuments,
		}, "", "  ")
		fmt.Println(string(b))
		return exitCodeOK
	}

	fmt.Printf("removed %d documents of source %s from %s\n", resp.Deleted, resp.SourceID, resp.DBPath)
	fmt.Printf("documents remaining: %d\n", resp.RemainingDocuments)
	return exitCodeOK
}

// firstNonBlank returns the first value that carries something other than whitespace.
func firstNonBlank(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// progressWriter returns the callback that prints progress events, or nil when progress
// was not asked for. Events go to stderr as one JSON object per line, so stdout keeps
// carrying only the final result; the version line on stderr is the one non-JSON line.
func progressWriter(enabled bool) func(service.ProgressEvent) {
	if !enabled {
		return nil
	}

	encoder := json.NewEncoder(os.Stderr)
	return func(event service.ProgressEvent) {
		_ = encoder.Encode(event)
	}
}

// sourceResultsJSON is the stable JSON shape of what each source contributed.
func sourceResultsJSON(results []service.SourceResult) []map[string]any {
	out := make([]map[string]any, 0, len(results))
	for _, result := range results {
		entry := map[string]any{
			"id":           result.ID,
			"type":         result.Type,
			"folder":       result.Folder,
			"metadataPath": result.MetadataPath,
			"pageCount":    result.PageCount,
			"checkedFiles": result.CheckedFiles,
		}
		if result.SkippedFiles > 0 {
			entry["skippedFiles"] = result.SkippedFiles
		}
		if len(result.SkipReasons) > 0 {
			entry["skipReasons"] = result.SkipReasons
		}
		if len(result.PartialDocuments) > 0 {
			partial := make([]map[string]any, 0, len(result.PartialDocuments))
			for _, document := range result.PartialDocuments {
				partial = append(partial, map[string]any{"path": document.Path, "reason": document.Reason, "missing": document.Missing, "total": document.Total})
			}
			entry["partialDocuments"] = partial
		}
		out = append(out, entry)
	}
	return out
}

// skipReasonText lists skipped files by reason in a stable order, for example
// "1 encrypted, 2 no text".
func skipReasonText(reasons map[string]int) string {
	names := make([]string, 0, len(reasons))
	for name := range reasons {
		names = append(names, name)
	}
	sort.Strings(names)

	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%d %s", reasons[name], name))
	}

	return strings.Join(parts, ", ")
}

// shellQuote wraps a value that a shell would split or expand. Single quotes are literal in
// POSIX shells and PowerShell; a value carrying one falls back to double quotes with the
// characters both shells still read escaped.
func shellQuote(value string) string {
	if value == "" {
		return `""`
	}
	if !strings.ContainsAny(value, " \t'\"$`&|<>()*?[]{}!;#~") {
		return value
	}
	if !strings.ContainsRune(value, '\'') {
		return "'" + value + "'"
	}

	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(value)

	return `"` + escaped + `"`
}

func (a *App) printUsage(out *os.File) {
	_, _ = fmt.Fprintln(out, "confluence2md-indexer - index and query confluence2md output")
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "Usage:")
	_, _ = fmt.Fprintln(out, "  confluence2md-indexer index [folder] [--db path] [--config file] [--rebuild] [--json] [--skip-embeddings] [--source id=folder ...] [--progress]")
	_, _ = fmt.Fprintln(out, "  confluence2md-indexer index --remove-source id --db path [--config file] [--json]")
	_, _ = fmt.Fprintln(out, "  confluence2md-indexer query --q text [--db path] [--config file] [--mode hybrid|lexical|vector] [--fusion weighted|rrf] [--offset N] [--limit N] [--json] [--explain] [--lexical-only]")
	_, _ = fmt.Fprintln(out, "  confluence2md-indexer stats [--db path] [--config file] [--json]")
	_, _ = fmt.Fprintln(out, "  confluence2md-indexer document --id documentId [--section N] [--db path] [--config file] [--json]")
	_, _ = fmt.Fprintln(out, "  confluence2md-indexer --version")
	_, _ = fmt.Fprintln(out, "  confluence2md-indexer help")
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "Metadata filters, accepted by query (metadata comes from the crawler output):")
	_, _ = fmt.Fprintln(out, "  --space <key>                space_key, repeatable")
	_, _ = fmt.Fprintln(out, "  --source <id>                source id from indexing, repeatable")
	_, _ = fmt.Fprintln(out, "  --page-id <id>               single page")
	_, _ = fmt.Fprintln(out, "  --host <host>                crawled host, for corpora that span sites")
	_, _ = fmt.Fprintln(out, "  --author <name>              creator or last modifier, case-insensitive")
	_, _ = fmt.Fprintln(out, "  --created-by <name>          creator only           --modified-by <name>  last modifier only")
	_, _ = fmt.Fprintln(out, "  --depth-min N --depth-max N  crawl depth range; 1 excludes seed pages")
	_, _ = fmt.Fprintln(out, "  --seed-only                  only the pages the crawl started from")
	_, _ = fmt.Fprintln(out, "  --has-attachments            only pages that carry an attachment")
	_, _ = fmt.Fprintln(out, "  --from/--to YYYY-MM-DD       last_modified_at bounds   --updated-since 30d|2w|12h")
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "Metadata ranking priors, off unless requested (--priors recency,authority,seed,depth,richness):")
	_, _ = fmt.Fprintln(out, "  --priors <list>              recency, authority, seed, depth, richness")
	_, _ = fmt.Fprintln(out, "  --prior-strength <0..1>      largest relative score adjustment (default 0.15)")
	_, _ = fmt.Fprintln(out, "  --recency-half-life <age>    age at which recency halves (default 180d)")
	_, _ = fmt.Fprintln(out, "  --source-weight id=weight    score multiplier for one source, repeatable (off by default)")
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "A query section in the configuration file can supply defaults for mode, fusion,")
	_, _ = fmt.Fprintln(out, "alpha, top_k, candidate_k, expand and the priors; a flag you pass still wins.")
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "Indexing defaults to incremental mode; use --rebuild for full rebuild.")
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "Embedding flags, accepted by index and query:")
	_, _ = fmt.Fprintln(out, "  --embedding <id>             provider id, or \"list\" to enumerate providers")
	_, _ = fmt.Fprintln(out, "  --embedding-model <name>     provider model name")
	_, _ = fmt.Fprintln(out, "  --embedding-base-url <url>   base URL for HTTP providers")
	_, _ = fmt.Fprintln(out, "  --embedding-path <path>      embeddings path appended to the base URL")
	_, _ = fmt.Fprintln(out, "  --embedding-dim <n>          vector size when the model is not known locally")
	_, _ = fmt.Fprintln(out, "  --embedding-api-key-env <V>  name of the variable holding the API key")
	_, _ = fmt.Fprintln(out, "  --embedding-header k=v       extra request header (repeatable)")
	_, _ = fmt.Fprintln(out, "  --embedding-query-param k=v  extra query parameter (repeatable)")
	_, _ = fmt.Fprintln(out, "  --embedding-document-prefix <text> / --embedding-query-prefix <text>")
	_, _ = fmt.Fprintln(out, "  --embedding-batch-size <n>   --embedding-timeout <dur>   --embedding-max-retries <n>")
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "Query and index must use the same embedding identity; a mismatch is reported")
	_, _ = fmt.Fprintln(out, "instead of returning empty results.")
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "Configuration file, accepted by every subcommand:")
	_, _ = fmt.Fprintln(out, "  --config <file>              YAML file with db and embedding sections;")
	_, _ = fmt.Fprintln(out, "                               defaults to config.yaml when it exists")
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "A setting resolves from the flag you pass, then the CONFLUENCE2MD_EMBEDDING_*")
	_, _ = fmt.Fprintln(out, "environment variable, then the configuration file, then the built-in default.")
}

// firstSpace returns the first value that carries something other than whitespace. It
// keeps the single-valued SpaceKey field populated for callers that still read it
// while Spaces carries the whole list.
func firstSpace(values []string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}

	return ""
}

// optionalDepth turns the -1 sentinel of the depth flags into "unbounded".
func optionalDepth(value int) *int {
	if value < 0 {
		return nil
	}

	return &value
}

// parseUpdatedSince turns a relative age into the absolute lower bound the SQL
// comparison needs.
func parseUpdatedSince(value string, now time.Time) (string, error) {
	age, err := query.ParseAge(value)
	if err != nil {
		return "", fmt.Errorf("query --updated-since %w", err)
	}
	if age == 0 {
		return "", nil
	}

	return now.Add(-age).Format(time.RFC3339), nil
}

// formatPriorFactors renders prior values in a stable order, so explain output does
// not depend on map iteration order.
func formatPriorFactors(factors map[string]float64) string {
	names := make([]string, 0, len(factors))
	for name := range factors {
		names = append(names, name)
	}
	sort.Strings(names)

	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s=%.2f", name, factors[name]))
	}

	return strings.Join(parts, ",")
}

func summarizeText(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if max <= 3 || len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}

// resolveSourceWeights combines the weights the configuration file lists with the
// --source-weight flags. A flag for a source replaces its configured weight, and the rest
// stay, so one invocation can adjust a configured setup without restating it.
func resolveSourceWeights(fileQuery *config.Query, specs []string) (map[string]float64, error) {
	weights, err := fileQuery.SourceWeightMap()
	if err != nil {
		return nil, fmt.Errorf("query.source_weights: %w", err)
	}

	for _, spec := range specs {
		id, value, found := strings.Cut(spec, "=")
		if !found {
			return nil, fmt.Errorf("--source-weight %q must be written id=weight", spec)
		}

		weight, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return nil, fmt.Errorf("--source-weight %q: the weight is not a number", spec)
		}

		if weights == nil {
			weights = map[string]float64{}
		}
		weights[strings.TrimSpace(id)] = weight
	}

	if err := query.ValidateSourceWeights(weights); err != nil {
		return nil, fmt.Errorf("--source-weight: %w", err)
	}

	return weights, nil
}

func buildExplainSummary(results []query.Result, req query.Request) []string {
	effectiveFusion := req.Fusion
	switch req.Mode {
	case "lexical":
		effectiveFusion = "lexical"
	case "vector":
		effectiveFusion = "vector"
	}

	lines := []string{
		fmt.Sprintf("mode=%s", req.Mode),
		fmt.Sprintf("fusion=%s", effectiveFusion),
		fmt.Sprintf("alpha=%.2f", req.Alpha),
		fmt.Sprintf("rrf-k=%d", req.RRFK),
		fmt.Sprintf("expand=%d", req.Expand),
		fmt.Sprintf("returned=%d", len(results)),
	}
	if len(results) == 0 {
		return lines
	}

	if len(req.SourceWeights) > 0 {
		ids := make([]string, 0, len(req.SourceWeights))
		for id := range req.SourceWeights {
			ids = append(ids, id)
		}
		sort.Strings(ids)

		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, fmt.Sprintf("%s=%g", id, req.SourceWeights[id]))
		}
		lines = append(lines, "source-weights="+strings.Join(parts, ","))
	}

	best := results[0]
	weightedLex := req.Alpha * best.Lexical
	weightedVec := (1 - req.Alpha) * best.Vector
	lines = append(lines, fmt.Sprintf("top chunk=%s fused=%.4f lexical=%.4f vector=%.4f", best.ChunkID, best.Fused, best.Lexical, best.Vector))
	if effectiveFusion == "weighted" {
		lines = append(lines, fmt.Sprintf("top weighted-components lex=%.4f vec=%.4f", weightedLex, weightedVec))
	}
	if best.ContextChunkCount > 0 {
		lines = append(lines,
			fmt.Sprintf("top context-range=%d..%d (%d chunks)", best.ContextStartIndex, best.ContextEndIndex, best.ContextChunkCount),
		)
	}

	if req.Priors.Enabled() {
		resolved := req.Priors.Resolved()
		names := make([]string, 0, len(resolved.Priors))
		for _, prior := range resolved.Priors {
			names = append(names, string(prior))
		}
		lines = append(lines, fmt.Sprintf(
			"priors=%s strength=%.2f recency-half-life=%s",
			strings.Join(names, ","), resolved.Strength, resolved.RecencyHalfLife,
		))
		if len(best.MetadataFactors) > 0 {
			lines = append(lines, "top metadata factors="+formatPriorFactors(best.MetadataFactors))
		}
		if best.MetadataBoost != 0 {
			lines = append(lines, fmt.Sprintf("top metadata boost=+%.4f", best.MetadataBoost))
		}
	}

	sorted := append([]query.Result(nil), results...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Fused > sorted[j].Fused })
	if len(sorted) > 1 {
		gap := sorted[0].Fused - sorted[1].Fused
		lines = append(lines, fmt.Sprintf("top gap=%.4f", gap))
	}

	return lines
}

// resolveDBPath picks the index location: --db when the user passed it, then
// db.path from the configuration file, then the default file inside the indexed
// folder.
func resolveDBPath(folder string, dbPathFlag string, configuredPath string) (string, error) {
	switch {
	case strings.TrimSpace(dbPathFlag) != "":
		return filepath.Abs(dbPathFlag)
	case strings.TrimSpace(configuredPath) != "":
		return filepath.Abs(configuredPath)
	}

	folderAbs, err := filepath.Abs(folder)
	if err != nil {
		return "", fmt.Errorf("resolve folder %q: %w", folder, err)
	}
	return filepath.Join(folderAbs, defaultDBFileName), nil
}

func parseOptionalDate(flagName, value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse("2006-01-02", value)
	if err != nil {
		return time.Time{}, fmt.Errorf("query %s must be YYYY-MM-DD", flagName)
	}
	return t, nil
}

func isOneOf(value string, allowed ...string) bool {
	return slices.Contains(allowed, value)
}
