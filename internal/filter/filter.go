package filter

import (
	"path/filepath"
	"strings"
)

var blacklistDirs = map[string]struct{}{
	".nutstore": {}, "$recycle.bin": {}, "system volume information": {},
}

func ShouldProcess(path string, extraIgnore []string) bool {
	if path == "" {
		return false
	}
	base := filepath.Base(path)
	if base == "" || base == "." || base == ".." {
		return false
	}
	if strings.HasPrefix(base, ".") {
		return false
	}
	if strings.HasPrefix(base, "#") || strings.HasPrefix(base, "~$") {
		return false
	}
	if !IsAllowedExt(base) && !IsZip(base) {
		return false
	}
	parts := splitPath(path)
	for _, p := range parts {
		pl := strings.ToLower(p)
		if strings.HasPrefix(p, ".") {
			return false
		}
		if _, ok := blacklistDirs[pl]; ok {
			return false
		}
		if strings.Contains(p, "(冲突)") || strings.Contains(p, "冲突副本") ||
			strings.Contains(pl, "nsconflict") {
			return false
		}
		for _, ig := range extraIgnore {
			if ig != "" && strings.EqualFold(p, ig) {
				return false
			}
		}
	}
	return true
}

func IsAllowedExt(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".pdf" || ext == ".docx"
}

func IsZip(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".zip")
}

func splitPath(path string) []string {
	path = strings.ReplaceAll(path, "/", string(filepath.Separator))
	var out []string
	for _, p := range strings.Split(path, string(filepath.Separator)) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
