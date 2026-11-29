package office

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

const (
	sheetNamespace       = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	sheetStrictNamespace = "http://purl.oclc.org/ooxml/spreadsheetml/main"
)

func isSheet(name xml.Name, local string) bool {
	return name.Local == local && (name.Space == sheetNamespace || name.Space == sheetStrictNamespace)
}

// maxCells is the most cells read from one workbook. A sheet that goes beyond it is cut off and
// the document is reported as partial. It is a variable so tests can lower it.
var maxCells = 2000000

// XLSX reads Excel workbooks.
type XLSX struct{}

// Extensions implements extract.Extractor.
func (XLSX) Extensions() []string { return []string{".xlsx"} }

// MaxSize implements extract.Extractor.
func (XLSX) MaxSize() int64 { return MaxSize }

// Extract implements extract.Extractor: one section per visible sheet, named after it, with one
// line per row and the cells of the row separated by tabs. Text, numbers, booleans and dates
// are read as the values the file stores; formulas are not evaluated. Hidden sheets are left
// out.
func (XLSX) Extract(ctx context.Context, r io.ReaderAt, size int64) (extract.Result, error) {
	a, err := openArchive(r, size)
	if err != nil {
		return extract.Result{}, err
	}

	main, err := a.target(ctx, "", "officeDocument")
	if err != nil {
		return extract.Result{}, err
	}
	if main == "" {
		main = "xl/workbook.xml"
	}
	if !a.has(main) {
		return extract.Result{}, extract.Fail(extract.ReasonUnsupported, errors.New("the package has no workbook"))
	}

	book, err := a.readWorkbook(ctx, main)
	if err != nil {
		return extract.Result{}, err
	}
	rels, err := a.relationshipsByID(ctx, main)
	if err != nil {
		return extract.Result{}, err
	}

	env := &sheetEnv{date1904: book.date1904}
	if env.shared, err = a.readSharedStrings(ctx, main); err != nil {
		return extract.Result{}, err
	}
	if env.dateStyles, err = a.readDateStyles(ctx, main); err != nil {
		return extract.Result{}, err
	}

	budget := maxCells
	var sections []extract.Section
	cut := false
	for _, sheet := range book.sheets {
		if sheet.hidden || cut {
			continue
		}
		rel, found := rels[sheet.rel]
		if !found || !strings.HasSuffix(rel.Type, "/worksheet") {
			continue
		}
		part := resolve(main, rel.Target)
		if part == "" || !a.has(part) {
			continue
		}

		lines, used, limitHit, err := a.readSheet(ctx, part, env, budget)
		if err != nil {
			return extract.Result{}, err
		}
		budget -= used
		cut = limitHit
		if text := strings.Join(lines, "\n"); text != "" {
			sections = append(sections, extract.Section{Breadcrumb: sheet.name, Text: text})
		}
	}

	result := extract.Result{Sections: sections}
	if cut {
		result.Partial = &extract.Partial{Reason: extract.ReasonCellLimit}
	}

	return result, nil
}

type sheetRef struct {
	name   string
	rel    string
	hidden bool
}

type workbook struct {
	sheets   []sheetRef
	date1904 bool
}

func (a *archive) readWorkbook(ctx context.Context, main string) (workbook, error) {
	var book workbook
	err := a.with(main, func(source io.Reader) error {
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
				if !isSheet(start.Name, "workbook") {
					return extract.Fail(extract.ReasonUnsupported, errors.New("the part is not a workbook"))
				}
			}
			switch {
			case isSheet(start.Name, "workbookPr"):
				book.date1904 = attr(start, "date1904") == "1" || attr(start, "date1904") == "true"
			case isSheet(start.Name, "sheet"):
				state := attr(start, "state")
				book.sheets = append(book.sheets, sheetRef{
					name:   attr(start, "name"),
					rel:    relationshipID(start),
					hidden: state == "hidden" || state == "veryHidden",
				})
			}
		}
	})

	return book, err
}

