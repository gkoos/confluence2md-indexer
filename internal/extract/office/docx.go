package office

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

const (
	wordNamespace       = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	wordStrictNamespace = "http://purl.oclc.org/ooxml/wordprocessingml/main"
)

// isWord reports whether an element is the named WordprocessingML element. The namespace is
// checked because other vocabularies reuse the names: "t" is text in Word and in Office math.
func isWord(name xml.Name, local string) bool {
	return name.Local == local && (name.Space == wordNamespace || name.Space == wordStrictNamespace)
}

// DOCX reads Word documents.
type DOCX struct{}

// Extensions implements extract.Extractor.
func (DOCX) Extensions() []string { return []string{".docx"} }

// MaxSize implements extract.Extractor.
func (DOCX) MaxSize() int64 { return MaxSize }

// Extract implements extract.Extractor. Body paragraphs and table rows become lines, and the
// headings, which are found through the styles of the document, give the sections their
// breadcrumbs. Deleted text, headers, footers and comments are left out; footnotes and
// endnotes follow under a "Footnotes" heading.
func (DOCX) Extract(ctx context.Context, r io.ReaderAt, size int64) (extract.Result, error) {
	a, err := openArchive(r, size)
	if err != nil {
		return extract.Result{}, err
	}

	main, err := a.target(ctx, "", "officeDocument")
	if err != nil {
		return extract.Result{}, err
	}
	if main == "" {
		main = "word/document.xml"
	}
	if !a.has(main) {
		return extract.Result{}, extract.Fail(extract.ReasonUnsupported, errors.New("the package has no Word document"))
	}

	levels, err := a.headingLevels(ctx, main)
	if err != nil {
		return extract.Result{}, err
	}

	body := &outline{}
	if err := a.with(main, func(source io.Reader) error {
		return (&wordWalker{x: newReader(ctx, source), levels: levels, sink: body, root: "document"}).walk()
	}); err != nil {
		return extract.Result{}, err
	}
	firstHeading := body.firstHeading

	var notes noteLines
	for _, kind := range []string{"footnotes", "endnotes"} {
		part, err := a.target(ctx, main, kind)
		if err != nil {
			return extract.Result{}, err
		}
		if part == "" || !a.has(part) {
			continue
		}
		if err := a.with(part, func(source io.Reader) error {
			return (&wordWalker{x: newReader(ctx, source), levels: levels, sink: &notes}).walk()
		}); err != nil {
			return extract.Result{}, err
		}
	}
	if len(notes) > 0 {
		body.addHeading(1, "Footnotes")
		for _, line := range notes {
			body.addText(line)
		}
	}

	title, err := a.corePropertiesTitle(ctx)
	if err != nil {
		return extract.Result{}, err
	}
	if title == "" {
		title = firstHeading
	}

	return extract.Result{Title: title, Sections: body.result()}, nil
}

// with reads one part of the archive.
func (a *archive) with(name string, read func(io.Reader) error) error {
	source, err := a.open(name)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()

	return read(source)
}

// headingLevels reads the styles of a Word document and returns the heading level of every
// paragraph style, 1 for the highest. A style is a heading when it, or a style it is based
// on, carries an outline level, or has one of the built-in heading names. Style ids and
// names change with the language of the program that wrote the file, so neither is matched
// as written.
func (a *archive) headingLevels(ctx context.Context, main string) (map[string]int, error) {
	part, err := a.target(ctx, main, "styles")
	if err != nil || part == "" || !a.has(part) {
		return nil, err
	}

	type style struct {
		name    string
		basedOn string
		outline int
	}
	styles := map[string]*style{}

	err = a.with(part, func(source io.Reader) error {
		x := newReader(ctx, source)
		var current *style
		inParagraphProperties := false
		for {
			token, err := x.next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}

			switch t := token.(type) {
			case xml.StartElement:
				switch {
				case isWord(t.Name, "style"):
					current = nil
					if kind := attr(t, "type"); kind == "" || kind == "paragraph" {
						current = &style{outline: -1}
						styles[attr(t, "styleId")] = current
					}
				case current == nil:
				case isWord(t.Name, "name"):
					current.name = attr(t, "val")
				case isWord(t.Name, "basedOn"):
					current.basedOn = attr(t, "val")
				case isWord(t.Name, "pPr"):
					inParagraphProperties = true
				case inParagraphProperties && isWord(t.Name, "outlineLvl"):
					if level, err := strconv.Atoi(attr(t, "val")); err == nil {
						current.outline = level
					}
				}
			case xml.EndElement:
				switch {
				case isWord(t.Name, "pPr"):
					inParagraphProperties = false
				case isWord(t.Name, "style"):
					current = nil
				}
			}
		}
	})
	if err != nil {
		return nil, err
	}

	var resolve func(id string, depth int) int
	resolve = func(id string, depth int) int {
		s := styles[id]
		if s == nil || depth > 32 {
			return 0
		}
		if s.outline >= 0 {
			if s.outline <= 8 {
				return s.outline + 1
			}

			return 0
		}
		if level := builtinHeadingLevel(s.name); level > 0 {
			return level
		}
		if s.basedOn != "" {
			return resolve(s.basedOn, depth+1)
		}

		return 0
	}

	levels := make(map[string]int, len(styles))
	for id := range styles {
		levels[id] = resolve(id, 0)
	}

	return levels, nil
}

// builtinHeadingLevel returns the level of the style names Word gives its heading styles.
func builtinHeadingLevel(name string) int {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "title" {
		return 1
	}
	if rest, ok := strings.CutPrefix(lower, "heading "); ok {
		if level, err := strconv.Atoi(rest); err == nil && level >= 1 && level <= 9 {
			return level
		}
	}

	return 0
}

