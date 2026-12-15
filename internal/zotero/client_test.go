package zotero

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestProbeAndAuthorizationIgnoreOldEndpoint(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.Header().Set("Zotero-Server-ID", "old")
	}))
	defer server.Close()
	c := New(server.URL)
	c.ApplyEndpoint(server.URL, "same", "before")
	old, err := c.ForServer("same")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Probe()
		done <- err
	}()
	<-started
	c.ApplyEndpoint("http://localhost:32123/api", "same", "new")
	old.OnPersistAuth(server.URL, "same", "stale")
	close(release)
	if err := <-done; err == nil || c.APIKey != "new" || c.ServerID != "same" {
		t.Fatalf("stale response changed active library: %v, %q, %q", err, c.APIKey, c.ServerID)
	}
}

func TestExistingCollectionOnSecondPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Total-Results", "2")
		switch r.URL.Query().Get("start") {
		case "0":
			io.WriteString(w, `[{"key":"ROOT","data":{"name":"pdf-watcher","parentCollection":false}}]`)
		case "1":
			io.WriteString(w, `[{"key":"CHILD","data":{"name":"inbox","parentCollection":"ROOT"}}]`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	if key, err := New(server.URL).EnsureChildCollection("inbox"); err != nil || key != "CHILD" {
		t.Fatalf("key=%s err=%v", key, err)
	}
}

func TestLocalUploadDestinationAndBody(t *testing.T) {
	path := filepath.Join(t.TempDir(), "paper.pdf")
	if err := os.WriteFile(path, []byte("document"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := FileMD5(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/upload", "https://other.invalid/upload", "//other.invalid/upload", "/redirect"} {
		t.Run(target, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/users/0/items/A/file":
					if r.FormValue("upload") == "ok" {
						w.WriteHeader(204)
						return
					}
					fmt.Fprintf(w, `{"url":%q,"prefix":"pre","suffix":"post","uploadKey":"ok"}`, target)
				case "/redirect":
					http.Redirect(w, r, "/upload", http.StatusFound)
				case "/upload":
					body, err := io.ReadAll(r.Body)
					if target != "/upload" || err != nil || string(body) != "predocumentpost" {
						t.Errorf("unexpected upload %q, %v", body, err)
					}
					w.WriteHeader(201)
				default:
					t.Errorf("unexpected request %s", r.URL)
				}
			}))
			defer server.Close()
			c := New(server.URL)
			c.ApplyEndpoint(server.URL, "lib", "key")
			if err := c.UploadFile("A", path, hash); (err == nil) != (target == "/upload") {
				t.Fatalf("upload to %s: %v", target, err)
			}
		})
	}
}
