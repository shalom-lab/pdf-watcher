package settings

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"pdf-watcher/internal/index"
	"pdf-watcher/internal/meta"
)

func TestReviewPageRequiresExplicitScopedApproval(t *testing.T) {
	store, err := index.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := index.Review{ServerID: "library", FileHash: "fixture", Record: meta.Record{Title: "Paper title", Source: "pubmed"}}
	if _, err := store.AddReview(&r); err != nil {
		t.Fatal(err)
	}
	calls := 0
	p := Page{ListReviews: store.Reviews, GetReview: store.Review, ReviewAction: func(id, rev, action string) error {
		if id != r.ID || rev != r.Revision || action != "approve" {
			t.Fatalf("incorrect action %s", action)
		}
		calls++
		return nil
	}}
	const host = "127.0.0.1:12345"
	const settingsKey = "settings-secret"
	const origin = "http://" + host
	token := reviewToken(settingsKey)
	handler := p.handler(host, settingsKey, nil)
	req := func(method, path, key, from string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, origin+path, strings.NewReader(`{"ID":"`+r.ID+`","Revision":"`+r.Revision+`"}`))
		request.Header.Set("Authorization", "Bearer "+key)
		request.Header.Set("Origin", from)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request)
		return w
	}
	if w := req("GET", "/review.html", "", ""); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := req("GET", "/review-api/list", token, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Paper title") {
		t.Fatal("missing detail")
	}
	if req("GET", "/review-api/approve", token, "").Code != 405 || req("POST", "/review-api/approve", settingsKey, origin).Code != 403 || req("POST", "/review-api/approve", token, "https://example.invalid").Code != 403 || req("GET", "/config", token, "").Code != 403 || calls != 0 {
		t.Fatal("unsafe review or settings access")
	}
	if w := req("POST", "/review-api/approve", token, origin); w.Code != 204 || calls != 1 {
		t.Fatal("approval failed")
	}
}
