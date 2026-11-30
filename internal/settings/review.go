package settings

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/i18n"
	"pdf-watcher/internal/win"
	"pdf-watcher/internal/zotero"
)

func reviewToken(token string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("review"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (p *Page) ReviewURL(cfg *config.Manager) (string, error) {
	address, err := p.URL(cfg)
	if err != nil {
		return "", err
	}
	base, token, _ := strings.Cut(address, "#")
	return base + "review.html#token=" + reviewToken(token), nil
}

func (p *Page) reviewAPI(w http.ResponseWriter, r *http.Request, host, token string) {
	if !hmac.Equal([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) || (r.Method == "POST" && r.Header.Get("Origin") != "http://"+host) {
		http.Error(w, "Forbidden", 403)
		return
	}
	if p.ListReviews == nil || p.GetReview == nil || p.ReviewAction == nil {
		http.NotFound(w, r)
		return
	}
	action := strings.TrimPrefix(r.URL.Path, "/review-api/")
	if action == "list" && r.Method == "GET" {
		list, err := p.ListReviews()
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"reviews": list, "language": i18n.Get()})
		return
	}
	if r.Method != "POST" {
		http.Error(w, "Method not allowed", 405)
		return
	}
	var draft struct{ ID, Revision string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&draft); err != nil {
		http.Error(w, "Invalid request", 400)
		return
	}
	if action == "open" {
		row, err := p.GetReview(draft.ID)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		ext := strings.ToLower(filepath.Ext(row.Path))
		if row.Revision != draft.Revision || !filepath.IsAbs(row.Path) || (ext != ".pdf" && ext != ".docx") {
			http.Error(w, "Invalid document", 400)
			return
		}
		hash, err := zotero.FileMD5(row.Path)
		if err != nil || hash != row.FileHash {
			http.Error(w, "Source file missing or changed / 原文件已移动或改变", 409)
			return
		}
		if err := win.OpenFile(row.Path); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
	} else if action == "approve" || action == "discard" {
		if err := p.ReviewAction(draft.ID, draft.Revision, action); err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
	} else {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
