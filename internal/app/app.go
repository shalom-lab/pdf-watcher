package app

import (
	"encoding/csv"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/energye/systray"
	"github.com/fsnotify/fsnotify"

	"pdf-watcher/assets"
	"pdf-watcher/internal/config"
	"pdf-watcher/internal/i18n"
	"pdf-watcher/internal/index"
	"pdf-watcher/internal/logx"
	"pdf-watcher/internal/pipeline"
	"pdf-watcher/internal/settings"
	"pdf-watcher/internal/win"
	"pdf-watcher/internal/zotero"
)

type App struct {
	cfg     *config.Manager
	log     *logx.Logger
	idx     *index.Store
	zc      *zotero.Client
	pipe    *pipeline.Pipeline
	watch   *WatcherHub
	exePath string

	settings  settings.Page
	menuMu    sync.Mutex
	trayReady atomic.Bool
}

func Run() error {
	exe, _ := os.Executable()
	exe, _ = filepath.Abs(exe)

	cfg, err := config.LoadOrCreate()
	if err != nil {
		return err
	}
	log, err := logx.New(cfg.LogsDir(), cfg.Get().System.LogRetentionDays)
	if err != nil {
		return err
	}
	idx, err := index.Open(cfg.IndexPath())
	if err != nil {
		return err
	}

	i18n.ApplyConfigOrSystem(cfg.Get().UI.Language, win.SystemUILang())

	zc := zotero.New(cfg.Get().Zotero.LocalAPIURL)
	activeURL := cfg.Get().Zotero.LocalAPIURL
	zc.ServerID = cfg.Get().Zotero.ServerID
	zc.APIKey = cfg.Get().Zotero.APIKey
	zc.OnPersistAuth = func(serverID, apiKey string) {
		_ = cfg.Update(func(c *config.Config) {
			if c.Zotero.LocalAPIURL != activeURL {
				return
			}
			c.Zotero.ServerID = serverID
			c.Zotero.APIKey = apiKey
		})
	}
	zc.OnClearKey = func() {
		_ = cfg.Update(func(c *config.Config) {
			if c.Zotero.LocalAPIURL != activeURL {
				return
			}
			c.Zotero.APIKey = ""
		})
	}

	a := &App{cfg: cfg, log: log, idx: idx, zc: zc, exePath: exe}
	a.log.Infof("-", "startup", "starting exe=%s", exe)
	a.settings.RenameCollections = a.renameCollections
	a.settings.OpenConfig = win.OpenNotepad
	a.settings.OpenLogs = win.OpenExplorer
	a.settings.Logs = log
	idx.SetRetentionDays(cfg.Get().Index.RetentionDays)
	pipe := pipeline.New(cfg.Get, log, idx, zc, win.TryExclusiveOpen)
	pipe.PersistCollectionID = a.persistCollectionID
	a.settings.ListReviews, a.settings.GetReview, a.settings.ReviewAction = pipe.PendingReviews, idx.Review, pipe.ReviewAction
	pipe.OnReview = func(r index.Review) { go a.showReview(r) }
	pipe.OnZoteroReachable = func(ok bool) {
		if ok {
			a.log.Info("-", "zotero", "status=connected")
			go func() { _ = a.reconcileCollections() }()
		} else {
			a.log.Warn("-", "zotero", "status=unavailable (install/open Zotero 10, enable local API)")
		}
		a.rebuildMenu()
	}
	a.pipe = pipe
	a.watch = NewWatcherHub(log, pipe)

	cfg.OnChange(func(c config.Config) {
		idx.SetRetentionDays(c.Index.RetentionDays)
		if err := log.SetRetentionDays(c.System.LogRetentionDays); err != nil {
			log.Warn("-", "log_retention", err.Error())
		}
		a.syncAutoStart(c.System.AutoStart)
		i18n.ApplyConfigOrSystem(c.UI.Language, win.SystemUILang())
		a.watch.Rebuild(c)
		pipe.ConfigChanged()
		a.rebuildMenu()
	})

	pipe.Start()
	go a.watchConfigFile()
	a.watch.Rebuild(cfg.Get())

	a.syncAutoStart(cfg.Get().System.AutoStart)

	systray.Run(a.onReady, a.onExit)
	return nil
}

