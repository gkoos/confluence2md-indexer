//go:build !nopdf

package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

const (
	// maxSize is the largest PDF read. The file is held in memory and copied into the
	// runtime, so memory use is a small multiple of it.
	maxSize = 100 << 20
	// headerWindow is how far into a file the "%PDF-" marker may start. Readers accept a
	// few bytes of leading junk, and so does this one.
	headerWindow = 1024
)

// document is an opened PDF.
type document interface {
	// Pages returns the number of pages.
	Pages() int
	// PageText returns the text of one page, counted from zero.
	PageText(index int) (string, error)
	Close()
}

// backend parses PDFs. The WebAssembly runtime is the only real one; the interface is what
// lets the page logic be tested with pages that fail.
type backend interface {
	// Open parses a document held in memory. Errors that say why a file cannot be read are
	// extract.Failure values.
	Open(data []byte) (document, error)
	// Interrupt stops a call in flight and discards the runtime. A later Open starts a
	// new one.
	Interrupt()
}

// Extractor reads PDF files.
type Extractor struct {
	backend backend
}

// New returns an extractor on the WebAssembly runtime. Nothing starts until a PDF is read.
func New() *Extractor {
	return &Extractor{backend: &wasmBackend{}}
}

func newWithBackend(b backend) *Extractor {
	return &Extractor{backend: b}
}

// RuntimeStarts reports how many times the runtime was started, which is zero until a PDF
// is read and more than one only after a timeout discarded it.
func (e *Extractor) RuntimeStarts() int {
	if b, ok := e.backend.(*wasmBackend); ok {
		return b.startCount()
	}

	return 0
}

// Extensions implements extract.Extractor.
func (*Extractor) Extensions() []string { return []string{".pdf"} }

// MaxSize implements extract.Extractor.
func (*Extractor) MaxSize() int64 { return maxSize }

// Extract implements extract.Extractor: one section per page that holds text, named
// "Page N". A page that cannot be read is left out and the document is reported as partial.
func (e *Extractor) Extract(ctx context.Context, r io.ReaderAt, size int64) (result extract.Result, err error) {
	data := make([]byte, size)
	if _, err := r.ReadAt(data, 0); err != nil && !errors.Is(err, io.EOF) {
		return extract.Result{}, err
	}

	head := data
	if len(head) > headerWindow {
		head = head[:headerWindow]
	}
	if !bytes.Contains(head, []byte("%PDF-")) {
		return extract.Result{}, extract.Fail(extract.ReasonCorrupt, errors.New("not a PDF file"))
	}
	if err := ctx.Err(); err != nil {
		return extract.Result{}, err
	}

	// The runtime cannot be told to stop between two of its own calls, so a deadline that
	// passes while one runs has to take the runtime down. The caller cancels its context once
	// a read returns, so the interrupt is only allowed while this read is still running:
	// otherwise it could discard the runtime the next file is using.
	var running sync.Mutex
	finished := false
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-ctx.Done():
			running.Lock()
			defer running.Unlock()
			if !finished {
				e.backend.Interrupt()
			}
		case <-done:
		}
	}()
	defer func() {
		running.Lock()
		finished = true
		running.Unlock()
		close(done)
		<-exited
	}()

	defer func() {
		if recovered := recover(); recovered != nil {
			e.backend.Interrupt()
			result = extract.Result{}
			err = extract.Fail(extract.ReasonCorrupt, fmt.Errorf("the PDF reader failed: %v", recovered))
		}
	}()

	doc, err := e.backend.Open(data)
	if err != nil {
		if ctx.Err() != nil {
			return extract.Result{}, ctx.Err()
		}

		return extract.Result{}, err
	}
	defer doc.Close()

	pages := doc.Pages()
	sections := make([]extract.Section, 0, pages)
	failed := 0
	for i := 0; i < pages; i++ {
		if err := ctx.Err(); err != nil {
			return extract.Result{}, err
		}

		text, err := doc.PageText(i)
		if err != nil {
			if ctx.Err() != nil {
				return extract.Result{}, ctx.Err()
			}
			failed++

			continue
		}
		if text = cleanText(text); text != "" {
			sections = append(sections, extract.Section{Breadcrumb: fmt.Sprintf("Page %d", i+1), Text: text})
		}
	}
	if pages > 0 && failed == pages {
		return extract.Result{}, extract.Fail(extract.ReasonCorrupt, errors.New("no page could be read"))
	}

	result = extract.Result{Sections: sections}
	if failed > 0 {
		result.Partial = &extract.Partial{Reason: extract.ReasonPagesFailed, Missing: failed, Total: pages}
	}

	return result, nil
}

// cleanText removes what would break the index: NUL bytes and invalid UTF-8.
func cleanText(text string) string {
	text = strings.ToValidUTF8(text, "")
	text = strings.ReplaceAll(text, "\x00", "")

	return strings.TrimSpace(text)
}

// wasmBackend starts the PDFium runtime on first use.
type wasmBackend struct {
	// startMu serialises starts. Interrupt does not take it, so it can cut a start short.
	startMu sync.Mutex

	mu      sync.Mutex
	runtime *wasmRuntime
	// failed remembers a runtime that could not start, so every later PDF fails at once and
	// does not pay the start-up cost again.
	failed error
	starts int
	// generation counts interrupts, so a start can tell that it was cut short.
	generation  int
	cancelStart context.CancelFunc
}

// startRuntime is startWasm, replaced in tests.
var startRuntime = startWasm

func (b *wasmBackend) startCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.starts
}

func (b *wasmBackend) current() (*wasmRuntime, error) {
	b.startMu.Lock()
	defer b.startMu.Unlock()

	b.mu.Lock()
	if b.failed != nil {
		defer b.mu.Unlock()

		return nil, b.failed
	}
	if b.runtime != nil {
		defer b.mu.Unlock()

		return b.runtime, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancelStart = cancel
	generation := b.generation
	b.mu.Unlock()

	// Starting takes seconds when nothing is cached, and runs without b.mu so that a deadline
	// can interrupt it.
	started, err := startRuntime(ctx, cancel)

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cancelStart = nil
	if b.generation != generation {
		if started != nil {
			started.close()
		}

		return nil, context.Canceled
	}
	if err != nil {
		b.failed = extract.Fail(extract.ReasonUnsupported, fmt.Errorf("the PDF runtime did not start: %w", err))

		return nil, b.failed
	}
	b.starts++
	b.runtime = started

	return started, nil
}

func (b *wasmBackend) Open(data []byte) (document, error) {
	runtime, err := b.current()
	if err != nil {
		return nil, err
	}

	return runtime.open(data)
}

func (b *wasmBackend) Interrupt() {
	b.mu.Lock()
	b.generation++
	runtime := b.runtime
	b.runtime = nil
	cancelStart := b.cancelStart
	b.mu.Unlock()

	if cancelStart != nil {
		cancelStart()
	}
	if runtime != nil {
		runtime.close()
	}
}
