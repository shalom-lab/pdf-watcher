package meta

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestResolveBatchAttributionThenCatalog(t *testing.T) {
	const title = "A precise title about a collection of observations"
	const doi = "10.1234/verified"
	ai := NewOpenAI("https://example.invalid/responses", "test", "test", 1)
	round := 0
	ai.HTTP.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method == "DELETE" {
			return reply("{}"), nil
		}
		if strings.HasSuffix(req.URL.Path, "/files") {
			return reply(`{"id":"file-batch"}`), nil
		}
		var body struct {
			Instructions string
			Input        []struct {
				Content []map[string]string
			}
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		round++
		switch round {
		case 1:
			if body.Instructions != batchAttrPrompt {
				t.Fatalf("round1 prompt")
			}
			if len(body.Input) != 1 || len(body.Input[0].Content) < 3 {
				t.Fatalf("expected multi-file content: %+v", body.Input)
			}
			return modelResponse(`{"files":[{"id":"f1","role":"main","group":"g1","confidence":"high"},{"id":"f2","role":"supplement","group":"g1","confidence":"high","parentId":"f1"}]}`), nil
		case 2:
			if body.Instructions != batchCatalogPrompt {
				t.Fatalf("round2 prompt")
			}
			hints, _ := json.Marshal(map[string]any{"files": []map[string]string{
				{"id": "f1", "title": title, "DOI": doi, "firstAuthorLastName": "Winter"},
				{"id": "f2", "title": title, "DOI": doi, "firstAuthorLastName": "Winter"},
			}})
			return modelResponse(string(hints)), nil
		default:
			t.Fatalf("extra model call %d", round)
			return nil, nil
		}
	})
	cr := NewCrossref()
	cr.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		work := `{"title":["` + title + `"],"DOI":"` + doi + `","author":[{"family":"Winter"}],"issued":{"date-parts":[[2016]]}}`
		if req.URL.Path == "/works" {
			return reply(`{"message":{"items":[` + work + `]}}`), nil
		}
		return reply(`{"message":` + work + `}`), nil
	})}
	r := Resolver{Models: []*OpenAIClient{ai}, Crossref: cr}
	results, err := r.Identify([]BatchFile{
		{ID: "f1", Path: `C:\x\paper.pdf`, Name: "paper.pdf", Text: title + "\nA. Winter"},
		{ID: "f2", Path: `C:\x\paper-mmc1.pdf`, Name: "paper-mmc1.pdf", Text: "Supplementary Figure 1"},
	}, []KnownEntry{{Title: title, DOI: doi, FileName: "old.pdf"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || round != 2 {
		t.Fatalf("results=%d round=%d", len(results), round)
	}
	if results[0].Role != "main" || results[0].Record.DOI != doi {
		t.Fatalf("main %+v", results[0])
	}
	if !results[1].Supplement || results[1].Record.DOI != doi {
		t.Fatalf("supplement %+v", results[1])
	}
}

func TestDocumentUploadBoundaries(t *testing.T) {
	ai := NewOpenAI("https://model.invalid/responses", "test", "test", 1)
	ai.PDFPages = 1
	calls := 0
	ai.HTTP.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		b, err := io.ReadAll(req.Body)
		if err != nil || strings.Count(string(b), "文") != 3000 || strings.Contains(string(b), "private") {
			t.Errorf("unexpected document upload: bytes=%d err=%v", len(b), err)
		}
		return modelResponse("{}"), nil
	})
	if _, err := ai.completeFiles("test", "test", []BatchFile{{Name: "a.docx", Text: strings.Repeat("文", 3000) + "private"}}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := ai.completeFiles("test", "test", []BatchFile{{PDFPath: "missing.pdf"}}, 0); err == nil || calls != 1 {
		t.Fatalf("expected no request after failed trim, calls=%d err=%v", calls, err)
	}
}

func TestNormalizeAttributionsFillsGaps(t *testing.T) {
	files := []BatchFile{{ID: "f1", Path: "a.pdf"}, {ID: "f2", Path: "a-mmc1.pdf"}}
	got := normalizeAttributions(files, nil)
	if len(got) != 2 || got[1].Role != "supplement" {
		t.Fatalf("%+v", got)
	}
}

func TestIdentifySoloSkipsAttributionRound(t *testing.T) {
	const title = "A precise title about a collection of observations"
	const doi = "10.1234/verified"
	ai := NewOpenAI("https://example.invalid/responses", "test", "test", 1)
	round := 0
	ai.HTTP.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		round++
		var body struct{ Instructions string }
		_ = json.NewDecoder(req.Body).Decode(&body)
		if body.Instructions == batchAttrPrompt {
			t.Fatal("solo Identify must not call attribution")
		}
		if body.Instructions != batchCatalogPrompt {
			t.Fatalf("unexpected prompt: %s", body.Instructions)
		}
		hints, _ := json.Marshal(map[string]any{"files": []map[string]string{
			{"id": "f1", "title": title, "DOI": doi, "firstAuthorLastName": "Winter"},
		}})
		return modelResponse(string(hints)), nil
	})
	cr := NewCrossref()
	cr.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		work := `{"title":["` + title + `"],"DOI":"` + doi + `","author":[{"family":"Winter"}],"issued":{"date-parts":[[2016]]}}`
		return reply(`{"message":` + work + `}`), nil
	})}
	r := Resolver{Models: []*OpenAIClient{ai}, Crossref: cr}
	results, err := r.Identify([]BatchFile{{
		ID: "f1", Path: `C:\x\paper.pdf`, Name: "paper.pdf", Text: title + "\nA. Winter",
	}}, nil)
	if err != nil || len(results) != 1 || round != 1 {
		t.Fatalf("results=%d round=%d err=%v", len(results), round, err)
	}
	if results[0].Role != "main" || results[0].Record.DOI != doi {
		t.Fatalf("%+v", results[0])
	}
}

