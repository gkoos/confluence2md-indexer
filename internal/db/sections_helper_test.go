package db

import "strings"

// withSections gives a test document the sections its chunks name, holding the text of
// those chunks, so a store that requires every chunk to have a section accepts it.
func withSections(doc DocumentRecord, chunks []ChunkRecord) DocumentRecord {
	texts := map[int][]string{}
	breadcrumbs := map[int]string{}
	count := 0
	for _, chunk := range chunks {
		texts[chunk.SectionIndex] = append(texts[chunk.SectionIndex], chunk.Text)
		breadcrumbs[chunk.SectionIndex] = chunk.Section
		count = max(count, chunk.SectionIndex+1)
	}

	doc.Sections = make([]SectionRecord, 0, count)
	for i := range count {
		doc.Sections = append(doc.Sections, SectionRecord{Index: i, Breadcrumb: breadcrumbs[i], Text: strings.Join(texts[i], "\n\n")})
	}
	return doc
}
