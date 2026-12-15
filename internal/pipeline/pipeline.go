package pipeline

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"pdf-watcher/internal/config"
	"pdf-watcher/internal/extract"
	"pdf-watcher/internal/filter"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/logx"
	"pdf-watcher/internal/stable"
	"pdf-watcher/internal/unzip"
	"pdf-watcher/internal/zotero"
)

const (
	holdZotero = "zotero"
	holdAI     = "ai"
	holdRetry  = "retry"

	aiRetryDelay     = 5 * time.Minute
	stableRetryDelay = 5 * time.Second
	processWorkers   = 2
)

type Job struct {
	Path         string
	WatchDir     string // monitored folder; used for pdf-watcher/<folderName> collection
	CollectionID string // explicit override; empty => auto folder collection
}

type heldJob struct {
	Job
	Reason     string
	RetryAfter time.Time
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

	workers chan struct{}
	ready   chan Job

	stabilizing sync.Map // path -> struct{}
	working     sync.Map // path -> struct{}
	reviewMu    sync.Mutex
	OnReview    func(index.Review)

	pausedMu sync.RWMutex
	paused   bool

	zoteroOK  atomic.Bool
	backoff   time.Duration
	pendingMu sync.Mutex
	pending   map[string]heldJob

	batchOnce sync.Once
	batchMu   sync.Mutex
	batches   map[string]*batchBucket
	batching  sync.Map // path -> struct{}; waiting for multi-file AI round
}

func New(getCfg func() config.Config, log *logx.Logger, idx *index.Store, zc *zotero.Client, excl stable.ExclusiveOpener) *Pipeline {
	return &Pipeline{
		Log:       log,
		Index:     idx,
		Zotero:    zc,
		Exclusive: excl,
		getCfg:    getCfg,
		workers:   make(chan struct{}, processWorkers),
		ready:     make(chan Job, 256),
		backoff:   5 * time.Second,
		pending:   map[string]heldJob{},
	}
}

// Start after the app has installed its notification and status handlers.
func (p *Pipeline) Start() {
	p.restoreHeld()
	go p.loop()
	go p.probeLoop()
	go p.retryLoop()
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
		p.flushHeld()
	}
	if p.OnZoteroReachable != nil {
		p.OnZoteroReachable(ok)
	}
}

func (p *Pipeline) maxQueue() int {
	max := p.getCfg().System.MaxQueue
	if max <= 0 {
		return 200
	}
	return max
}

func (p *Pipeline) activeCount() int {
	n := len(p.ready)
	p.stabilizing.Range(func(any, any) bool { n++; return true })
	p.working.Range(func(any, any) bool { n++; return true })
	p.batching.Range(func(any, any) bool { n++; return true })
	p.pendingMu.Lock()
	n += len(p.pending)
	p.pendingMu.Unlock()
	return n
}

func (p *Pipeline) hold(job Job, reason string, retryAfter time.Time) {
	cfgMax := p.maxQueue()
	p.pendingMu.Lock()
	_, existed := p.pending[job.Path]
	if !existed && len(p.pending) >= cfgMax {
		p.pendingMu.Unlock()
		p.Log.Error(job.Path, "queue", "held full; drop reason="+reason)
		return
	}
	p.pending[job.Path] = heldJob{Job: job, Reason: reason, RetryAfter: retryAfter}
	n := len(p.pending)
	p.pendingMu.Unlock()

	retryUnix := int64(0)
	if !retryAfter.IsZero() {
		retryUnix = retryAfter.Unix()
	}
	if err := p.Index.UpsertHeldJob(index.HeldJob{
		Path: job.Path, WatchDir: job.WatchDir, CollectionID: job.CollectionID,
		Reason: reason, RetryAfter: retryUnix,
	}); err != nil {
		p.Log.Warn(job.Path, "queue", "persist held: "+err.Error())
	}
	if !existed {
		p.Log.Infof(job.Path, "queue", "held reason=%s (n=%d)", reason, n)
	}
}

func (p *Pipeline) unhold(path string) {
	p.pendingMu.Lock()
	delete(p.pending, path)
	p.pendingMu.Unlock()
	if err := p.Index.DeleteHeldJob(path); err != nil {
		p.Log.Warn(path, "queue", "clear held: "+err.Error())
	}
}

func (p *Pipeline) restoreHeld() {
	rows, err := p.Index.HeldJobs()
	if err != nil {
		p.Log.Warn("-", "queue", "restore held: "+err.Error())
		return
	}
	if len(rows) == 0 {
		return
	}
	p.pendingMu.Lock()
	for _, row := range rows {
		h := heldJob{
			Job:    Job{Path: row.Path, WatchDir: row.WatchDir, CollectionID: row.CollectionID},
			Reason: row.Reason,
		}
		if row.RetryAfter > 0 {
			h.RetryAfter = time.Unix(row.RetryAfter, 0)
		}
		p.pending[row.Path] = h
	}
	n := len(p.pending)
	p.pendingMu.Unlock()
	p.Log.Infof("-", "queue", "restored held=%d", n)
	p.flushHeld()
}

func (p *Pipeline) canRelease(h heldJob) bool {
	switch h.Reason {
	case holdZotero:
		return p.ZoteroOK()
	case holdAI:
		return p.ZoteroOK() && len(p.getCfg().AI.ActiveProfiles()) > 0
	case holdRetry:
		return p.ZoteroOK() && len(p.getCfg().AI.ActiveProfiles()) > 0 &&
			(h.RetryAfter.IsZero() || !time.Now().Before(h.RetryAfter))
	default:
		return p.ZoteroOK()
	}
}

