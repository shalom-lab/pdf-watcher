package pipeline

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/logx"
	"pdf-watcher/internal/meta"
	"pdf-watcher/internal/zotero"
)

// Exercise the normal Zotero request/response format without touching a personal library.
type localLibrary struct {
	items       map[string]map[string]any
	writes      int
	failUpload  bool
	server      string
	collections map[string]zotero.Collection
}

func (l *localLibrary) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	path := strings.TrimPrefix(r.URL.Path, "/api/users/0/items")
	if r.Method != http.MethodGet {
		l.writes++
		if r.Header.Get("Zotero-Server-ID") != l.server || r.Header.Get("Zotero-API-Key") != "test-key" {
			return nil, errors.New("incorrect library or API key")
		}
	}
	switch {
	case r.URL.Path == "/api/":
		w.Header().Set("Zotero-Server-ID", l.server)
	case strings.HasPrefix(r.URL.Path, "/api/users/0/collections/") && r.Method == http.MethodGet:
		coll, ok := l.collections[strings.TrimPrefix(r.URL.Path, "/api/users/0/collections/")]
		if !ok {
			w.WriteHeader(404)
			break
		}
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"name": coll.Name, "parentCollection": coll.Parent}})
	case path == "" && r.Method == http.MethodPost:
		var batch []map[string]any
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			return nil, err
		}
		item := batch[0]
		key := item["key"].(string)
		if l.items[key] != nil || len(key) != 8 || item["version"] != float64(0) {
			return nil, errors.New("unexpected item creation")
		}
		l.items[key] = item
		json.NewEncoder(w).Encode(map[string]any{"successful": map[string]any{"0": map[string]string{"key": key}}})
	case strings.HasSuffix(path, "/file") && r.Method == http.MethodPost:
		key := strings.TrimSuffix(strings.TrimPrefix(path, "/"), "/file")
		if l.items[key] == nil || r.FormValue("md5") == "" {
			return nil, errors.New("missing attachment or file hash")
		}
		if l.failUpload {
			l.failUpload = false
			w.WriteHeader(503)
			break
		}
		l.items[key]["md5"] = r.FormValue("md5")
		io.WriteString(w, `{"exists":1}`)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/"):
		item := l.items[strings.TrimPrefix(path, "/")]
		if item == nil {
			w.WriteHeader(404)
		} else {
			json.NewEncoder(w).Encode(map[string]any{"data": item})
		}
	default:
		return nil, errors.New("unexpected request " + r.Method + " " + r.URL.Path)
	}
	return w.Result(), nil
}

