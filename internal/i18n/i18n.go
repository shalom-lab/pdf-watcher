package i18n

import (
	"strings"
	"sync"
)

type Lang string

const (
	ZhCN Lang = "zh-CN"
	En   Lang = "en"
)

var (
	mu      sync.RWMutex
	current = En
)

var en = map[string]string{
	"tray.review":            "Pending review",
	"review.approve":         "Confirm import",
	"review.details":         "View details",
	"review.unverified":      "Unverified",
	"review.target":          "Target paper",
	"review.collection":      "Collection",
	"review.collectionKey":   "Key",
	"review.keepCollections": "Keep existing collections",
	"review.unfiled":         "Unfiled Items",
	"review.waiting":         "Waiting for the main paper",
	"review.attach":          "Attach to existing item",
	"tray.tooltip":           "pdf-watcher → Zotero",
	"tray.tooltip.down":      "pdf-watcher — Zotero offline",
	"tray.tooltip.paused":    "pdf-watcher — paused",
	"tray.zotero.ok":         "Zotero: connected",
	"tray.zotero.down":       "Zotero: offline",
	"tray.watching":          "Watching: %d",
	"tray.aiMissing":         "Model not configured",
	"startup.ready":          "pdf-watcher is running",
	"startup.watching":       "Watching %d folders. Click to open Settings.",
	"startup.noFolders":      "No folders watched. Click to check paths or add one.",
	"startup.noAI":           "Set up a model and API key before importing.",
	"startup.noZotero":       "Zotero is offline; files will wait in memory.",
	"action.resumed":         "Watching resumed",
	"action.paused":          "Watching paused",
	"action.folderAdded":     "Folder added",
	"action.folderRemoved":   "Folder removed",
	"action.folderPaused":    "Folder paused",
	"action.folderResumed":   "Folder resumed",
	"action.folderExists":    "This folder is already in the list",
	"action.folderFailed":    "Folder change failed. Check the logs.",
	"action.autostartOn":     "Autostart enabled",
	"action.autostartOff":    "Autostart disabled",
	"action.autostartFailed": "Could not change autostart. Check the logs.",
	"action.openFailed":      "Could not open it. Check the logs.",
	"action.changeFailed":    "Could not save the change. Check the logs.",
	"action.exportFailed":    "Could not export collections. Check the logs.",
	"action.configFailed":    "Configuration reload failed. Check the logs.",
	"tray.addWatch":          "Add folder",
	"tray.watched":           "Folders",
	"tray.pauseDir":          "Pause",
	"tray.resumeDir":         "Resume",
	"tray.removeDir":         "Remove",
	"tray.pauseAll":          "Pause",
	"tray.resumeAll":         "Resume",
	"tray.openConfig":        "Settings",
	"tray.rawConfig":         "Edit YAML",
	"tray.openLogs":          "Logs",
	"tray.help":              "Help",
	"tray.version":           "Version %s",
	"tray.openGuideZh":       "Guide (中文)",
	"tray.openGuideEn":       "Guide (EN)",
	"tray.exportCollections": "Export",
	"tray.autoStart":         "Autostart",
	"tray.language":          "Language",
	"tray.lang.zh":           "中文",
	"tray.lang.en":           "English",
	"tray.quit":              "Quit",
	"tray.emptyWatch":        "(none)",
	"msg.alwaysAllow":        "Please choose Always Allow in the Zotero dialog",
	"msg.denied":             "Zotero write authorization denied",
	"msg.zoteroDown":         "Zotero local API unreachable; queuing",
}

