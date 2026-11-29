package doc

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
	"github.com/gkoos/confluence2md-indexer/internal/extract/doc/doctest"
)

func read(t *testing.T, data []byte) (extract.Result, error) {
	t.Helper()

	return Reader{}.Extract(context.Background(), bytes.NewReader(data), int64(len(data)))
}

func sectionTexts(result extract.Result) []string {
	var out []string
	for _, s := range result.Sections {
		out = append(out, s.Breadcrumb+"|"+s.Text)
	}

	return out
}

func TestTheBodyIsReadWhateverTheStorage(t *testing.T) {
	const text = "Hello café\rSecond 日本 line\r"
	for name, d := range map[string]doctest.Doc{
		"8-bit first piece":       {Main: text, Compress: true},
		"UTF-16 pieces":           {Main: text},
		"1Table stream":           {Main: text, Table1: true},
		"property modifier first": {Main: text, Prc: true},
		"regular sectors":         {Main: text, Pad: 8000},
		"regular sectors, 1Table": {Main: text, Pad: 8000, Table1: true, Compress: true},
		"Word 97 version number":  {Main: text, NFib: 0x00C1},
		"all options at once":     {Main: text, Pad: 5000, Prc: true, Table1: true},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := read(t, d.File())
			if err != nil {
				t.Fatal(err)
			}
			if got := sectionTexts(result); len(got) < 1 || got[0] != "|Hello café\nSecond 日本 line" {
				t.Fatalf("sections = %q", got)
			}
		})
	}
}

func TestFieldInstructionsAreLeftOutAndResultsKept(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"hyperlink": {"Visit \x13 HYPERLINK \"http://x\" \x14the site\x15 now\r", "Visit the site now"},
		"nested":    {"a \x13 IF \x13 X \x15 \x14 shown \x15 b\r", "a  shown  b"},
		"no result": {"a\x13 PAGE \x15b\r", "ab"},
		"unclosed":  {"a\x13 PAGE", "a"},
		"stray end": {"a\x15b\r", "ab"},
	} {
		t.Run(name, func(t *testing.T) {
			result, err := read(t, doctest.Doc{Main: tc.text}.File())
			if err != nil {
				t.Fatal(err)
			}
			if got := sectionTexts(result)[0]; got != "|"+tc.want {
				t.Fatalf("body = %q, want %q", got, "|"+tc.want)
			}
		})
	}
}

func TestTableCellsAreTabSeparatedAndRowsBreak(t *testing.T) {
	result, err := read(t, doctest.Doc{Main: "a\x07b\x07\x07c\x07d\x07\x07"}.File())
	if err != nil {
		t.Fatal(err)
	}
	if got := sectionTexts(result)[0]; got != "|a\tb\nc\td" {
		t.Fatalf("body = %q", got)
	}
}

func TestControlCharactersAndHyphens(t *testing.T) {
	result, err := read(t, doctest.Doc{Main: "a\x01b\x08c\x1Ed\x0Be\x0Cf\r"}.File())
	if err != nil {
		t.Fatal(err)
	}
	if got := sectionTexts(result)[0]; got != "|abc-d\ne\nf" {
		t.Fatalf("body = %q", got)
	}
}

func TestNotesFollowAndHeadersAndCommentsAreLeftOut(t *testing.T) {
	result, err := read(t, doctest.Doc{
		Main: "Body\r", Footnotes: "Note one\r", Headers: "HEADER TEXT\r", Comments: "COMMENT\r", Endnotes: "End note\r", TextBoxes: "Boxed words\r",
	}.File())
	if err != nil {
		t.Fatal(err)
	}

	got := sectionTexts(result)
	if len(got) != 3 || got[0] != "|Body" || got[1] != "Footnotes|Note one\nEnd note" || got[2] != "Text boxes|Boxed words" {
		t.Fatalf("sections = %q", got)
	}
}

func TestStreamsOfEmbeddedStoragesAreNotTheDocuments(t *testing.T) {
	decoy := doctest.Doc{Main: "EMBEDDED\r"}.Streams()
	for i := range decoy {
		decoy[i].Orphan = true
	}
	streams := append(decoy, doctest.Doc{Main: "real body\r"}.Streams()...)

	result, err := read(t, doctest.CFB(streams...))
	if err != nil {
		t.Fatal(err)
	}
	if got := sectionTexts(result)[0]; got != "|real body" {
		t.Fatalf("body = %q, want the document's own streams", got)
	}
}

func TestLargeFilesNeedTheExtraFATSectorList(t *testing.T) {
	result, err := read(t, doctest.Doc{Main: "big body\r", Pad: 8 << 20}.File())
	if err != nil {
		t.Fatal(err)
	}
	if got := sectionTexts(result)[0]; got != "|big body" {
		t.Fatalf("body = %q", got)
	}
}

