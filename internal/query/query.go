package query

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/gkoos/confluence2md-indexer/internal/db"
	"github.com/gkoos/confluence2md-indexer/internal/embedding"
)

// Modes lists the retrieval modes a request may select, in documentation order.
var Modes = []string{"hybrid", "lexical", "vector"}

// Fusions lists the fusion strategies a request may select.
var Fusions = []string{"weighted", "rrf"}

// Groups lists the result granularities a request may select. Chunk-level results are
// the default, so an empty Group means "chunk".
var Groups = []string{"document"}

type Request struct {
	Text       string
	Mode       string
	Fusion     string
	Alpha      float64
	RRFK       int
	TopK       int
	Offset     int
	Limit      int
	CandidateK int
	Expand     int
	// MaxPerPage caps how many chunks of the same document may appear in the
	// results. Zero means unlimited, which keeps the default behaviour intact. It is
	// omitted from the echoed request when unset, so an opt-in shaping option never
	// changes the default JSON contract.
	MaxPerPage int `json:",omitempty"`
	// Group selects the result granularity. "document" returns one result per page,
	// carrying its best chunk; empty keeps the chunk-level contract.
	Group string `json:",omitempty"`
	// Facets lists the dimensions to count over the matching set. Empty is the
	// default and omits the facets block entirely.
	Facets  []string `json:",omitempty"`
	Filters db.SearchFilters
	// SourceWeights scales the fused score of every result from the named sources. Empty
	// is the default and leaves ranking exactly as fusion and priors produced it.
	SourceWeights map[string]float64 `json:",omitempty"`
	// Embedding configures provider resolution for this query. It is not part of
	// the request contract: the command or API layer fills it in.
	Embedding embedding.Options `json:"-"`
	// Priors are the metadata ranking signals to apply. They are empty by default,
	// which leaves ranking exactly as text relevance and fusion produced it.
	Priors PriorConfig `json:"-"`
}

type Result struct {
	Rank          int    `json:"rank"`
	ChunkID       string `json:"chunkId"`
	DocumentID    string `json:"documentId"`
	PageID        string `json:"pageId"`
	Title         string `json:"title"`
	LocalPath     string `json:"localPath"`
	SpaceKey      string `json:"spaceKey"`
	SourceID      string `json:"sourceId"`
	SourceType    string `json:"sourceType"`
	SourceURL     string `json:"sourceUrl"`
	CanonicalURL  string `json:"canonicalUrl,omitempty"`
	ChunkText     string `json:"chunkText"`
	BaseChunkText string `json:"baseChunkText,omitempty"`
	ChunkIndex    int    `json:"chunkIndex"`
	// Section is the heading breadcrumb of the chunk, omitted for text above the first
	// heading; SectionIndex is the section to read whole for more context.
	Section           string  `json:"section,omitempty"`
	SectionIndex      int     `json:"sectionIndex"`
	ContextStartIndex int     `json:"contextStartIndex,omitempty"`
	ContextEndIndex   int     `json:"contextEndIndex,omitempty"`
	ContextChunkCount int     `json:"contextChunkCount,omitempty"`
	Lexical           float64 `json:"lexicalScore"`
	Vector            float64 `json:"vectorScore"`
	Fused             float64 `json:"fusedScore"`
	Fusion            string  `json:"fusion"`
	// MetadataBoost is the adjustment the enabled priors applied, in the same units
	// as the fused score. It is omitted when no prior is enabled.
	MetadataBoost float64 `json:"metadataBoost,omitempty"`
	// SourceWeight is the multiplier the request set for this result's source. It is
	// omitted when no weight applied, which includes a weight of 1.
	SourceWeight float64 `json:"sourceWeight,omitempty"`
	// MetadataFactors holds the normalised value of every enabled prior for this
	// result, which makes the adjustment explainable.
	MetadataFactors map[string]float64 `json:"metadataFactors,omitempty"`
	// ChunkCount is how many of the page's chunks matched. It is set only in document
	// grouping, where one result stands for the whole page.
	ChunkCount int `json:"chunkCount,omitempty"`
	// Metadata is the crawler metadata of the result's document; it is omitted when
	// the crawler reported none.
	Metadata db.DocumentMetadata `json:"metadata,omitzero"`
}

