package office

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

const (
	presentationNamespace       = "http://schemas.openxmlformats.org/presentationml/2006/main"
	presentationStrictNamespace = "http://purl.oclc.org/ooxml/presentationml/main"
	drawingNamespace            = "http://schemas.openxmlformats.org/drawingml/2006/main"
	drawingStrictNamespace      = "http://purl.oclc.org/ooxml/drawingml/main"
)

func isPresentation(name xml.Name, local string) bool {
	return name.Local == local && (name.Space == presentationNamespace || name.Space == presentationStrictNamespace)
}

func isDrawing(name xml.Name, local string) bool {
	return name.Local == local && (name.Space == drawingNamespace || name.Space == drawingStrictNamespace)
}

// PPTX reads PowerPoint presentations.
type PPTX struct{}

// Extensions implements extract.Extractor.
func (PPTX) Extensions() []string { return []string{".pptx"} }

// MaxSize implements extract.Extractor.
func (PPTX) MaxSize() int64 { return MaxSize }

// Extract implements extract.Extractor: one section per slide, "Slide N", in the order the
// presentation lists them, and the speaker notes of a slide under "Slide N > Notes". Footers,
// slide numbers and dates, which repeat on every slide, are left out.
func (PPTX) Extract(ctx context.Context, r io.ReaderAt, size int64) (extract.Result, error) {
	a, err := openArchive(r, size)
	if err != nil {
		return extract.Result{}, err
	}

	main, err := a.target(ctx, "", "officeDocument")
	if err != nil {
		return extract.Result{}, err
	}
	if main == "" {
		main = "ppt/presentation.xml"
	}
	if !a.has(main) {
		return extract.Result{}, extract.Fail(extract.ReasonUnsupported, errors.New("the package has no presentation"))
	}

	slides, err := a.slideParts(ctx, main)
	if err != nil {
		return extract.Result{}, err
	}

	var sections []extract.Section
	title := ""
	for i, part := range slides {
		lines, slideTitle, err := a.readShapes(ctx, part, "sld")
		if err != nil {
			return extract.Result{}, err
		}
		if title == "" {
			title = slideTitle
		}
		if text := strings.Join(lines, "\n"); text != "" {
			sections = append(sections, extract.Section{Breadcrumb: fmt.Sprintf("Slide %d", i+1), Text: text})
		}

		notes, err := a.target(ctx, part, "notesSlide")
		if err != nil {
			return extract.Result{}, err
		}
		if notes == "" || !a.has(notes) {
			continue
		}
		noteLines, _, err := a.readShapes(ctx, notes, "notes")
		if err != nil {
			return extract.Result{}, err
		}
		if text := strings.Join(noteLines, "\n"); text != "" {
			sections = append(sections, extract.Section{Breadcrumb: fmt.Sprintf("Slide %d > Notes", i+1), Text: text})
		}
	}

	properties, err := a.corePropertiesTitle(ctx)
	if err != nil {
		return extract.Result{}, err
	}
	if properties != "" {
		title = properties
	}

	return extract.Result{Title: title, Sections: sections}, nil
}

// slideParts returns the slides in the order the presentation lists them. The names of the
// parts say nothing about the order: moving a slide changes the list and not the file names.
func (a *archive) slideParts(ctx context.Context, main string) ([]string, error) {
	rels, err := a.relationshipsByID(ctx, main)
	if err != nil {
		return nil, err
	}

	var parts []string
	err = a.with(main, func(source io.Reader) error {
		x := newReader(ctx, source)
		first := true
		for {
			token, err := x.next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			start, ok := token.(xml.StartElement)
			if !ok {
				continue
			}
			if first {
				first = false
				if !isPresentation(start.Name, "presentation") {
					return extract.Fail(extract.ReasonUnsupported, errors.New("the part is not a presentation"))
				}
			}
			if isPresentation(start.Name, "sldId") {
				rel, found := rels[relationshipID(start)]
				if !found {
					continue
				}
				if part := resolve(main, rel.Target); part != "" && a.has(part) {
					parts = append(parts, part)
				}
			}
		}
	})

	return parts, err
}

