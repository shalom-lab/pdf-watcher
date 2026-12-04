package meta

import "path/filepath"

type Creator struct {
	CreatorType string `json:"creatorType"`
	FirstName   string `json:"firstName"`
	LastName    string `json:"lastName"`
}

type Record struct {
	Title            string    `json:"title"`
	Creators         []Creator `json:"creators"`
	Date             string    `json:"date"`
	AbstractNote     string    `json:"abstractNote"`
	DOI              string    `json:"DOI"`
	PublicationTitle string    `json:"publicationTitle"`
	PMID             string    `json:"pmid,omitempty"`
	PMCID            string    `json:"pmcid,omitempty"`
	Source           string    `json:"source,omitempty"` // crossref, pubmed, crossref+pubmed (optionally +ai-id), or unverified
	Warn             string    `json:"warn,omitempty"`   // e.g. dual-source mismatch
}

// A review placeholder preserves the attachment when no catalogue record is verified.
func reviewRecord(path, reason string) Record {
	return ReviewPlaceholder(path, reason)
}

// ReviewPlaceholder is the unverified attachment/paper shell shown in the review queue.
func ReviewPlaceholder(path, reason string) Record {
	return Record{Title: "[待核验] " + filepath.Base(path), Source: "unverified", Warn: reason}
}