// lineSink receives what a Word part says, in order.
type lineSink interface {
	addHeading(level int, text string)
	addText(text string)
}

// noteLines collects the paragraphs of the footnotes and endnotes. They have no headings.
type noteLines []string

func (n *noteLines) addHeading(_ int, text string) { n.addText(text) }
func (n *noteLines) addText(text string) {
	if text = strings.TrimSpace(text); text != "" {
		*n = append(*n, text)
	}
}

// wordWalker reads the paragraphs and tables of one WordprocessingML part.
type wordWalker struct {
	x      *reader
	levels map[string]int
	sink   lineSink
	// root, when set, is the name the part's root element must have.
	root string

	paragraphs []*paragraph
	frames     []*frame
	started    bool
}

type paragraph struct {
	style      string
	outline    int
	inProperty bool
	text       strings.Builder
}

// frame is a table row or a table cell that is being read. A cell collects its paragraphs,
// and a row its cells, so a table becomes one line per row.
type frame struct {
	row   bool
	parts []string
}

func (w *wordWalker) top() *paragraph {
	if len(w.paragraphs) == 0 {
		return nil
	}

	return w.paragraphs[len(w.paragraphs)-1]
}

func (w *wordWalker) walk() error {
	for {
		token, err := w.x.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		switch t := token.(type) {
		case xml.StartElement:
			if err := w.start(t); err != nil {
				return err
			}
		case xml.EndElement:
			w.end(t)
		}
	}
}

func (w *wordWalker) start(t xml.StartElement) error {
	if !w.started {
		w.started = true
		if w.root != "" && !isWord(t.Name, w.root) {
			return extract.Fail(extract.ReasonUnsupported, errors.New("the part is not a Word document"))
		}
	}

	// A fallback repeats what its alternative content already said.
	if t.Name.Local == "Fallback" {
		return w.x.skip()
	}

	p := w.top()
	switch {
	case isWord(t.Name, "p"):
		w.paragraphs = append(w.paragraphs, &paragraph{outline: -1})
	case isWord(t.Name, "pPr") && p != nil:
		p.inProperty = true
	case isWord(t.Name, "pStyle") && p != nil && p.inProperty:
		p.style = attr(t, "val")
	case isWord(t.Name, "outlineLvl") && p != nil && p.inProperty:
		if level, err := strconv.Atoi(attr(t, "val")); err == nil {
			p.outline = level
		}
	case isWord(t.Name, "t") && p != nil:
		text, err := w.x.text()
		if err != nil {
			return err
		}
		p.text.WriteString(text)
	case isWord(t.Name, "tab") && p != nil && !p.inProperty:
		p.text.WriteByte('\t')
	case (isWord(t.Name, "br") || isWord(t.Name, "cr")) && p != nil && !p.inProperty:
		p.text.WriteByte('\n')
	case isWord(t.Name, "noBreakHyphen") && p != nil:
		p.text.WriteByte('-')
	case isWord(t.Name, "del"), isWord(t.Name, "moveFrom"), isWord(t.Name, "sdtPr"), isWord(t.Name, "sdtEndPr"):
		return w.x.skip()
	case isWord(t.Name, "tr"):
		w.frames = append(w.frames, &frame{row: true})
	case isWord(t.Name, "tc"):
		w.frames = append(w.frames, &frame{})
	}

	return nil
}

func (w *wordWalker) end(t xml.EndElement) {
	switch {
	case isWord(t.Name, "pPr"):
		if p := w.top(); p != nil {
			p.inProperty = false
		}
	case isWord(t.Name, "p"):
		if len(w.paragraphs) == 0 {
			return
		}
		p := w.paragraphs[len(w.paragraphs)-1]
		w.paragraphs = w.paragraphs[:len(w.paragraphs)-1]
		w.emit(strings.TrimSpace(p.text.String()), w.levelOf(p))
	case isWord(t.Name, "tc"):
		cell := w.popFrame(false)
		if cell == nil {
			return
		}
		if row := w.currentFrame(); row != nil && row.row {
			row.parts = append(row.parts, strings.Join(cell.parts, " "))
		}
	case isWord(t.Name, "tr"):
		row := w.popFrame(true)
		if row == nil {
			return
		}
		if line := strings.Join(row.parts, "\t"); strings.TrimSpace(line) != "" {
			w.emit(line, 0)
		}
	}
}

func (w *wordWalker) currentFrame() *frame {
	if len(w.frames) == 0 {
		return nil
	}

	return w.frames[len(w.frames)-1]
}

// popFrame removes the innermost frame when it is of the wanted kind.
func (w *wordWalker) popFrame(row bool) *frame {
	current := w.currentFrame()
	if current == nil || current.row != row {
		return nil
	}
	w.frames = w.frames[:len(w.frames)-1]

	return current
}

// levelOf returns the heading level of a paragraph: its own outline level when it has one,
// otherwise the level of its style.
func (w *wordWalker) levelOf(p *paragraph) int {
	if p.outline >= 0 {
		if p.outline <= 8 {
			return p.outline + 1
		}

		return 0
	}
	if p.style == "" {
		return 0
	}
	if level, ok := w.levels[p.style]; ok {
		return level
	}

	// A document without a styles part still names the built-in styles by their ids.
	return builtinHeadingLevel(strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(p.style), "heading", "heading ")), " "))
}

// emit hands a finished paragraph or row to the cell that holds it, or to the sink.
func (w *wordWalker) emit(text string, level int) {
	if text == "" {
		return
	}
	if cell := w.currentFrame(); cell != nil && !cell.row {
		cell.parts = append(cell.parts, text)

		return
	}
	if level > 0 {
		w.sink.addHeading(level, text)

		return
	}
	w.sink.addText(text)
}
