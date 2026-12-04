package meta

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/pdfcpu/pdfcpu/pkg/api"
)

// preparePDF returns the path AI should upload. When maxPages > 0 it writes a
// temporary PDF with only the leading pages; caller must run cleanup.
// On trim failure it falls back to the original file so recognition still runs.
func preparePDF(path string, maxPages int) (upload string, cleanup func(), err error) {
	cleanup = func() {}
	if maxPages <= 0 || path == "" {
		return path, cleanup, nil
	}
	tmp, err := os.CreateTemp("", "pdf-watcher-p"+fmt.Sprint(maxPages)+"-*.pdf")
	if err != nil {
		return path, cleanup, nil
	}
	out := tmp.Name()
	_ = tmp.Close()
	if err := api.TrimFile(path, out, []string{fmt.Sprintf("1-%d", maxPages)}, nil); err != nil {
		_ = os.Remove(out)
		return path, cleanup, nil
	}
	if filepath.Ext(out) == "" {
		_ = os.Remove(out)
		return path, cleanup, nil
	}
	return out, func() { _ = os.Remove(out) }, nil
}
