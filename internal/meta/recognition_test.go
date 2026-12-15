package meta

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"pdf-watcher/internal/responses"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func reply(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func modelResponse(text string) *http.Response {
	part, _ := json.Marshal(map[string]string{"type": "output_text", "text": text})
	return reply(`{"status":"completed","output":[{"type":"reasoning"},{"type":"message","role":"assistant","content":[` + string(part) + `] }]}`)
}

func TestHintsRetrieveCatalogueTitle(t *testing.T) {
	const title = "A precise title about a collection of observations"
	front := "A precise title about a\ncollection of observations\nA. Winter"
	aiCalls := 0
	ai := NewOpenAI("https://model.invalid", "test", "test", 1)
	ai.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		aiCalls++
		b, _ := io.ReadAll(req.Body)
		if strings.Contains(string(b), "TailMarker") {
			t.Fatal("sent references to AI")
		}
		hints := `{"files":[{"id":"f1","title":"a precise title about a collection of observations","DOI":"10.9999/invented","date":"2099"}]}`
		return modelResponse(hints), nil
	})}
	cr := NewCrossref()
	cr.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/works" || !strings.EqualFold(req.URL.Query().Get("query.bibliographic"), title) {
			t.Fatalf("unexpected lookup %s", req.URL)
		}
		return reply(`{"message":{"items":[{"title":["Unrelated search result"]},{"title":["` + title + `"],"DOI":"10.1234/verified","author":[{"family":"Winter"}],"issued":{"date-parts":[[2016]]}}]}}`), nil
	})}
	r := Resolver{Models: []*OpenAIClient{ai}, Crossref: cr}
	rec := r.Resolve(ResolveInput{Path: "263.pdf", Text: "", LayoutPage: func() string { return front + "\nReferences\nTailMarker 10.1234/other" }})
	if rec.Title != title || rec.DOI != "10.1234/verified" || rec.Date != "2016" || rec.Source != "crossref" || aiCalls != 1 {
		t.Fatalf("unexpected %+v, aiCalls=%d", rec, aiCalls)
	}
}

func TestModelFailoverStopsAtFirstValidHints(t *testing.T) {
	var calls []string
	const title = "A precise title about a collection of observations"
	r := Resolver{}
	for _, name := range []string{"rate-limited", "invalid-json", "no-hints", "available", "unused"} {
		client := NewOpenAI("https://example.invalid/responses", "test", name, 1)
		client.HTTP.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			calls = append(calls, name)
			switch name {
			case "rate-limited":
				resp := reply("")
				resp.StatusCode = 429
				return resp, nil
			case "invalid-json":
				return modelResponse("invalid"), nil
			case "no-hints":
				return modelResponse("{}"), nil
			case "available":
				return modelResponse(`{"files":[{"id":"f1","title":"` + title + `","date":"2099"}]}`), nil
			default:
				t.Fatal("continued after successful model")
				return nil, nil
			}
		})
		r.Models = append(r.Models, client)
	}
	r.Crossref = NewCrossref()
	r.Crossref.HTTP.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return reply(`{"message":{"items":[{"title":["` + title + `"],"DOI":"10.1234/verified","author":[{"family":"Winter"}],"issued":{"date-parts":[[2016]]}}]}}`), nil
	})
	in := ResolveInput{Path: "1.pdf", Text: title + "\nA. Winter"}
	record := r.Resolve(in)
	if strings.Join(calls, ",") != "rate-limited,invalid-json,no-hints,available" || record.Source != "crossref" || record.Date != "2016" {
		t.Fatalf("order %v, record %+v", calls, record)
	}
	r.Models, r.Crossref, calls = r.Models[:2], nil, nil
	record = r.Resolve(in)
	if len(calls) != 2 || record.Source != "unverified" || record.DOI != "" {
		t.Fatal("unexpected exhaustion result")
	}
}

func TestWrongArticleRemainsUnverified(t *testing.T) {
	cr := NewCrossref()
	cr.HTTP = &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/works" {
			return reply(`{"message":{"items":[]}}`), nil
		}
		return reply(`{"message":{"title":["The referenced study in another field"],"DOI":"10.1234/other"}}`), nil
	})}
	ai := NewOpenAI("https://model.invalid", "test", "test", 1)
	ai.HTTP.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return modelResponse(`{"files":[{"id":"f1","DOI":"10.1234/other","title":"Current investigation in a different topic"}]}`), nil
	})
	r := Resolver{Crossref: cr, Models: []*OpenAIClient{ai}}
	rec := r.Resolve(ResolveInput{Path: "263.pdf", Text: "Current investigation in a different topic\nPrior study DOI 10.1234/other"})
	if rec.Source != "unverified" || rec.DOI != "" || rec.PMID != "" || !strings.Contains(rec.Title, "待核验") {
		t.Fatalf("%+v", rec)
	}
}

func TestPubMedUsesReturnedIdentifiersAndInlineTitle(t *testing.T) {
	xml := `<PubmedArticleSet><PubmedArticle><MedlineCitation><PMID>123456</PMID><Article><ArticleTitle>History of <i>Roman</i> law</ArticleTitle><Journal><JournalIssue><PubDate><Year>2008</Year></PubDate></JournalIssue></Journal></Article></MedlineCitation><PubmedData><ArticleIdList><ArticleId IdType="doi">10.1234/real</ArticleId><ArticleId IdType="pmc">PMC55555</ArticleId></ArticleIdList></PubmedData></PubmedArticle></PubmedArticleSet>`
	rec, err := parsePubmedXML([]byte(xml), "123456")
	if err != nil || rec.Title != "History of Roman law" || rec.Date != "2008" || rec.DOI != "10.1234/real" || rec.PMCID != "PMC55555" {
		t.Fatalf("%+v %v", rec, err)
	}
	if _, err := parsePubmedXML([]byte(xml), "55555"); err == nil {
		t.Fatal("accepted a different PMID")
	}
}

