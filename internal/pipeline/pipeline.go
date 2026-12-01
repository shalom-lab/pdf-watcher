package pipeline

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/extract"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/logx"
	"pdf-watcher/internal/meta"
	"pdf-watcher/internal/responses"
	"pdf-watcher/internal/stable"
	"pdf-watcher/internal/zotero"
)

type Job struct {
	Path         string
	WatchDir     string // monitored folder; used for pdf-watcher/<folderName> collection
	CollectionID string // explicit override; empty => auto folder collection
	IgnoreNames  []string
}

type Pipeline struct {
	Log       *logx.Logger
	Index     *index.Store
	Zotero    *zotero.Client
	Exclusive stable.ExclusiveOpener

	getCfg func() config.Config
	// PersistCollectionID writes Zotero collection key back into watchDirs config.
	PersistCollectionID func(watchDir, collectionName, collectionID string)
	// OnZoteroReachable fires when Local API reachability flips (true=up).
	OnZoteroReachable func(ok bool)

	sem      chan struct{}
	queue    chan Job
	inflight sync.Map   // path -> struct{}
	reviewMu sync.Mutex // serialize confirmation and target revalidation
	OnReview func(index.Review)

	pausedMu sync.RWMutex
	paused   bool

	zoteroOK  atomic.Bool
	backoff   time.Duration
	pendingMu sync.Mutex
	pending   map[string]Job // path -> job; held while Zotero is down
}

func New(getCfg func() config.Config, log *logx.Logger, idx *index.Store, zc *zotero.Client, excl stable.ExclusiveOpener) *Pipeline {
	return &Pipeline{
		Log:       log,
		Index:     idx,
		Zotero:    zc,
		Exclusive: excl,
		getCfg:    getCfg,
		sem:       make(chan struct{}, 2),
		queue:     make(chan Job, 256),
		backoff:   5 * time.Second,
		pending:   map[string]Job{},
	}
}

// Start after the app has installed its notification and status handlers.
func (p *Pipeline) Start() {
	go p.loop()
	go p.probeLoop()
}

func (p *Pipeline) SetPaused(v bool) {
	p.pausedMu.Lock()
	p.paused = v
	p.pausedMu.Unlock()
}

func (p *Pipeline) Paused() bool {
	p.pausedMu.RLock()
	defer p.pausedMu.RUnlock()
	return p.paused
}

func (p *Pipeline) ZoteroOK() bool { return p.zoteroOK.Load() }

func (p *Pipeline) setZoteroOK(ok bool) {
	prev := p.zoteroOK.Swap(ok)
	if prev == ok {
		return
	}
	if ok {
		go p.refreshWaiting()
		p.flushPending()
	}
	if p.OnZoteroReachable != nil {
		p.OnZoteroReachable(ok)
	}
}

// parkPending keeps watching results until Zotero Local API is back.
func (p *Pipeline) parkPending(job Job) {
	cfg := p.getCfg()
	max := cfg.System.MaxQueue
	if max <= 0 {
		max = 200
	}
	p.pendingMu.Lock()
	_, existed := p.pending[job.Path]
	if !existed && len(p.pending) >= max {
		p.pendingMu.Unlock()
		p.Log.Error(job.Path, "queue", "pending full; drop")
		return
	}
	p.pending[job.Path] = job
	n := len(p.pending)
	p.pendingMu.Unlock()
	if !existed {
		p.Log.Infof(job.Path, "queue", "pending until Zotero up (n=%d)", n)
	}
}

func (p *Pipeline) flushPending() {
	p.pendingMu.Lock()
	if len(p.pending) == 0 {
		p.pendingMu.Unlock()
		return
	}
	jobs := make([]Job, 0, len(p.pending))
	for _, j := range p.pending {
		jobs = append(jobs, j)
	}
	p.pending = map[string]Job{}
	p.pendingMu.Unlock()
	p.Log.Infof("-", "queue", "resuming pending=%d", len(jobs))
	retry := false
	for _, j := range jobs {
		if !p.enqueueNow(j) {
			p.parkPending(j)
			retry = true
		}
	}
	if retry {
		time.AfterFunc(5*time.Second, p.flushPending)
	}
}

// A newly saved model key wakes files held before identification.
func (p *Pipeline) ConfigChanged() {
	if p.ZoteroOK() && len(p.getCfg().AI.ActiveProfiles()) > 0 {
		time.AfterFunc(time.Second, p.flushPending)
	}
}

func (p *Pipeline) Enqueue(job Job) {
	if p.Paused() {
		p.Log.Info(job.Path, "queue", "skipped: global pause")
		return
	}
	// Keep watching even when Zotero is down: park and flush on connect.
	if !p.ZoteroOK() {
		p.parkPending(job)
		return
	}
	p.enqueueNow(job)
}

func (p *Pipeline) enqueueNow(job Job) bool {
	cfg := p.getCfg()
	if len(p.queue) >= cfg.System.MaxQueue {
		p.Log.Error(job.Path, "queue", "full; drop")
		return false
	}
	if _, loaded := p.inflight.LoadOrStore(job.Path, struct{}{}); loaded {
		return false
	}
	select {
	case p.queue <- job:
		p.Log.Info(job.Path, "queue", "enqueued")
		return true
	default:
		p.inflight.Delete(job.Path)
		p.Log.Error(job.Path, "queue", "full; drop")
		return false
	}
}