func (p *Pipeline) flushHeld() {
	p.pendingMu.Lock()
	var ready []heldJob
	for path, h := range p.pending {
		if p.canRelease(h) {
			ready = append(ready, h)
			delete(p.pending, path)
		}
	}
	p.pendingMu.Unlock()
	if len(ready) == 0 {
		return
	}
	p.Log.Infof("-", "queue", "resuming held=%d", len(ready))
	for _, h := range ready {
		if err := p.Index.DeleteHeldJob(h.Path); err != nil {
			p.Log.Warn(h.Path, "queue", "clear held: "+err.Error())
		}
		p.admit(h.Job)
	}
}

// ConfigChanged wakes jobs held for missing AI (or after a model key is saved).
func (p *Pipeline) ConfigChanged() {
	time.AfterFunc(time.Second, p.flushHeld)
}

func (p *Pipeline) retryLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		p.flushHeld()
	}
}

func (p *Pipeline) Enqueue(job Job) {
	if p.Paused() {
		p.Log.Info(job.Path, "queue", "skipped: global pause")
		return
	}
	p.admit(job)
}

func (p *Pipeline) admit(job Job) {
	// ZIP unpack does not need Zotero or AI; extracted documents still do.
	if !filter.IsZip(job.Path) {
		if !p.ZoteroOK() {
			p.hold(job, holdZotero, time.Time{})
			return
		}
		if len(p.getCfg().AI.ActiveProfiles()) == 0 {
			p.hold(job, holdAI, time.Time{})
			return
		}
	}
	if _, busy := p.working.Load(job.Path); busy {
		return
	}
	if _, busy := p.batching.Load(job.Path); busy {
		return
	}
	if _, loaded := p.stabilizing.LoadOrStore(job.Path, struct{}{}); loaded {
		return
	}
	p.unhold(job.Path)
	if p.activeCount() > p.maxQueue() {
		p.stabilizing.Delete(job.Path)
		p.hold(job, holdRetry, time.Now().Add(stableRetryDelay))
		p.Log.Warn(job.Path, "queue", "over capacity; deferred")
		return
	}
	p.Log.Info(job.Path, "queue", "stabilizing")
	go p.stabilize(job)
}

func (p *Pipeline) stabilize(job Job) {
	defer p.stabilizing.Delete(job.Path)
	cfg := p.getCfg()
	err := stable.WaitReady(job.Path, stable.Options{
		Wait:      time.Duration(cfg.System.StableWaitMs) * time.Millisecond,
		Poll:      time.Duration(cfg.System.StablePollMs) * time.Millisecond,
		Timeout:   time.Duration(cfg.System.StableTimeoutMs) * time.Millisecond,
		Exclusive: p.Exclusive,
	})
	if err != nil {
		p.Log.Error(job.Path, "stable", err.Error())
		if errors.Is(err, stable.ErrTimeout) {
			p.hold(job, holdRetry, time.Now().Add(stableRetryDelay))
		}
		return
	}
	p.submitReady(job)
}

func (p *Pipeline) submitReady(job Job) {
	if _, loaded := p.working.LoadOrStore(job.Path, struct{}{}); loaded {
		return
	}
	select {
	case p.ready <- job:
		p.Log.Info(job.Path, "queue", "ready")
	default:
		p.working.Delete(job.Path)
		p.hold(job, holdRetry, time.Now().Add(stableRetryDelay))
		p.Log.Warn(job.Path, "queue", "ready full; deferred")
	}
}

func (p *Pipeline) loop() {
	for job := range p.ready {
		p.workers <- struct{}{}
		go func(j Job) {
			defer func() {
				<-p.workers
				p.working.Delete(j.Path)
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

	if filter.IsZip(path) {
		p.processZip(job)
		return
	}

	if !p.ZoteroOK() {
		if _, err := p.Zotero.Probe(); err != nil {
			p.setZoteroOK(false)
			p.hold(job, holdZotero, time.Time{})
			return
		}
		p.setZoteroOK(true)
	}
	if len(cfg.AI.ActiveProfiles()) == 0 {
		p.Log.Warn(path, "ai", "configure an enabled AI model and API key; file held")
		p.hold(job, holdAI, time.Time{})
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
		p.hold(job, holdZotero, time.Time{})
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

	if existing, err := p.Index.FindByHash(serverID, hash); err != nil {
		p.Log.Error(path, "index", err.Error())
		return
	} else if existing != nil {
		p.Log.Info(path, "skip", "same file hash")
		return
	}

	ex := extract.FromFile(path)
	if ex.Reason != "" {
		p.Log.Warn(path, "extract", ex.Reason)
	} else {
		p.Log.Infof(path, "extract", "chars=%d", len(ex.Text))
	}

	// Hand off to the multi-file AI window so siblings can be attributed together.
	// The process worker is released while the quiet window / batch AI runs.
	p.batchOffer(prepared{
		Job: job, ServerID: serverID, Hash: hash,
		Text: ex.Text, Title: ex.Title, Subject: ex.Subject,
	})
}

func (p *Pipeline) processZip(job Job) {
	path := job.Path
	dest := job.WatchDir
	if dest == "" {
		dest = filepath.Dir(path)
	}
	written, err := unzip.Extract(path, dest)
	if err != nil {
		p.Log.Error(path, "unzip", err.Error())
		return
	}
	var ignore []string
	if wd, ok := config.FindWatchDir(p.getCfg().WatchDirs, job.WatchDir); ok {
		ignore = wd.IgnoreNames
	}
	var queued int
	for _, out := range written {
		if !filter.ShouldProcess(out, ignore) {
			continue
		}
		p.Enqueue(Job{Path: out, WatchDir: job.WatchDir, CollectionID: job.CollectionID})
		queued++
	}
	p.Log.Infof(path, "unzip", "files=%d queued=%d dest=%s", len(written), queued, dest)
}
