package db

// DocumentMetadata is the crawler metadata of a document as callers see it. The index
// stores an unreported value as an empty string or zero, which cannot be told apart from
// a reported zero, so every field is omitted at its zero value: an absent field means
// "none, or not reported", never an established fact.
type DocumentMetadata struct {
	LastModifiedAt string `json:"lastModifiedAt,omitempty"`
	CreatedAt      string `json:"createdAt,omitempty"`
	CrawledAt      string `json:"crawledAt,omitempty"`
	Version        int    `json:"version,omitempty"`
	ParentID       string `json:"parentId,omitempty"`
	// Depth zero is a seed page or a crawler that reported nothing, so it is omitted too.
	Depth       int    `json:"depth,omitempty"`
	IsSeed      bool   `json:"isSeed,omitempty"`
	Host        string `json:"host,omitempty"`
	CreatedBy   string `json:"createdBy,omitempty"`
	ModifiedBy  string `json:"modifiedBy,omitempty"`
	LinksIn     int    `json:"linksIn,omitempty"`
	LinksOut    int    `json:"linksOut,omitempty"`
	Attachments int    `json:"attachments,omitempty"`
	Comments    int    `json:"comments,omitempty"`
}

// Metadata returns the document metadata a search candidate carries.
func (c Candidate) Metadata() DocumentMetadata {
	return DocumentMetadata{
		LastModifiedAt: c.LastModifiedAt,
		CreatedAt:      c.CreatedAt,
		CrawledAt:      c.CrawledAt,
		Version:        c.Version,
		ParentID:       c.ParentID,
		Depth:          c.Depth,
		IsSeed:         c.IsSeed,
		Host:           c.Host,
		CreatedBy:      c.CreatedByName,
		ModifiedBy:     c.ModifiedByName,
		LinksIn:        c.LinkIn,
		LinksOut:       c.LinkOut,
		Attachments:    c.Attachments,
		Comments:       c.Comments,
	}
}

// Metadata returns the metadata a stored document row carries.
func (doc DocumentRecord) Metadata() DocumentMetadata {
	return DocumentMetadata{
		LastModifiedAt: doc.LastModifiedAt,
		CreatedAt:      doc.CreatedAt,
		CrawledAt:      doc.CrawledAt,
		Version:        doc.Version,
		ParentID:       doc.ParentID,
		Depth:          doc.Depth,
		IsSeed:         doc.IsSeed,
		Host:           doc.Host,
		CreatedBy:      doc.CreatedByName,
		ModifiedBy:     doc.ModifiedByName,
		LinksIn:        doc.LinkIn,
		LinksOut:       doc.LinkOut,
		Attachments:    doc.Attachments,
		Comments:       doc.Comments,
	}
}