// Response is one query's output: the shaped, paginated results, the size of the shaped
// set before pagination, and the facet counts the request asked for.
type Response struct {
	Results []Result
	Total   int
	Facets  Facets
}

func Run(ctx context.Context, database *sql.DB, provider embedding.Provider, req Request) ([]Result, int, error) {
	response, err := RunWithFacets(ctx, database, provider, req)
	if err != nil {
		return nil, 0, err
	}

	return response.Results, response.Total, nil
}

// RunWithFacets is Run with the facet counts the request asked for. Run stays the plain
// results-and-total entry point, so adding facets never changes an existing caller.
func RunWithFacets(ctx context.Context, database *sql.DB, provider embedding.Provider, req Request) (Response, error) {
	if database == nil {
		return Response{}, fmt.Errorf("database is nil")
	}
	if err := requireVectorProvider(provider, req.Mode); err != nil {
		return Response{}, err
	}

	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" {
		return Response{}, nil
	}
	if err := ValidateSourceWeights(req.SourceWeights); err != nil {
		return Response{}, err
	}

	dimensions, err := ParseFacets(strings.Join(req.Facets, ","))
	if err != nil {
		return Response{}, err
	}
	req.Facets = dimensions

	if req.TopK <= 0 {
		req.TopK = 10
	}
	if req.Offset < 0 {
		req.Offset = 0
	}
	if req.Limit <= 0 {
		req.Limit = req.TopK
	}
	if req.CandidateK <= 0 {
		req.CandidateK = 50
	}
	if req.MaxPerPage < 0 {
		req.MaxPerPage = 0
	}
	if req.Alpha < 0 || req.Alpha > 1 {
		req.Alpha = 0.70
	}
	if req.RRFK <= 0 {
		req.RRFK = 60
	}
	if req.Priors.Enabled() {
		// Resolve once, so every result and the explain output see the same defaults.
		req.Priors = req.Priors.Resolved()
	}
	req.Filters.Candidate = req.CandidateK

	// Guard the vector channel before using it: comparing a query vector against
	// vectors from another identity scores zero everywhere and would silently
	// return "no results" instead of reporting the mismatch.
	if req.Mode == "vector" || req.Mode == "hybrid" {
		manifest, err := db.EmbeddingManifest(ctx, database)
		if err != nil {
			return Response{}, fmt.Errorf("query embedding manifest: %w", err)
		}
		if err := verifyEmbeddingIdentity(provider, manifest); err != nil {
			return Response{}, err
		}
		req.Filters.EmbeddingName = provider.Name()
	}

	var lexical []db.Candidate
	var vector []db.Candidate

	if req.Mode == "lexical" || req.Mode == "hybrid" {
		var err error
		lexical, err = db.SearchLexical(ctx, database, req.Text, req.Filters)
		if err != nil {
			return Response{}, fmt.Errorf("lexical search: %w", err)
		}
	}

	if req.Mode == "vector" || req.Mode == "hybrid" {
		vecs, err := provider.Embed(ctx, embedding.KindQuery, []string{req.Text})
		if err != nil {
			return Response{}, fmt.Errorf("query embedding: %w", err)
		}
		if len(vecs) > 0 {
			vector, err = db.SearchVector(ctx, database, vecs[0], req.Filters)
			if err != nil {
				return Response{}, fmt.Errorf("vector search: %w", err)
			}
		}
	}

	allResults, candidates := fuseWithCandidates(req, lexical, vector)
	// Grouping collapses each page to its best chunk before the cap runs, which is
	// why --max-per-page is a no-op in this mode: there is already one row per
	// document, and chunkCount still reports every chunk that matched.
	if req.Group == "document" {
		allResults = groupByDocument(allResults)
	}
	// The per-page cap runs before truncation, so the slots a long page would have
	// taken with near-duplicate passages go to other documents instead.
	allResults = capPerDocument(allResults, req.MaxPerPage)
	// Facets describe the matching set, not the returned page, so they are counted
	// before truncation. Every shaping stage above only removes duplicate chunks of
	// one document, which cannot change a document count.
	facets := buildFacets(req.Facets, allResults, candidates)
	if len(allResults) > req.TopK {
		allResults = allResults[:req.TopK]
	}
	total := len(allResults)

	start := min(req.Offset, total)
	end := min(start+req.Limit, total)

	results := append([]Result(nil), allResults[start:end]...)
	if req.Expand > 0 {
		if err := applyExpansion(ctx, database, results, req.Expand); err != nil {
			return Response{}, fmt.Errorf("apply expansion: %w", err)
		}
	}
	for i := range results {
		results[i].Rank = start + i + 1
	}

	return Response{Results: results, Total: total, Facets: facets}, nil
}

