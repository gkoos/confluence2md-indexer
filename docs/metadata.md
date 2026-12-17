# Metadata

The crawler writes more than page text: every page carries authorship, hierarchy, link
and attachment information, and the crawl as a whole records when it ran. The indexer
reads that metadata, stores it, and uses it for filtering and for ranking. This
document describes what is implemented.

## What is read

Two sources, merged per page:

1. **`metadata.json`** (authoritative). Per page: `title`, `space_key`, `local_path`,
   `last_modified_at`, `source_url`, `canonical_url`, `host`, `version`, `depth`,
   `confluence_parent_id`, `created_at`, `crawled_at`, `created_by_name`,
   `last_modified_by_name`, `outgoing_links`, `incoming_links`, `attachments`,
   `comment_count`. At the root: `seed_page_ids`, `crawl_started_at`,
   `last_completed_crawl_completed_at`, `last_completed_crawl_mode`,
   `last_successful_crawl_completed_at`.
2. **Markdown front matter** (fills gaps). `canonical_url`, `is_seed`, `crawled_at`,
   `created_at`, `created_by`, `last_modified_by`, `confluence_parent_id`,
   `comment_count`, `attachments`. A page whose `metadata.json` record already carries
   a value keeps the JSON value.

Derived values:

- `link_in` and `link_out` are the lengths of `incoming_links` and `outgoing_links`.
- `attachment_count` and `comment_count` prefer the JSON record and fall back to the
  front matter.
- `is_seed` comes from `seed_page_ids`; when a crawler writes no seed list, the front
  matter's `is_seed` is used instead.

A crawler that omits a field leaves it at its zero value. Zero therefore means "not
reported" as often as it means "none", which is why every metadata filter is opt-in and
why `--depth-min 1` is the documented way to exclude seed pages.

## What is stored

`documents` gains one column per stored value (all `NOT NULL` with a zero default):
`canonical_url`, `host`, `created_at`, `crawled_at`, `version`, `depth`, `parent_id`,
`created_by_name`, `modified_by_name`, `is_seed`, `link_in`, `link_out`,
`attachment_count`, `comment_count`, plus `metadata_hash`. Indexes cover `space_key`,
`page_id`, `last_modified_at`, `host`, `depth`, `is_seed` and the two author columns
(case-insensitive).

`corpus_snapshot` records the crawl each run indexed: start/completion timestamps, its
mode, and the seed and page counts. `stats` reports the most recent one next to a
metadata coverage summary; `index` stays silent about it.

`canonical_url` is read back out on the query path: every result carries `canonicalUrl`
when the crawler stored one, and omits the field when it did not. `sourceUrl` is
unchanged, so a caller that wants the page the crawler considered authoritative no longer
has to reconstruct it.