// readSharedStrings reads the table the cells of type "s" point into. Phonetic guides, which
// repeat a reading of the text, are left out.
func (a *archive) readSharedStrings(ctx context.Context, main string) ([]string, error) {
	part, err := a.target(ctx, main, "sharedStrings")
	if err != nil || part == "" || !a.has(part) {
		return nil, err
	}

	var table []string
	err = a.with(part, func(source io.Reader) error {
		x := newReader(ctx, source)
		var current strings.Builder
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
				case isSheet(t.Name, "si"):
					current.Reset()
				case isSheet(t.Name, "rPh"):
					if err := x.skip(); err != nil {
						return err
					}
				case isSheet(t.Name, "t"):
					text, err := x.text()
					if err != nil {
						return err
					}
					current.WriteString(text)
				}
			case xml.EndElement:
				if isSheet(t.Name, "si") {
					table = append(table, current.String())
				}
			}
		}
	})

	return table, err
}

// readDateStyles returns, for every cell style, whether it formats a number as a date or a time.
func (a *archive) readDateStyles(ctx context.Context, main string) ([]bool, error) {
	part, err := a.target(ctx, main, "styles")
	if err != nil || part == "" || !a.has(part) {
		return nil, err
	}

	custom := map[int]string{}
	var styles []bool
	err = a.with(part, func(source io.Reader) error {
		x := newReader(ctx, source)
		inCellFormats := false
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
				case isSheet(t.Name, "numFmt"):
					if id, err := strconv.Atoi(attr(t, "numFmtId")); err == nil {
						custom[id] = attr(t, "formatCode")
					}
				case isSheet(t.Name, "cellXfs"):
					inCellFormats = true
				case inCellFormats && isSheet(t.Name, "xf"):
					id, err := strconv.Atoi(attr(t, "numFmtId"))
					styles = append(styles, err == nil && isDateFormat(id, custom))
				}
			case xml.EndElement:
				if isSheet(t.Name, "cellXfs") {
					inCellFormats = false
				}
			}
		}
	})

	return styles, err
}

// isDateFormat reports whether a number format shows a date or a time: one of the built-in
// formats for them, or a custom one that uses date or time symbols.
func isDateFormat(id int, custom map[int]string) bool {
	if code, ok := custom[id]; ok {
		return isDateFormatCode(code)
	}

	return (id >= 14 && id <= 22) || (id >= 27 && id <= 36) || (id >= 45 && id <= 47) || (id >= 50 && id <= 58)
}

// isDateFormatCode looks for the symbols of a date or a time in a format code, outside quoted
// text, escaped characters and the bracketed parts that hold colors, conditions and locales.
// An elapsed time such as [h]:mm counts.
func isDateFormatCode(code string) bool {
	var symbols strings.Builder
	runes := []rune(code)
	for i := 0; i < len(runes); i++ {
		switch runes[i] {
		case '"':
			for i++; i < len(runes) && runes[i] != '"'; i++ {
			}
		case '\\', '_', '*':
			i++
		case '[':
			end := i + 1
			for end < len(runes) && runes[end] != ']' {
				end++
			}
			switch strings.ToLower(string(runes[i+1 : min(end, len(runes))])) {
			case "h", "hh", "m", "mm", "s", "ss":
				symbols.WriteByte('h')
			}
			i = end
		default:
			symbols.WriteRune(runes[i])
		}
	}

	lower := strings.ToLower(symbols.String())
	if strings.Contains(lower, "general") {
		return false
	}

	return strings.ContainsAny(lower, "dmyhs")
}

// excelDate turns the serial number Excel stores for a date into text: a date, a time, or both.
// Day 60 of the 1900 system is a day that never existed, kept for compatibility with an old
// program; dates from day 61 on are counted from 30 December 1899.
func excelDate(serial float64, date1904 bool) (string, bool) {
	if serial < 0 || serial >= 2958466 {
		return "", false
	}

	days := math.Floor(serial)
	seconds := int(math.Round((serial - days) * 86400))
	if seconds >= 86400 {
		// A time that rounds up to midnight belongs to the next day.
		days++
		seconds = 0
	}

	var base time.Time
	switch {
	case date1904:
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	case days < 61:
		base = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	default:
		base = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	}
	moment := base.AddDate(0, 0, int(days)).Add(time.Duration(seconds) * time.Second)

	switch {
	case days == 0 && !date1904:
		return moment.Format("15:04:05"), true
	case seconds == 0:
		return moment.Format("2006-01-02"), true
	default:
		return moment.Format("2006-01-02 15:04:05"), true
	}
}