// groupByDocument collapses the ranked chunks into one result per page. The input is
// already sorted, so the first chunk of a document is its highest-scoring one and its
// score becomes the page's score; equal page scores keep the existing chunk-id order.
// ChunkCount records how many of the page's chunks matched, so a caller can tell a
// one-passage page from a page that dominated the ranking.
func groupByDocument(results []Result) []Result {
	if len(results) == 0 {
		return results
	}

	counts := make(map[string]int, len(results))
	for _, result := range results {
		counts[result.DocumentID]++
	}

	grouped := make([]Result, 0, len(counts))
	seen := make(map[string]bool, len(counts))
	for _, result := range results {
		if seen[result.DocumentID] {
			continue
		}
		seen[result.DocumentID] = true
		result.ChunkCount = counts[result.DocumentID]
		grouped = append(grouped, result)
	}

	return grouped
}

// capPerDocument keeps at most maxPerPage chunks of one document in the ranked
// list. It is applied to the already-sorted results, so the retained rows and their
// order are the top of what the caller would have received without the cap.
func capPerDocument(results []Result, maxPerPage int) []Result {
	if maxPerPage <= 0 {
		return results
	}

	kept := make([]Result, 0, len(results))
	perDocument := make(map[string]int, len(results))
	for _, result := range results {
		if perDocument[result.DocumentID] >= maxPerPage {
			continue
		}
		perDocument[result.DocumentID]++
		kept = append(kept, result)
	}

	return kept
}

func applyExpansion(ctx context.Context, database *sql.DB, results []Result, expand int) error {
	for i := range results {
		window, err := db.FetchChunkWindow(ctx, database, results[i].DocumentID, results[i].ChunkIndex, expand)
		if err != nil {
			return err
		}
		if len(window) == 0 {
			continue
		}

		parts := make([]string, 0, len(window))
		results[i].BaseChunkText = results[i].ChunkText
		results[i].ContextStartIndex = window[0].ChunkIndex
		results[i].ContextEndIndex = window[len(window)-1].ChunkIndex
		results[i].ContextChunkCount = len(window)
		for _, item := range window {
			parts = append(parts, strings.TrimSpace(item.Text))
		}
		results[i].ChunkText = strings.Join(parts, "\n\n")
	}

	return nil
}

func fuse(req Request, lexical, vector []db.Candidate) []Result {
	results, _ := fuseWithCandidates(req, lexical, vector)

	return results
}