The other stored values come back in each result's `metadata` object. Zero and empty
values are omitted, because the index cannot tell "not reported" from a reported zero;
see the [output reference](output-reference.md#document-metadata).

### Freshness and coverage

`stats` answers two questions about an index:

- **How stale is it?** The `corpus` block reports the crawl the index was built from
  (`crawlMode`, `crawlStartedAt`, `crawlCompletedAt`, `crawlSucceededAt`, `seedCount`,
  `pageCount`) beside `indexedAt`, the moment the indexing run started. A
  `crawlCompletedAt` later than `indexedAt` means the corpus moved on after the index was
  written, so re-run `index`.
- **How much metadata does it hold?** The `metadata` block counts the pages carrying each
  value: `withAuthors`, `withLinks`, `withAttachments`, `withComments`, `seeds`, `nested`
  (pages below the seed level) and the number of distinct `hosts`. Zero means "none, or
  the crawler did not report it", so compare the counts with the crawler output before
  reading anything into a filter that matches nothing.

```text
metadata: authors=3 links=0 attachments=2 comments=0 seeds=1 nested=2 hosts=2
corpus: mode=updates pages=3 seeds=1 indexed 2026-09-20T19:04:13Z crawl completed 2026-05-22T10:20:03Z
```

Both blocks are omitted when there is nothing to report, and neither appears in `index`
output: an indexing run never warns about freshness.

`chunks_fts` indexes `text`, `title` and `section`, where `section` is the heading
breadcrumb the chunk sits under (`Deployment > Rollback`). Headings inside fenced code
blocks are content, so they neither split a section nor enter the breadcrumb. Page id
and space key are **not** indexed: they are filters, and indexing them made a space key
match every page in that space.

An index written before the breadcrumb was stored keeps an empty `section` column: a plain
re-index skips unchanged pages, so run `index <folder> --rebuild` once to fill it. Ranking
can move when it is filled, because section matches start contributing weight and a query
for an ancestor heading finds the chunks below it.

`metadata_hash` fingerprints every stored metadata value, including the ones that also
feed the search index (title, space, URL, dates), so a run can distinguish three cases.

## How a run decides what to do

| Text (`content_hash`) | Metadata (`metadata_hash`) | Vectors | Result |
| --- | --- | --- | --- |
| changed | any | any | full rewrite: chunks, full-text rows and embeddings (`updated`, or `inserted` when new) |
| unchanged | changed | complete | metadata refresh only: the document row and the indexed title (`metadata`) |
| unchanged | unchanged | complete | nothing (`skipped`) |
| unchanged | changed or not | incomplete | full rewrite, so the missing vectors are recreated |

A metadata-only refresh costs SQL, not embedding calls, which is what makes a re-crawl
that only renamed pages or filled in authors cheap. When only the title moved, the title
copy in the full-text index is updated in the same transaction, so the new name is
searchable immediately. Index output counts those pages separately:

```sh
confluence2md-indexer index ./output --json   # documents.metadata, and "metadata refreshed: N" in text output
```

## How retrieval uses it

### The lexical query

`--q` is turned into an FTS5 expression: every whitespace-separated token becomes one
quoted term, and the terms are combined with `OR`.

- Punctuation is removed, so `release-train` becomes the phrase `"release train"`,
  `c++` becomes `"c"`, and `apple:` or `apple-banana` are ordinary searches instead of
  SQLite errors.
- A quoted phrase stays a phrase: `"rollback procedure"` matches the words next to each
  other.
- A trailing `*` makes a prefix search: `deploy*`.
- Words that FTS5 reserves (`AND`, `OR`, `NOT`, `NEAR`) are ordinary terms, so
  `apple OR` searches for *apple* or *or* rather than failing.
- At most 32 terms are used.

Ranking uses weighted BM25: body text counts once, the heading breadcrumb twice, and
the page title four times. A document that matches more terms still ranks above one that
matches fewer.

### Filters

All of these narrow both the lexical and the vector channel, and a filter that is not
passed changes nothing:

| flag | JSON key | meaning |
| --- | --- | --- |
| `--space <key>` (repeatable) | `Spaces` | any of these `space_key` values |
| `--source <id>` (repeatable) | `Sources` | any of these source ids, the ones the index was built with (`--source id=folder` or `sources:`) |
| `--page-id <id>` | `PageID` | one page |
| `--parent <id>` | `ParentID` | the direct children of one page; a page with no parent id never matches. A recursive subtree filter is not part of this flag |
| `--host <host>` | `Host` | one crawled site; matters when a corpus spans hosts, where space keys can repeat |
| `--author <name>` | `Author` | creator *or* last modifier, case-insensitive |
| `--created-by <name>` | `CreatedBy` | creator only |
| `--modified-by <name>` | `ModifiedBy` | last modifier only |
| `--depth-min N` | `DepthMin` | crawl depth at least N; `1` excludes seed pages |
| `--depth-max N` | `DepthMax` | crawl depth at most N |
| `--seed-only` | `SeedOnly` | only the pages the crawl started from |
| `--has-attachments` | `HasAttachments` | pages that carry at least one attachment |
| `--from` / `--to` | `FromDate` / `ToDate` | `last_modified_at` bounds (`YYYY-MM-DD`) |
| `--updated-since 30d` | `UpdatedSince` | `last_modified_at` within an age: `30d`, `2w`, `12h`, `90m`; resolved to a timestamp before the query runs |

Filters are applied in SQL, so they narrow the candidate set before ranking, and they
appear in the echoed `request.filters` block of JSON output.

### Result ranking

Both channels are min-max normalised and then combined (weighted `--alpha`, or
`--fusion rrf`). A channel is only consulted when it produced a positive score: rows
with no similarity at all are dropped, while the weakest *real* match is kept, because
normalisation maps it to exactly zero.

### Source weights

In an index built from several sources, `--source-weight id=weight` (repeatable) or
`query.source_weights` in the configuration file makes one source count for more or less:
a weight of 2 counts that source's relevance twice over, 0.5 counts it half. Weights must
be between 0.000001 and 1000000; to leave a source out, use `--source`. A weight of 1, or an id the
index does not hold, changes nothing.

The weight scales the raw channel score before normalisation, so it can move a result
past one from another source. A multiplier on the final score could not: normalisation
maps the weakest real match to exactly zero, and zero times any weight is zero. With
`--fusion rrf` there are no raw scores, so the weight multiplies the fused rank score
instead. Either way a weight only reorders: results stay in the set, `request.sourceWeights`
echoes the weights used, and each affected result reports its `sourceWeight`. A weight for
a source applies to its chunks on both channels, so it also shifts the normalised scores of
the other sources a little, because the lowest and highest raw scores move.

A flag for a source replaces that source's configured weight; the others stay.

### Result shaping

Text relevance and fusion decide *which* rows rank where; these options change the shape
of the result set afterwards, never the scores:

| flag | meaning |
| --- | --- |
| `--max-per-page N` | at most N chunks of the same document in the ranked list; `0` (default) means unlimited |
| `--group document` | one result per page instead of one per chunk |
| `--facets space,author,source` | per-bucket document counts for the matching set |

The cap is applied after fusion and priors and before `--top-k`, so the slots a long page
would have taken with near-duplicate passages go to other documents, and `total` counts
what is left. Both `total` and `count` describe the shaped set: `count` is the page you
received, `total` is the ranked list before `--offset`/`--limit`.

`--group document` keeps the chunk-level contract as the default and adds a page-level
view. Each result carries the page's highest-scoring chunk, that chunk's score as the
page score (ties keep the existing chunk-id order), and `chunkCount`, the number of the
page's chunks that matched. `total` counts documents in this mode, `--max-per-page` is a
no-op because a page is already represented once, and the result remains deterministic.

`--facets space,author` answers "what does this search actually touch". Counts are
documents, not chunks: a page with five matching chunks counts once. They describe the
whole matching set of the retrieval window, not the returned page, so a `--top-k 1`
request still reports the full shape of what matched; they never change ranking, scores or
`total`, and the block is omitted entirely when the flag is not passed. Author buckets
follow `--author`: a page counts for its creator and for its last modifier, so filtering
by a person and faceting on authors agree. An empty value (a page the crawler reported no
space or author for) adds no bucket. Author names are grouped case-insensitively under the
first spelling seen, because `--author` matches that way; space keys keep their exact
spelling, because `--space` is case-sensitive.

The retrieval window is `--candidate-k` per channel (default 50), so that is how many
matches a bucket can count. Raise it to widen the counted pool:

```sh
confluence2md-indexer query --db ./confluence2md-index.db --q "rotate secrets" \
  --facets space,author --candidate-k 500
```

Counting every row the filters admit would make vector and hybrid facets report the
corpus's space and author distribution, because the vector channel scores every embedded
chunk instead of matching a predicate. If you need corpus-wide counts, `stats` is the
right source, not a query.

### Ranking priors

Text relevance and fusion decide the ranking on their own. An optional set of metadata
priors can nudge that ordering:

```sh
confluence2md-indexer query --db ./confluence2md-index.db --q "rotate secrets" \
  --priors recency,authority --prior-strength 0.15 --recency-half-life 180d --explain
```

| prior | value | meaning |
| --- | --- | --- |
| `recency` | `1 / (1 + age / half-life)` over `last_modified_at` | a page touched recently ranks above an equally relevant stale one; `--recency-half-life` (default `180d`) is the age at which the value halves |
| `authority` | `log1p(link_in) / log1p(10)`, capped at 1 | often-linked pages are hubs |
| `seed` | `1` for a page in `seed_page_ids`, else `0` | the crawl's entry points |
| `depth` | `1 / (1 + depth)` | shallower pages sit closer to an entry point |
| `richness` | `min(1, (attachments + comments) / 5)` | pages with more material attached or discussed |

How they act:

- Off by default: ranking is unchanged until `--priors` names them.
- The same settings can live in the `query` section of `config.yaml` (`priors`,
  `prior_strength`, `recency_half_life`); a flag you pass still wins, and
  `--priors ""` clears a configured list for one query.
- Applied after fusion and before truncation, as a **multiplicative** adjustment,
  `score × (1 + strength × mean(prior values))`. The mean keeps adding a prior from
  inflating the boost, and the multiplication keeps the effect proportional, so a
  weighted score near 1.0 and an RRF score near 0.03 behave the same way.
- Bounded by `--prior-strength` (default 0.15, maximum 1), so a prior can reorder
  near-ties but cannot outrank a clearly better text match.
- A missing field carries no signal: a page without a timestamp, links or attachments
  contributes 0 for that prior. Recency decays asymptotically, so a very old page keeps
  a sliver rather than dropping to nothing.
- Deterministic: equal scores with equal prior values still fall back to the chunk id,
  and the same inputs always produce the same order.
- `--explain` reports the active priors, the resolved strength and half-life, and the
  factors behind the top result. JSON results carry `metadataBoost` and
  `metadataFactors` when priors are on, and omit both when they are off.

## Schema versioning and rebuilds

The schema is versioned through `PRAGMA user_version`, and this build writes version 3.
A database stamped with any other version is refused rather than upgraded in place:

```text
query: database schema 2 is not the schema this build writes (3); rebuild the index with: confluence2md-indexer index <folder> --rebuild
```

That is deliberate: a rebuild from the crawler output is deterministic, and it is the
only path that fills the metadata columns for pages indexed before those columns
existed. `index --rebuild` deletes the database file, so a rebuild always starts from
the current schema. Running `index` without `--rebuild` against an older file reports
the same message.

## Troubleshooting

- **A metadata filter returns nothing.** Check that the crawler actually wrote the
  field: `depth`, `host`, `version` and the link lists come only from `metadata.json`,
  and an older crawler may not write them. Compare with the same query without filters.
- **`--depth-min 1` hides my main pages.** Depth 0 is the seed level, so those pages are
  excluded on purpose.
- **`--author` finds nothing although the page lists an author.** Matching is
  case-insensitive but exact otherwise, including punctuation, and it compares display
  names: a crawl that failed name resolution keeps account ids instead.
- **A query returns more results than it used to.** Multi-word queries are `OR`-joined
  now instead of requiring the words to be adjacent; use `"two words"` when adjacency is
  what you mean.