func TestFailuresSayWhy(t *testing.T) {
	good := doctest.Doc{Main: "text\r", Pad: 5000}.File()

	patched := func(edit func(streams []doctest.Stream)) []byte {
		streams := doctest.Doc{Main: "text\r"}.Streams()
		edit(streams)

		return doctest.CFB(streams...)
	}

	looping := bytes.Clone(good)
	for i := 1; i < 128; i++ {
		binary.LittleEndian.PutUint32(looping[512+4*i:], uint32(i))
	}
	huge := bytes.Clone(good)
	// Entry 1 of the directory (sector 1) is the WordDocument stream.
	binary.LittleEndian.PutUint32(huge[512*2+128+0x78:], 0x7FFFFFF0)

	for name, tc := range map[string]struct {
		data []byte
		want extract.Reason
	}{
		"encrypted":                   {doctest.Doc{Main: "x", Encrypted: true}.File(), extract.ReasonEncrypted},
		"Word 95":                     {doctest.Doc{Main: "x", NFib: 0x65}.File(), extract.ReasonUnsupported},
		"not a compound":              {[]byte(strings.Repeat("plain text ", 100)), extract.ReasonUnsupported},
		"small RTF saved as .doc":     {[]byte(`{\rtf1 hello}`), extract.ReasonUnsupported},
		"no Word stream":              {doctest.CFB(doctest.Stream{Name: "Other", Data: []byte("x")}), extract.ReasonUnsupported},
		"cut in half":                 {good[:len(good)/2], extract.ReasonCorrupt},
		"too short":                   {good[:100], extract.ReasonCorrupt},
		"sector loop":                 {looping, extract.ReasonCorrupt},
		"stream larger than the file": {huge, extract.ReasonCorrupt},
		"text longer than the piece table": {patched(func(s []doctest.Stream) {
			binary.LittleEndian.PutUint32(s[0].Data[0x4C:], 1_000_000)
		}), extract.ReasonCorrupt},
		"too much text": {patched(func(s []doctest.Stream) {
			binary.LittleEndian.PutUint32(s[0].Data[0x4C:], 1<<30)
		}), extract.ReasonTooLarge},
		"piece outside the stream": {patched(func(s []doctest.Stream) {
			binary.LittleEndian.PutUint32(s[1].Data[19:], 0x3FFFFFF0)
		}), extract.ReasonCorrupt},
		"no piece table": {patched(func(s []doctest.Stream) { s[1].Data[0] = 0x07 }), extract.ReasonCorrupt},
		"piece table beyond the stream": {patched(func(s []doctest.Stream) {
			binary.LittleEndian.PutUint32(s[0].Data[0x1A2:], 1_000_000)
		}), extract.ReasonCorrupt},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := read(t, tc.data)
			if err == nil || extract.ReasonOf(err) != tc.want {
				t.Fatalf("err = %v (%s), want %s", err, extract.ReasonOf(err), tc.want)
			}
		})
	}
}

func TestACancelledContextStopsTheRead(t *testing.T) {
	data := doctest.Doc{Main: "text\r"}.File()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := (Reader{}).Extract(ctx, bytes.NewReader(data), int64(len(data))); err == nil {
		t.Fatal("err = nil, want the context error")
	}
}

// FuzzDOCStreams puts arbitrary bytes into the two streams of a valid compound file, so the
// fuzzer gets past the container and into the FIB, the piece table and the text.
func FuzzDOCStreams(f *testing.F) {
	seed := doctest.Doc{Main: "Hello\r", Footnotes: "note\r", TextBoxes: "box\r", Compress: true}.Streams()
	f.Add(seed[0].Data, seed[1].Data)

	f.Fuzz(func(t *testing.T, word, table []byte) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		data := doctest.CFB(doctest.Stream{Name: "WordDocument", Data: word}, doctest.Stream{Name: "0Table", Data: table})
		_, _ = Reader{}.Extract(ctx, bytes.NewReader(data), int64(len(data)))
	})
}

func FuzzDOC(f *testing.F) {
	f.Add(doctest.Doc{Main: "Hello\r", Footnotes: "note\r", Compress: true}.File())
	f.Add(doctest.Doc{Main: "a\x13 X \x14b\x15\x07\x07", Pad: 5000, Prc: true}.File())
	f.Add([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1})

	f.Fuzz(func(t *testing.T, data []byte) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		_, _ = Reader{}.Extract(ctx, bytes.NewReader(data), int64(len(data)))
	})
}
