// Package extract turns document formats that are not plain text (PDF, Office files and
// the like) into the sections an index run chunks and stores. Formats register an
// Extractor for their file extensions; the files source asks the registry what to do with
// an extension it does not read as text.
package extract

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// DefaultTimeout bounds one file. Extractors have to honour it themselves: Go cannot stop
// a running function, so an extractor checks its context between units of work.
const DefaultTimeout = 60 * time.Second

// Reason names why a file was left out of an index run, or only partly read.
type Reason string

const (
	ReasonEncrypted   Reason = "encrypted"
	ReasonNoText      Reason = "no text"
	ReasonCorrupt     Reason = "corrupt"
	ReasonTooLarge    Reason = "too large"
	ReasonUnsupported Reason = "unsupported"
	ReasonTimeout     Reason = "timeout"
	ReasonNotText     Reason = "not text"
	ReasonLink        Reason = "link"

	// ReasonPagesFailed is the reason of a partial document whose pages could not all be read.
	ReasonPagesFailed Reason = "pages failed"

	// ReasonCellLimit is the reason of a partial spreadsheet that was cut off at the cell limit.
	ReasonCellLimit Reason = "cell limit"
)

// Section is a part of a document with the path that leads to it, such as "Page 3" or
// "Deployment > Rollback". The breadcrumb is stored and searched like a Markdown heading path.
type Section struct {
	Breadcrumb string
	Text       string
}

// Partial says that a document was read but not completely.
type Partial struct {
	Reason  Reason
	Missing int
	Total   int
}

// Result is what an extractor read from one file.
type Result struct {
	// Title is empty when the document does not carry a usable one.
	Title    string
	Sections []Section
	// Partial is set when part of the document could not be read.
	Partial *Partial
}

// Extractor reads one document format.
type Extractor interface {
	// Extensions lists the lower-case file extensions it handles, each with its dot.
	Extensions() []string
	// MaxSize is the largest file it accepts, in bytes.
	MaxSize() int64
	// Extract reads the document. It must watch ctx between units of work and return
	// ctx.Err() when it is done, and it must not read more than size bytes.
	Extract(ctx context.Context, r io.ReaderAt, size int64) (Result, error)
}

// Failure is an extraction error that says why a file was left out.
type Failure struct {
	Reason Reason
	Err    error
}

func (f *Failure) Error() string {
	if f.Err == nil {
		return string(f.Reason)
	}

	return fmt.Sprintf("%s: %v", f.Reason, f.Err)
}

func (f *Failure) Unwrap() error { return f.Err }

// Fail wraps err with the reason the file is left out.
func Fail(reason Reason, err error) error {
	return &Failure{Reason: reason, Err: err}
}

// ReasonOf reports why an extraction failed. An error that names no reason means the file
// could not be parsed, which is what a parser that gives up on its input usually means.
func ReasonOf(err error) Reason {
	var failure *Failure
	switch {
	case errors.As(err, &failure):
		return failure.Reason
	case errors.Is(err, context.DeadlineExceeded):
		return ReasonTimeout
	default:
		return ReasonCorrupt
	}
}

var (
	registryMu sync.RWMutex
	registry   = map[string]*registration{}
)

// registration ties an extractor to the extensions it was registered for. Registrations
// are compared by address, because an extractor value need not be comparable.
type registration struct {
	extractor Extractor
}

// Register makes an extractor handle its extensions. It panics when an extension is not
// lower case with a dot, or is already taken, because both are mistakes in the program,
// not in the input. The returned function removes the registration again, for tests.
func Register(e Extractor) func() {
	registryMu.Lock()
	defer registryMu.Unlock()

	extensions := e.Extensions()
	for _, ext := range extensions {
		if len(ext) < 2 || ext[0] != '.' || ext != strings.ToLower(ext) {
			panic(fmt.Sprintf("extract: extension %q must be lower case and start with a dot", ext))
		}
		if _, taken := registry[ext]; taken {
			panic(fmt.Sprintf("extract: extension %q is already registered", ext))
		}
	}
	entry := &registration{extractor: e}
	for _, ext := range extensions {
		registry[ext] = entry
	}

	return func() {
		registryMu.Lock()
		defer registryMu.Unlock()
		for _, ext := range extensions {
			if registry[ext] == entry {
				delete(registry, ext)
			}
		}
	}
}

// Lookup returns the extractor for a file extension, compared in lower case.
func Lookup(ext string) (Extractor, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()

	entry, ok := registry[strings.ToLower(ext)]
	if !ok {
		return nil, false
	}

	return entry.extractor, true
}

// Run reads one file with panic recovery and a deadline. Blank sections are dropped, and a
// document with no text left is reported as such. A cancelled parent context is returned
// as it is, so the caller can stop the whole run instead of skipping the file.
func Run(ctx context.Context, e Extractor, r io.ReaderAt, size int64, timeout time.Duration) (result Result, err error) {
	if size > e.MaxSize() {
		return Result{}, Fail(ReasonTooLarge, fmt.Errorf("file is %d bytes, the limit is %d", size, e.MaxSize()))
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	defer func() {
		if recovered := recover(); recovered != nil {
			result = Result{}
			err = Fail(ReasonCorrupt, fmt.Errorf("the parser panicked: %v", recovered))
		}
	}()

	result, err = e.Extract(runCtx, r, size)
	if err == nil {
		// A reader that finished after the deadline or a cancel did not finish in time.
		err = runCtx.Err()
	}
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}

		return Result{}, Fail(ReasonOf(err), err)
	}

	sections := make([]Section, 0, len(result.Sections))
	for _, section := range result.Sections {
		section.Text = strings.TrimSpace(section.Text)
		section.Breadcrumb = strings.TrimSpace(section.Breadcrumb)
		if section.Text != "" {
			sections = append(sections, section)
		}
	}
	if len(sections) == 0 {
		return Result{}, Fail(ReasonNoText, errors.New("the document holds no text"))
	}
	result.Sections = sections
	result.Title = strings.TrimSpace(result.Title)

	return result, nil
}