func TestReviewPersistsAndResumesWithConfirmedTarget(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "index.db")
	openStore := func() *index.Store {
		store, err := index.Open(db)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	logger, err := logx.New(dir, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	server := &localLibrary{items: map[string]map[string]any{}, server: "library"}
	client := zotero.New("http://127.0.0.1/api")
	client.HTTP.Transport = server
	client.ServerID, client.APIKey = server.server, "test-key"
	p := &Pipeline{Index: openStore(), Log: logger, Zotero: client, getCfg: config.Default}
	defer func() { p.Index.Close() }()
	rec := meta.Record{Title: "A catalogue-verified paper", Creators: []meta.Creator{{LastName: "李", CreatorType: "author"}}, Date: "2024", PMID: "123456", DOI: "10.1234/paper", Source: "crossref+pubmed"}
	notifications := map[string]index.Review{}
	p.OnReview = func(r index.Review) { notifications[filepath.Base(r.Path)] = r }
	stage := func(name string, record meta.Record, auto bool) index.Review {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		hash, err := zotero.FileMD5(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = p.stageReview(index.Review{Path: path, FileHash: hash, ServerID: "library", Record: record}, auto); err != nil {
			t.Fatal(err)
		}
		return notifications[name]
	}
	si := stage("paper-supplement.pdf", rec, true)
	paper := stage("paper.pdf", rec, false)
	if len(notifications) != 2 || server.writes != 0 || !si.Supplement {
		t.Fatal("staging or auto mode wrote an unmatched supplement")
	}
	if err = p.ReviewAction(si.ID, si.Revision, "approve"); err == nil || server.writes != 0 {
		t.Fatal("supplement became a new paper")
	}
	p.Index.Close()
	p.Index = openStore()
	back, err := p.Index.Review(paper.ID)
	if err != nil || back.Record.PMID != rec.PMID || back.Record.Source != rec.Source || back.Record.Creators[0].LastName != "李" {
		t.Fatalf("review after restart: %+v %v", back, err)
	}

	server.server = "other"
	if err = p.ReviewAction(paper.ID, paper.Revision, "approve"); err == nil || server.writes != 0 {
		t.Fatal("approved in the wrong library")
	}
	server.server = "library"
	if _, err = client.Probe(); err != nil {
		t.Fatal(err)
	}
	client.APIKey = "test-key"
	server.failUpload = true
	if err = p.ReviewAction(paper.ID, paper.Revision, "approve"); err == nil {
		t.Fatal("expected interrupted upload")
	}
	back, err = p.Index.Review(paper.ID)
	if err != nil || !back.Started || back.ParentKey == "" || back.AttachmentKey == "" || len(server.items) != 2 {
		t.Fatalf("missing checkpoint: %+v %v", back, err)
	}
	copy := stage("another-copy.pdf", rec, false)
	writesBefore := server.writes
	if err = p.ReviewAction(copy.ID, copy.Revision, "approve"); err == nil || server.writes != writesBefore {
		t.Fatal("duplicate paper created during an interrupted import")
	}
	if err = p.ReviewAction(copy.ID, copy.Revision, "discard"); err != nil {
		t.Fatal(err)
	}
	p.Index.Close()
	p.Index = openStore()
	if err = p.ReviewAction(paper.ID, paper.Revision, "approve"); err != nil {
		t.Fatal(err)
	}
	done, err := p.Index.FindByHash(paper.ServerID, paper.FileHash)
	if err != nil || done == nil || done.ItemKey != back.ParentKey || done.AttachmentKey != back.AttachmentKey || len(server.items) != 2 {
		t.Fatalf("incorrect resume: %+v %v", done, err)
	}

	writes := server.writes
	if err = p.ReviewAction(si.ID, si.Revision, "approve"); err == nil || server.writes != writes {
		t.Fatal("outdated toast approved a new target")
	}
	target := notifications["paper-supplement.pdf"]
	if target.Target.Title != rec.Title || target.TargetKey != done.ItemKey || target.Revision == si.Revision {
		t.Fatalf("missing target preview: %+v", target)
	}
	if err = p.ReviewAction(si.ID, target.Revision, "approve"); err != nil {
		t.Fatal(err)
	}
	child, err := p.Index.FindByHash(si.ServerID, si.FileHash)
	if err != nil || child == nil || child.ItemKey != done.ItemKey || len(server.items) != 3 || server.items[child.AttachmentKey]["parentItem"] != done.ItemKey {
		t.Fatalf("wrong supplement parent: %+v %v", child, err)
	}
	if err = p.ReviewAction(si.ID, target.Revision, "approve"); err == nil {
		t.Fatal("double approval accepted")
	}
	rows, err := p.Index.Reviews()
	if err != nil || len(rows) != 0 {
		t.Fatalf("reviews left: %+v %v", rows, err)
	}
	writes = server.writes
	unknown := stage("unknown.pdf", meta.Record{Title: "[待核验] unknown.pdf", Source: "unverified"}, true)
	if unknown.ID == "" || server.writes != writes {
		t.Fatal("unverified file automatically imported")
	}
	if err = os.WriteFile(unknown.Path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = p.ReviewAction(unknown.ID, unknown.Revision, "approve"); err == nil || server.writes != writes {
		t.Fatal("imported changed bytes")
	}
	stage("verified.pdf", meta.Record{Title: "Another verified paper", Source: "pubmed", PMID: "654321"}, true)
	if server.writes == writes || len(server.items) != 5 {
		t.Fatal("verified auto-import failed")
	}
}

func TestCollectionPreviewAndApproval(t *testing.T) {
	dir := t.TempDir()
	store, err := index.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	logger, err := logx.New(dir, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	server := &localLibrary{server: "library", items: map[string]map[string]any{}, collections: map[string]zotero.Collection{
		"DESK":  {Name: "研究"},
		"TOPIC": {Name: "呼吸疾病", Parent: "DESK"},
		"GROUP": {Name: "JW1", Parent: "TOPIC"},
	}}
	client := zotero.New("http://127.0.0.1/api")
	client.ServerID, client.APIKey = server.server, "test-key"
	client.HTTP.Transport = server
	cfg := config.Default()
	p := &Pipeline{Index: store, Log: logger, Zotero: client, getCfg: func() config.Config { return cfg }}
	folder := filepath.Join(dir, "JW1")
	cfg.WatchDirs = []config.WatchDir{{Path: folder, CollectionName: "JW1", Enable: true}}
	path := filepath.Join(dir, "paper.pdf")
	if err = os.WriteFile(path, []byte("paper"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := zotero.FileMD5(path)
	if err != nil {
		t.Fatal(err)
	}
	// Pre-upgrade pending row without a saved destination.
	r := index.Review{ServerID: "library", WatchDir: folder, FileHash: hash, Path: path, Record: meta.Record{Title: "A sample paper", Source: "pubmed"}}
	if _, err = store.AddReview(&r); err != nil {
		t.Fatal(err)
	}
	list, err := p.PendingReviews()
	if err != nil || len(list) != 1 || list[0].Destination.Path != "pdf-watcher / JW1" || server.writes != 0 {
		t.Fatalf("legacy preview: %+v %v", list, err)
	}
	cfg.WatchDirs[0].CollectionName = "A/JW1"
	list, err = p.PendingReviews()
	if err != nil || list[0].Destination.Path != "pdf-watcher / A/JW1" {
		t.Fatalf("disambiguated path: %+v %v", list, err)
	}
	cfg.WatchDirs[0].CollectionID = "GROUP"
	if err = p.ReviewAction(r.ID, list[0].Revision, "approve"); err == nil || server.writes != 0 {
		t.Fatal("stale approval wrote to different collection")
	}
	list, err = p.PendingReviews()
	if err != nil || list[0].Destination.Path != "研究 / 呼吸疾病 / JW1" || list[0].Destination.Key != "GROUP" {
		t.Fatalf("keyed path: %+v %v", list, err)
	}
	server.failUpload = true
	if err = p.ReviewAction(r.ID, list[0].Revision, "approve"); err == nil {
		t.Fatal("expected interrupted upload")
	}
	cfg.WatchDirs[0].CollectionID = "DESK"
	list, err = p.PendingReviews()
	if err != nil || !list[0].Started || list[0].Destination.Key != "GROUP" {
		t.Fatalf("retry changed its destination: %+v %v", list, err)
	}
	if err = p.ReviewAction(r.ID, list[0].Revision, "approve"); err != nil {
		t.Fatal(err)
	}
	collections := server.items[list[0].ParentKey]["collections"].([]any)
	if len(collections) != 1 || collections[0] != "GROUP" {
		t.Fatalf("actual collections: %v", collections)
	}

	cfg.Zotero.DefaultCollectionID = "GROUP"
	r = index.Review{ServerID: "library"}
	p.previewCollection(&r)
	if r.Destination.Path != "研究 / 呼吸疾病 / JW1" {
		t.Fatalf("default: %+v", r.Destination)
	}
	r.CollectionID = "UNKNOWN"
	p.previewCollection(&r)
	if r.Destination.Key != "UNKNOWN" || r.Destination.Path != "" {
		t.Fatalf("unresolvable key: %+v", r.Destination)
	}
	r.CollectionID, cfg.Zotero.DefaultCollectionID = "", ""
	p.previewCollection(&r)
	if *r.Destination != (index.CollectionDestination{}) {
		t.Fatalf("unfiled: %+v", r.Destination)
	}
}
