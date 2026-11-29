package office

import (
	"strings"

	"github.com/gkoos/confluence2md-indexer/internal/extract"
)

// outline turns a stream of headings and lines into sections, the way the Markdown reader
// does: a heading closes every heading at its own level or deeper, and the breadcrumb of a
// section is the path of headings above and including its own. Text before the first
// heading has no breadcrumb.
type outline struct {
	stack    []headingEntry
	lines    []string
	sections []extract.Section
	// firstHeading is the title of the first heading, for a document without a title.
	firstHeading string
}

type headingEntry struct {
	level int
	title string
}

// addHeading starts a new section under a heading of the given level. The heading is also
// the first line of the section, as in a Markdown page.
func (o *outline) addHeading(level int, title string) {
	title = strings.Join(strings.Fields(title), " ")
	o.flush()

	for len(o.stack) > 0 && o.stack[len(o.stack)-1].level >= level {
		o.stack = o.stack[:len(o.stack)-1]
	}
	if title == "" {
		return
	}
	o.stack = append(o.stack, headingEntry{level: level, title: title})
	if o.firstHeading == "" {
		o.firstHeading = title
	}
	o.lines = append(o.lines, title)
}

// addText adds a line to the current section.
func (o *outline) addText(line string) {
	if line = strings.TrimSpace(line); line != "" {
		o.lines = append(o.lines, line)
	}
}

func (o *outline) flush() {
	if len(o.lines) == 0 {
		return
	}

	titles := make([]string, len(o.stack))
	for i, entry := range o.stack {
		titles[i] = entry.title
	}
	o.sections = append(o.sections, extract.Section{
		Breadcrumb: strings.Join(titles, " > "),
		Text:       strings.Join(o.lines, "\n"),
	})
	o.lines = nil
}

// result returns the sections read so far, including the one that is still open.
func (o *outline) result() []extract.Section {
	o.flush()

	return o.sections
}
