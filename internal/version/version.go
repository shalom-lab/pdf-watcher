package version

// Version is the release shown in Help. Keep in sync with winres/winres.json.
// CI may override with: -ldflags="-X pdf-watcher/internal/version.Version=1.2.3"
var Version = "0.5.1"
