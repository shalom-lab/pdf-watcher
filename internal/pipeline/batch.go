package pipeline

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"pdf-watcher/internal/extract"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/meta"
	"pdf-watcher/internal/responses"
)

const (
	batchQuiet    = 45 * time.Second
	batchMaxWait  = 3 * time.Minute
	batchMaxFiles = 8
)

type prepared struct {
	Job
	ServerID string
	Hash     string
	Text     string
	Title    string
	Subject  string
}

type batchBucket struct {
	items   []prepared
	firstAt time.Time
	timer   *time.Timer
}

// batchOffer queues a prepared file into a per-folder quiet window, then runs
// full-PDF Round A attribution + Round B catalogue hints for the whole batch.
func (p *Pipeline) batchOffer(item prepared) {
	key := item.WatchDir
	if key == "" {
		key = filepath.Dir(item.Path)
	}
	p.ensureBatch()
	p.batchMu.Lock()
	defer p.batchMu.Unlock()
	p.batching.Store(item.Path, struct{}{})
	b := p.batches[key]
	if b == nil {
		b = &batchBucket{firstAt: time.Now()}
		p.batches[key] = b
	}
	for i, existing := range b.items {
		if existing.Path == item.Path {
			b.items[i] = item
			p.resetBatchTimer(key, b)
			return
		}
	}
	b.items = append(b.items, item)
	if len(b.items) >= batchMaxFiles || time.Since(b.firstAt) >= batchMaxWait {
		items := append([]prepared(nil), b.items...)
		delete(p.batches, key)
		if b.timer != nil {
			b.timer.Stop()
		}
		go p.runBatch(key, items)
		return
	}
	p.resetBatchTimer(key, b)
	p.Log.Infof(item.Path, "batch", "queued n=%d quiet=%s", len(b.items), batchQuiet)
}

func (p *Pipeline) resetBatchTimer(key string, b *batchBucket) {
	if b.timer != nil {
		b.timer.Stop()
	}
	wait := batchQuiet
	if remain := batchMaxWait - time.Since(b.firstAt); remain > 0 && remain < wait {
		wait = remain
	}
	b.timer = time.AfterFunc(wait, func() {
		p.batchMu.Lock()
		cur := p.batches[key]
		if cur == nil {
			p.batchMu.Unlock()
			return
		}
		items := append([]prepared(nil), cur.items...)
		delete(p.batches, key)
		p.batchMu.Unlock()
		p.runBatch(key, items)
	})
}

func (p *Pipeline) ensureBatch() {
	p.batchOnce.Do(func() {
		p.batches = map[string]*batchBucket{}
	})
}

func (p *Pipeline) runBatch(key string, items []prepared) {
	if len(items) == 0 {
		return
	}
	defer func() {
		for _, item := range items {
			p.batching.Delete(item.Path)
		}
	}()
	p.Log.Infof("-", "batch", "flush watch=%s n=%d", key, len(items))
	if len(items) == 1 {
		p.identifyOne(items[0])
		return
	}
	if err := p.identifyBatch(items); err != nil {
		p.Log.Warn("-", "batch", err.Error()+"; falling back to single-file identify")
		for _, item := range items {
			p.identifyOne(item)
		}
	}
}

