package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

var notifyMu sync.Mutex
var lastNotify time.Time

func notifyThrottled(title, message string) {
	notifyMu.Lock()
	if time.Since(lastNotify) < 30*time.Second {
		notifyMu.Unlock()
		return
	}
	lastNotify = time.Now()
	notifyMu.Unlock()
	systemNotify(title, message)
}

func sanitizeNotifyText(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 240 {
		s = s[:240] + "…"
	}
	return strings.TrimSpace(s)
}

// buildNotifyCommand 构造跨平台通知命令。
// 安全原则：用户/上游可控的 title 与 message 绝不拼入脚本源码字符串（避免 PowerShell/AppleScript 注入），
// 而是通过 argv 或环境变量作为纯数据传入固定脚本。
func buildNotifyCommand(goos, title, message string) (name string, args []string, extraEnv []string) {
	title = sanitizeNotifyText(title)
	message = sanitizeNotifyText(message)
	switch goos {
	case "darwin":
		return "osascript", []string{
			"-e", "on run argv",
			"-e", "display notification (item 1 of argv) with title (item 2 of argv)",
			"-e", "end run",
			"--", message, title,
		}, nil
	case "linux":
		return "notify-send", []string{"--", title, message}, nil
	case "windows":
		// 固定脚本仅读取环境变量作为字符串，不执行任何插值；使用非阻塞托盘气球提示替代模态 MessageBox。
		const psScript = `Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing; ` +
			`$n = New-Object System.Windows.Forms.NotifyIcon; ` +
			`$n.Icon = [System.Drawing.SystemIcons]::Information; ` +
			`$n.Visible = $true; ` +
			`$n.ShowBalloonTip(5000, $env:RELAY_NOTIFY_TITLE, $env:RELAY_NOTIFY_MSG, [System.Windows.Forms.ToolTipIcon]::Info); ` +
			`Start-Sleep -Seconds 6; $n.Dispose()`
		return "powershell", []string{"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", psScript}, []string{
			"RELAY_NOTIFY_TITLE=" + title,
			"RELAY_NOTIFY_MSG=" + message,
		}
	default:
		return "", nil, nil
	}
}

// 跨平台系统通知：macOS 用 osascript argv，Linux 用 notify-send，Windows 用环境变量传参的非阻塞气球提示。
func systemNotify(title, message string) {
	name, args, extraEnv := buildNotifyCommand(goruntime.GOOS, title, message)
	if name == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		if len(extraEnv) > 0 {
			cmd.Env = append(os.Environ(), extraEnv...)
		}
		_ = cmd.Run()
	}()
}

type UpdateInfo struct {
	Current         string            `json:"current"`
	Latest          string            `json:"latest,omitempty"`
	UpdateAvailable bool              `json:"updateAvailable,omitempty"`
	HasUpdate       bool              `json:"hasUpdate"`
	Notes           string            `json:"notes,omitempty"`
	PublishedAt     string            `json:"publishedAt,omitempty"`
	Downloads       map[string]string `json:"downloads,omitempty"`
	Error           string            `json:"error,omitempty"`
	CheckedAt       string            `json:"checkedAt"`
}

func (a *App) CheckUpdate() string { return toJSON(a.checkUpdate(false)) }

// mergeUpdateDownloads 同时兼容 downloads（macArm/macIntel/win/linux）与 assets（darwin-arm64/darwin-x64/win-x64/linux-x64）。
func mergeUpdateDownloads(downloads, assets map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range downloads {
		if strings.TrimSpace(v) != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	aliasMap := map[string]string{
		"darwin-arm64": "macArm",
		"darwin-amd64": "macIntel",
		"darwin-x64":   "macIntel",
		"win-x64":      "win",
		"windows-x64":  "win",
		"windows-amd64": "win",
		"linux-x64":    "linux",
		"linux-amd64":  "linux",
	}
	for k, v := range assets {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		key := k
		if mapped, ok := aliasMap[strings.ToLower(k)]; ok {
			key = mapped
		}
		if out[key] == "" {
			out[key] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *App) checkUpdate(emit bool) UpdateInfo {
	info := UpdateInfo{Current: appVersion, CheckedAt: time.Now().Format(time.RFC3339)}
	cfg := a.configSnapshot()
	url := cfg.UpdateURL
	if url == "" {
		url = defaultUpdateURL
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		info.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return info
	}
	var feed struct {
		Version     string            `json:"version"`
		Notes       string            `json:"notes"`
		PublishedAt string            `json:"publishedAt"`
		Downloads   map[string]string `json:"downloads"`
		Assets      map[string]string `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&feed); err != nil {
		info.Error = err.Error()
		return info
	}
	info.Latest = feed.Version
	info.Notes = feed.Notes
	info.PublishedAt = feed.PublishedAt
	info.Downloads = mergeUpdateDownloads(feed.Downloads, feed.Assets)
	info.UpdateAvailable = newerVersion(feed.Version, appVersion)
	info.HasUpdate = info.UpdateAvailable
	if emit && info.HasUpdate && a.ctx != nil {
		systemNotify("Relay 有新版本", feed.Version+" 可用")
		runtime.EventsEmit(a.ctx, "update:available", info)
	}
	return info
}

// 启动后定期检查更新；失败静默，不影响主流程。
func (a *App) startUpdateChecker() {
	go func() {
		time.Sleep(30 * time.Second)
		a.checkUpdate(true)
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			a.checkUpdate(true)
		}
	}()
}

func newerVersion(latest, current string) bool {
	parse := func(s string) []int {
		parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(s), "v"), ".")
		out := make([]int, 0, len(parts))
		for _, p := range parts {
			n, _ := strconv.Atoi(p)
			out = append(out, n)
		}
		return out
	}
	a, b := parse(latest), parse(current)
	for i := 0; i < 3; i++ {
		av, bv := 0, 0
		if i < len(a) {
			av = a[i]
		}
		if i < len(b) {
			bv = b[i]
		}
		if av != bv {
			return av > bv
		}
	}
	return false
}