func (p *Pipeline) loop() {
	for job := range p.queue {
		p.sem <- struct{}{}
		go func(j Job) {
			defer func() {
				<-p.sem
				p.inflight.Delete(j.Path)
			}()
			p.process(j)
		}(job)
	}
}

func (p *Pipeline) probeLoop() {
	var lastErr string
	for {
		_, err := p.Zotero.Probe()
		if err != nil {
			p.setZoteroOK(false)
			msg := err.Error()
			if msg != lastErr {
				p.Log.Warn("-", "zotero", "probe: "+msg)
				lastErr = msg
			}
			time.Sleep(p.backoff)
			if p.backoff < 60*time.Second {
				p.backoff *= 2
				if p.backoff > 60*time.Second {
					p.backoff = 60 * time.Second
				}
			}
			continue
		}
		wasDown := lastErr != ""
		p.setZoteroOK(true)
		if wasDown {
			p.Log.Info("-", "zotero", "probe ok; resumed")
			lastErr = ""
		}
		p.backoff = 5 * time.Second
		// While up, re-check often so quitting Zotero flips status quickly.
		time.Sleep(5 * time.Second)
	}
}

func (p *Pipeline) process(job Job) {
	cfg := p.getCfg()
	path := job.Path
	p.Log.Info(path, "start", "begin")

	if !p.ZoteroOK() {
		if _, err := p.Zotero.Probe(); err != nil {
			p.setZoteroOK(false)
			p.parkPending(job)
			return
		}
		p.setZoteroOK(true)
	}
	if len(cfg.AI.ActiveProfiles()) == 0 {
		p.Log.Warn(path, "ai", "configure an enabled AI model and API key; file queued")
		p.parkPending(job)
		return
	}

	err := stable.WaitReady(path, stable.Options{
		Wait:      time.Duration(cfg.System.StableWaitMs) * time.Millisecond,
		Poll:      time.Duration(cfg.System.StablePollMs) * time.Millisecond,
		Timeout:   time.Duration(cfg.System.StableTimeoutMs) * time.Millisecond,
		Exclusive: p.Exclusive,
	})
	if err != nil {
		p.Log.Error(path, "stable", err.Error())
		if err.Error() == "stable wait timeout" {
			time.AfterFunc(5*time.Second, func() { p.enqueueNow(job) })
		}
		return
	}

	if err := extract.CheckMagic(path); err != nil {
		p.Log.Warn(path, "magic", err.Error())
		return
	}

	hash, err := zotero.FileMD5(path)
	if err != nil {
		p.Log.Error(path, "hash", err.Error())
		return
	}

	serverID, err := p.Zotero.Probe()
	if err != nil {
		p.setZoteroOK(false)
		p.parkPending(job)
		return
	}
	if exists, err := p.Index.PendingFile(serverID, hash); err != nil {
		p.Log.Error(path, "review", err.Error())
		return
	} else if exists != nil {
		if exists.Path != path {
			p.reviewMu.Lock()
			current, e := p.Index.Review(exists.ID)
			if e == nil && !current.Started {
				if _, e := os.Stat(current.Path); os.IsNotExist(e) {
					current.Path, current.WatchDir, current.CollectionID, current.Revision = path, job.WatchDir, job.CollectionID, rand.Text()
					current.Destination = nil
					p.previewCollection(&current)
					if e = p.Index.UpdateReview(current); e == nil {
						p.notifyReview(current)
					}
				}
			}
			p.reviewMu.Unlock()
		}
		return
	}

	if existing, _ := p.Index.FindByHash(serverID, hash); existing != nil {
		p.Log.Info(path, "skip", "same file hash")
		return
	}

	ex := extract.FromFile(path)
	if ex.Reason != "" {
		p.Log.Warn(path, "extract", ex.Reason)
	} else {
		p.Log.Infof(path, "extract", "chars=%d", len(ex.Text))
	}

	in := meta.ResolveInput{Path: path, Text: ex.Text, Title: ex.Title, Subject: ex.Subject}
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
	// Take one config snapshot per job so a hot reload cannot change the AI destination mid-request.
	resolver := meta.Resolver{
		Crossref: meta.NewCrossref(), PubMed: meta.NewPubMed(cfg.PubMed.Tool, cfg.PubMed.Email, cfg.PubMed.TimeoutSec),
		OnModelError: func(model string, err error) { p.Log.Warn(path, "ai", fmt.Sprintf("model %q: %v", model, err)) },
	}
	for _, profile := range cfg.AI.ActiveProfiles() {
		client := meta.NewOpenAI(responses.ProviderEndpoint(profile.Provider), profile.APIKey, profile.Model, profile.TimeoutSec)
		resolver.Models = append(resolver.Models, client)
	}
	rec := resolver.ResolveFull(in)
	if strings.HasPrefix(rec.Warn, "AI identification failed:") || rec.Warn == "AI did not identify this document" {
		p.Log.Warn(path, "ai", rec.Warn+"; retrying later")
		p.parkPending(job)
		time.AfterFunc(5*time.Minute, p.ConfigChanged)
		return
	}
	r := index.Review{ServerID: serverID, FileHash: hash, Path: path, WatchDir: job.WatchDir, CollectionID: job.CollectionID, Record: rec}
	if rec.Source == "unverified" && rec.Warn == meta.NoMatch && meta.IsSupplement(path) &&
		meta.ExtractIDs(ex.Subject+" "+ex.Text) == (meta.IDs{}) {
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

func ExtOK(path string) bool {
	ext := filepath.Ext(path)
	return ext != ""
}
