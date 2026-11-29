package indexer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

// maxFileSize is the largest text file a files source indexes. A text file this size is almost
// always a log or a data dump, which would flood the index with chunks nobody searches for.
// Document formats read through an extractor have their own limit.
const maxFileSize = 8 << 20

// indexableExtensions are the text file types a files source reads, compared in lower case.
// Document formats join them through the extract registry. Everything else, including
// binaries, databases and configuration, is left alone.
var indexableExtensions = map[string]bool{".md": true, ".markdown": true, ".txt": true}

// extensionOf returns the lower-case extension of a file name, with its dot.
func extensionOf(name string) string {
	return strings.ToLower(filepath.Ext(name))
}

// skipCounts counts the files a scan or a load left out, by the reason.
type skipCounts map[extract.Reason]int

func (s skipCounts) add(reason extract.Reason) { s[reason]++ }

func (s skipCounts) total() int {
	total := 0
	for _, count := range s {
		total += count
	}

	return total
}

// byName returns the counts keyed by the reason text, or nil when nothing was skipped.
func (s skipCounts) byName() map[string]int {
	if len(s) == 0 {
		return nil
	}
	named := make(map[string]int, len(s))
	for reason, count := range s {
		named[string(reason)] = count
	}

	return named
}

// sourceFile is one file a files source will index.
type sourceFile struct {
	// RelPath is the path below the source folder, with forward slashes.
	RelPath string
	ModTime time.Time
}

// scanFiles lists the files a files source can read below a folder in path order, and counts
// the ones it left out for a reason worth reporting: a link, a file over its size limit.
//
// Hidden files and folders are skipped, and so are the lock files office programs leave
// next to an open document. Symbolic links are never followed or listed, so a link inside
// the folder cannot lead the walk outside it.
//
// An error is only tolerated for something that has disappeared since the walk reached it.
// Any other failure, such as an unreadable subfolder, stops the scan: a listing that
// silently lacks part of the tree would make the index treat the missing documents as
// deleted and remove them.
func scanFiles(root string) ([]sourceFile, skipCounts, error) {
	skips := skipCounts{}

	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fmt.Errorf("source folder does not exist: %s", root)
		}
		return nil, nil, fmt.Errorf("stat source folder %s: %w", root, err)
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("source path is not a directory: %s", root)
	}

	var files []sourceFile

	err = filepath.WalkDir(root, func(p string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if p == root {
			return nil
		}

		if strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			skips.add(extract.ReasonLink)
			return nil
		}

		ext := extensionOf(entry.Name())
		extractor, extracted := extract.Lookup(ext)
		if entry.IsDir() || (!indexableExtensions[ext] && !extracted) {
			return nil
		}
		if extracted && strings.HasPrefix(entry.Name(), "~$") {
			return nil
		}

		entryInfo, err := entry.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		limit := int64(maxFileSize)
		if extracted {
			limit = extractor.MaxSize()
		}
		if !entryInfo.Mode().IsRegular() {
			skips.add(extract.ReasonNotText)
			return nil
		}
		if entryInfo.Size() > limit {
			skips.add(extract.ReasonTooLarge)
			return nil
		}

		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files = append(files, sourceFile{RelPath: filepath.ToSlash(rel), ModTime: entryInfo.ModTime()})

		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("scan source folder %s: %w", root, err)
	}

	return files, skips, nil
}

// PreflightSource checks a source with the preflight that fits its type.
func PreflightSource(source Source) (*PreflightSummary, error) {
	if source.Type == TypeFiles {
		return PreflightFiles(source.Folder)
	}

	return Preflight(source.Folder)
}

