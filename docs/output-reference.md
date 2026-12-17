# Output Reference

This document explains command output fields for `index`, `query`, and `stats`.

It covers:

- text output (default)
- JSON output (`--json`)
- explain diagnostics (`query --explain`)

## Common Output Conventions

- `schemaVersion`: string version for machine-readable JSON contracts. It is versioned per command: `index` is `"2"`, `query` and `stats` are `"1"`.
- `command`: command name (`index`, `query`, `stats`).
- `dbPath`: resolved path to the SQLite database used for the command.
- **Data goes to stdout, diagnostics to stderr.** Every command that does work writes
  its version to stderr first (`confluence2md-indexer <version>`), so stdout stays
  parseable: `index --json | jq` sees exactly one JSON document.
- `--version` (also `-v` or the `version` subcommand) prints the bare version to stdout
  and exits 0, without reading configuration or a database. A build the release pipeline
  did not stamp reports `dev`.

## Index Output

## Text Output (`index`)

Example:

```text
index preflight passed: 29 pages, 29 markdown files validated
db path: <db-path>
run id: <run-id>
runs recorded: 1
documents inserted: 29
documents updated: 0
documents skipped: 0
documents deleted: 0
chunks written: 319
embeddings written: 319 (bow-local:fnv1a@256; source=default, capability=lexical, dim=256)
mode: full rebuild
```

Field meaning:

- `index preflight passed`: source validation completed.
- `db path`: active DB file path.
- `run id`: run-tracking identifier for this indexing run.
- `runs recorded`: total runs persisted in DB run table.
- `documents inserted/updated/skipped/deleted`: document-level write summary.
- `source <id>: N files skipped (...)`: printed for a source that left files out, with the count per reason, for example `(1 encrypted, 2 no text)`.
- `source <id>: <path> was indexed in part (...)`: printed for a document that was read only partly, with what is missing.
- `chunks written`: chunk rows written during this run.
- `embeddings written`: embedding rows written, followed by the embedding identity, the configuration layer that chose it, its capability and its dimension.
- `embeddings pruned`: printed only when vectors belonging to another identity were removed.
- `mode`: incremental default or full rebuild.

## JSON Output (`index --json`)

Top-level fields:

- `schemaVersion`
- `command`
- `status`
- `incremental`
- `rebuild`
- `dbPath`
- `embedding`
- `sources`
- `pageCount`
- `checkedFiles`
- `documents`
- `chunkWrites`
- `runId`
- `dbStats`

Nested fields:

- `embedding.provider`: the embedding identity, for example `bow-local:fnv1a@256`.
- `embedding.source`: which configuration layer chose the provider id: `flag`, `env` or `default`.
- `embedding.written`: embeddings written in this run.
- `embedding.pruned`: vectors removed because they belonged to another identity.
- `embedding.dimension`: vector size.
- `embedding.capability`: `semantic`, `lexical` or `none`.
- `sources[]`: one entry per source the run read, in the order they were given.
- `sources[].id|type`: the source id and its type, `confluence` (crawler output) or `files` (a plain folder).
- `sources[].folder|metadataPath`: the resolved folder and its `metadata.json`, which is empty for a `files` source.
- `sources[].pageCount|checkedFiles`: pages and markdown files validated for that source. The top-level `pageCount` and `checkedFiles` total them.
- optional `sources[].skippedFiles`: for a `files` source, the files left out because they are links, over their size limit, empty, not text, or documents the registered extractor could not read.
- optional `sources[].skipReasons`: the same files counted by reason, an object such as `{"encrypted": 1, "no text": 2}`. The reasons are `link`, `too large`, `not text`, `no text`, `encrypted`, `corrupt`, `unsupported` and `timeout`. New reasons may be added.
- optional `sources[].partialDocuments`: documents that were indexed but not read completely, each with `path`, `reason`, `missing` and `total` (for example 2 of 5 pages missing). A partial document is not counted as skipped.
- `documents.inserted|updated|skipped|deleted`: per-run document counters.
- `dbStats.runs|documents|chunks|embeddings`: DB aggregate counters.
- `dbStats.vectorReady|vectorName|vectorCapability`: whether the index holds a usable vector channel, and which identity and capability it recorded.
- `dbStats.embeddingModels`: per-identity counters (`name`, `dimension`, `chunks`).
- `dbStats.sources`: per-source counters (`id`, `type`, `documents`, `chunks`).

## Progress Events (`index --progress`)

`--progress` writes one JSON object per line to **stderr** while the run advances, so stdout still carries only the final result. The version line printed first on stderr is the only line that is not JSON.