func TestIdentifyCatalogFailureReturnsError(t *testing.T) {
	ai := NewOpenAI("https://example.invalid/responses", "test", "test", 1)
	ai.HTTP.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		return nil, io.ErrUnexpectedEOF
	})
	r := Resolver{Models: []*OpenAIClient{ai}}
	_, err := r.Identify([]BatchFile{{
		ID: "f1", Path: `C:\x\paper.pdf`, Name: "paper.pdf", Text: "Some paper text",
	}}, nil)
	if err == nil {
		t.Fatal("expected catalogue failure")
	}
}

func TestRecordFromHintsUsesSubjectDOI(t *testing.T) {
	const title = "A precise title about a collection of observations"
	const doi = "10.1234/subject-doi"
	ai := NewOpenAI("https://example.invalid/responses", "test", "test", 1)
	ai.HTTP.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		return modelResponse(`{"files":[{"id":"f1","title":"","DOI":"","firstAuthorLastName":""}]}`), nil
	})
	cr := NewCrossref()
	cr.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		work := `{"title":["` + title + `"],"DOI":"` + doi + `","author":[{"family":"Winter"}],"issued":{"date-parts":[[2016]]}}`
		return reply(`{"message":` + work + `}`), nil
	})}
	r := Resolver{Models: []*OpenAIClient{ai}, Crossref: cr}
	results, err := r.Identify([]BatchFile{{
		ID: "f1", Path: `C:\x\paper.pdf`, Name: "paper.pdf",
		Text: title + "\nA. Winter", Subject: "doi:" + doi, Title: title,
	}}, nil)
	if err != nil || len(results) != 1 {
		t.Fatalf("err=%v results=%d", err, len(results))
	}
	if results[0].Record.DOI != doi || !strings.HasPrefix(results[0].Record.Source, "crossref") {
		t.Fatalf("%+v", results[0].Record)
	}
}

func TestCompleteJSONStripsFence(t *testing.T) {
	ai := NewOpenAI("https://example.invalid/responses", "test", "m", 1)
	ai.HTTP.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return modelResponse("```json\n{\"title\":\"T\"}\n```"), nil
	})
	raw, err := ai.completeJSON("x", "hello")
	if err != nil || raw != `{"title":"T"}` {
		b, _ := io.ReadAll(strings.NewReader(raw))
		t.Fatalf("%q %v %s", raw, err, b)
	}
}
