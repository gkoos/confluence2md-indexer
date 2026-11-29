package rtf

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

func read(t *testing.T, document string) (string, error) {
	t.Helper()

	data := []byte(document)
	result, err := Reader{}.Extract(context.Background(), bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	if len(result.Sections) == 0 {
		return "", nil
	}
	if len(result.Sections) != 1 || result.Sections[0].Breadcrumb != "" {
		t.Fatalf("sections = %+v, want one without a breadcrumb", result.Sections)
	}

	return result.Sections[0].Text, nil
}

func TestParagraphsLinesAndTables(t *testing.T) {
	text, err := read(t, `{\rtf1\ansi\deff0 First paragraph\par Second\line still second\par `+
		`\trowd\cellx1000 a\cell b\cell\row c\tab d\par}`)
	if err != nil {
		t.Fatal(err)
	}
	want := "First paragraph\nSecond\nstill second\na\tb\nc\td"
	if text != want {
		t.Fatalf("text = %q, want %q", text, want)
	}
}

func TestDestinationsThatAreNotTextAreLeftOut(t *testing.T) {
	text, err := read(t, `{\rtf1\ansi{\fonttbl{\f0 Arial;}}{\colortbl;\red0\green0\blue0;}{\stylesheet{\s1 Heading;}}`+
		`{\info{\title Secret title}}{\header Page header}{\*\generator Tool 1.0;}`+
		`Body {\field{\*\fldinst HYPERLINK "http://example.com"}{\fldrslt link text}} end{\pict\jpegblip 89504E47}\par}`)
	if err != nil {
		t.Fatal(err)
	}
	if text != "Body link text end" {
		t.Fatalf("text = %q, want only the body and the visible link text", text)
	}
}

func TestCodePages(t *testing.T) {
	for name, tc := range map[string]struct{ document, want string }{
		"default is Windows-1252":   {`{\rtf1\ansi caf\'e9 \'80}`, "café €"},
		"Cyrillic":                  {`{\rtf1\ansi\ansicpg1251 \'cf\'f0\'e8\'e2\'e5\'f2}`, "Привет"},
		"Shift JIS":                 {`{\rtf1\ansi\ansicpg932 \'93\'fa\'96\'7b}`, "日本"},
		"Shift JIS, raw trail byte": {"{\\rtf1\\ansi\\ansicpg932 \x83\x65}", "\u30c6"},
		"unknown page":              {`{\rtf1\ansi\ansicpg99999 \'e9}`, "é"},
	} {
		t.Run(name, func(t *testing.T) {
			text, err := read(t, tc.document)
			if err != nil || text != tc.want {
				t.Fatalf("text = %q, %v, want %q", text, err, tc.want)
			}
		})
	}
}

func TestUnicodeEscapes(t *testing.T) {
	for name, tc := range map[string]struct{ document, want string }{
		"fallback skipped":       {`{\rtf1\ansi caf\u233?}`, "café"},
		"uc0 has no fallback":    {`{\rtf1\ansi\uc0 caf\u233 x}`, "caféx"},
		"uc2 skips two":          {`{\rtf1\ansi\uc2 caf\u233\'e9\'e9x}`, "caféx"},
		"surrogate pair":         {`{\rtf1\ansi \u-10179?\u-8704?}`, "\U0001F600"},
		"upr keeps the twin":     {`{\rtf1\ansi{\upr{ansi text}{\*\ud{\uc0 unicode text}}}}`, "unicode text"},
		"escaped specials":       {`{\rtf1\ansi a\\b\{c\}d\~e}`, "a\\b{c}d\u00a0e"},
		"typographic":            {`{\rtf1\ansi a\emdash b\lquote c\rquote}`, "a\u2014b\u2018c\u2019"},
		"binary data is jumped":  {`{\rtf1 a\bin3 {}} b}`, "a b"},
		"emdash is the fallback": {`{\rtf1\ansi\uc1\u8212\emdash X}`, "\u2014X"},
		"tilde is the fallback":  {`{\rtf1\ansi\uc1\u233\~X}`, "éX"},
		"info stays skipped":     {`{\rtf1\ansi{\info{\title{\upr{ANSI title}{\*\ud Unicode title}}}}Body}`, "Body"},
	} {
		t.Run(name, func(t *testing.T) {
			text, err := read(t, tc.document)
			if err != nil || text != tc.want {
				t.Fatalf("text = %q, %v, want %q", text, err, tc.want)
			}
		})
	}
}

func TestSomethingThatIsNotRTFIsCorrupt(t *testing.T) {
	_, err := read(t, "just some text")
	if extract.ReasonOf(err) != extract.ReasonCorrupt {
		t.Fatalf("err = %v, want corrupt", err)
	}
}

func TestDeepNestingIsRefused(t *testing.T) {
	_, err := read(t, `{\rtf1`+strings.Repeat("{", 5000)+"x")
	if extract.ReasonOf(err) != extract.ReasonCorrupt {
		t.Fatalf("err = %v, want corrupt", err)
	}
}

func TestADocumentWithoutTextHasNoSections(t *testing.T) {
	text, err := read(t, `{\rtf1\ansi{\fonttbl{\f0 Arial;}}\par\par}`)
	if err != nil || text != "" {
		t.Fatalf("text = %q, %v, want nothing", text, err)
	}
}

func TestAnUnbalancedDocumentIsReadAsFarAsItGoes(t *testing.T) {
	text, err := read(t, `{\rtf1 text}}}} more{{`)
	if err != nil || text != "text more" {
		t.Fatalf("text = %q, %v", text, err)
	}
}

func TestACancelledContextStopsTheRead(t *testing.T) {
	data := []byte(`{\rtf1 ` + strings.Repeat("word ", 100000) + `}`)
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()

	if _, err := (Reader{}).Extract(ctx, bytes.NewReader(data), int64(len(data))); err == nil {
		t.Fatal("err = nil, want the context error")
	}
}

func FuzzRTF(f *testing.F) {
	f.Add([]byte(`{\rtf1\ansi\ansicpg1252{\fonttbl{\f0 Arial;}}Hello\par \u233? \'e9 {\*\x y}{\upr{a}{\*\ud{\uc0 b}}}\bin5 abcde}`))
	f.Add([]byte(`{\rtf1\u-10179?\u-8704?\row\cell`))
	f.Add([]byte(`{\rtf1\bin99999999999999999999 }`))

	f.Fuzz(func(t *testing.T, data []byte) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, _ = Reader{}.Extract(ctx, bytes.NewReader(data), int64(len(data)))
	})
}
