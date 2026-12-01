//go:build windows

package main

import (
	"os"

	"pdf-watcher/internal/app"
	"pdf-watcher/internal/config"
	"pdf-watcher/internal/win"
)

func main() {
	release, alreadyRunning, err := win.SingleInstance(config.AppName)
	if err != nil {
		win.ShowStartupError(err)
		os.Exit(1)
	}
	if alreadyRunning {
		_ = win.StatusToast("pdf-watcher", "Already running / 已在运行，请查看任务栏托盘", "")
		os.Exit(0)
	}
	defer release()
	if err := app.Run(); err != nil {
		win.ShowStartupError(err)
		os.Exit(1)
	}
}