func (a *App) syncAutoStart(enabled bool) {
	if win.AutoStartEnabledReg(config.AppName) != enabled {
		if err := win.SetAutoStartReg(config.AppName, a.exePath, enabled); err != nil {
			a.log.Warn("-", "autostart", err.Error())
		}
	}
}

func (a *App) toggleAutoStart() {
	next := !win.AutoStartEnabledReg(config.AppName)
	if err := win.SetAutoStartReg(config.AppName, a.exePath, next); err != nil {
		a.log.Error("-", "autostart", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.autostartFailed"))
		return
	}
	if err := a.cfg.Update(func(c *config.Config) { c.System.AutoStart = next }); err != nil {
		_ = win.SetAutoStartReg(config.AppName, a.exePath, !next)
		a.log.Error("-", "autostart", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.autostartFailed"))
		return
	}
	a.rebuildMenu()
	key := "action.autostartOff"
	if next {
		key = "action.autostartOn"
	}
	a.notifyStatus("pdf-watcher", i18n.T(key))
}

func (a *App) onReady() {
	systray.SetIcon(assets.Icon)
	systray.SetOnClick(func(menu systray.IMenu) { menu.ShowMenu() })
	systray.SetOnRClick(func(menu systray.IMenu) { menu.ShowMenu() })
	a.trayReady.Store(true)
	a.rebuildMenu()
	go func() {
		if _, err := a.zc.Probe(); err != nil {
			a.log.Warn("-", "zotero", "startup probe failed: "+err.Error())
			a.announceStartup(false)
		} else {
			a.log.Info("-", "zotero", "startup probe ok")
			a.announceStartup(true)
			_ = a.reconcileCollections()
		}
	}()
}

func (a *App) notifyStatus(title, message string) {
	go func() {
		if err := win.StatusToast(title, message, ""); err != nil {
			a.log.Warn("-", "notification", err.Error())
		}
	}()
}

func (a *App) announceStartup(zoteroOK bool) {
	count := a.watch.ActiveCount()
	message := fmt.Sprintf(i18n.T("startup.watching"), count)
	if count == 0 {
		message = i18n.T("startup.noFolders")
	}
	if len(a.cfg.Get().AI.ActiveProfiles()) == 0 {
		message += "\n" + i18n.T("startup.noAI")
	}
	if !zoteroOK {
		message += "\n" + i18n.T("startup.noZotero")
	}
	url, err := a.settings.URL(a.cfg)
	if err != nil {
		a.log.Warn("-", "settings", err.Error())
	}
	a.log.Infof("-", "startup", "ready watching=%d ai=%t zotero=%t", count, len(a.cfg.Get().AI.ActiveProfiles()) > 0, zoteroOK)
	if err := win.StatusToast(i18n.T("startup.ready"), message, url); err != nil {
		a.log.Warn("-", "notification", err.Error())
	}
}

func (a *App) onExit() {
	a.settings.Close()
	a.watch.Close()
	_ = a.idx.Close()
	_ = a.log.Close()
}

func (a *App) rebuildMenu() {
	if !a.trayReady.Load() {
		return
	}
	a.menuMu.Lock()
	defer a.menuMu.Unlock()
	// The background probe updates the status and triggers a rebuild on transitions.
	systray.ResetMenu()
	zoteroOK := a.pipe != nil && a.pipe.ZoteroOK()
	if a.pipe.Paused() {
		systray.SetTooltip(i18n.T("tray.tooltip.paused"))
	} else if zoteroOK {
		systray.SetTooltip(i18n.T("tray.tooltip"))
	} else {
		systray.SetTooltip(i18n.T("tray.tooltip.down"))
	}

	cfg := a.cfg.Get()

	statusKey := "tray.zotero.down"
	if zoteroOK {
		statusKey = "tray.zotero.ok"
	}
	systray.AddMenuItem(i18n.T(statusKey), "").Disable()
	systray.AddMenuItem(fmt.Sprintf(i18n.T("tray.watching"), a.watch.ActiveCount()), "").Disable()
	if len(a.cfg.Get().AI.ActiveProfiles()) == 0 {
		systray.AddMenuItem(i18n.T("tray.aiMissing"), "").Disable()
	}
	systray.AddSeparator()

	mReview := systray.AddMenuItem(i18n.T("tray.review"), "")
	mReview.Click(func() {
		go func() {
			address, err := a.settings.ReviewURL(a.cfg)
			if err == nil {
				err = win.OpenFile(address)
			}
			if err != nil {
				a.log.Error("-", "review", err.Error())
				a.notifyStatus("pdf-watcher", i18n.T("action.openFailed"))
			}
		}()
	})

	mAdd := systray.AddMenuItem(i18n.T("tray.addWatch"), "")
	mAdd.Click(func() { go a.addWatch() })

	mWatched := systray.AddMenuItem(i18n.T("tray.watched"), "")
	anyDir := false
	for i, d := range cfg.WatchDirs {
		if d.Path == "" {
			continue
		}
		anyDir = true
		idx := i
		sub := mWatched.AddSubMenuItem(d.Path, "")
		if d.Enable {
			p := sub.AddSubMenuItem(i18n.T("tray.pauseDir"), "")
			p.Click(func() { a.setDirEnable(idx, false) })
		} else {
			p := sub.AddSubMenuItem(i18n.T("tray.resumeDir"), "")
			p.Click(func() { a.setDirEnable(idx, true) })
		}
		rm := sub.AddSubMenuItem(i18n.T("tray.removeDir"), "")
		rm.Click(func() { a.removeDir(idx) })
	}
	if !anyDir {
		mWatched.AddSubMenuItem(i18n.T("tray.emptyWatch"), "").Disable()
	}

	systray.AddSeparator()
	if a.pipe.Paused() {
		m := systray.AddMenuItem(i18n.T("tray.resumeAll"), "")
		m.Click(func() {
			a.pipe.SetPaused(false)
			a.rebuildMenu()
			a.notifyStatus("pdf-watcher", i18n.T("action.resumed"))
		})
	} else {
		m := systray.AddMenuItem(i18n.T("tray.pauseAll"), "")
		m.Click(func() {
			a.pipe.SetPaused(true)
			a.rebuildMenu()
			a.notifyStatus("pdf-watcher", i18n.T("action.paused"))
		})
	}

	mCfg := systray.AddMenuItem(i18n.T("tray.openConfig"), "")
	mCfg.Click(func() {
		go func() {
			address, err := a.settings.URL(a.cfg)
			if err == nil {
				err = win.OpenFile(address)
			}
			if err != nil {
				a.log.Error("-", "settings", err.Error())
				a.notifyStatus("pdf-watcher", i18n.T("action.openFailed"))
			}
		}()
	})
	mLogs := systray.AddMenuItem(i18n.T("tray.openLogs"), "")
	mLogs.Click(func() {
		if err := win.OpenExplorer(a.cfg.LogsDir()); err != nil {
			a.log.Error("-", "logs", err.Error())
			a.notifyStatus("pdf-watcher", i18n.T("action.openFailed"))
		}
	})

	mHelp := systray.AddMenuItem(i18n.T("tray.help"), "")
	mRaw := mHelp.AddSubMenuItem(i18n.T("tray.rawConfig"), "")
	mRaw.Click(func() {
		if err := win.OpenNotepad(a.cfg.Path()); err != nil {
			a.log.Error("-", "settings", err.Error())
			a.notifyStatus("pdf-watcher", i18n.T("action.openFailed"))
		}
	})
	mGuideZh := mHelp.AddSubMenuItem(i18n.T("tray.openGuideZh"), "")
	mGuideZh.Click(func() { go a.openGuide("zh") })
	mGuideEn := mHelp.AddSubMenuItem(i18n.T("tray.openGuideEn"), "")
	mGuideEn.Click(func() { go a.openGuide("en") })
	mColl := mHelp.AddSubMenuItem(i18n.T("tray.exportCollections"), "")
	mColl.Click(func() { go a.exportCollectionsCSV() })

	mLang := systray.AddMenuItem(i18n.T("tray.language"), "")
	mZh := mLang.AddSubMenuItemCheckbox(i18n.T("tray.lang.zh"), "", i18n.Get() == i18n.ZhCN)
	mEn := mLang.AddSubMenuItemCheckbox(i18n.T("tray.lang.en"), "", i18n.Get() == i18n.En)
	mZh.Click(func() { a.setLang("zh-CN") })
	mEn.Click(func() { a.setLang("en") })

	autoOn := win.AutoStartEnabledReg(config.AppName)
	mAuto := systray.AddMenuItemCheckbox(i18n.T("tray.autoStart"), "", autoOn)
	mAuto.Click(func() { go a.toggleAutoStart() })

	systray.AddSeparator()
	mQuit := systray.AddMenuItem(i18n.T("tray.quit"), "")
	mQuit.Click(func() { systray.Quit() })
}

var publicationYear = regexp.MustCompile(`[12][0-9]{3}`)

func (a *App) showReview(r index.Review) {
	base, err := a.settings.ReviewURL(a.cfg)
	if err != nil {
		a.log.Error(r.Path, "notification", err.Error())
		return
	}
	details := base + "&id=" + url.QueryEscape(r.ID) + "&v=" + url.QueryEscape(r.Revision)
	label, target := i18n.T("review.approve"), ""
	rec := r.Record
	if r.TargetKey != "" {
		label = i18n.T("review.attach")
		target = r.Target.Title
		if r.LookupFamily != "" {
			rec = r.Target
		}
	}
	author := "—"
	if len(rec.Creators) > 0 {
		author = strings.TrimSpace(rec.Creators[0].FirstName + " " + rec.Creators[0].LastName)
	}
	date := publicationYear.FindString(rec.Date)
	if date == "" {
		date = "—"
	}
	source := strings.NewReplacer("crossref", "Crossref", "pubmed", "PubMed", "+ai-id", "", "+", " + ", "unverified", i18n.T("review.unverified")).Replace(rec.Source)
	title := rec.Title
	summary := author + " · " + date + " · " + source
	if target != "" {
		if target == rec.Title {
			title = i18n.T("review.target") + " · " + target
		} else {
			summary += "\n" + i18n.T("review.target") + " · " + target
		}
	}
	if d := r.Destination; d != nil {
		collection := d.Path
		if collection == "" {
			switch {
			case d.Key != "":
				collection = i18n.T("review.collectionKey") + " " + d.Key
			case r.TargetKey != "":
				collection = i18n.T("review.keepCollections")
			default:
				collection = i18n.T("review.unfiled")
			}
		}
		summary += "\n" + i18n.T("review.collection") + " · " + collection
	}
	approveURL := details + "&action=approve"
	if r.Supplement && r.TargetKey == "" {
		approveURL = ""
		summary += "\n" + i18n.T("review.waiting")
	}
	if err = win.ReviewToast(filepath.Base(r.Path), title, summary, label, i18n.T("review.details"), approveURL, details); err != nil {
		a.log.Warn(r.Path, "notification", err.Error())
	}
}

func (a *App) setLang(lang string) {
	if err := a.cfg.Update(func(c *config.Config) { c.UI.Language = lang }); err != nil {
		a.log.Error("-", "language", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.changeFailed"))
		return
	}
	i18n.Set(lang)
	a.rebuildMenu()
}

// openGuide writes embedded READMEs to APPDATA and opens one in Notepad.
// which: "zh" or "en"
func (a *App) openGuide(which string) {
	zhPath, enPath, err := assets.EnsureGuides(a.cfg.Dir())
	if err != nil {
		a.log.Error("-", "guide", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.openFailed"))
		return
	}
	path := enPath
	if which == "zh" {
		path = zhPath
	}
	if err := win.OpenNotepad(path); err != nil {
		a.log.Error("-", "guide", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.openFailed"))
	}
}

func (a *App) persistCollectionID(watchDir, collectionName, collectionID string) {
	_ = a.cfg.Update(func(c *config.Config) {
		for i := range c.WatchDirs {
			if _, ok := config.FindWatchDir([]config.WatchDir{c.WatchDirs[i]}, watchDir); ok {
				wd := &c.WatchDirs[i]
				if wd.CollectionID != "" || (wd.CollectionName != collectionName && !(wd.CollectionName == "" && collectionName == "inbox")) {
					return
				}
				wd.CollectionID, wd.CollectionName = collectionID, collectionName
				return
			}
		}
	})
}

func (a *App) reconcileCollections() error {
	var renames []config.CollRename
	err := a.cfg.Update(func(c *config.Config) {
		var r []config.CollRename
		c.WatchDirs, r = config.ReconcileWatchCollections(c.WatchDirs)
		renames = r
	})
	if err != nil {
		return err
	}
	a.renameCollections(renames)
	return nil
}

func (a *App) renameCollections(renames []config.CollRename) {
	for _, r := range renames {
		if r.CollectionID == "" || r.NewName == "" {
			continue
		}
		if err := a.zc.RenameCollection(r.CollectionID, r.NewName); err != nil {
			a.log.Warn("-", "collection_rename", err.Error())
		} else {
			a.log.Infof("-", "collection_rename", "id=%s name=%s", r.CollectionID, r.NewName)
		}
	}
}

func (a *App) addWatch() {
	dir, err := win.PickFolder(i18n.T("tray.addWatch"))
	if err != nil {
		a.log.Error("-", "watch", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.folderFailed"))
		return
	}
	if dir == "" {
		return
	}
	duplicate := false
	if err := a.cfg.Update(func(c *config.Config) {
		if _, exists := config.FindWatchDir(c.WatchDirs, dir); exists {
			duplicate = true
			return
		}
		for i := range c.WatchDirs {
			if c.WatchDirs[i].Path == "" {
				c.WatchDirs[i] = config.WatchDir{Path: dir, Enable: true}
				return
			}
		}
		c.WatchDirs = append(c.WatchDirs, config.WatchDir{Path: dir, Enable: true})
	}); err != nil {
		a.log.Error(dir, "watch", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.folderFailed"))
		return
	}
	if duplicate {
		a.notifyStatus("pdf-watcher", i18n.T("action.folderExists"))
		return
	}
	if err := a.reconcileCollections(); err != nil {
		a.log.Warn(dir, "collection", err.Error())
	}
	if !a.watch.IsWatching(dir) {
		a.notifyStatus("pdf-watcher", i18n.T("action.folderFailed"))
		return
	}
	a.notifyStatus(i18n.T("action.folderAdded"), dir)
}

func (a *App) setDirEnable(i int, enable bool) {
	path := ""
	if err := a.cfg.Update(func(c *config.Config) {
		if i >= 0 && i < len(c.WatchDirs) {
			path = c.WatchDirs[i].Path
			c.WatchDirs[i].Enable = enable
		}
	}); err != nil {
		a.log.Error(path, "watch", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.folderFailed"))
		return
	}
	if path == "" {
		return
	}
	if err := a.reconcileCollections(); err != nil {
		a.log.Warn(path, "collection", err.Error())
	}
	key := "action.folderPaused"
	if enable {
		if !a.watch.IsWatching(path) {
			a.notifyStatus("pdf-watcher", i18n.T("action.folderFailed"))
			return
		}
		key = "action.folderResumed"
	}
	a.notifyStatus(i18n.T(key), path)
}

func (a *App) removeDir(i int) {
	path := ""
	if err := a.cfg.Update(func(c *config.Config) {
		if i >= 0 && i < len(c.WatchDirs) {
			path = c.WatchDirs[i].Path
			c.WatchDirs = append(c.WatchDirs[:i], c.WatchDirs[i+1:]...)
		}
	}); err != nil {
		a.log.Error(path, "watch", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.folderFailed"))
		return
	}
	if path == "" {
		return
	}
	if err := a.reconcileCollections(); err != nil {
		a.log.Warn(path, "collection", err.Error())
	}
	a.notifyStatus(i18n.T("action.folderRemoved"), path)
}

func (a *App) exportCollectionsCSV() {
	fail := func(err error) {
		a.log.Error("-", "collections", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.exportFailed"))
	}
	if _, err := a.zc.Probe(); err != nil {
		fail(fmt.Errorf("Zotero unavailable: %w", err))
		return
	}
	cols, err := a.zc.ListCollectionsParsed()
	if err != nil {
		fail(err)
		return
	}
	byKey := make(map[string]zotero.Collection, len(cols))
	for _, c := range cols {
		byKey[c.Key] = c
	}
	pathFn := func(c zotero.Collection) string {
		parts := []string{c.Name}
		seen := map[string]bool{c.Key: true}
		p := c.Parent
		for p != "" && !seen[p] {
			seen[p] = true
			parent, ok := byKey[p]
			if !ok {
				break
			}
			parts = append([]string{parent.Name}, parts...)
			p = parent.Parent
		}
		return strings.Join(parts, "/")
	}

	outPath := filepath.Join(a.cfg.Dir(), "zotero-collections.csv")
	f, err := os.Create(outPath)
	if err != nil {
		fail(err)
		return
	}
	// UTF-8 BOM so Excel on Chinese Windows shows Chinese correctly.
	if _, err := f.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		_ = f.Close()
		fail(err)
		return
	}
	w := csv.NewWriter(f)
	_ = w.Write([]string{"path", "name", "key", "parentKey"})
	for _, c := range cols {
		_ = w.Write([]string{pathFn(c), c.Name, c.Key, c.Parent})
	}
	w.Flush()
	cerr := w.Error()
	closeErr := f.Close()
	if cerr != nil {
		fail(cerr)
		return
	}
	if closeErr != nil {
		fail(closeErr)
		return
	}
	a.log.Infof("-", "collections", "exported=%s count=%d", outPath, len(cols))
	if err := win.OpenFile(outPath); err != nil {
		fail(err)
	}
}

func (a *App) watchConfigFile() {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		a.log.Error(a.cfg.Path(), "config", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.configFailed"))
		return
	}
	if err := w.Add(filepath.Dir(a.cfg.Path())); err != nil {
		a.log.Error(a.cfg.Path(), "config", err.Error())
		a.notifyStatus("pdf-watcher", i18n.T("action.configFailed"))
		_ = w.Close()
		return
	}
	deb := config.Debounce(400*time.Millisecond, func() {
		if err := a.cfg.ReloadFromDisk(); err != nil {
			a.log.Error(a.cfg.Path(), "config", err.Error())
			a.notifyStatus("pdf-watcher", i18n.T("action.configFailed"))
		}
	})
	for {
		select {
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			if strings.EqualFold(filepath.Clean(ev.Name), filepath.Clean(a.cfg.Path())) {
				deb()
			}
		case <-w.Errors:
		}
	}
}
