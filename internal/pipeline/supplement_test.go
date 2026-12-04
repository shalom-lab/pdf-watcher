package pipeline

import (
	"path/filepath"
	"testing"

	"pdf-watcher/internal/index"
	"pdf-watcher/internal/meta"
)

func TestParentHintUsesSupplementTitleAndFamily(t *testing.T) {
	path := filepath.Join(`C:\papers`, "The roles of pre-season immunity 附件.pdf")
	r := index.Review{
		Path:       path,
		Supplement: true,
		Record: meta.Record{
			Title:  "The roles of pre-season immunity, age, viral shedding",
			Source: "unverified",
			Warn:   meta.NoMatch,
			DOI:    "10.1234/parent",
		},
	}
	hint := parentHint(r)
	if hint.DOI != "10.1234/parent" {
		t.Fatalf("doi %q", hint.DOI)
	}
	if hint.FamilyKey == "" || hint.TitleNorm == "" {
		t.Fatalf("expected family and title hints: %+v", hint)
	}
	if hint.FamilyKey != meta.FileFamilyKey(path) {
		t.Fatalf("family %q", hint.FamilyKey)
	}
}
