//go:build !nopdf

package pdf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium"
	pdferrors "github.com/klippa-app/go-pdfium/errors"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

// compiled keeps the compiled module for the life of the process, so a runtime started again
// after a timeout does not compile PDFium a second time.
// userCacheDir is os.UserCacheDir, replaced in tests.
var userCacheDir = os.UserCacheDir

var (
	compiledOnce sync.Once
	compiled     wazero.CompilationCache
)

// compilationCache returns the cache the compiled module lives in. It is opened on first use,
// so a program that never reads a PDF does not touch the disk for it.
func compilationCache() wazero.CompilationCache {
	compiledOnce.Do(func() { compiled = openCompilationCache() })

	return compiled
}

// openCompilationCache keeps the compiled PDFium in the user's cache folder. Compiling it takes
// about three seconds and 300 MB; loading it from the folder takes a quarter of a second and
// 60 MB, for every process after the first. Without a usable folder (none is defined, or it
// cannot be written, as in a read-only container) the cache lives in memory, which still
// spares a runtime that is started again after a timeout.
func openCompilationCache() wazero.CompilationCache {
	if base, err := userCacheDir(); err == nil {
		dir := filepath.Join(base, "confluence2md-indexer", "wasm")
		if err := os.MkdirAll(dir, 0o700); err == nil {
			if cache, err := wazero.NewCompilationCacheWithDir(dir); err == nil {
				return cache
			}
		}
	}

	return wazero.NewCompilationCache()
}

// wasmRuntime is one PDFium instance inside a WebAssembly runtime.
type wasmRuntime struct {
	cancel context.CancelFunc
	pool   pdfium.Pool
	// mu serialises the calls into instance with its release. The library's instance is not
	// safe against a Close from another goroutine while a call is running.
	mu       sync.Mutex
	instance pdfium.Pdfium
}

func startWasm(ctx context.Context, cancel context.CancelFunc) (*wasmRuntime, error) {
	pool, err := webassembly.Init(webassembly.Config{
		Context:  ctx,
		MinIdle:  1,
		MaxIdle:  1,
		MaxTotal: 1,
		// Nothing of the host is mounted: the module has no files to read or write. The
		// library mounts the whole file system when this is left out.
		FSConfig: wazero.NewFSConfig(),
		Stdout:   io.Discard,
		Stderr:   io.Discard,
		// PDFium needs exception handling, which the library's default config enables
		// and a custom one has to. Closing on context done is what lets a deadline stop a
		// call in flight.
		RuntimeConfig: wazero.NewRuntimeConfig().
			WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
			WithCloseOnContextDone(true).
			WithCompilationCache(compilationCache()),
	})
	if err != nil {
		cancel()

		return nil, err
	}

	instance, err := pool.GetInstance(time.Minute)
	if err != nil {
		_ = pool.Close()
		cancel()

		return nil, err
	}

	return &wasmRuntime{cancel: cancel, pool: pool, instance: instance}, nil
}

// close stops whatever the runtime is doing and releases it. Cancelling first, without the
// lock, is what interrupts a call in flight; the release then waits for that call to return.
// The closes can fail on a module that is already gone, which does not matter.
func (r *wasmRuntime) close() {
	r.cancel()

	r.mu.Lock()
	defer r.mu.Unlock()
	quietly(func() { _ = r.instance.Close() })
	quietly(func() { _ = r.pool.Close() })
}

func quietly(f func()) {
	defer func() { _ = recover() }()
	f()
}

func (r *wasmRuntime) open(data []byte) (document, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	opened, err := r.instance.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return nil, openFailure(err)
	}

	count, err := r.instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: opened.Document})
	if err != nil {
		_, _ = r.instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: opened.Document})

		return nil, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("count pages: %w", err))
	}

	return &wasmDocument{runtime: r, handle: opened.Document, pages: count.PageCount}, nil
}

// openFailure says why PDFium refused a file.
func openFailure(err error) error {
	switch {
	case errors.Is(err, pdferrors.ErrPassword):
		return extract.Fail(extract.ReasonEncrypted, errors.New("a password is required"))
	case errors.Is(err, pdferrors.ErrSecurity):
		return extract.Fail(extract.ReasonUnsupported, errors.New("the encryption is not supported"))
	default:
		return extract.Fail(extract.ReasonCorrupt, err)
	}
}

type wasmDocument struct {
	runtime *wasmRuntime
	handle  references.FPDF_DOCUMENT
	pages   int
}

func (d *wasmDocument) Pages() int { return d.pages }

func (d *wasmDocument) PageText(index int) (string, error) {
	d.runtime.mu.Lock()
	defer d.runtime.mu.Unlock()

	page, err := d.runtime.instance.GetPageText(&requests.GetPageText{
		Page: requests.Page{ByIndex: &requests.PageByIndex{Document: d.handle, Index: index}},
	})
	if err != nil {
		return "", err
	}

	return page.Text, nil
}

func (d *wasmDocument) Close() {
	d.runtime.mu.Lock()
	defer d.runtime.mu.Unlock()

	quietly(func() {
		_, _ = d.runtime.instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: d.handle})
	})
}
