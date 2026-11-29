//go:build !nopdf

package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/pdf/pdftest"
)

// shared is the extractor most tests use, so the runtime starts once for them.
var shared = New()

func read(t *testing.T, e *Extractor, data []byte, timeout time.Duration) (extract.Result, error) {
	t.Helper()

	return extract.Run(context.Background(), e, bytes.NewReader(data), int64(len(data)), timeout)
}

func TestReadsPagesWithBreadcrumbs(t *testing.T) {
	data := pdftest.Build("alpha one", "", "gamma three\nsecond line (with) brackets")

	result, err := read(t, shared, data, time.Minute)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(result.Sections) != 2 || result.Partial != nil {
		t.Fatalf("sections = %+v, partial = %+v, want the two pages that hold text", result.Sections, result.Partial)
	}
	if result.Sections[0].Breadcrumb != "Page 1" || !strings.Contains(result.Sections[0].Text, "alpha one") {
		t.Fatalf("first section = %+v", result.Sections[0])
	}
	if result.Sections[1].Breadcrumb != "Page 3" || !strings.Contains(result.Sections[1].Text, "second line (with) brackets") {
		t.Fatalf("second section = %+v, want the blank page skipped and the numbering kept", result.Sections[1])
	}
	if result.Title != "" {
		t.Fatalf("title = %q, a PDF takes its title from the file name", result.Title)
	}
}

func TestTheHeaderMayEndWithABlank(t *testing.T) {
	// A real-world PDF that opens in every reader and that a stricter parser rejected.
	data := pdftest.BuildWithHeader("%PDF-1.6 ", "sloppy header words")

	result, err := read(t, shared, data, time.Minute)
	if err != nil || len(result.Sections) != 1 || !strings.Contains(result.Sections[0].Text, "sloppy header words") {
		t.Fatalf("result = %+v, %v, want the file read", result, err)
	}
}

func TestLeadingBytesBeforeTheHeaderAreAccepted(t *testing.T) {
	data := append([]byte("\r\n\r\n junk before the header\n"), pdftest.Build("after junk")...)

	result, err := read(t, shared, data, time.Minute)
	if err != nil || len(result.Sections) != 1 || !strings.Contains(result.Sections[0].Text, "after junk") {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

func TestAPDFWithoutTextHasNoText(t *testing.T) {
	_, err := read(t, shared, pdftest.Build("", ""), time.Minute)
	if extract.ReasonOf(err) != extract.ReasonNoText {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonNoText)
	}
}

func TestAPasswordProtectedPDFIsReportedAsEncrypted(t *testing.T) {
	_, err := read(t, shared, pdftest.BuildEncrypted("secret", "hidden words"), time.Minute)
	if extract.ReasonOf(err) != extract.ReasonEncrypted {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonEncrypted)
	}
}

func TestAFileThatIsNotAPDFIsRejectedWithoutStartingTheRuntime(t *testing.T) {
	fresh := New()

	_, err := read(t, fresh, []byte("just some text, no marker anywhere"), time.Minute)
	if extract.ReasonOf(err) != extract.ReasonCorrupt {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonCorrupt)
	}
	if fresh.RuntimeStarts() != 0 {
		t.Fatalf("runtime starts = %d, a file without the marker must not start PDFium", fresh.RuntimeStarts())
	}
}

func TestTheRuntimeStartsOnlyWhenAPDFIsRead(t *testing.T) {
	fresh := New()
	_ = fresh.Extensions()
	_ = fresh.MaxSize()
	if fresh.RuntimeStarts() != 0 {
		t.Fatal("creating an extractor must not start the runtime")
	}

	if _, err := read(t, fresh, pdftest.Build("first"), time.Minute); err != nil {
		t.Fatalf("read: %v", err)
	}
	if _, err := read(t, fresh, pdftest.Build("second"), time.Minute); err != nil {
		t.Fatalf("read: %v", err)
	}
	if fresh.RuntimeStarts() != 1 {
		t.Fatalf("runtime starts = %d, want one start for any number of PDFs", fresh.RuntimeStarts())
	}
}