func TestOriginalPDFUploadAndVerifiedCatalogue(t *testing.T) {
	const title = "A catalogue title confirmed on the scanned cover"
	const doi = "10.1234/sample"
	const pdf = "%PDF-1.7\nfirst page\nsecond page\nlast page\n%%EOF"
	path := filepath.Join(t.TempDir(), "263.pdf")
	if err := os.WriteFile(path, []byte(pdf), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, endpoint, purpose, family string
		verified                        bool
	}{
		{"OpenAI", responses.OpenAI, "user_data", "Lee", true},
		{"DeepSeek", responses.DeepSeek, "text_recognition", "Lee", true},
		{"conflicting author", responses.OpenAI, "user_data", "Brown", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ai := NewOpenAI(tc.endpoint, "test", "deepseek-flash", 1)
			var actions []string
			ai.HTTP.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				actions = append(actions, req.Method+" "+req.URL.Path)
				if req.Header.Get("Authorization") != "Bearer test" {
					t.Fatal("credentials")
				}
				if req.Method == "DELETE" {
					return reply("{}"), nil
				}
				if strings.HasSuffix(req.URL.Path, "/files") {
					m, err := req.MultipartReader()
					if err != nil {
						t.Fatal(err)
					}
					order := []string{"purpose", "expires_after[anchor]", "expires_after[seconds]", "file"}
					values := []string{tc.purpose, "created_at", "3600", pdf}
					for i, name := range order {
						part, err := m.NextPart()
						if err != nil {
							t.Fatal(err)
						}
						data, err := io.ReadAll(part)
						if err != nil || part.FormName() != name || string(data) != values[i] {
							t.Fatal("wrong file or fields")
						}
						if name == "file" && part.FileName() != "263.pdf" {
							t.Fatal("wrong filename")
						}
					}
					return reply(`{"id":"file-example"}`), nil
				}
				var body struct {
					Input []struct {
						Role    string
						Content []map[string]string
					}
					Instructions string
				}
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body.Input) != 1 || body.Input[0].Role != "user" || body.Instructions != batchCatalogPrompt || req.URL.String() != tc.endpoint {
					t.Fatalf("unexpected model request: %v", err)
				}
				parts := body.Input[0].Content
				if len(parts) != 3 || parts[0]["file_id"] != "file-example" || parts[0]["type"] != "input_file" {
					t.Fatal("expected uploaded PDF")
				}

				hints, _ := json.Marshal(map[string]string{"id": "f1", "title": title, "DOI": doi, "firstAuthorLastName": tc.family, "date": "2099"})
				return modelResponse(`{"files":[` + string(hints) + `]}`), nil
			})
			cr := NewCrossref()
			cr.HTTP.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
				work := `{"title":["` + title + `"],"DOI":"` + doi + `","author":[{"family":"Lee"}],"issued":{"date-parts":[[2014]]}}`
				if req.URL.Path == "/works" {
					return reply(`{"message":{"items":[` + work + `]}}`), nil
				}
				return reply(`{"message":` + work + `}`), nil
			})
			r := Resolver{Models: []*OpenAIClient{ai}, Crossref: cr}
			rec := r.Resolve(ResolveInput{Path: path, PDFPath: path})
			if len(actions) != 3 || !strings.HasSuffix(actions[2], "/files/file-example") {
				t.Fatalf("unexpected calls %v", actions)
			}
			if tc.verified {
				if rec.Title != title || rec.DOI != doi || rec.Date != "2014" {
					t.Fatalf("wrong catalogue fields: %+v", rec)
				}
			} else if rec.Source != "unverified" || rec.DOI != "" || len(rec.Creators) != 0 {
				t.Fatalf("unverified fields accepted: %+v", rec)
			}
		})
	}
}

func TestTitleSearchCannotOverrideDocumentDOI(t *testing.T) {
	const title = "Research with a near-identical published version"
	cr := NewCrossref()
	cr.HTTP.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/works" {
			return reply(`{"message":{"items":[{"title":["` + title + `"],"DOI":"10.1234/other","author":[{"family":"Smith"}]}]}}`), nil
		}
		return reply(`{"message":{}}`), nil
	})
	ai := NewOpenAI("https://model.invalid", "test", "test", 1)
	ai.HTTP.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return modelResponse(`{"files":[{"id":"f1","title":"` + title + `","firstAuthorLastName":"Smith"}]}`), nil
	})
	r := Resolver{Crossref: cr, Models: []*OpenAIClient{ai}}
	rec := r.Resolve(ResolveInput{Path: "01.pdf", Title: title, Text: title + "\nA. Smith\nDOI 10.1234/version"})
	if rec.Source != "unverified" || rec.DOI != "" {
		t.Fatalf("accepted conflicting DOI: %+v", rec)
	}
}

func TestSurnameInTitleDoesNotConfirmAuthorship(t *testing.T) {
	rec := Record{Title: "A new history of Smith and Jones", Creators: []Creator{{LastName: "Smith"}}}
	if authorInHeader(rec, rec.Title+"\nEdited by A. West") {
		t.Fatal("title counted as an author match")
	}
	if !authorInHeader(rec, rec.Title+"\nA. Smith, B. West") {
		t.Fatal("missed the credited author")
	}
}