| `event` | When | Fields |
| --- | --- | --- |
| `start` | The sources are read and the run is about to write | `total`: documents across all sources |
| `document` | After each document is stored | `sourceId`, `documentId`, `status` (`inserted`, `updated`, `metadata`, `skipped`), `done`, `total` |
| `finished` | The run is complete | `done`, `total`, `summary` (`inserted`, `updated`, `metadata`, `skipped`, `deleted`, `chunkWrites`, `embeddingWrites`) |

An indexing failure writes no `finished` event; the error is the usual message on stderr and a non-zero exit code. `finished` only means the index was written: `--fail-if-stale` is checked after it, so a run can emit `finished` and still exit non-zero. A wrapper must check the process exit code as well as the events.

## Remove Source Output (`index --remove-source`)

Text output prints `removed <n> documents of source <id> from <db>` and `documents remaining: <n>`. With `--json` the payload is:

- `schemaVersion`: `"1"`
- `command`: `remove-source`
- `dbPath`
- `sourceId`
- `deleted`: documents removed
- `remainingDocuments`: documents left across the other sources

The command exits 2 for an unknown source id, a missing database, or when combined with a folder, `--source` or `--rebuild`.

## Query Output

## Text Output (`query`)

Per result block:

- `<rank>. [<pageId>] <title> (chunk <chunkIndex>)`
- `score=<fused> lexical=<lexical> vector=<vector> fusion=<fusion>`
- optional `context-range=<start>..<end> (<count> chunks)` when `--expand > 0`
- `path=<localPath>`
- `text=<chunkText summary>`

After the result list, an optional facets block appears when `--facets` is used:

```text
facets:
- space: SRE=4, OPS=1
- author: Ada Lovelace=3, Grace Hopper=2
```

Buckets are ordered by count descending and then by name, so the same query always prints
the same block.

Example:

```text
1. [<page-id>] <example-title> (chunk 7)
	score=0.8473 lexical=1.0000 vector=0.4908 fusion=weighted
	path=<example-file>.md
	text=<chunk summary text>
```

Score fields:

- `score`: final fused score used for ranking.
- `lexical`: normalized lexical channel score.
- `vector`: normalized vector channel score.
- `fusion`: effective fusion strategy for that result (`lexical`, `vector`, `weighted`, `rrf`).

## Fusion Calculation Mini-Examples

### Weighted fusion

Given:

- `alpha = 0.70`
- `lexical = 1.0000`
- `vector = 0.4908`

Calculation:

```text
fused = alpha*lexical + (1-alpha)*vector
	= 0.70*1.0000 + 0.30*0.4908
	= 0.7000 + 0.14724
	= 0.84724 -> 0.8473
```

### RRF fusion

Given:

- `rrf-k = 60`
- lexical rank = 1
- vector rank = 2

Calculation:

```text
fused = 1/(rrf-k + lexical-rank) + 1/(rrf-k + vector-rank)
	= 1/(60+1) + 1/(60+2)
	= 1/61 + 1/62
	= 0.01639 + 0.01613
	= 0.03252 -> 0.0325
```

Notes:

- In RRF, score depends on rank position, not raw lexical/vector magnitude.
- A channel contributes only if the chunk appears in that channel's candidate list.

No-results case:

```text
no results
```

Failure cases exit with code 2 and write to stderr, for example:

```text
query: embedding mismatch: index vectors are "bow-local:fnv1a@64" but the configured provider is "bow-local:fnv1a@256"; re-index with --rebuild, select the stored provider, or query with --mode lexical
query: the index holds no embeddings to search with "bow-local:fnv1a@256"; re-index with --embedding bow-local:fnv1a@256, or query with --mode lexical
query: unknown embedding provider "oops" (available: bow-local, openai, openai-compatible)
```

## JSON Output (`query --json`)

Top-level fields:

- `schemaVersion`
- `command`
- `dbPath`
- `request`
- `count`
- `total`
- `results`
- `pagination`
- optional `facets` when `--facets` is used: per-dimension document counts for the
  matching set, keyed by dimension and then by bucket value
- optional `explain` when `--explain` is used

Important counters:

- `count`: number of results in this page.
- `total`: total results available after ranking and scoring filters, including the
  `--max-per-page` cap; in `--group document` mode it counts documents rather than chunks.

`pagination`:

- `offset`: zero-based start in ranked results.
- `limit`: page size (`0` means defaulted from top-k in request handling).

Result object fields:

- `rank`
- `chunkId`
- `documentId`
- `pageId`
- `title`
- `localPath`
- `spaceKey`
- `sourceId`: the source the page came from; `documentId` is this id and the page key joined with a slash
- `sourceType`: the type of that source, `confluence` or `files`. A `files` document has an empty `spaceKey` and `sourceUrl`, and its `localPath` is the path below the source folder
- `sourceUrl`
- optional `canonicalUrl` when the crawler recorded one; it is the link to open and is never reconstructed from `sourceUrl`
- `chunkText`
- optional `baseChunkText` when context expansion is applied
- `chunkIndex`
- optional `section`: the heading breadcrumb of the section the chunk is in, omitted before the first heading
- `sectionIndex`: the position of that section in the document, for `document --section`
- optional `chunkCount` in `--group document` mode: how many of the page's chunks matched
- optional `contextStartIndex`, `contextEndIndex`, `contextChunkCount`
- `lexicalScore`
- `vectorScore`
- `fusedScore`
- `fusion`
- optional `sourceWeight` when `--source-weight` or `query.source_weights` applied a weight other than 1 to this result's source. The weights used are echoed in `request.SourceWeights`
- optional `metadata`: the crawler metadata of the result's document, omitted when none was reported. See [Document metadata](#document-metadata)

### Document metadata

The `metadata` object carries what the crawler reported about a document. The index stores
an unreported value as an empty string or zero, which cannot be told apart from a reported
zero, so every field is omitted at its zero value. An absent field means "none, or not
reported", never "zero".

- `lastModifiedAt`, `createdAt`, `crawledAt`: timestamps as the crawler wrote them
- `version`: the page version
- `parentId`: the page id of the parent page
- `depth`: crawl depth; omitted at zero, which is a seed page or a crawler that reported nothing
- `isSeed`: present and `true` only for a page the crawl started from
- `host`: the crawled site
- `createdBy`, `modifiedBy`: creator and last modifier
- `linksIn`, `linksOut`, `attachments`, `comments`: counts

## Explain Output (`query --explain`)

Text explain section lines:

- `mode=<mode>`
- `fusion=<effective-fusion>`
- `alpha=<alpha>`
- `rrf-k=<rrf-k>`
- `expand=<expand>`
- `returned=<count>`
- `top chunk=...`
- optional `top weighted-components ...` only when effective fusion is `weighted`
- optional `top context-range=...` when expansion exists
- `top gap=<gap>` when at least two results exist

Note:

- `effective-fusion` reflects mode-aware behavior (`lexical` mode shows `fusion=lexical`, `vector` mode shows `fusion=vector`).

## Stats Output

## Text Output (`stats`)

Fields:

- `db path`
- `runs`
- `documents`
- `chunks`
- `embeddings`
- `vector ready`
- `embedding identity` (printed when the index holds embeddings)
- `vector capability` (printed when a capability was recorded)

With `--fail-if-stale`, a stale index (the crawl completed after the index run started)
prints the same report and then exits 2 with a message naming both timestamps and the
command that re-indexes that database on stderr. A fresh index, or one whose crawler
recorded no completion timestamp, exits 0.

## JSON Output (`stats --json`)

The payload is exactly `indexerapi.StatsResponse`, so an in-process caller gets the same
document the command prints.

Top-level fields:

- `schemaVersion`
- `command`
- `dbPath`
- `stats`

Nested `stats` fields:

- `runs`
- `documents`
- `chunks`
- `embeddings`
- `vectorReady`
- `vectorName`
- `vectorCapability`
- `embeddingModels` (array of `name`, `dimension`, `chunks`)
- `sources` (array of `id`, `type`, `documents`, `chunks`, ordered by `id`; empty for an index without documents)

## Document Output

### Text Output (`document`)

Without `--section`: `document`, `title`, `chars`, one `section N: breadcrumb (C chars)`
line per section, then the full content. With `--section N`: `document`, `title`,
`section`, `chars`, then the section text. A missing document or section exits 2.

### JSON Output (`document --json`)

Top-level fields:

- `schemaVersion` (`"1"`)
- `command` (`"document"`)
- `dbPath`
- `document` without `--section`, or `section` with it

`document` fields: `documentId`, `pageId`, `title`, `sourceId`, `sourceType`, optional
`spaceKey`, `localPath`, optional `sourceUrl`, optional `canonicalUrl`, optional `metadata`
(see [Document metadata](#document-metadata)), `content` (the page text before chunking),
`chars`, and `sections` (array of `index`, optional `breadcrumb`, `chars`).

`section` fields: `document` (the same identifying fields and `metadata`, without
`content` or `sections`), `index`, optional `breadcrumb`, `text`, `chars`.

`chars` counts Unicode code points. Section indexes are only stable for the indexed
revision of a document.

## Notes for Automation

- Use JSON mode for scripts and parsers.
- Treat `schemaVersion` as the contract gate for parsers.
- Prefer `count` and `total` over assumptions about page size.
- For explain parsing, treat explain entries as human diagnostics, not a strict machine contract.
