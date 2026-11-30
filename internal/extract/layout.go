package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"pdf-watcher/internal/win"
)

// LayoutPage uses a locally installed Poppler for difficult first pages.
func LayoutPage(path string) (string, error) {
	data, err := readPage(path, "pdftotext", 256<<10, "-layout", "-enc", "UTF-8")
	return strings.TrimSpace(string(data)), err
}

func readPage(path, program string, limit int, args ...string) ([]byte, error) {
	tool, err := exec.LookPath(program)
	if err != nil {
		return nil, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args = append(args, "-f", "1", "-l", "1", path, "-")
	cmd := exec.CommandContext(ctx, tool, args...)
	win.HideConsole(cmd)
	output := pageBuffer{limit: limit}
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w", program, err)
	}
	return output.text.Bytes(), nil
}

type pageBuffer struct {
	text  bytes.Buffer
	limit int
}

func (b *pageBuffer) Write(p []byte) (int, error) {
	if b.text.Len()+len(p) > b.limit {
		return 0, errors.New("first-page output exceeds limit")
	}
	return b.text.Write(p)
}