// sheetEnv is what the cells of every sheet are read against.
type sheetEnv struct {
	shared     []string
	dateStyles []bool
	date1904   bool
}

type cell struct {
	kind   string
	style  int
	value  string
	inline string
}

// text returns what a cell shows, "" for a cell without a value.
func (e *sheetEnv) text(c cell) string {
	switch c.kind {
	case "s":
		if index, err := strconv.Atoi(strings.TrimSpace(c.value)); err == nil && index >= 0 && index < len(e.shared) {
			return e.shared[index]
		}

		return ""
	case "inlineStr":
		return c.inline
	case "str", "d":
		return c.value
	case "b":
		switch strings.TrimSpace(c.value) {
		case "1":
			return "TRUE"
		case "0":
			return "FALSE"
		}

		return ""
	case "e":
		return ""
	}

	value := strings.TrimSpace(c.value)
	if value != "" && c.style >= 0 && c.style < len(e.dateStyles) && e.dateStyles[c.style] {
		if serial, err := strconv.ParseFloat(value, 64); err == nil {
			if date, ok := excelDate(serial, e.date1904); ok {
				return date
			}
		}
	}

	return value
}

// readSheet reads the rows of one sheet, using at most budget cells. It returns the cells it
// used and whether it stopped because the budget ran out.
func (a *archive) readSheet(ctx context.Context, part string, env *sheetEnv, budget int) ([]string, int, bool, error) {
	var lines []string
	used := 0
	limitHit := false

	err := a.with(part, func(source io.Reader) error {
		x := newReader(ctx, source)
		first := true
		var row []string
		var current cell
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
					if !isSheet(t.Name, "worksheet") {
						return extract.Fail(extract.ReasonUnsupported, errors.New("the part is not a worksheet"))
					}
				}
				switch {
				case isSheet(t.Name, "row"):
					row = row[:0]
				case isSheet(t.Name, "c"):
					if used >= budget {
						limitHit = true
						if len(row) > 0 {
							lines = append(lines, strings.Join(row, "\t"))
						}

						return nil
					}
					used++
					style, _ := strconv.Atoi(attr(t, "s"))
					current = cell{kind: attr(t, "t"), style: style}
				case isSheet(t.Name, "v"):
					text, err := x.text()
					if err != nil {
						return err
					}
					current.value = text
				case isSheet(t.Name, "is"):
					text, err := readInlineString(x)
					if err != nil {
						return err
					}
					current.inline = text
				case isSheet(t.Name, "f"):
					if err := x.skip(); err != nil {
						return err
					}
				}
			case xml.EndElement:
				switch {
				case isSheet(t.Name, "c"):
					if text := strings.TrimSpace(env.text(current)); text != "" {
						row = append(row, text)
					}
					current = cell{}
				case isSheet(t.Name, "row"):
					if len(row) > 0 {
						lines = append(lines, strings.Join(row, "\t"))
					}
				}
			}
		}
	})

	return lines, used, limitHit, err
}

// readInlineString reads the text of an inline string, which may be split into runs, up to the
// end of its element.
func readInlineString(x *reader) (string, error) {
	var text strings.Builder
	target := x.depth - 1
	for x.depth > target {
		token, err := x.next()
		if err != nil {
			return "", err
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch {
		case isSheet(start.Name, "rPh"):
			if err := x.skip(); err != nil {
				return "", err
			}
		case isSheet(start.Name, "t"):
			part, err := x.text()
			if err != nil {
				return "", err
			}
			text.WriteString(part)
		}
	}

	return text.String(), nil
}