// PreflightFiles checks a files source folder and counts what it holds.
func PreflightFiles(folder string) (*PreflightSummary, error) {
	absFolder, err := filepath.Abs(strings.TrimSpace(folder))
	if err != nil {
		return nil, fmt.Errorf("resolve source folder %q: %w", folder, err)
	}

	files, skips, err := scanFiles(absFolder)
	if err != nil {
		return nil, err
	}

	// An empty folder is far more likely a mistake than an intent to index nothing, and
	// indexing it would remove everything the source held before. A folder of crawler
	// output that lost its metadata.json looks like this too, so the message says so.
	if len(files) == 0 {
		return nil, fmt.Errorf("no Markdown, text or document files found in %s (a folder of crawler output needs a %s; the source type can be set with id:type=folder)", absFolder, MetadataFileName)
	}

	return &PreflightSummary{FolderPath: absFolder, PageCount: len(files), MarkdownChecked: len(files), SkippedFiles: skips.total()}, nil
}

// loadFiles reads a files source: one document per file, identified by its path below the
// folder. Markdown and text files are read as text; other types go through the extractor
// registered for their extension. A file that is not text, is empty, is over its size limit
// or cannot be extracted is left out and counted with its reason, and one that vanished
// between the scan and the read is simply gone.
//
// Every other read failure stops the run. Leaving the file out would drop its document from
// the corpus, and the index removes documents the corpus no longer holds, so a permission
// or I/O error would delete stored documents. A corpus with no documents at all is
// rejected for the same reason: a folder emptied or made unreadable since the preflight
// must not wipe what the source held.
//
// Files are opened through an os.Root on the source folder, which refuses any path that
// resolves outside it, symbolic links included. The scan already skips links, so this
// only matters if one is swapped in afterwards, and it keeps the containment from
// depending on that earlier check.
func loadFiles(ctx context.Context, source Source, chunkSize int, overlap int, opts LoadOptions) (Corpus, error) {
	chunkSize, overlap = normalizeChunking(chunkSize, overlap)

	files, skips, err := scanFiles(source.Folder)
	if err != nil {
		return Corpus{}, err
	}

	root, err := os.OpenRoot(source.Folder)
	if err != nil {
		return Corpus{}, fmt.Errorf("open source folder %s: %w", source.Folder, err)
	}
	defer func() { _ = root.Close() }()

	docs := make([]DocumentInput, 0, len(files))
	var partial []PartialDocument
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return Corpus{}, err
		}

		if extractor, extracted := extract.Lookup(extensionOf(file.RelPath)); extracted {
			doc, outcome, err := loadExtracted(ctx, root, source, file, extractor, chunkSize, overlap, opts)
			switch {
			case err != nil:
				return Corpus{}, err
			case outcome.gone:
				continue
			case outcome.reason != "":
				skips.add(outcome.reason)
				continue
			}
			if outcome.partial != nil {
				partial = append(partial, *outcome.partial)
			}
			docs = append(docs, doc)
			continue
		}

		content, err := readConfined(root, file.RelPath)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case errors.Is(err, errTooLarge):
			skips.add(extract.ReasonTooLarge)
			continue
		case errors.Is(err, errSkipFile):
			skips.add(extract.ReasonNotText)
			continue
		case err != nil:
			return Corpus{}, fmt.Errorf("read %s in source folder %s: %w", file.RelPath, source.Folder, err)
		}
		if !isText(content) {
			skips.add(extract.ReasonNotText)
			continue
		}

		raw := strings.TrimPrefix(string(content), "\ufeff")
		isMarkdown := strings.ToLower(filepath.Ext(file.RelPath)) != ".txt"

		body := raw
		if isMarkdown {
			body = stripFrontMatter(raw)
		}
		clean := normalizeContent(body)
		if strings.TrimSpace(clean) == "" {
			skips.add(extract.ReasonNoText)
			continue
		}

		// Plain text has no headings: a '#' line in it is text, not a section.
		sections := []contentSection{{Text: strings.TrimSpace(clean)}}
		title := strings.TrimSuffix(path.Base(file.RelPath), path.Ext(file.RelPath))
		if isMarkdown {
			sections = splitSections(clean)
			if heading := firstHeading(clean); heading != "" {
				title = heading
			}
		}

		docID := source.ID + "/" + file.RelPath
		drafts := chunkSections(sections, chunkSize, overlap)
		chunks := make([]ChunkInput, 0, len(drafts))
		for i, draft := range drafts {
			chunks = append(chunks, ChunkInput{
				ID:         ChunkID(docID, i),
				ChunkIndex: i,
				Text:       draft.Text,
				ChunkHash:  ContentHash(draft.Text),
				Section:    draft.Section,
			})
		}

		docs = append(docs, DocumentInput{
			ID:          docID,
			PageID:      file.RelPath,
			SourceID:    source.ID,
			SourceType:  TypeFiles,
			Title:       title,
			LocalPath:   file.RelPath,
			ModifiedAt:  file.ModTime.UTC().Format(time.RFC3339),
			ContentHash: ContentHash(clean),
			Chunks:      chunks,
		})
	}

	if len(docs) == 0 {
		return Corpus{}, fmt.Errorf("no indexable files in source folder %s (%d files were empty, not text, unreadable as documents, or over the size limit)", source.Folder, skips.total())
	}

	return Corpus{
		Documents:   docs,
		Crawl:       CrawlInfo{PageCount: len(docs)},
		Skipped:     skips.total(),
		SkipReasons: skips.byName(),
		Partial:     partial,
	}, nil
}