func TestATruncatedPDFEndsWithoutCrashing(t *testing.T) {
	data := pdftest.Build("one two three", "four five six", "seven eight nine")
	data = data[:len(data)*6/10]

	result, err := read(t, shared, data, time.Minute)
	if err != nil {
		switch extract.ReasonOf(err) {
		case extract.ReasonCorrupt, extract.ReasonNoText:
		default:
			t.Fatalf("reason = %q (%v)", extract.ReasonOf(err), err)
		}

		return
	}
	t.Logf("a truncated PDF was recovered: %d sections", len(result.Sections))
}

func TestFiveHundredPagesAreReadInAFewSeconds(t *testing.T) {
	pages := make([]string, 500)
	for i := range pages {
		pages[i] = fmt.Sprintf("page number %d\n%s", i+1, strings.Repeat("lorem ipsum dolor sit amet consectetur adipiscing elit ", 6))
	}
	data := pdftest.Build(pages...)

	// The runtime is started by an earlier read, so this measures the pages and not start-up.
	if _, err := read(t, shared, pdftest.Build("warm up"), time.Minute); err != nil {
		t.Fatalf("warm up: %v", err)
	}

	started := time.Now()
	result, err := read(t, shared, data, time.Minute)
	elapsed := time.Since(started)
	if err != nil || len(result.Sections) != 500 {
		t.Fatalf("sections = %d, %v, want every page", len(result.Sections), err)
	}
	t.Logf("500 pages, %d KB: %s", len(data)/1024, elapsed.Round(time.Millisecond))
	if elapsed > 30*time.Second {
		t.Fatalf("500 pages took %s", elapsed)
	}
}

func TestADeadlineStopsAReadInFlightAndALaterFileStillWorks(t *testing.T) {
	e := New()
	if _, err := read(t, e, pdftest.Build("warm up"), time.Minute); err != nil {
		t.Fatalf("warm up: %v", err)
	}

	// One page whose text is huge, so a single call into PDFium runs for seconds.
	line := strings.Repeat("slow words ", 40)
	huge := pdftest.Build(strings.Repeat(line+"\n", 60000))

	started := time.Now()
	_, err := read(t, e, huge, 300*time.Millisecond)
	elapsed := time.Since(started)
	if extract.ReasonOf(err) != extract.ReasonTimeout {
		t.Fatalf("reason = %q (%v) after %s, want %q", extract.ReasonOf(err), err, elapsed, extract.ReasonTimeout)
	}
	t.Logf("a %d KB page was stopped after %s", len(huge)/1024, elapsed.Round(time.Millisecond))
	if elapsed > 5*time.Second {
		t.Fatalf("the deadline took %s to take effect", elapsed)
	}

	result, err := read(t, e, pdftest.Build("after the timeout"), time.Minute)
	if err != nil || len(result.Sections) != 1 || !strings.Contains(result.Sections[0].Text, "after the timeout") {
		t.Fatalf("result = %+v, %v, want the extractor usable again", result, err)
	}
	// A deadline that the read notices between two calls leaves nothing in flight, so the runtime
	// is kept; one that lands inside a call interrupts it and a new runtime starts. Both are right.
	if starts := e.RuntimeStarts(); starts != 1 && starts != 2 {
		t.Fatalf("runtime starts = %d, want the runtime kept or started once more", starts)
	}
}

// fakeBackend lets the page logic run with pages that fail.
type fakeBackend struct {
	pages       []string
	failing     map[int]bool
	interrupted atomic.Int32
	panicOn     int
	onPage      func(index int)
}

func (f *fakeBackend) Open([]byte) (document, error) { return &fakeDocument{f}, nil }
func (f *fakeBackend) Interrupt()                    { f.interrupted.Add(1) }

type fakeDocument struct{ backend *fakeBackend }

func (d *fakeDocument) Pages() int { return len(d.backend.pages) }
func (d *fakeDocument) Close()     {}
func (d *fakeDocument) PageText(index int) (string, error) {
	if d.backend.onPage != nil {
		d.backend.onPage(index)
	}
	if d.backend.panicOn > 0 && index == d.backend.panicOn-1 {
		panic("parser blew up")
	}
	if d.backend.failing[index] {
		return "", errors.New("page cannot be read")
	}

	return d.backend.pages[index], nil
}

func fakeReader(f *fakeBackend) *Extractor { return newWithBackend(f) }

