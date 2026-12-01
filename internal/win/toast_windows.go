//go:build windows

package win

import (
	"bytes"
	"context"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func ReviewToast(title, description, target, approveLabel, detailsLabel, approveURL, detailsURL string) error {
	escape := func(s string) string { var b bytes.Buffer; xml.EscapeText(&b, []byte(s)); return b.String() }
	approve := ""
	if approveURL != "" {
		approve = `<action activationType="protocol" content="` + escape(approveLabel) + `" arguments="` + escape(approveURL) + `"/>`
	}
	message := `<toast activationType="protocol" launch="` + escape(detailsURL) + `"><visual><binding template="ToastGeneric"><text>` + escape(title) + `</text><text>` + escape(description) + `</text><text>` + escape(target) + `</text></binding></visual><actions>` + approve + `<action activationType="protocol" content="` + escape(detailsLabel) + `" arguments="` + escape(detailsURL) + `"/></actions></toast>`
	return showToast(message)
}

func StatusToast(title, description, openURL string) error {
	return showToast(statusToastXML(title, description, openURL))
}

func statusToastXML(title, description, openURL string) string {
	escape := func(s string) string { var b bytes.Buffer; xml.EscapeText(&b, []byte(s)); return b.String() }
	launch := ""
	if openURL != "" {
		launch = ` activationType="protocol" launch="` + escape(openURL) + `"`
	}
	return `<toast` + launch + `><visual><binding template="ToastGeneric"><text>` + escape(title) + `</text><text>` + escape(description) + `</text></binding></visual></toast>`
}

func ShowStartupError(err error) {
	message, _ := windows.UTF16PtrFromString("pdf-watcher could not start / 启动失败\n\n" + err.Error())
	title, _ := windows.UTF16PtrFromString("pdf-watcher")
	_, _ = windows.MessageBox(0, message, title, windows.MB_OK|windows.MB_ICONERROR)
}

func showToast(message string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\AppUserModelId\pdf-watcher.Tray`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	err = key.SetStringValue("DisplayName", "pdf-watcher")
	key.Close()
	if err != nil {
		return err
	}
	// All document-derived data travels on stdin, never in the script.
	const script = `$ErrorActionPreference='Stop'
[Console]::InputEncoding=[Text.UTF8Encoding]::new($false)
$null=[Windows.UI.Notifications.ToastNotificationManager,Windows.UI.Notifications,ContentType=WindowsRuntime]
$null=[Windows.Data.Xml.Dom.XmlDocument,Windows.Data.Xml.Dom.XmlDocument,ContentType=WindowsRuntime]
$doc=[Windows.Data.Xml.Dom.XmlDocument]::new()
$doc.LoadXml([Console]::In.ReadToEnd())
$toast=[Windows.UI.Notifications.ToastNotification,Windows.UI.Notifications,ContentType=WindowsRuntime]::new($doc)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('pdf-watcher.Tray').Show($toast)`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script)
	HideConsole(cmd)
	cmd.Stdin = strings.NewReader(message)
	return cmd.Run()
}