// skippedPlaceholders hold what repeats on every slide, or no text at all.
var skippedPlaceholders = map[string]bool{"sldNum": true, "hdr": true, "ftr": true, "dt": true, "sldImg": true}

// readShapes reads the text of a slide or of a notes page, and the text of the first title
// placeholder. The root is the name the part's root element must have.
func (a *archive) readShapes(ctx context.Context, part string, root string) ([]string, string, error) {
	type paragraph struct{ text strings.Builder }

	var (
		lines      []string
		title      string
		paragraphs []*paragraph
		frames     []*frame
		shapes     []string
	)

	emit := func(text string) {
		if text == "" {
			return
		}
		if n := len(frames); n > 0 && !frames[n-1].row {
			frames[n-1].parts = append(frames[n-1].parts, text)

			return
		}
		lines = append(lines, text)
	}
	popFrame := func(row bool) *frame {
		if n := len(frames); n > 0 && frames[n-1].row == row {
			current := frames[n-1]
			frames = frames[:n-1]

			return current
		}

		return nil
	}

	err := a.with(part, func(source io.Reader) error {
		x := newReader(ctx, source)
		first := true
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
				if first {
					first = false
					if !isPresentation(t.Name, root) {
						return extract.Fail(extract.ReasonUnsupported, fmt.Errorf("the part is not a %s", root))
					}
				}

				switch {
				case t.Name.Local == "Fallback", isDrawing(t.Name, "fld"):
					if err := x.skip(); err != nil {
						return err
					}
				case isPresentation(t.Name, "sp"):
					shapes = append(shapes, "")
				case isPresentation(t.Name, "ph") && len(shapes) > 0:
					shapes[len(shapes)-1] = attr(t, "type")
				case isDrawing(t.Name, "p"):
					paragraphs = append(paragraphs, &paragraph{})
				case isDrawing(t.Name, "t") && len(paragraphs) > 0:
					text, err := x.text()
					if err != nil {
						return err
					}
					paragraphs[len(paragraphs)-1].text.WriteString(text)
				case isDrawing(t.Name, "br") && len(paragraphs) > 0:
					paragraphs[len(paragraphs)-1].text.WriteByte('\n')
				case isDrawing(t.Name, "tr"):
					frames = append(frames, &frame{row: true})
				case isDrawing(t.Name, "tc"):
					frames = append(frames, &frame{})
				}
			case xml.EndElement:
				switch {
				case isPresentation(t.Name, "sp"):
					if len(shapes) > 0 {
						shapes = shapes[:len(shapes)-1]
					}
				case isDrawing(t.Name, "p"):
					if len(paragraphs) == 0 {
						continue
					}
					p := paragraphs[len(paragraphs)-1]
					paragraphs = paragraphs[:len(paragraphs)-1]
					text := strings.TrimSpace(p.text.String())

					kind := ""
					if len(shapes) > 0 {
						kind = shapes[len(shapes)-1]
					}
					if skippedPlaceholders[kind] {
						continue
					}
					if title == "" && (kind == "title" || kind == "ctrTitle") {
						title = strings.Join(strings.Fields(text), " ")
					}
					emit(text)
				case isDrawing(t.Name, "tc"):
					if cell := popFrame(false); cell != nil && len(frames) > 0 && frames[len(frames)-1].row {
						row := frames[len(frames)-1]
						row.parts = append(row.parts, strings.Join(cell.parts, " "))
					}
				case isDrawing(t.Name, "tr"):
					if row := popFrame(true); row != nil {
						if line := strings.Join(row.parts, "\t"); strings.TrimSpace(line) != "" {
							emit(line)
						}
					}
				}
			}
		}
	})

	return lines, title, err
}
