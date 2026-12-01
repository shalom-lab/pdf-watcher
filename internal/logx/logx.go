package logx

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Logger struct {
	mu            sync.Mutex
	dir           string
	day           string
	f             *os.File
	retentionDays int
}

type Entry struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Path    string `json:"path"`
	Stage   string `json:"stage"`
	Message string `json:"message"`
}

type TodayLog struct {
	Date    string  `json:"date"`
	Entries []Entry `json:"entries"`
}

func New(dir string, retentionDays int) (*Logger, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	l := &Logger{dir: dir, retentionDays: retentionDays}
	if err := l.rotate(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Logger) rotate() error {
	now := time.Now()
	day := now.Format("2006-01-02")
	if l.f != nil && l.day == day {
		return nil
	}
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
	path := filepath.Join(l.dir, day+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	l.f = f
	l.day = day
	if err := l.prune(now); err != nil {
		_, _ = fmt.Fprintf(l.f, "%s\tWARN\t-\tlog_retention\t%s\n", now.Format("2006-01-02 15:04:05"), clean(err.Error()))
	}
	return nil
}

func clean(s string) string {
	return strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(s)
}

// Retain whole local calendar days, including today. Zero disables pruning.
func (l *Logger) prune(now time.Time) error {
	if l.retentionDays <= 0 {
		return nil
	}
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return err
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	cutoff := today.AddDate(0, 0, 1-l.retentionDays)
	var first error
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || len(name) != len("2006-01-02.log") || !strings.HasSuffix(name, ".log") {
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", strings.TrimSuffix(name, ".log"), now.Location())
		if err != nil || day.Format("2006-01-02.log") != name || !day.Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(l.dir, name)); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (l *Logger) SetRetentionDays(days int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if days == l.retentionDays {
		return nil
	}
	l.retentionDays = days
	return l.prune(time.Now())
}

// Today returns a bounded view of the current day's log for the local settings UI.
func (l *Logger) Today(limit int) (TodayLog, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.rotate(); err != nil {
		return TodayLog{}, err
	}
	result := TodayLog{Date: l.day, Entries: []Entry{}}
	f, err := os.Open(filepath.Join(l.dir, l.day+".log"))
	if err != nil {
		return result, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return result, err
	}
	const maxBytes int64 = 256 << 10
	start := stat.Size() - maxBytes
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return result, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return result, err
	}
	if start > 0 {
		firstEnd := bytes.IndexByte(data, '\n')
		if firstEnd < 0 {
			return result, nil
		}
		data = data[firstEnd+1:]
	}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		parts := strings.SplitN(string(line), "\t", 5)
		if len(parts) != 5 {
			continue
		}
		result.Entries = append(result.Entries, Entry{Time: parts[0], Level: parts[1], Path: parts[2], Stage: parts[3], Message: parts[4]})
	}
	if limit > 0 && len(result.Entries) > limit {
		result.Entries = result.Entries[len(result.Entries)-limit:]
	}
	return result, nil
}

func (l *Logger) log(level, path, stage, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.rotate()
	line := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\n",
		time.Now().Format("2006-01-02 15:04:05"),
		clean(level), clean(path), clean(stage), clean(msg))
	if l.f != nil {
		_, _ = l.f.WriteString(line)
	}
}

func (l *Logger) Info(path, stage, msg string)  { l.log("INFO", path, stage, msg) }
func (l *Logger) Warn(path, stage, msg string)  { l.log("WARN", path, stage, msg) }
func (l *Logger) Error(path, stage, msg string) { l.log("ERROR", path, stage, msg) }

func (l *Logger) Infof(path, stage, format string, args ...any) {
	l.Info(path, stage, fmt.Sprintf(format, args...))
}
func (l *Logger) Warnf(path, stage, format string, args ...any) {
	l.Warn(path, stage, fmt.Sprintf(format, args...))
}
func (l *Logger) Errorf(path, stage, format string, args ...any) {
	l.Error(path, stage, fmt.Sprintf(format, args...))
}

func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		err := l.f.Close()
		l.f = nil
		return err
	}
	return nil
}
