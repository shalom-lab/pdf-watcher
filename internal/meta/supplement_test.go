package meta

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestIsSupplementPatterns(t *testing.T) {
	yes := []string{
		`C:\x\paper 附件.pdf`,
		`C:\x\paper-mmc1.pdf`,
		`C:\x\study_SI.pdf`,
		`C:\x\Supporting_Information.pdf`,
		`C:\x\Supplementary Materials.pdf`,
		`C:\x\41586_2024_78123_MOESM1_ESM.pdf`,
		`C:\x\Data_Sheet_1.pdf`,
		`C:\x\online-resource.pdf`,
	}
	no := []string{
		`C:\x\paper.pdf`,
		`C:\x\The roles of immunity.pdf`,
		`C:\x\1-s2.0-S2542519626000616-main.pdf`,
		`C:\x\s43856-026-01611-9.pdf`,
	}
	for _, path := range yes {
		if !IsSupplement(path) {
			t.Fatalf("expected supplement: %s", path)
		}
	}
	for _, path := range no {
		if IsSupplement(path) {
			t.Fatalf("expected main article: %s", path)
		}
	}
}

func TestFileFamilyKeyMOESM(t *testing.T) {
	main := FileFamilyKey(`C:\x\The roles of pre-season immunity.pdf`)
	si := FileFamilyKey(`C:\x\The roles of pre-season immunity Supporting_Information.pdf`)
	if main == "" || main != si {
		t.Fatalf("family main=%q si=%q", main, si)
	}
	a := FileFamilyKey(`C:\x\Networked SIRS model MOESM1_ESM.pdf`)
	b := FileFamilyKey(`C:\x\Networked SIRS model.pdf`)
	if a == "" || a != b {
		t.Fatalf("moesm family %q vs %q", a, b)
	}
}

func TestResolveSoloSupplementUsesIdentifyCatalog(t *testing.T) {
	ai := NewOpenAI("https://model.invalid", "test", "test", 1)
	calls := 0
	ai.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		var body struct{ Instructions string }
		_ = json.NewDecoder(req.Body).Decode(&body)
		if body.Instructions != batchCatalogPrompt {
			t.Fatalf("solo supplement should use catalog prompt, got %q", body.Instructions)
		}
		return modelResponse(`{}`), nil
	})}
	r := Resolver{Models: []*OpenAIClient{ai}}
	rec := r.Resolve(ResolveInput{Path: `paper-mmc1.pdf`, Text: "Figure S1. Extra plot\nReferences\n10.9999/other"})
	if calls != 1 {
		t.Fatalf("expected one catalog round, got %d", calls)
	}
	if IsAIFailure(rec) {
		t.Fatalf("empty catalog hints should not be AI failure: %+v", rec)
	}
	if rec.Source != "unverified" || rec.Warn != NoMatch {
		t.Fatalf("%+v", rec)
	}
}

func TestResolveSoloSupplementFindsParentByModelDOIAndTitle(t *testing.T) {
	const title = "A precise title about a collection of observations"
	const doi = "10.1234/verified"
	ai := NewOpenAI("https://model.invalid", "test", "test", 1)
	ai.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		hints, _ := json.Marshal(map[string]any{"files": []map[string]string{
			{"id": "f1", "title": title, "DOI": doi, "firstAuthorLastName": "Winter"},
		}})
		return modelResponse(string(hints)), nil
	})}
	cr := NewCrossref()
	cr.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		work := `{"title":["` + title + `"],"DOI":"` + doi + `","author":[{"family":"Winter"}],"issued":{"date-parts":[[2016]]}}`
		if req.URL.Path == "/works" {
			return reply(`{"message":{"items":[` + work + `]}}`), nil
		}
		return reply(`{"message":` + work + `}`), nil
	})}
	r := Resolver{Models: []*OpenAIClient{ai}, Crossref: cr}
	rec := r.Resolve(ResolveInput{
		Path: `C:\x\` + title + ` 附件.pdf`,
		Text: "Supplementary Figure 1\nReferences\n10.9999/unrelated cited work",
	})
	if rec.DOI != doi || rec.Title != title || !strings.HasPrefix(rec.Source, "crossref") {
		t.Fatalf("expected verified parent, got %+v", rec)
	}
}

func TestResolveSoloSupplementIgnoresReferenceDOIInBody(t *testing.T) {
	ai := NewOpenAI("https://model.invalid", "test", "test", 1)
	ai.HTTP = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		return modelResponse(`{"files":[{"id":"f1","title":"","DOI":"","firstAuthorLastName":""}]}`), nil
	})}
	cr := NewCrossref()
	cr.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("should not look up reference DOI from SI body: %s", req.URL)
		return nil, nil
	})}
	r := Resolver{Models: []*OpenAIClient{ai}, Crossref: cr}
	rec := r.Resolve(ResolveInput{
		Path: `C:\x\study_SI.pdf`,
		Text: "Supplementary methods\nReferences\n1. Other. DOI 10.1234/other",
	})
	if rec.DOI != "" || rec.Source != "unverified" {
		t.Fatalf("reference DOI leaked into supplement record: %+v", rec)
	}
}

func TestNormalizeForcesFilenameSupplement(t *testing.T) {
	files := []BatchFile{{ID: "f1", Path: "paper-mmc1.pdf"}, {ID: "f2", Path: "paper.pdf"}}
	got := normalizeAttributions(files, []FileAttribution{
		{ID: "f1", Role: "main", Group: "g1"},
		{ID: "f2", Role: "main", Group: "g1"},
	})
	if got[0].Role != "supplement" {
		t.Fatalf("filename mmc must force supplement, got %+v", got[0])
	}
	if got[1].Role != "main" {
		t.Fatalf("main article role=%q", got[1].Role)
	}
}