// extractedOutcome says what became of an extractor-handled file that produced no document
// or a partly complete one.
type extractedOutcome struct {
	// gone is set when the file vanished between the scan and the read.
	gone bool
	// reason is set when the file is left out.
	reason  extract.Reason
	partial *PartialDocument
}

// loadExtracted reads one document format through its extractor. A file the extractor cannot
// read is a property of the file and is reported through the outcome; an error is returned
// only when the file itself cannot be opened or read, or the run was cancelled.
func loadExtracted(ctx context.Context, root *os.Root, source Source, file sourceFile, extractor extract.Extractor, chunkSize int, overlap int, opts LoadOptions) (DocumentInput, extractedOutcome, error) {
	docID := source.ID + "/" + file.RelPath
	modifiedAt := file.ModTime.UTC().Format(time.RFC3339)

	// A file the store already holds at this modification time is not read again: for a
	// PDF that is the difference between an index run that costs nothing and one that
	// extracts every document every time.
	if opts.Unchanged != nil && opts.Unchanged(docID, modifiedAt) {
		return DocumentInput{
			ID: docID, PageID: file.RelPath, SourceID: source.ID, SourceType: TypeFiles,
			LocalPath: file.RelPath, ModifiedAt: modifiedAt, Unchanged: true,
		}, extractedOutcome{}, nil
	}

	handle, size, err := openConfined(root, file.RelPath, extractor.MaxSize())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return DocumentInput{}, extractedOutcome{gone: true}, nil
	case errors.Is(err, errTooLarge):
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonTooLarge}, nil
	case errors.Is(err, errSkipFile):
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonNotText}, nil
	case err != nil:
		return DocumentInput{}, extractedOutcome{}, fmt.Errorf("read %s in source folder %s: %w", file.RelPath, source.Folder, err)
	}
	defer func() { _ = handle.Close() }()

	// The section reader keeps an extractor inside the size that was checked, even if the
	// file grows while it is being read. The watch tells a file that cannot be read from one
	// that is bad: only the second is skipped.
	watch := &readWatch{r: io.NewSectionReader(handle, 0, size)}
	result, err := extract.Run(ctx, extractor, watch, size, opts.Timeout)
	if ctx.Err() != nil {
		return DocumentInput{}, extractedOutcome{}, ctx.Err()
	}
	if readErr := watch.failure(); readErr != nil {
		return DocumentInput{}, extractedOutcome{}, fmt.Errorf("read %s in source folder %s: %w", file.RelPath, source.Folder, readErr)
	}
	if err != nil {
		return DocumentInput{}, extractedOutcome{reason: extract.ReasonOf(err)}, nil
	}

	sections := make([]contentSection, 0, len(result.Sections))
	for _, section := range result.Sections {
		sections = append(sections, contentSection{Text: strings.TrimSpace(normalizeContent(section.Text)), Breadcrumb: section.Breadcrumb})
	}

	title := result.Title
	if title == "" {
		title = strings.TrimSuffix(path.Base(file.RelPath), path.Ext(file.RelPath))
	}

	drafts := chunkSections(sections, chunkSize, overlap)
	chunks := make([]ChunkInput, 0, len(drafts))
	for i, draft := range drafts {
		chunks = append(chunks, ChunkInput{
			ID:         ChunkID(docID, i),
			ChunkIndex: i,
			Text:       draft.Text,
			ChunkHash:  ContentHash(draft.Text),
			Section:    draft.Section,
		})
	}

	outcome := extractedOutcome{}
	if result.Partial != nil {
		outcome.partial = &PartialDocument{
			Path: file.RelPath, Reason: string(result.Partial.Reason),
			Missing: result.Partial.Missing, Total: result.Partial.Total,
		}
	}

	return DocumentInput{
		ID:          docID,
		PageID:      file.RelPath,
		SourceID:    source.ID,
		SourceType:  TypeFiles,
		Title:       title,
		LocalPath:   file.RelPath,
		ModifiedAt:  modifiedAt,
		ContentHash: sectionsHash(sections),
		Chunks:      chunks,
	}, outcome, nil
}

