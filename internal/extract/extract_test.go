package extract

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

type stub struct {
	exts    []string
	max     int64
	extract func(ctx context.Context, r io.ReaderAt, size int64) (Result, error)
}

func (s stub) Extensions() []string { return s.exts }
func (s stub) MaxSize() int64       { return s.max }
func (s stub) Extract(ctx context.Context, r io.ReaderAt, size int64) (Result, error) {
	return s.extract(ctx, r, size)
}

func run(t *testing.T, e Extractor, timeout time.Duration) (Result, error) {
	t.Helper()

	data := []byte("data")

	return Run(context.Background(), e, bytes.NewReader(data), int64(len(data)), timeout)
}

func TestRunDropsBlankSectionsAndTrims(t *testing.T) {
	result, err := run(t, stub{max: 1 << 20, extract: func(context.Context, io.ReaderAt, int64) (Result, error) {
		return Result{Title: "  Title  ", Sections: []Section{{Breadcrumb: " Page 1 ", Text: "  one \n"}, {Breadcrumb: "Page 2", Text: " \n "}, {Text: "three"}}}, nil
	}}, time.Second)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.Title != "Title" || len(result.Sections) != 2 || result.Sections[0] != (Section{Breadcrumb: "Page 1", Text: "one"}) || result.Sections[1].Text != "three" {
		t.Fatalf("result = %+v, want trimmed sections without the blank one", result)
	}
}

func TestRunReportsNoText(t *testing.T) {
	_, err := run(t, stub{max: 1 << 20, extract: func(context.Context, io.ReaderAt, int64) (Result, error) {
		return Result{Sections: []Section{{Text: "  "}}}, nil
	}}, time.Second)
	if ReasonOf(err) != ReasonNoText {
		t.Fatalf("reason = %q (%v), want %q", ReasonOf(err), err, ReasonNoText)
	}
}

func TestRunTurnsAPanicIntoACorruptFile(t *testing.T) {
	_, err := run(t, stub{max: 1 << 20, extract: func(context.Context, io.ReaderAt, int64) (Result, error) {
		var nothing []int

		return Result{}, Fail(ReasonCorrupt, errors.New(string(rune(nothing[3]))))
	}}, time.Second)
	if ReasonOf(err) != ReasonCorrupt {
		t.Fatalf("reason = %q (%v), want a panic to read as %q", ReasonOf(err), err, ReasonCorrupt)
	}
}

func TestRunKeepsTheReasonAnExtractorGives(t *testing.T) {
	_, err := run(t, stub{max: 1 << 20, extract: func(context.Context, io.ReaderAt, int64) (Result, error) {
		return Result{}, Fail(ReasonEncrypted, errors.New("password required"))
	}}, time.Second)
	if ReasonOf(err) != ReasonEncrypted {
		t.Fatalf("reason = %q, want %q", ReasonOf(err), ReasonEncrypted)
	}

	_, err = run(t, stub{max: 1 << 20, extract: func(context.Context, io.ReaderAt, int64) (Result, error) {
		return Result{}, errors.New("unexpected token")
	}}, time.Second)
	if ReasonOf(err) != ReasonCorrupt {
		t.Fatalf("reason = %q, want an unnamed error to read as %q", ReasonOf(err), ReasonCorrupt)
	}
}

func TestRunStopsAnExtractorThatWatchesItsContext(t *testing.T) {
	started := time.Now()
	_, err := run(t, stub{max: 1 << 20, extract: func(ctx context.Context, _ io.ReaderAt, _ int64) (Result, error) {
		for {
			select {
			case <-ctx.Done():
				return Result{}, ctx.Err()
			case <-time.After(time.Millisecond):
			}
		}
	}}, 30*time.Millisecond)
	if ReasonOf(err) != ReasonTimeout {
		t.Fatalf("reason = %q (%v), want %q", ReasonOf(err), err, ReasonTimeout)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("took %s, the deadline did not stop the extractor", time.Since(started))
	}
}

func TestRunRejectsAResultThatArrivedAfterTheDeadline(t *testing.T) {
	_, err := run(t, stub{max: 1 << 20, extract: func(ctx context.Context, _ io.ReaderAt, _ int64) (Result, error) {
		<-ctx.Done()

		return Result{Sections: []Section{{Text: "late"}}}, nil
	}}, 20*time.Millisecond)
	if ReasonOf(err) != ReasonTimeout {
		t.Fatalf("reason = %q (%v), want %q for work that ignored its deadline", ReasonOf(err), err, ReasonTimeout)
	}
}

func TestRunReturnsAParentCancellationAsIs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Run(ctx, stub{max: 1 << 20, extract: func(ctx context.Context, _ io.ReaderAt, _ int64) (Result, error) {
		return Result{}, ctx.Err()
	}}, bytes.NewReader([]byte("x")), 1, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation, which must stop the run and not skip a file", err)
	}
}

func TestRunRefusesAFileOverTheLimitWithoutReadingIt(t *testing.T) {
	called := false
	_, err := Run(context.Background(), stub{max: 10, extract: func(context.Context, io.ReaderAt, int64) (Result, error) {
		called = true

		return Result{}, nil
	}}, bytes.NewReader(nil), 11, time.Second)
	if ReasonOf(err) != ReasonTooLarge || called {
		t.Fatalf("reason = %q, called = %v, want %q without calling the extractor", ReasonOf(err), called, ReasonTooLarge)
	}
}

func TestRegistry(t *testing.T) {
	e := stub{exts: []string{".zzz", ".zzy"}, max: 1}
	unregister := Register(e)

	if got, ok := Lookup(".ZZZ"); !ok || got == nil {
		t.Fatal("lookup must ignore the case of the extension")
	}
	if _, ok := Lookup(".zzy"); !ok {
		t.Fatal("every extension of an extractor must be registered")
	}

	for name, exts := range map[string][]string{"duplicate": {".zzz"}, "upper case": {".ZZA"}, "no dot": {"zzb"}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s extension must panic", name)
				}
			}()
			Register(stub{exts: exts, max: 1})
		}()
	}
	if _, ok := Lookup(".zza"); ok {
		t.Fatal("a rejected registration must register nothing")
	}

	unregister()
	if _, ok := Lookup(".zzz"); ok {
		t.Fatal("unregister must remove the extensions")
	}
}