// fuseWithCandidates returns the ranked results and the candidate rows behind them, so
// stages that need metadata fusion already read (facets, priors) do not query again.
func fuseWithCandidates(req Request, lexical, vector []db.Candidate) ([]Result, map[string]db.Candidate) {
	// A channel only speaks when it scored something: both BM25 (negated, so higher
	// is better) and cosine similarity treat zero as "no signal". Filtering here,
	// on the raw score, keeps the weakest real match, which min-max normalisation
	// maps to exactly zero and the previous version then dropped.
	lexical = withSignal(lexical, func(c db.Candidate) float64 { return c.LexicalScoreRaw })
	vector = withSignal(vector, func(c db.Candidate) float64 { return c.VectorScoreRaw })

	// Source weights scale the raw scores before they are normalised; rank fusion has no
	// raw scores, so it is weighted after fusion instead.
	if !usesRRF(req) {
		lexical = scaleRawScores(lexical, req.SourceWeights, func(c *db.Candidate, w float64) { c.LexicalScoreRaw *= w })
		vector = scaleRawScores(vector, req.SourceWeights, func(c *db.Candidate, w float64) { c.VectorScoreRaw *= w })
	}

	lexNorm := normalizeScores(lexical, func(c db.Candidate) float64 { return c.LexicalScoreRaw })
	vecNorm := normalizeScores(vector, func(c db.Candidate) float64 { return c.VectorScoreRaw })

	combined := map[string]*Result{}
	// candidates remembers the row behind every result, so priors can read the
	// metadata long after the channel lists have been consumed.
	candidates := map[string]db.Candidate{}
	merge := func(c db.Candidate) *Result {
		if existing, ok := combined[c.ChunkID]; ok {
			return existing
		}
		candidates[c.ChunkID] = c
		r := &Result{
			ChunkID:      c.ChunkID,
			DocumentID:   c.DocumentID,
			PageID:       c.PageID,
			Title:        c.Title,
			LocalPath:    c.LocalPath,
			SpaceKey:     c.SpaceKey,
			SourceID:     c.SourceID,
			SourceType:   c.SourceType,
			SourceURL:    c.SourceURL,
			CanonicalURL: c.CanonicalURL,
			ChunkText:    c.ChunkText,
			ChunkIndex:   c.ChunkIndex,
			Section:      c.Section,
			SectionIndex: c.SectionIndex,
			Metadata:     c.Metadata(),
		}
		if weight, ok := req.SourceWeights[c.SourceID]; ok && weight != 1 {
			r.SourceWeight = weight
		}
		combined[c.ChunkID] = r
		return r
	}

	for _, c := range lexical {
		r := merge(c)
		r.Lexical = lexNorm[c.ChunkID]
	}
	for _, c := range vector {
		r := merge(c)
		r.Vector = vecNorm[c.ChunkID]
	}

	if req.Mode == "lexical" {
		for _, r := range combined {
			r.Fused = r.Lexical
			r.Fusion = "lexical"
		}
	} else if req.Mode == "vector" {
		for _, r := range combined {
			r.Fused = r.Vector
			r.Fusion = "vector"
		}
	} else if req.Fusion == "rrf" {
		rrf(req, lexical, vector, combined)
	} else {
		for _, r := range combined {
			r.Fused = req.Alpha*r.Lexical + (1-req.Alpha)*r.Vector
			r.Fusion = "weighted"
		}
	}

	// Priors run after fusion and before truncation, so they can reorder the
	// candidates that fusion produced but never invent relevance of their own.
	if req.Priors.Enabled() {
		applyPriors(req.Priors, combined, candidates)
	}
	if usesRRF(req) {
		weightRankedScores(req.SourceWeights, combined, candidates)
	}

	out := make([]Result, 0, len(combined))
	for _, r := range combined {
		out = append(out, *r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Fused == out[j].Fused {
			return out[i].ChunkID < out[j].ChunkID
		}
		return out[i].Fused > out[j].Fused
	})

	return out, candidates
}

func rrf(req Request, lexical, vector []db.Candidate, combined map[string]*Result) {
	ranksL := rankMap(lexical)
	ranksV := rankMap(vector)
	for chunkID, r := range combined {
		score := 0.0
		if rank, ok := ranksL[chunkID]; ok {
			score += 1.0 / float64(req.RRFK+rank)
		}
		if rank, ok := ranksV[chunkID]; ok {
			score += 1.0 / float64(req.RRFK+rank)
		}
		r.Fused = score
		r.Fusion = "rrf"
	}
}

