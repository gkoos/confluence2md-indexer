package indexer

import (
	"errors"
	"io"
	"strings"
	"testing"
)

type failingReader struct{ err error }

func (f failingReader) ReadAt([]byte, int64) (int, error) { return 0, f.err }

func TestReadWatchRemembersARealFailureButNotTheEndOfTheFile(t *testing.T) {
	end := &readWatch{r: strings.NewReader("abc")}
	if _, err := end.ReadAt(make([]byte, 10), 0); !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want the end of the file", err)
	}
	if end.failure() != nil {
		t.Fatalf("failure = %v, a short file is not a failing disk", end.failure())
	}

	disk := errors.New("disk error")
	broken := &readWatch{r: failingReader{disk}}
	_, _ = broken.ReadAt(make([]byte, 1), 0)
	_, _ = broken.ReadAt(make([]byte, 1), 0)
	if !errors.Is(broken.failure(), disk) {
		t.Fatalf("failure = %v, want the disk error", broken.failure())
	}
}