// sectionsHash identifies a document by its sections and the path that leads to each one.
// The hash of the text alone would miss a structural change (a page inserted before the
// others, a renamed sheet, another heading level), and the store only rewrites chunks when
// the hash moves, so the stored breadcrumbs would go stale.
func sectionsHash(sections []contentSection) string {
	var builder strings.Builder
	for _, section := range sections {
		builder.WriteString(section.Breadcrumb)
		builder.WriteByte(0)
		builder.WriteString(section.Text)
		builder.WriteByte(0)
	}

	return ContentHash(builder.String())
}

// readWatch remembers the first error of a read that is not the end of the file.
type readWatch struct {
	r   io.ReaderAt
	mu  sync.Mutex
	err error
}

func (w *readWatch) ReadAt(p []byte, off int64) (int, error) {
	n, err := w.r.ReadAt(p, off)
	if err != nil && !errors.Is(err, io.EOF) {
		w.mu.Lock()
		if w.err == nil {
			w.err = err
		}
		w.mu.Unlock()
	}

	return n, err
}

func (w *readWatch) failure() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.err
}

// errSkipFile marks a file that is left out on purpose: not a regular file, or too large.
var errSkipFile = errors.New("file is not indexable")

// errTooLarge is the oversized case of errSkipFile.
var errTooLarge = fmt.Errorf("%w: file is over the size limit", errSkipFile)

// openConfined opens one file below a root without leaving it and checks, on the opened
// handle, that it is a regular file within the limit.
func openConfined(root *os.Root, rel string, limit int64) (*os.File, int64, error) {
	file, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, 0, err
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, 0, errSkipFile
	}
	if info.Size() > limit {
		_ = file.Close()
		return nil, 0, errTooLarge
	}

	return file, info.Size(), nil
}

// readConfined reads one file below a root without leaving it. The size is checked on the
// opened handle and the read is capped, so a file that grew since the scan cannot be read
// whole either.
func readConfined(root *os.Root, rel string) ([]byte, error) {
	file, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errSkipFile
	}

	content, err := io.ReadAll(io.LimitReader(file, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxFileSize {
		return nil, errTooLarge
	}

	return content, nil
}

// isText reports whether bytes look like text: valid UTF-8 with no NUL byte. A NUL near the
// start is the usual sign of a binary file that happens to carry a text extension.
func isText(content []byte) bool {
	head := content
	if len(head) > 8000 {
		head = head[:8000]
	}

	return !bytes.Contains(head, []byte{0}) && utf8.Valid(content)
}

// firstHeading returns the title of the first heading outside a fenced code block.
func firstHeading(content string) string {
	fence := &fenceTracker{}
	for _, line := range strings.Split(content, "\n") {
		if fence.observe(line) || fence.open() {
			continue
		}
		if _, title, ok := parseHeading(line); ok && title != "" {
			return title
		}
	}

	return ""
}
