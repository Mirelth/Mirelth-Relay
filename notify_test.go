package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildNotifyCommandPreventsInjection(t *testing.T) {
	payload := `$(calc.exe) ` + "`whoami`" + ` "; rm -rf /; "` + "\x00\nline2"

	// Windows: 脚本本身必须是常量，恶意载荷不得出现在命令行参数中，只能走环境变量
	name, args, env := buildNotifyCommand("windows", "Relay 网关", payload)
	if name != "powershell" {
		t.Fatalf("windows cmd = %q", name)
	}
	for _, a := range args {
		if strings.Contains(a, "calc.exe") || strings.Contains(a, "whoami") || strings.Contains(a, "rm -rf") {
			t.Fatalf("windows powershell args interpolated untrusted input: %q", a)
		}
	}
	if len(env) != 2 || !strings.HasPrefix(env[1], "RELAY_NOTIFY_MSG=") {
		t.Fatalf("windows extraEnv unexpected: %v", env)
	}
	if strings.Contains(env[1], "\x00") || strings.Contains(env[1], "\n") {
		t.Fatalf("windows env should strip NUL and newlines: %q", env[1])
	}

	// macOS: 使用 on run argv，载荷只能出现在 -- 之后
	name, args, _ = buildNotifyCommand("darwin", "Relay", payload)
	if name != "osascript" {
		t.Fatalf("darwin cmd = %q", name)
	}
	sepIdx := -1
	for i, a := range args {
		if a == "--" {
			sepIdx = i
			break
		}
		if strings.Contains(a, "calc.exe") {
			t.Fatalf("darwin AppleScript interpolated untrusted input: %q", a)
		}
	}
	if sepIdx < 0 || sepIdx+2 >= len(args) {
		t.Fatalf("darwin missing -- argv separator: %v", args)
	}

	// Linux: 必须使用 -- 阻止参数注入
	name, args, _ = buildNotifyCommand("linux", "-u critical", payload)
	if name != "notify-send" || len(args) != 3 || args[0] != "--" {
		t.Fatalf("linux args unexpected: %q %v", name, args)
	}
}

func TestCheckUpdateSupportsDownloadsAndAssetsSchema(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/assets" {
			_, _ = fmt.Fprint(w, `{"version":"9.9.9","notes":"asset schema","assets":{"darwin-arm64":"https://ex/mac.dmg","win-x64":"https://ex/win.exe","linux-x64":"https://ex/linux.AppImage"}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"version":"9.9.8","notes":"downloads schema","downloads":{"macArm":"https://ex/m.dmg","win":"https://ex/w.exe"}}`)
	}))
	defer srv.Close()

	cfg := defaultConfig()
	cfg.UpdateURL = srv.URL + "/assets"
	app := &App{cfg: cfg}
	info := app.checkUpdate(false)
	if !info.HasUpdate || info.Latest != "9.9.9" {
		t.Fatalf("expected update from assets schema: %+v", info)
	}
	if info.Downloads["macArm"] != "https://ex/mac.dmg" || info.Downloads["win"] != "https://ex/win.exe" || info.Downloads["linux"] != "https://ex/linux.AppImage" {
		t.Fatalf("assets did not normalize to downloads: %+v", info.Downloads)
	}

	cfg2 := defaultConfig()
	cfg2.UpdateURL = srv.URL + "/downloads"
	app2 := &App{cfg: cfg2}
	info2 := app2.checkUpdate(false)
	if !info2.HasUpdate || info2.Downloads["macArm"] != "https://ex/m.dmg" || info2.Downloads["win"] != "https://ex/w.exe" {
		t.Fatalf("downloads schema failed: %+v", info2)
	}
}
