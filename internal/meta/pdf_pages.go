package meta

import (
	"fmt"
	"os"

	"github.com/pdfcpu/pdfcpu/pkg/api"
)

// preparePDF returns the path AI should upload. When maxPages > 0 it writes a
// temporary PDF with only the leading pages; caller must run cleanup.
// Never substitute the original when the user limited the upload range.
func preparePDF(path string, maxPages int) (upload string, cleanup func(), err error) {
	cleanup = func() {}
	if maxPages == 0 {
		return path, cleanup, nil
	}
	if maxPages < 0 || path == "" {
		return "", cleanup, fmt.Errorf("invalid PDF upload range or path")
	}
	tmp, err := os.CreateTemp("", "pdf-watcher-p"+fmt.Sprint(maxPages)+"-*.pdf")
	if err != nil {
		return "", cleanup, err
	}
	out := tmp.Name()
	if err = tmp.Close(); err == nil {
		err = api.TrimFile(path, out, []string{fmt.Sprintf("1-%d", maxPages)}, nil)
	}
	if err != nil {
		_ = os.Remove(out)
		return "", cleanup, fmt.Errorf("cannot limit PDF to first %d pages: %w", maxPages, err)
	}
	return out, func() { _ = os.Remove(out) }, nil
}
