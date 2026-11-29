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

// maxDepth is how deeply elements may nest. Real documents stay far below it; a file built to
// exhaust the stack or the memory of a parser does not.
const maxDepth = 512

// reader walks the tokens of one XML part. It uses the standard decoder, which reads no
// external entity and expands none that a DOCTYPE declares, and adds the bounds a parser of
// untrusted input needs: a depth limit and a check of the context. Parts are UTF-8, which
// is what Office and OpenDocument write; a part that declares another encoding is rejected.
type reader struct {
	decoder *xml.Decoder
	ctx     context.Context
	depth   int
	tokens  int
}

func newReader(ctx context.Context, source io.Reader) *reader {
	return &reader{decoder: xml.NewDecoder(source), ctx: ctx}
}

// next returns the next token, io.EOF at the end of the part, and a failure that names the
// reason for anything else.
func (r *reader) next() (xml.Token, error) {
	r.tokens++
	if r.tokens&0x3ff == 0 {
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
	}

	token, err := r.decoder.Token()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		if ctxErr := r.ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		var failure *extract.Failure
		if errors.As(err, &failure) {
			return nil, err
		}

		return nil, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("read XML: %w", err))
	}

	switch token.(type) {
	case xml.StartElement:
		if r.depth++; r.depth > maxDepth {
			return nil, extract.Fail(extract.ReasonCorrupt, fmt.Errorf("the XML nests deeper than %d levels", maxDepth))
		}
	case xml.EndElement:
		r.depth--
	}

	return token, nil
}

// skip reads to the end of the element that was just started.
func (r *reader) skip() error {
	target := r.depth - 1
	for r.depth > target {
		if _, err := r.next(); err != nil {
			return err
		}
	}

	return nil
}

// text reads the character data of the element that was just started, up to its end.
func (r *reader) text() (string, error) {
	var text strings.Builder
	target := r.depth - 1
	for r.depth > target {
		token, err := r.next()
		if err != nil {
			return "", err
		}
		if data, ok := token.(xml.CharData); ok {
			text.Write(data)
		}
	}

	return text.String(), nil
}

// attr returns the value of an attribute by its local name, whatever its namespace.
func attr(start xml.StartElement, local string) string {
	for _, a := range start.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}

	return ""
}

// relationshipID returns the r:id attribute of an element, which names a relationship. It
// is told apart by its namespace from the plain "id" attributes the same elements carry.
func relationshipID(start xml.StartElement) string {
	for _, a := range start.Attr {
		if a.Name.Local == "id" && (a.Name.Space == relationshipsNamespace || a.Name.Space == relationshipsStrictNamespace) {
			return a.Value
		}
	}

	return ""
}

const (
	relationshipsNamespace       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	relationshipsStrictNamespace = "http://purl.oclc.org/ooxml/officeDocument/relationships"
)

// relationshipsByID returns the relationships of a part keyed by their id.
func (a *archive) relationshipsByID(ctx context.Context, part string) (map[string]relationship, error) {
	found, err := a.relationshipsOf(ctx, part)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]relationship, len(found))
	for _, rel := range found {
		byID[rel.ID] = rel
	}

	return byID, nil
}

// relationshipsOf reads the relationships of a part, which is empty when it has none.
func (a *archive) relationshipsOf(ctx context.Context, part string) ([]relationship, error) {
	source, err := a.open(relsName(part))
	if errors.Is(err, errMissingPart) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = source.Close() }()

	var found []relationship
	x := newReader(ctx, source)
	for {
		token, err := x.next()
		if errors.Is(err, io.EOF) {
			return found, nil
		}
		if err != nil {
			return nil, err
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "Relationship" && attr(start, "TargetMode") != "External" {
			found = append(found, relationship{ID: attr(start, "Id"), Type: attr(start, "Type"), Target: attr(start, "Target")})
		}
	}
}

// target returns the part a relationship of the given kind points to, "" when there is none.
// A kind is the last segment of the relationship type, for example "officeDocument" or
// "styles"; the strict and the transitional schemas differ only before it.
func (a *archive) target(ctx context.Context, part string, kind string) (string, error) {
	found, err := a.relationshipsOf(ctx, part)
	if err != nil {
		return "", err
	}
	for _, rel := range found {
		if rel.Type == kind || strings.HasSuffix(rel.Type, "/"+kind) {
			if name := resolve(part, rel.Target); name != "" {
				return name, nil
			}
		}
	}

	return "", nil
}

// corePropertiesTitle reads the title from the document properties of the package, "" when
// there are none or the title is blank.
func (a *archive) corePropertiesTitle(ctx context.Context) (string, error) {
	name, err := a.target(ctx, "", "core-properties")
	if err != nil || name == "" {
		return "", err
	}

	source, err := a.open(name)
	if errors.Is(err, errMissingPart) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = source.Close() }()

	x := newReader(ctx, source)
	for {
		token, err := x.next()
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "title" {
			title, err := x.text()

			return strings.Join(strings.Fields(title), " "), err
		}
	}
}