// applyPriors folds the metadata signals into every fused score.
//
// The adjustment is multiplicative and bounded by the configured strength, which
// keeps it meaningful for both fusion modes: a weighted score near 1.0 and an RRF
// score near 0.03 scale the same way, and a prior can never outrank a clearly better
// text match. The mean of the enabled prior values is used, so enabling another prior
// does not inflate the boost.
func applyPriors(config PriorConfig, combined map[string]*Result, candidates map[string]db.Candidate) {
	resolved := config.Resolved()

	for chunkID, result := range combined {
		candidate, ok := candidates[chunkID]
		if !ok {
			continue
		}

		factors := resolved.Values(candidate)
		total := 0.0
		for _, value := range factors {
			total += value
		}
		mean := total / float64(len(factors))

		boost := result.Fused * resolved.Strength * mean
		result.Fused += boost
		result.MetadataBoost = boost
		result.MetadataFactors = factors
	}
}

// withSignal keeps the candidates a channel actually scored, dropping the rows it
// returned with no similarity at all.
func withSignal(candidates []db.Candidate, selector func(db.Candidate) float64) []db.Candidate {
	kept := make([]db.Candidate, 0, len(candidates))
	for _, c := range candidates {
		if selector(c) > 0 {
			kept = append(kept, c)
		}
	}

	return kept
}

func rankMap(candidates []db.Candidate) map[string]int {
	m := map[string]int{}
	for i, c := range candidates {
		if _, exists := m[c.ChunkID]; !exists {
			m[c.ChunkID] = i + 1
		}
	}
	return m
}

func normalizeScores(candidates []db.Candidate, selector func(db.Candidate) float64) map[string]float64 {
	out := map[string]float64{}
	if len(candidates) == 0 {
		return out
	}
	min := selector(candidates[0])
	max := min
	for _, c := range candidates {
		v := selector(c)
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	if max == min {
		for _, c := range candidates {
			if max <= 0 {
				// Every candidate scored zero, so this channel carries no signal.
				// Reporting 0 (rather than 1) keeps them out of the results
				// instead of ranking them all equally.
				out[c.ChunkID] = 0
				continue
			}
			out[c.ChunkID] = 1
		}
		return out
	}
	for _, c := range candidates {
		v := selector(c)
		out[c.ChunkID] = (v - min) / (max - min)
	}
	return out
}

// verifyEmbeddingIdentity refuses to compare vectors from different spaces. The
// stored identity is authoritative: a provider mismatch, a missing API key or a
// re-index with a different model all land here instead of degrading into empty
// results.
func verifyEmbeddingIdentity(provider embedding.Provider, manifest *db.Manifest) error {
	if manifest == nil || manifest.Chunks == 0 {
		return fmt.Errorf(
			"the index holds no embeddings to search with %q; re-index with --embedding %s, or query with --mode lexical",
			provider.Name(), provider.Name(),
		)
	}

	if stored := manifest.SingleName(); stored != "" {
		if stored == provider.Name() {
			return nil
		}
		return fmt.Errorf(
			"embedding mismatch: index vectors are %q but the configured provider is %q; re-index with --rebuild, select the stored provider, or query with --mode lexical",
			stored, provider.Name(),
		)
	}

	return fmt.Errorf(
		"index mixes embedding identities %v; re-index with --rebuild to rebuild it for %q",
		manifest.Names, provider.Name(),
	)
}

// requireVectorProvider guards the vector channel. Modes that need embeddings
// must have a usable provider, and explicitly disabled embeddings must fail with
// guidance instead of silently degrading to lexical-only results.
func requireVectorProvider(provider embedding.Provider, mode string) error {
	if mode != "vector" && mode != "hybrid" {
		return nil
	}
	if provider == nil {
		return fmt.Errorf("query mode %q requires an embedding provider", mode)
	}
	if !provider.Caps().Enabled() {
		return fmt.Errorf(
			"query mode %q requires embeddings, but they are disabled (drop --skip-embeddings or select a provider with --embedding)",
			mode,
		)
	}
	return nil
}
