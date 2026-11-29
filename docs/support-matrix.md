# Support Matrix (Draft)

Policy:

- The project ships one standalone executable per supported platform.
- Vector capability is mandatory and must work offline: the default provider (`bow-local`) needs no network, no model download and no API key, so every target can index and search vectors out of the box. Hosted providers are optional extras.

## Target matrix

| OS | Arch | Status | Notes |
| --- | --- | --- | --- |
| linux | amd64 | draft | Release candidate target |
| windows | amd64 | draft | Release candidate target |
| darwin | arm64 | draft | Release candidate target |

## Document formats

All six release targets are built with the document readers, including the PDF reader (PDFium
compiled to WebAssembly, pure Go, `CGO_ENABLED=0`). The cross-compile of the six targets and the
`nopdf` build were checked; the reader tests run in CI on Linux (amd64 and arm64), Windows and
macOS. No target has a separate build without PDF support.

| Format | Extension | Notes |
| --- | --- | --- |
| PDF | `.pdf` | text layer only, no OCR; `-tags nopdf` builds without it |
| Word | `.docx` | |
| OpenDocument text | `.odt` | |
| PowerPoint | `.pptx` | |
| Excel | `.xlsx` | cut off at 2,000,000 cells per workbook |
| Rich Text | `.rtf` | |
| Word 97 to 2003 | `.doc` | partial: no headings, no headers, footers or comments; Word 95 and earlier are not read |

Legacy binary `.xls` and `.ppt` are not supported.

## Release gate checks per target

1. Binary builds successfully.
2. Binary starts and executes CLI help.
3. Vector smoke gate passes: index a fixture corpus with the default provider and query it with `--mode vector`, expecting results.
4. End-to-end index/query/stats JSON contract smoke (golden tests in CI).

The vector smoke gate is `task smoke:vector` (`go run ./internal/tools/smokevector`).
It indexes a fixture corpus with the default provider and checks the vector query,
hybrid fusion, lexical-only retrieval and the embedding identity guard, all without
network access, and runs in CI on every push and pull request.