func pdfMarker() []byte { return []byte("%PDF-1.4 fake") }

func TestAFailingPageMakesTheDocumentPartial(t *testing.T) {
	e := fakeReader(&fakeBackend{pages: []string{"one", "two", "three"}, failing: map[int]bool{1: true}})

	result, err := read(t, e, pdfMarker(), time.Minute)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(result.Sections) != 2 || result.Sections[1].Breadcrumb != "Page 3" {
		t.Fatalf("sections = %+v, want the pages that could be read, numbered by position", result.Sections)
	}
	want := extract.Partial{Reason: extract.ReasonPagesFailed, Missing: 1, Total: 3}
	if result.Partial == nil || *result.Partial != want {
		t.Fatalf("partial = %+v, want %+v", result.Partial, want)
	}
}

func TestADocumentWhoseEveryPageFailsIsCorrupt(t *testing.T) {
	e := fakeReader(&fakeBackend{pages: []string{"a", "b"}, failing: map[int]bool{0: true, 1: true}})

	_, err := read(t, e, pdfMarker(), time.Minute)
	if extract.ReasonOf(err) != extract.ReasonCorrupt {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonCorrupt)
	}
}

func TestAPanicInTheReaderDiscardsTheRuntime(t *testing.T) {
	backend := &fakeBackend{pages: []string{"a", "b", "c"}, panicOn: 2}

	_, err := read(t, fakeReader(backend), pdfMarker(), time.Minute)
	if extract.ReasonOf(err) != extract.ReasonCorrupt {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonCorrupt)
	}
	if backend.interrupted.Load() == 0 {
		t.Fatal("after a panic the runtime may be in any state and must be discarded")
	}
}

func TestACancelAfterAFinishedReadDoesNotDiscardTheRuntime(t *testing.T) {
	backend := &fakeBackend{pages: []string{"a"}}
	e := fakeReader(backend)
	data := pdfMarker()

	// extract.Run cancels its context as soon as a read returns; the next file's runtime
	// must not pay for it.
	for range 2000 {
		ctx, cancel := context.WithCancel(context.Background())
		if _, err := e.Extract(ctx, bytes.NewReader(data), int64(len(data))); err != nil {
			t.Fatalf("read: %v", err)
		}
		cancel()
	}
	time.Sleep(100 * time.Millisecond)

	if n := backend.interrupted.Load(); n != 0 {
		t.Fatalf("the runtime was interrupted %d times after reads that had finished", n)
	}
}

func TestADeadlineCutsAColdStartShort(t *testing.T) {
	restore := startRuntime
	t.Cleanup(func() { startRuntime = restore })
	startRuntime = func(ctx context.Context, cancel context.CancelFunc) (*wasmRuntime, error) {
		<-ctx.Done()
		cancel()

		return nil, ctx.Err()
	}

	e := New()
	started := time.Now()
	_, err := read(t, e, pdftest.Build("x"), 100*time.Millisecond)
	if extract.ReasonOf(err) != extract.ReasonTimeout {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonTimeout)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the deadline took %s to cut the start short", elapsed)
	}

	startRuntime = restore
	if result, err := read(t, e, pdftest.Build("after"), time.Minute); err != nil || len(result.Sections) != 1 {
		t.Fatalf("result = %+v, %v, a start that was cut short must not be remembered as a failure", result, err)
	}
}

func TestADeadlineBetweenPagesStopsTheLoop(t *testing.T) {
	pagesRead := 0
	backend := &fakeBackend{pages: []string{"a", "b", "c", "d", "e"}}
	backend.onPage = func(int) {
		pagesRead++
		time.Sleep(60 * time.Millisecond)
	}

	_, err := read(t, fakeReader(backend), pdfMarker(), 100*time.Millisecond)
	if extract.ReasonOf(err) != extract.ReasonTimeout {
		t.Fatalf("reason = %q (%v), want %q", extract.ReasonOf(err), err, extract.ReasonTimeout)
	}
	if pagesRead >= 5 {
		t.Fatalf("read %d pages, the deadline must stop the loop", pagesRead)
	}
	if backend.interrupted.Load() == 0 {
		t.Fatal("a deadline must interrupt the runtime")
	}
}