func (p *Pipeline) identifyBatch(items []prepared) error {
	cfg := p.getCfg()
	profiles := cfg.AI.ActiveProfiles()
	if len(profiles) == 0 {
		return fmt.Errorf("no AI profiles")
	}
	serverID := items[0].ServerID
	knownRows, err := p.Index.RecentVerified(serverID, 40)
	if err != nil {
		return err
	}
	known := make([]meta.KnownEntry, 0, len(knownRows))
	for _, row := range knownRows {
		known = append(known, meta.KnownEntry{
			Title: row.TitleNorm, DOI: row.DOI, PMID: row.PMID, PMCID: row.PMCID,
			FamilyKey: row.FamilyKey, FileName: filepath.Base(row.Path),
		})
	}
	files := make([]meta.BatchFile, 0, len(items))
	byPath := map[string]prepared{}
	for i, item := range items {
		byPath[item.Path] = item
		f := meta.BatchFile{
			ID: meta.BaseNameID(i, item.Path), Path: item.Path, Name: filepath.Base(item.Path),
			Text: item.Text,
		}
		if strings.EqualFold(filepath.Ext(item.Path), ".pdf") {
			f.PDFPath = item.Path
		}
		files = append(files, f)
	}
	resolver := meta.Resolver{
		Crossref: meta.NewCrossref(), PubMed: meta.NewPubMed(cfg.PubMed.Tool, cfg.PubMed.Email, cfg.PubMed.TimeoutSec),
		OnModelError: func(model string, err error) {
			p.Log.Warn("-", "ai", fmt.Sprintf("batch model %q: %v", model, err))
		},
	}
	for _, profile := range profiles {
		client := meta.NewOpenAI(responses.ProviderEndpoint(profile.Provider), profile.APIKey, profile.Model, profile.TimeoutSec)
		client.PDFPages = cfg.System.PDFUploadPages
		resolver.Models = append(resolver.Models, client)
	}
	results, err := resolver.ResolveBatch(files, known)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, result := range results {
		item, ok := byPath[result.Path]
		if !ok || seen[result.Path] {
			continue
		}
		seen[result.Path] = true
		rec := result.Record
		if meta.IsAIFailure(rec) {
			if result.Supplement {
				rec = meta.ReviewPlaceholder(result.Path, meta.NoMatch)
			} else {
				p.Log.Warn(result.Path, "ai", rec.Warn+"; retrying later")
				p.hold(item.Job, holdRetry, time.Now().Add(aiRetryDelay))
				continue
			}
		}
		r := index.Review{
			ServerID: item.ServerID, FileHash: item.Hash, Path: item.Path,
			WatchDir: item.WatchDir, CollectionID: item.CollectionID, Record: rec,
		}
		if result.Supplement || meta.IsSupplement(result.Path) {
			r.LookupFamily = result.LookupFamily
			if r.LookupFamily == "" {
				r.LookupFamily = meta.FileFamilyKey(result.Path)
			}
		}
		if rec.Warn != "" {
			p.Log.Warn(result.Path, "meta", rec.Warn)
		}
		p.Log.Infof(result.Path, "meta", "batch role=%s group=%s source=%s title=%q doi=%s", result.Role, result.Group, rec.Source, rec.Title, rec.DOI)
		if err := p.stageReview(r, cfg.System.AutoVerified); err != nil {
			p.Log.Error(result.Path, "review", err.Error())
		}
	}
	for _, item := range items {
		if !seen[item.Path] {
			p.identifyOne(item)
		}
	}
	return nil
}

func (p *Pipeline) identifyOne(item prepared) {
	cfg := p.getCfg()
	path := item.Path
	in := meta.ResolveInput{Path: path, Text: item.Text, Title: item.Title, Subject: item.Subject}
	if strings.EqualFold(filepath.Ext(path), ".pdf") {
		in.PDFPath = path
		in.LayoutPage = func() string {
			page, err := extract.LayoutPage(path)
			if err != nil {
				p.Log.Info(path, "layout", err.Error())
				return ""
			}
			p.Log.Infof(path, "layout", "pdftotext first page chars=%d", len([]rune(page)))
			return page
		}
	}
	resolver := meta.Resolver{
		Crossref: meta.NewCrossref(), PubMed: meta.NewPubMed(cfg.PubMed.Tool, cfg.PubMed.Email, cfg.PubMed.TimeoutSec),
		OnModelError: func(model string, err error) { p.Log.Warn(path, "ai", fmt.Sprintf("model %q: %v", model, err)) },
	}
	for _, profile := range cfg.AI.ActiveProfiles() {
		client := meta.NewOpenAI(responses.ProviderEndpoint(profile.Provider), profile.APIKey, profile.Model, profile.TimeoutSec)
		client.PDFPages = cfg.System.PDFUploadPages
		resolver.Models = append(resolver.Models, client)
	}
	rec := resolver.Resolve(in)
	if meta.IsAIFailure(rec) {
		if !meta.IsSupplement(path) {
			p.Log.Warn(path, "ai", rec.Warn+"; retrying later")
			p.hold(item.Job, holdRetry, time.Now().Add(aiRetryDelay))
			return
		}
		p.Log.Warn(path, "ai", rec.Warn+"; continuing as supplement")
		rec = meta.ReviewPlaceholder(path, meta.NoMatch)
	}
	r := index.Review{
		ServerID: item.ServerID, FileHash: item.Hash, Path: item.Path,
		WatchDir: item.WatchDir, CollectionID: item.CollectionID, Record: rec,
	}
	if meta.IsSupplement(path) {
		r.LookupFamily = meta.FileFamilyKey(path)
	}
	if rec.Warn != "" {
		p.Log.Warn(path, "meta", rec.Warn)
	}
	p.Log.Infof(path, "meta", "source=%s title=%q doi=%s", rec.Source, rec.Title, rec.DOI)
	if err := p.stageReview(r, cfg.System.AutoVerified); err != nil {
		p.Log.Error(path, "review", err.Error())
	}
}