var zh = map[string]string{
	"tray.review":            "待确认",
	"review.approve":         "确认入库",
	"review.details":         "查看详情",
	"review.unverified":      "待核验",
	"review.target":          "目标文献",
	"review.collection":      "目标文集",
	"review.collectionKey":   "文集键",
	"review.keepCollections": "沿用已有条目的文集",
	"review.unfiled":         "未分类",
	"review.waiting":         "等待正文入库",
	"review.attach":          "挂到已有条目",
	"tray.tooltip":           "pdf-watcher → Zotero",
	"tray.tooltip.down":      "pdf-watcher — Zotero 不可用",
	"tray.tooltip.paused":    "pdf-watcher — 已暂停",
	"tray.zotero.ok":         "Zotero：已连接",
	"tray.zotero.down":       "Zotero：不可用",
	"tray.watching":          "监听：%d 个目录",
	"tray.aiMissing":         "模型待配",
	"startup.ready":          "pdf-watcher 已启动",
	"startup.watching":       "正在监听 %d 个目录。点击通知打开设置。",
	"startup.noFolders":      "没有可用的监听目录。点击通知检查路径或添加。",
	"startup.noAI":           "请先配置模型和 API 密钥。",
	"startup.noZotero":       "Zotero 暂不可用，文件会暂存内存队列。",
	"action.resumed":         "已继续监听",
	"action.paused":          "已暂停监听",
	"action.folderAdded":     "目录已添加",
	"action.folderRemoved":   "目录已删除",
	"action.folderPaused":    "目录已暂停",
	"action.folderResumed":   "目录已启用",
	"action.folderExists":    "该目录已在监听列表中",
	"action.folderFailed":    "目录操作失败，请查看日志。",
	"action.autostartOn":     "开机自启已开启",
	"action.autostartOff":    "开机自启已关闭",
	"action.autostartFailed": "开机自启修改失败，请查看日志。",
	"action.openFailed":      "打开失败，请查看日志。",
	"action.changeFailed":    "修改失败，请查看日志。",
	"action.exportFailed":    "导出文集失败，请查看日志。",
	"action.configFailed":    "配置热加载失败，请查看日志。",
	"tray.addWatch":          "添加目录",
	"tray.watched":           "监听目录",
	"tray.pauseDir":          "暂停",
	"tray.resumeDir":         "启用",
	"tray.removeDir":         "删除",
	"tray.pauseAll":          "暂停监听",
	"tray.resumeAll":         "继续监听",
	"tray.openConfig":        "打开设置",
	"tray.rawConfig":         "编辑配置",
	"tray.openLogs":          "打开日志",
	"tray.help":              "帮助",
	"tray.version":           "版本 %s",
	"tray.openGuideZh":       "中文指南",
	"tray.openGuideEn":       "英文指南",
	"tray.exportCollections": "导出文集",
	"tray.autoStart":         "开机自启",
	"tray.language":          "语言",
	"tray.lang.zh":           "中文",
	"tray.lang.en":           "English",
	"tray.quit":              "退出",
	"tray.emptyWatch":        "（无）",
	"msg.alwaysAllow":        "请在 Zotero 弹窗中选择 Always Allow",
	"msg.denied":             "Zotero 写入授权被拒绝",
	"msg.zoteroDown":         "Zotero 本地 API 不可用，任务已排队",
}

func Set(lang string) {
	mu.Lock()
	defer mu.Unlock()
	current = Resolve(lang)
}

func Get() Lang {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

func Resolve(lang string) Lang {
	l := strings.TrimSpace(lang)
	switch {
	case l == "" || strings.EqualFold(l, "auto"):
		return detectSystem()
	case strings.HasPrefix(strings.ToLower(l), "zh"):
		return ZhCN
	default:
		return En
	}
}

func detectSystem() Lang {
	// Overridden on Windows via SetFromWindowsUI; default en.
	return En
}

func SetSystemLang(lang Lang) {
	mu.Lock()
	defer mu.Unlock()
	if current == En || current == ZhCN {
		// only used at startup before config language applied
	}
	_ = lang
}

func ApplyConfigOrSystem(cfgLang string, system Lang) {
	mu.Lock()
	defer mu.Unlock()
	if strings.TrimSpace(cfgLang) == "" {
		current = system
		return
	}
	current = Resolve(cfgLang)
}

func T(key string) string {
	mu.RLock()
	lang := current
	mu.RUnlock()
	if lang == ZhCN {
		if v, ok := zh[key]; ok {
			return v
		}
	}
	if v, ok := en[key]; ok {
		return v
	}
	return key
}
