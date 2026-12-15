package pipeline

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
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
	netRetryDelay    = 45 * time.Second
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

	reviewMu sync.Mutex
	OnReview func(index.Review)

	paused atomic.Bool

	zoteroOK  atomic.Bool
	backoff   time.Duration
	pendingMu sync.Mutex
	pending   map[string]heldJob
	active    map[string]bool // one slot through stabilization, processing and AI; true if changed again

	batchMu sync.Mutex
	batches map[string]*batchBucket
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
		active:    map[string]bool{},
		batches:   map[string]*batchBucket{},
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
	if p.paused.Swap(v) && !v {
		p.flushHeld()
	}
}

func (p *Pipeline) Paused() bool { return p.paused.Load() }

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

func (p *Pipeline) hold(job Job, reason string, retryAfter time.Time) {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	p.holdLocked(job, reason, retryAfter)
}

func (p *Pipeline) holdLocked(job Job, reason string, retryAfter time.Time) {
	_, existed := p.pending[job.Path]
	p.pending[job.Path] = heldJob{Job: job, RetryAfter: retryAfter}
	p.persistJob(job, reason, retryAfter)
	if !existed {
		p.Log.Infof(job.Path, "queue", "held reason=%s (n=%d)", reason, len(p.pending))
	}
}

func (p *Pipeline) persistJob(job Job, reason string, retryAfter time.Time) {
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
}

func (p *Pipeline) clearHeldLocked(path string) {
	delete(p.pending, path)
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
			Job: Job{Path: row.Path, WatchDir: row.WatchDir, CollectionID: row.CollectionID},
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

// Re-check settings at each handoff. A removed or ignored file must never
// be sent to a model just because an earlier event was persisted.
func (p *Pipeline) refreshJob(job *Job, cfg config.Config) (keep, enabled bool) {
	if job.WatchDir != "" {
		d, ok := config.FindWatchDir(cfg.WatchDirs, job.WatchDir)
		if !ok || !filter.ShouldProcess(job.Path, d.IgnoreNames) {
			return false, false
		}
		job.CollectionID = d.CollectionID
		if !d.Enable {
			return true, false
		}
	}
	return true, !p.Paused()
}

func (p *Pipeline) waitReason(job Job, cfg config.Config) string {
	if !filter.IsZip(job.Path) {
		if !p.ZoteroOK() {
			return holdZotero
		}
		if len(cfg.AI.ActiveProfiles()) == 0 {
			return holdAI
		}
	}
	return ""
}

func (p *Pipeline) flushHeld() {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	cfg := p.getCfg()
	limit := p.maxQueue()
	for path, h := range p.pending {
		if _, busy := p.active[path]; busy {
			continue
		}
		keep, enabled := p.refreshJob(&h.Job, cfg)
		if !keep {
			p.clearHeldLocked(path)
			continue
		}
		if !enabled || len(p.active) >= limit || time.Now().Before(h.RetryAfter) || p.waitReason(h.Job, cfg) != "" {
			continue
		}
		// Retain the SQLite row until processing finishes, including the AI window.
		if filter.IsZip(path) {
			// Extraction is not idempotent. Do not unpack a partial batch again on restart.
			p.clearHeldLocked(path)
		} else {
			delete(p.pending, path)
		}
		p.startLocked(h.Job)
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
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	if _, busy := p.active[job.Path]; busy {
		p.active[job.Path] = true
		return
	}
	if _, held := p.pending[job.Path]; held {
		return
	}
	limit := p.maxQueue()
	reason := p.waitReason(job, p.getCfg())
	if reason != "" || len(p.active) >= limit {
		if len(p.pending) >= limit {
			p.Log.Error(job.Path, "queue", "held full; skipped")
			return
		}
		if reason == "" {
			reason = holdRetry
		}
		p.holdLocked(job, reason, time.Time{})
		return
	}
	if !filter.IsZip(job.Path) {
		// A restart during stabilization or AI processing must not lose a document.
		p.persistJob(job, holdRetry, time.Time{})
	}
	p.startLocked(job)
}

func (p *Pipeline) startLocked(job Job) {
	p.active[job.Path] = false
	p.Log.Info(job.Path, "queue", "stabilizing")
	go p.stabilize(job)
}

func (p *Pipeline) finish(job Job) {
	p.pendingMu.Lock()
	defer p.pendingMu.Unlock()
	changed := p.active[job.Path]
	delete(p.active, job.Path)
	if _, held := p.pending[job.Path]; !held {
		if changed {
			p.holdLocked(job, holdRetry, time.Time{})
		} else {
			p.clearHeldLocked(job.Path)
		}
	}
}

func (p *Pipeline) stabilize(job Job) {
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
		p.finish(job)
		return
	}
	// Writes observed while waiting have already been accounted for by WaitReady.
	p.pendingMu.Lock()
	p.active[job.Path] = false
	p.pendingMu.Unlock()
	p.Log.Info(job.Path, "queue", "ready")
	p.ready <- job
}

func (p *Pipeline) loop() {
	for job := range p.ready {
		p.workers <- struct{}{}
		go func() {
			defer func() { <-p.workers }()
			if item := p.process(job); item != nil {
				p.batchOffer(*item)
			} else {
				p.finish(job)
			}
		}()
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

func (p *Pipeline) process(job Job) (result *prepared) {
	cfg := p.getCfg()
	path := job.Path
	if keep, enabled := p.refreshJob(&job, cfg); !enabled {
		if keep {
			p.hold(job, holdRetry, time.Time{})
		}
		return nil
	}
	p.Log.Info(path, "start", "begin")

	if filter.IsZip(path) {
		p.processZip(job)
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
	return &prepared{
		Job: job, ServerID: serverID, Hash: hash,
		Text: ex.Text, Title: ex.Title, Subject: ex.Subject,
	}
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
	}
	var ignore []string
	if wd, ok := config.FindWatchDir(p.getCfg().WatchDirs, job.WatchDir); ok {
		ignore = wd.IgnoreNames
	}
	var queued int
	skipped := map[string]int{}
	for _, out := range written {
		if !filter.ShouldProcess(out, ignore) {
			ext := strings.ToLower(filepath.Ext(out))
			if ext == "" {
				ext = "(none)"
			}
			skipped[ext]++
			continue
		}
		p.Enqueue(Job{Path: out, WatchDir: job.WatchDir, CollectionID: job.CollectionID})
		queued++
	}
	if queued == 0 && len(written) > 0 {
		p.Log.Warn(path, "unzip", fmt.Sprintf("files=%d queued=0 skipped=%v (need PDF/DOCX) dest=%s", len(written), skipped, dest))
		return
	}
	p.Log.Infof(path, "unzip", "files=%d queued=%d dest=%s", len(written), queued, dest)
}

// transientNetError is true for timeouts / TLS / connection drops that deserve a short hold-and-retry.
func transientNetError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	s := strings.ToLower(err.Error())
	for _, needle := range []string{
		"timeout", "tls", "connection refused", "connection reset",
		"connection abort", "i/o timeout", "temporary failure",
		"network is unreachable", "wsarecv", "wsasend", "eof",
	} {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func retryDelayFor(err error) time.Duration {
	if transientNetError(err) {
		return netRetryDelay
	}
	return aiRetryDelay
}
