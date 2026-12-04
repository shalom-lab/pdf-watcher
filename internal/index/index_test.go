package index

import (
	"path/filepath"
	"testing"
)

func TestInsertAndFind(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := Record{
		ServerID: "s1", FileHash: "abc", Path: "a.pdf",
		DOI: "10.1/x", TitleNorm: "hello world title long enough",
		FamilyKey: "pii:S2542519626000616",
		ItemKey:   "ITEM1", AttachmentKey: "ATT1", Source: "crossref",
	}
	if err := s.Insert(r); err != nil {
		t.Fatal(err)
	}
	got, err := s.FindByDOI("s1", "10.1/x")
	if err != nil || got == nil || got.ItemKey != "ITEM1" {
		t.Fatalf("%v %#v", err, got)
	}
	got, _ = s.FindByHash("s1", "abc")
	if got == nil {
		t.Fatal("hash miss")
	}
	got, _ = s.FindByFamilyKey("s1", "pii:S2542519626000616")
	if got == nil || got.ItemKey != "ITEM1" {
		t.Fatal("family miss")
	}
	for _, tc := range []struct {
		hint Record
		want bool
	}{
		{Record{DOI: "10.1/X"}, true},
		{Record{FamilyKey: r.FamilyKey}, true},
		{Record{DOI: "10.1/other", TitleNorm: r.TitleNorm}, false},
	} {
		got, err := s.FindVerifiedParent(r.ServerID, tc.hint)
		if err != nil || (got != nil) != tc.want {
			t.Fatalf("lookup %+v: %+v %v", tc.hint, got, err)
		}
	}
	r.ItemKey, r.FileHash, r.Source = "PLACEHOLDER", "def", "filename"
	if err := s.Insert(r); err != nil {
		t.Fatal(err)
	}
	got, err = s.FindVerifiedParent(r.ServerID, Record{TitleNorm: r.TitleNorm})
	if err != nil || got == nil || got.ItemKey != "ITEM1" {
		t.Fatalf("legacy placeholder affected lookup: %+v %v", got, err)
	}
	r.ItemKey, r.FileHash, r.Source = "ITEM2", "ghi", "pubmed"
	if err := s.Insert(r); err != nil {
		t.Fatal(err)
	}
	got, err = s.FindVerifiedParent(r.ServerID, Record{TitleNorm: r.TitleNorm})
	if err != nil || got != nil {
		t.Fatalf("accepted ambiguous parent: %+v %v", got, err)
	}
}

func TestFindVerifiedParentStemFamily(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "stem.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	title := "the roles of pre-season immunity, age, viral shedding, and community exposures"
	stem := "stem:the roles of pre-season immunity"
	r := Record{
		ServerID: "s1", FileHash: "main", Path: `C:\x\The roles of pre-season immunity.pdf`,
		DOI: "10.1/x", TitleNorm: title, FamilyKey: stem,
		ItemKey: "ITEM1", AttachmentKey: "ATT1", Source: "crossref",
	}
	if err := s.Insert(r); err != nil {
		t.Fatal(err)
	}
	got, err := s.FindVerifiedParent("s1", Record{FamilyKey: stem})
	if err != nil || got == nil || got.ItemKey != "ITEM1" {
		t.Fatalf("stem family should match ingested parent: %+v %v", got, err)
	}
	got, err = s.FindVerifiedParent("s1", Record{FamilyKey: "stem:unrelated short name here"})
	if err != nil || got != nil {
		t.Fatalf("unrelated stem should not match: %+v %v", got, err)
	}
}
