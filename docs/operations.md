# Operations and Troubleshooting

This guide covers routine operations and common issues.

For command output field definitions, see [output-reference.md](output-reference.md).

## Typical Workflow

1. Export or refresh content using `confluence2md`.
2. Run incremental indexing:

```sh
confluence2md-indexer index ./output
```

3. Execute retrieval queries:

```sh
confluence2md-indexer query --db ./output/confluence2md-index.db --q "search terms"
```

4. Inspect index health:

```sh
confluence2md-indexer stats --db ./output/confluence2md-index.db
```

## Rebuild Strategy

Re-indexing is incremental by default: a document is skipped only when both its
content and its embedding identity match what is already stored, so changing
provider re-embeds the corpus without `--rebuild`.

Use full rebuild when:

- you want to start from an empty database
- the DB file was written by an older build whose schema predates embedding identity tracking
- a release changed how pages are chunked, since that shifts stored chunk boundaries
- index content looks inconsistent

Heading detection follows CommonMark since this release: a section starts only at one to
six `#` followed by a space, a tab or the end of the line, indented at most three
spaces. Pages containing `#hashtag`-style prose, `#TODO:` markers or indented `#` lines
used to split into extra sections and now do not, so their chunk boundaries shift.
Incremental indexing cannot notice that on its own when a page's chunk count happens to
stay the same, so re-run indexing with `--rebuild` once after upgrading.

In rebuild mode the DB file is recreated before indexing, so all pages, chunks and
embeddings are written from scratch. This is destructive to the DB file at that path.

```sh
confluence2md-indexer index ./output --rebuild
```

## Index Freshness and Coverage

`stats` reports the crawl an index was built from, so staleness is visible without
guessing:

```sh
confluence2md-indexer stats --db ./confluence2md-index.db
```

```text
metadata: authors=3 links=0 attachments=2 comments=0 seeds=1 nested=2 hosts=2
corpus: mode=updates pages=3 seeds=1 indexed 2026-09-20T19:04:13Z crawl completed 2026-05-22T10:20:03Z
```

- Compare `crawl completed …` with `indexed …`: a crawl that completed **after** the
  index was written means the crawler output has moved on, so run `index` again.
- `--fail-if-stale` (on `index` and `stats`) turns that comparison into an exit code for CI
  and agents:

  ```sh
  # index into an explicit database, then check that same database
  confluence2md-indexer index ./output --db ./state/confluence2md-index.db --fail-if-stale
  confluence2md-indexer stats --db ./state/confluence2md-index.db --fail-if-stale
  ```

  The command exits 2 and prints a message naming both timestamps when the stored crawl
  completed after the index run started, for example:

  ```text
  stats: index is stale: the crawl completed at 2999-01-01T00:00:00Z, after the index run started at 2026-09-20T19:04:13.5Z; re-index it with: confluence2md-indexer index <folder> --db ./state/confluence2md-index.db
  ```

  The hint always names `--db`, because the default database lives inside the indexed
  folder: replacing `<folder>` alone can update a different file. `index` fills in the
  folder and repeats a `--config` you passed; `stats` only knows the database, so its hint
  keeps `<folder>` as the placeholder. Paths that a shell would split are quoted.

  A fresh index exits 0, and so does one whose crawler recorded no completion timestamp —
  there is nothing to compare. `--json` still prints its payload; the failure goes to
  stderr.
- The check reads what the index stored, so it detects a run that raced the crawler (or a
  clock that disagrees), not a crawl that happened entirely after the run: the database
  never sees the newer `metadata.json`.
- `metadata:` counts the pages that carry each value, which is the quickest way to tell
  whether a filter that matches nothing is a genuine "no such page" or a crawler that
  never wrote the field. `nested` counts pages below the seed level.
- `index` never warns about freshness; this report is the only place it surfaces.
- Both blocks are omitted when the index has nothing to report, so an index built by an
  earlier version still prints its original summary.

## JSON for Automation

Prefer `--json` for scripts and pipelines:

```sh
confluence2md-indexer index ./output --json
confluence2md-indexer query --db ./output/confluence2md-index.db --q "topic" --json
confluence2md-indexer stats --db ./output/confluence2md-index.db --json
```

## Quality Checks

Run before commits or releases:

```sh
go test ./...
go vet ./...
task coverage:check
```

## Common Issues

### Missing metadata or markdown files

Symptoms:

- index preflight failure
- missing file errors

Actions:

- confirm `metadata.json` exists in input folder
- verify every `local_path` points to a real markdown file

### Empty or poor query results

Actions:

- confirm indexing completed successfully
- run `stats` and verify documents/chunks/embeddings counts
- try `--mode lexical` for exact term matches
- increase candidate pool with `--candidate-k`
- add `--expand` for broader local context

### Date filter errors

Symptoms:

- `query --from must be YYYY-MM-DD`
- `query date range invalid: --from must be <= --to`

Actions:

- use date format `YYYY-MM-DD`
- ensure lower bound is not after upper bound

### Embedding mismatch

Symptoms:

- exit code 2 with `query: embedding mismatch: index vectors are "A" but the configured provider is "B"`

Cause:

The index was built with different embedding settings than the query is using. Vectors from different models or dimensions are not comparable, so the query refuses to run instead of returning empty results.

Actions:

- pass the same `--embedding*` flags to `query` that you used for `index`, or set `CONFLUENCE2MD_EMBEDDING_*` once so both commands agree
- inspect the index with `stats` (`embedding identity`, `vector capability`)
- re-index with the settings you want, then query with those same settings
- use `--lexical-only` when only term matching is needed

### Vector channel missing

Symptoms:

- exit code 2 with `query: the index holds no embeddings to search with "..."`.
- `stats` reports `vector ready: false`

Actions:

- the index was built with `--skip-embeddings`; re-index without it
- confirm the provider worked during indexing by checking the `embeddings written` line in index output

### Choosing offline or hosted embeddings

- The default provider is offline and needs no configuration: `bow-local`, a local bag-of-words hashing provider whose vectors measure term overlap.
- For semantic similarity use `--embedding openai`, or `--embedding openai-compatible` against a local server (Ollama, LM Studio, llama.cpp, vLLM) or a hosted OpenAI-compatible API.
- A hosted setup can be written once in `config.yaml` instead of on every command line; see [Configuration File](#configuration-file).
- Setup recipes and the flag reference are in [embedding-providers.md](embedding-providers.md).

### DB path confusion

Notes:

- `index` default DB path is created under the input folder
- `query` and `stats` default to `./confluence2md-index.db` in current directory
- `db.path` in `config.yaml` replaces those defaults whenever `--db` is not passed

Recommendation:

- pass `--db` explicitly in scripted usage
- or set `db.path` once in `config.yaml` so every subcommand agrees on the location

## Configuration File

`db` and `embedding` settings can be written once in an optional YAML file instead of on every command line.
Copy `config.example.yaml` to `config.yaml` in the directory you run from, pass `--config <file>`, or name a
file with `CONFLUENCE2MD_CONFIG`. `config.yaml` is git-ignored, so it may hold a credential; the example is
committed and must stay free of one.

Release builds resolve a setting once, in this order:

1. a flag you passed - presence counts, so a flag with an empty value still wins
2. an environment variable set to a non-empty value
3. a key present in the file
4. the built-in default

| file key | equivalent | notes |
| --- | --- | --- |
| `db.path` | `--db` | used by index, query and stats when `--db` is not passed; empty keeps the database inside the indexed folder |
| `embedding.provider` | `--embedding` / `PROVIDER` | provider id |
| `embedding.model` | `--embedding-model` / `MODEL` | model name |
| `embedding.base_url` | `--embedding-base-url` / `BASE_URL` | endpoint base URL |
| `embedding.path` | `--embedding-path` / `PATH` | path appended to the base URL |
| `embedding.dimension` | `--embedding-dim` / `DIM` | vector size; it must match the index or the mismatch guard stops the query |
| `embedding.api_key_env` | `--embedding-api-key-env` / `API_KEY_ENV` | name of the variable that holds the credential |
| `embedding.api_key` | - | literal credential; set it only when a variable is not an option |
| `embedding.auth_header`, `embedding.auth_scheme` | `AUTH_HEADER`, `AUTH_SCHEME` | auth decoration for gateways such as Azure OpenAI |
| `embedding.headers`, `embedding.query_params` | `HEADERS`, `QUERY_PARAMS` | YAML lists of `key=value` entries |
| `embedding.document_prefix`, `embedding.query_prefix` | `DOCUMENT_PREFIX`, `QUERY_PREFIX` | asymmetric prefixes for E5-style models |
| `embedding.batch_size` | `BATCH_SIZE` | inputs per request |
| `embedding.timeout` | `TIMEOUT` | duration with a unit, for example `45s` or `2m` |
| `embedding.max_retries` | `MAX_RETRIES` | retries after the first attempt (`-1` disables them) |
| `embedding.skip` | `--skip-embeddings` / `SKIP` | index text only and leave the vector channel empty |

Rules worth knowing:

- Credentials: name a variable with `api_key_env` (preferred) or store a literal `api_key`. Setting both is
  rejected, because the winner would be ambiguous. An environment variable that is set but empty counts as
  unset; to clear a value the file supplies, pass the flag with an empty value, for example
  `--embedding-document-prefix ""`.
- Format: keys are `snake_case`, durations carry a unit, and `headers` / `query_params` are YAML lists rather
  than one comma-separated string. The format follows the file extension.
- Unknown keys and malformed values fail with exit code 2 and name the offending key, so a typo cannot quietly
  fall back to a default.
- Only `db` and `embedding` are read from the file. Retrieval settings such as `--mode`, `--fusion`, `--top-k`
  and pagination remain command-line flags.
- `embedding.source` in index JSON output reports the layer that chose the provider id: `flag`, `env`, `config`
  or `default`.
- The file is optional. Tests and the offline smoke gate pin it to an empty file, so a developer's `config.yaml`
  never changes what the gates observe.

## Query Defaults

A `query` section supplies defaults for retrieval settings, so a corpus-specific choice
does not have to be repeated on every command line:

```yaml
query:
  mode: "hybrid"
  fusion: "weighted"
  alpha: 0.70
  top_k: 10
  candidate_k: 50
  expand: 0
  priors: ["recency", "seed"]
  prior_strength: 0.15
  recency_half_life: 90d
```

| file key | equivalent | notes |
| --- | --- | --- |
| `query.mode` | `--mode` | `hybrid`, `lexical` or `vector` |
| `query.fusion` | `--fusion` | `weighted` or `rrf` |
| `query.alpha` | `--alpha` | lexical weight for weighted fusion, `0..1` |
| `query.top_k` | `--top-k` | result count |
| `query.candidate_k` | `--candidate-k` | candidates per channel |
| `query.expand` | `--expand` | adjacent-chunk expansion |
| `query.priors` | `--priors` | list of `recency`, `authority`, `seed`, `depth`, `richness` |
| `query.prior_strength` | `--prior-strength` | `0..1`; `0` means the built-in default of 0.15 |
| `query.recency_half_life` | `--recency-half-life` | a duration such as `90d`, `6w` or `12h`; `0s` means the built-in default of 180d |

Rules:

- A flag you pass wins, **including an empty one**: `--priors ""` turns priors off for
  that query even when the file lists them, and `--mode lexical` overrides a configured
  mode. The flag replaces the file value, it never merges with it.
- `--lexical-only` counts as a decision, so a configured `mode` cannot override it.
- `mode` and `fusion` must match exactly; the accepted values are printed in the error.
- Zero means "unset" for `prior_strength` and `recency_half_life`, matching how the
  other numeric settings treat zero.
- The merged values are echoed in the `request` block of JSON output, so a scripted
  query shows what it actually ran with.
- `index` and `stats` ignore this section; it only shapes `query`.

## Metadata Filters

Query filters use the crawler metadata that indexing stores, so they narrow both the
lexical and the vector channel before ranking:

```sh
# everything a person wrote or last touched, oldest first in the output
confluence2md-indexer query --db ./confluence2md-index.db --q "release checklist" --author "Ada Lovelace"

# the seed pages themselves, which are the entry points of a crawl
confluence2md-indexer query --db ./confluence2md-index.db --q "onboarding" --seed-only

# pages inside the wiki hierarchy, excluding the seed level
confluence2md-indexer query --db ./confluence2md-index.db --q "rollback" --depth-min 1 --depth-max 3

# documentation that carries an attachment, changed in the last 90 days
confluence2md-indexer query --db ./confluence2md-index.db --q "design" --has-attachments --updated-since 90d
```

Notes:

- Every filter is opt-in; a query without filters behaves exactly as before.
- `--space` is repeatable, which makes it a multi-space filter.
- `--updated-since` accepts `30d`, `2w`, `12h`, `90m` and resolves to a timestamp before
  the query runs, which is echoed in JSON output as `filters.UpdatedSince`.
- Filters compare stored values, so they can only match what the crawler wrote. `depth`,
  `host`, `version` and the link lists come from `metadata.json` only.
- An index built by an earlier version is refused until it is rebuilt once:

  ```sh
  confluence2md-indexer index ./output --rebuild
  ```

- A re-crawl that changes metadata but not text is refreshed without re-embedding
  anything; index output counts those pages under `documents.metadata`.

Ranking can also be nudged by metadata, off by default:

```sh
confluence2md-indexer query --db ./confluence2md-index.db --q "rotate secrets" --priors recency,authority --explain
```

`--priors` takes `recency`, `authority`, `seed`, `depth` and `richness`;
`--prior-strength` (default 0.15) bounds the adjustment and `--recency-half-life`
(default 180d) sets how fast recency decays. `--explain` shows the factors behind the
top result.

The full key and behaviour reference is in [metadata.md](metadata.md).

## CI and Release Notes

- document readers are fuzzed for 30 seconds each in CI (`FuzzPackages`, `FuzzXMLBodies`, `FuzzRTF`) and
  their tests run on Linux (amd64, arm64), Windows and macOS
- a document reader that is improved does not re-read files on its own, because unchanged files
  are skipped by modification time; run `index --rebuild` once after upgrading to apply it
- the first PDF read in a process starts the WebAssembly runtime (a few seconds on the first run
  of a machine, then a fraction of a second from the cache in the user cache folder under
  `confluence2md-indexer/wasm`; an unwritable cache folder falls back to memory)

- CI enforces minimum coverage via `task coverage:check`
- release pipeline builds reproducible binaries across supported targets
- support targets and gates are described in [support-matrix.md](support-matrix.md)
