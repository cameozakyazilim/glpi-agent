package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxLogFileSize = 5 * 1024 * 1024 // 5 MiB

// Logger writes timestamped log lines to a rotating file and optionally to stdout.
type Logger struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	console bool
}

// NewLogger creates a Logger writing to path (if non-empty) and optionally to stdout.
func NewLogger(path string, console bool) *Logger {
	l := &Logger{
		path:    path,
		console: console,
	}
	if path != "" {
		_ = l.openFile()
	}
	return l
}

func (l *Logger) openFile() error {
	if l.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	l.file = f
	return nil
}

func (l *Logger) rotateIfNeeded() {
	if l.file == nil || l.path == "" {
		return
	}
	info, err := l.file.Stat()
	if err != nil || info.Size() < maxLogFileSize {
		return
	}
	_ = l.file.Close()
	l.file = nil
	oldPath := l.path + ".old"
	_ = os.Remove(oldPath)
	_ = os.Rename(l.path, oldPath)
	_ = l.openFile()
}

func (l *Logger) logf(level, format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()

	msg := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("[%s][%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), level, msg)

	if l.file != nil {
		l.rotateIfNeeded()
		if l.file != nil {
			_, _ = io.WriteString(l.file, line)
		}
	}
	if l.console {
		_, _ = io.WriteString(os.Stdout, line)
	}
}

func (l *Logger) Info(format string, args ...any) {
	l.logf("info", format, args...)
}

func (l *Logger) Warn(format string, args ...any) {
	l.logf("warn", format, args...)
}

func (l *Logger) Error(format string, args ...any) {
	l.logf("error", format, args...)
}

func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}
