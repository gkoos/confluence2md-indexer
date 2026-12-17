# Changelog

All notable changes to this project will be documented in this file.

## [1.6.0](https://github.com/gkoos/eris/compare/v1.5.0...v1.6.0) (2026-12-17)


### Features

* rename project to Eris ([#87](https://github.com/gkoos/eris/issues/87)) ([e2642c5](https://github.com/gkoos/eris/commit/e2642c5b3d350ea734ad5d59dcb8aaccc95751db))

## [1.5.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.4.1...v1.5.0) (2026-12-17)


### Features

* store document content and sections, add document command and m… ([#84](https://github.com/gkoos/confluence2md-indexer/issues/84)) ([2144afa](https://github.com/gkoos/confluence2md-indexer/commit/2144afa5531baae866f650526c29e149a6e60105))

## [1.4.1](https://github.com/gkoos/confluence2md-indexer/compare/v1.4.0...v1.4.1) (2026-11-29)


### Bug Fixes

* **pdf:** keep a deadline's interrupt from racing the calls into PDFium ([#79](https://github.com/gkoos/confluence2md-indexer/issues/79)) ([933a680](https://github.com/gkoos/confluence2md-indexer/commit/933a68091cdb351e7d01b01c18a9cec2b07d6958))

## [1.4.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.3.0...v1.4.0) (2026-11-29)


### Features

* index PDF, Word, OpenDocument, PowerPoint, Excel and RTF documents ([#77](https://github.com/gkoos/confluence2md-indexer/issues/77)) ([2cca3f7](https://github.com/gkoos/confluence2md-indexer/commit/2cca3f72700fdad82759be92c84dca18507e668f))

## [1.3.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.2.0...v1.3.0) (2026-11-27)


### Features

* **api:** list space keys through indexerapi.Spaces ([#75](https://github.com/gkoos/confluence2md-indexer/issues/75)) ([34a6bb6](https://github.com/gkoos/confluence2md-indexer/commit/34a6bb68efe631d42ab63c793006e8e977912396))

## [1.2.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.1.0...v1.2.0) (2026-11-27)


### Features

* **stats:** report documents and chunks per source ([#73](https://github.com/gkoos/confluence2md-indexer/issues/73)) ([bbc9899](https://github.com/gkoos/confluence2md-indexer/commit/bbc989995a57ba2a5bfdd9561a69ec14c3e17dab))

## [1.1.0](https://github.com/gkoos/confluence2md-indexer/compare/v1.0.0...v1.1.0) (2026-11-27)


### Features

* **api:** expose configuration settings through indexerapi ([#71](https://github.com/gkoos/confluence2md-indexer/issues/71)) ([d0a0a70](https://github.com/gkoos/confluence2md-indexer/commit/d0a0a70db6a9ce6fa658b4204264bbd477bdd3d6))

## [1.0.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.9.1...v1.0.0) (2026-11-27)


### ⚠ BREAKING CHANGES

* schema version 2 and prefixed document ids; an existing index must be rebuilt with --rebuild. IndexRequest takes Sources instead of Folder, and the index JSON output reports sources instead of inputFolder and metadataPath.

### Features

* filter and facet query results by source ([#66](https://github.com/gkoos/confluence2md-indexer/issues/66)) ([6f7ed0a](https://github.com/gkoos/confluence2md-indexer/commit/6f7ed0abffb0b6a2bf3a76767c1a86d3df45554e))
* index plain folders of Markdown and text files as a files source ([#70](https://github.com/gkoos/confluence2md-indexer/issues/70)) ([3d375c4](https://github.com/gkoos/confluence2md-indexer/commit/3d375c46eafe14d58187750f004454c168cdca4a))
* index several sources into one database ([#64](https://github.com/gkoos/confluence2md-indexer/issues/64)) ([0e279fb](https://github.com/gkoos/confluence2md-indexer/commit/0e279fba9bb926dadb39ed8007a0d5a37f3bd6ff))
* remove one source from an index with --remove-source ([#68](https://github.com/gkoos/confluence2md-indexer/issues/68)) ([a9067d6](https://github.com/gkoos/confluence2md-indexer/commit/a9067d62cd7a5738d66c0811e37a0b72e1b34fe8))
* report index progress as JSON events with --progress ([#67](https://github.com/gkoos/confluence2md-indexer/issues/67)) ([30e6675](https://github.com/gkoos/confluence2md-indexer/commit/30e6675ce07a00aaf47116276d7a364290ffb35a))
* weight query results by source ([#69](https://github.com/gkoos/confluence2md-indexer/issues/69)) ([1d21a00](https://github.com/gkoos/confluence2md-indexer/commit/1d21a003feab16c4988c7a664967b2c51f630859))

## [0.9.1](https://github.com/gkoos/confluence2md-indexer/compare/v0.9.0...v0.9.1) (2026-11-27)


### Bug Fixes

* **db:** WAL mode, busy timeout and a cross-process lock for rebuild ([#62](https://github.com/gkoos/confluence2md-indexer/issues/62)) ([4e23ca9](https://github.com/gkoos/confluence2md-indexer/commit/4e23ca9d12faa3c0e57aea1c7bcb379c2542ebc1))

## [0.9.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.8.0...v0.9.0) (2026-10-21)


### Features

* **index:** add --fail-if-stale ([#57](https://github.com/gkoos/confluence2md-indexer/issues/57)) ([69456b1](https://github.com/gkoos/confluence2md-indexer/commit/69456b154c70ac553bc752ec6b67e2b853327879)), closes [#33](https://github.com/gkoos/confluence2md-indexer/issues/33)

## [0.8.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.7.0...v0.8.0) (2026-10-21)


### Features

* **embedding:** opt-in context header for document embeddings ([#54](https://github.com/gkoos/confluence2md-indexer/issues/54)) ([cbab1cf](https://github.com/gkoos/confluence2md-indexer/commit/cbab1cf01872c765a9512bbab71bd2bb688aaac8)), closes [#30](https://github.com/gkoos/confluence2md-indexer/issues/30)


### Bug Fixes

* **db:** index the heading breadcrumb in chunks_fts ([#56](https://github.com/gkoos/confluence2md-indexer/issues/56)) ([c7dc9ce](https://github.com/gkoos/confluence2md-indexer/commit/c7dc9ce8120b421cc5e05469c48132726916afbf)), closes [#53](https://github.com/gkoos/confluence2md-indexer/issues/53)

## [0.7.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.6.0...v0.7.0) (2026-10-21)


### Features

* **api:** expose indexerapi.Stats ([#50](https://github.com/gkoos/confluence2md-indexer/issues/50)) ([168e11d](https://github.com/gkoos/confluence2md-indexer/commit/168e11d0479ffdc453cac2f367e641998802cfff))

## [0.6.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.5.3...v0.6.0) (2026-10-21)


### Features

* **query:** shape query results with parent filters, grouping and facets ([#48](https://github.com/gkoos/confluence2md-indexer/issues/48)) ([4a2f0d8](https://github.com/gkoos/confluence2md-indexer/commit/4a2f0d8c194c58e46d7cbe4bfde89c5357692212)), closes [#35](https://github.com/gkoos/confluence2md-indexer/issues/35)

## [0.5.3](https://github.com/gkoos/confluence2md-indexer/compare/v0.5.2...v0.5.3) (2026-10-21)


### Performance Improvements

* **db:** stream vector candidates and hydrate after ranking ([#46](https://github.com/gkoos/confluence2md-indexer/issues/46)) ([ba75ddf](https://github.com/gkoos/confluence2md-indexer/commit/ba75ddf07a5a2794985ee8b07d67a5bdbed05009)), closes [#27](https://github.com/gkoos/confluence2md-indexer/issues/27)

## [0.5.2](https://github.com/gkoos/confluence2md-indexer/compare/v0.5.1...v0.5.2) (2026-10-20)


### Bug Fixes

* **indexer:** require a space after # for headings ([#43](https://github.com/gkoos/confluence2md-indexer/issues/43)) ([20a26b4](https://github.com/gkoos/confluence2md-indexer/commit/20a26b4f9e8900db9f1e8f1b0a7b5f33cf53c6f2)), closes [#25](https://github.com/gkoos/confluence2md-indexer/issues/25)

## [0.5.1](https://github.com/gkoos/confluence2md-indexer/compare/v0.5.0...v0.5.1) (2026-10-20)


### Bug Fixes

* **indexer:** accept a numeric confluence_parent_id in metadata.json ([#41](https://github.com/gkoos/confluence2md-indexer/issues/41)) ([eb54649](https://github.com/gkoos/confluence2md-indexer/commit/eb546494fb1e11796a600ec24e378bb224c6b997))

## [0.5.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.4.0...v0.5.0) (2026-09-20)


### Features

* **cli:** report the build through --version and on startup ([b339d54](https://github.com/gkoos/confluence2md-indexer/commit/b339d54efdeb613e56517dd952f6117f6a6c33d7))
* **metadata:** index crawler metadata and filter queries by it ([ee17211](https://github.com/gkoos/confluence2md-indexer/commit/ee172118a5dd4573609aad7fdfba0b15dc92e20b))
* **metadata:** index, filter and rank by crawler metadata ([4d681aa](https://github.com/gkoos/confluence2md-indexer/commit/4d681aa2f753dec3082b1a4605cd42ef57fa0834))
* **query:** add metadata ranking priors and a query section for retrieval defaults ([18a2f71](https://github.com/gkoos/confluence2md-indexer/commit/18a2f7172de309b1a2ca744d7381a005b9a77b2f))
* **stats:** report metadata coverage and crawl freshness ([3ebb8f4](https://github.com/gkoos/confluence2md-indexer/commit/3ebb8f4136649341526b048194df9b08887ede28))


### Bug Fixes

* **indexer:** stop reading headings inside fenced code blocks ([608a7e5](https://github.com/gkoos/confluence2md-indexer/commit/608a7e5bbc036c42c69d8daed05818e36fdc6f7e))


### Reverts

* metadata retrieval squash ([#18](https://github.com/gkoos/confluence2md-indexer/issues/18)) ([d96f5c2](https://github.com/gkoos/confluence2md-indexer/commit/d96f5c2b5419d669d9e5d7d62b0ba12fb7cb0a9a))

## [0.4.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.3.0...v0.4.0) (2026-09-20)


### Features

* **config:** add an optional YAML config file for db and embedding settings ([1d063c6](https://github.com/gkoos/confluence2md-indexer/commit/1d063c6381ffd09776d77a7cac85b670892e8f5a))

## [0.3.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.2.0...v0.3.0) (2026-09-20)


### Features

* **embedding:** add pluggable embedding providers, embedding flags and an offline vector smoke gate ([0600236](https://github.com/gkoos/confluence2md-indexer/commit/0600236cd32b3e60a03575308877601de167927a))

## [0.2.0](https://github.com/gkoos/confluence2md-indexer/compare/v0.1.2...v0.2.0) (2026-07-08)


### Features

* **indexerapi:** add pkg query entrypoint and route service query through it ([#4](https://github.com/gkoos/confluence2md-indexer/issues/4)) ([21ff685](https://github.com/gkoos/confluence2md-indexer/commit/21ff68570c9b63f03a9d8b7291bbef82d527263d))

## [0.1.2](https://github.com/gkoos/confluence2md-indexer/compare/v0.1.1...v0.1.2) (2026-07-07)


### Bug Fixes

* **release:** track cli entrypoint and narrow binary ignore rules ([#2](https://github.com/gkoos/confluence2md-indexer/issues/2)) ([b2bfa2c](https://github.com/gkoos/confluence2md-indexer/commit/b2bfa2c10c8b9db5520343cc70444364e1d96644))

## [0.1.1](https://github.com/gkoos/confluence2md-indexer/compare/v0.1.0...v0.1.1) (2026-07-07)


### Bug Fixes

* **ci:** align release workflows and bump go patch version ([6865c93](https://github.com/gkoos/confluence2md-indexer/commit/6865c93a5669bcc5a081ae27525df37960a35b24))
* **ci:** resolve lint failures and bump Go to 1.25.11 ([9482d50](https://github.com/gkoos/confluence2md-indexer/commit/9482d500b20ce0cdfde922b75f600b258afb09e5))
* **lint:** handle deferred rows close in chunk window query ([5354b69](https://github.com/gkoos/confluence2md-indexer/commit/5354b690b0392962cd3a63a33ecac78b45a1aef8))

## [Unreleased]

- Phase 4 delivery: embeddings persistence, lexical/vector retrieval, hybrid fusion, and query execution wiring.
- Phase 5 quality hardening: added query fusion tests, DB retrieval/filtering tests, and CLI query output integration tests.
- Phase 6 release readiness: coverage gate task and CI enforcement, expanded reproducible release matrix, and end-to-end golden JSON contract tests.
- Coverage uplift: added embedding, logging, and coveragecheck unit tests; raised enforced coverage baseline to 70%.
- Phase 7 retrieval UX completion: implemented `--expand` context stitching for query results, added context-range diagnostics in explain output, and added DB/query/CLI tests for expansion behavior.
- Phase 8 contract and paging: added `schemaVersion` to JSON outputs and deterministic query pagination via `--offset` and `--limit`, with updated contract tests and golden fixtures.
- Service-first completion: moved index and stats execution behind `internal/service` APIs, aligned query/index/stats on the same service-backed command pattern, and kept CLI as a thin validation/output adapter.
