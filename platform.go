package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// appDataDir 返回跨平台的用户配置应用数据目录：
// Windows -> %APPDATA% (或 ~/AppData/Roaming)
// macOS   -> ~/Library/Application Support
// Linux   -> $XDG_CONFIG_HOME (或 ~/.config)
func appDataDir() string {
	home := homeDir()
	switch runtime.GOOS {
	case "windows":
		if v := os.Getenv("APPDATA"); v != "" && os.Getenv("HOME") == "" {
			return v
		}
		return filepath.Join(home, "AppData", "Roaming")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support")
	default:
		if v := os.Getenv("XDG_CONFIG_HOME"); v != "" && os.Getenv("HOME") == "" {
			return v
		}
		return filepath.Join(home, ".config")
	}
}

// localAppDataDir 返回跨平台的本地应用数据目录：
// Windows -> %LOCALAPPDATA% (或 ~/AppData/Local)
// macOS   -> ~/Library/Application Support
// Linux   -> $XDG_DATA_HOME (或 ~/.local/share)
func localAppDataDir() string {
	home := homeDir()
	switch runtime.GOOS {
	case "windows":
		if v := os.Getenv("LOCALAPPDATA"); v != "" && os.Getenv("HOME") == "" {
			return v
		}
		return filepath.Join(home, "AppData", "Local")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support")
	default:
		if v := os.Getenv("XDG_DATA_HOME"); v != "" && os.Getenv("HOME") == "" {
			return v
		}
		return filepath.Join(home, ".local", "share")
	}
}

// desktopAppPaths 根据当前平台展开桌面端应用本体探测路径。
func desktopAppPaths(macApps, winExes []string) []string {
	switch runtime.GOOS {
	case "darwin":
		return appPaths(macApps...)
	case "windows":
		home := homeDir()
		roots := []string{
			filepath.Join(localAppDataDir(), "Programs"),
			localAppDataDir(),
			appDataDir(),
		}
		if os.Getenv("HOME") == "" {
			for _, envKey := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
				if v := os.Getenv(envKey); v != "" {
					roots = append(roots, v)
				}
			}
		}
		out := []string{}
		seen := map[string]bool{}
		add := func(p string) {
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
		for _, rel := range winExes {
			norm := filepath.FromSlash(rel)
			for _, root := range roots {
				add(filepath.Join(root, norm))
			}
			// 兼容桌面快捷方式与开始菜单快捷方式
			base := strings.TrimSuffix(filepath.Base(norm), filepath.Ext(norm))
			add(filepath.Join(home, "Desktop", base+".lnk"))
			add(filepath.Join(appDataDir(), "Microsoft", "Windows", "Start Menu", "Programs", base+".lnk"))
		}
		return out
	default:
		home := homeDir()
		out := []string{}
		for _, rel := range winExes {
			base := strings.ToLower(strings.TrimSuffix(filepath.Base(filepath.FromSlash(rel)), filepath.Ext(rel)))
			base = strings.ReplaceAll(base, " ", "-")
			out = append(out,
				filepath.Join("/usr/bin", base),
				filepath.Join("/usr/local/bin", base),
				filepath.Join("/opt", base, base),
				filepath.Join(home, ".local/share/applications", base+".desktop"),
			)
		}
		return out
	}
}

// readAppVersion 从应用安装路径中尽量读取版本号（macOS Info.plist / Windows Electron package.json）。
func readAppVersion(candidates ...string) string {
	for _, p := range candidates {
		if p == "" || !exists(p) {
			continue
		}
		if runtime.GOOS == "darwin" || strings.HasSuffix(p, ".app") {
			if v := readAppBundleVersion(p); v != "" {
				return v
			}
			continue
		}
		dir := p
		if !isDir(dir) {
			dir = filepath.Dir(dir)
		}
		for _, rel := range []string{
			filepath.Join("resources", "app", "package.json"),
			filepath.Join("resources", "app.asar.unpacked", "package.json"),
			"package.json",
		} {
			if obj := readJSON(filepath.Join(dir, rel)); obj != nil {
				if v := strOf(obj["version"]); v != "" {
					return v
				}
			}
		}
	}
	return ""
}

// decodeEncodedProjectDir 还原 Claude Code / Qoder 等编码后的项目目录名：
//   - Unix:    -Users-new-proj  -> /Users/new/proj
//   - Windows: C--Users-new-proj -> C:/Users/new/proj
func decodeEncodedProjectDir(name string) string {
	if name == "" {
		return ""
	}
	if len(name) >= 3 && ((name[0] >= 'A' && name[0] <= 'Z') || (name[0] >= 'a' && name[0] <= 'z')) && strings.HasPrefix(name[1:], "--") {
		drive := strings.ToUpper(name[:1])
		rest := strings.TrimPrefix(name[1:], "--")
		parts := []string{}
		for _, p := range strings.Split(rest, "-") {
			if p != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) == 0 {
			return drive + ":/"
		}
		return drive + ":/" + strings.Join(parts, "/")
	}
	if !strings.HasPrefix(name, "-") {
		return ""
	}
	parts := []string{}
	for _, p := range strings.Split(name, "-") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return "/" + strings.Join(parts, "/")
}

func vscodeUserDir() string {
	home := homeDir()
	switch runtime.GOOS {
	case "windows":
		if os.Getenv("HOME") == "" {
			if v := os.Getenv("APPDATA"); v != "" {
				return filepath.Join(v, "Code", "User")
			}
		}
		return filepath.Join(home, "AppData", "Roaming", "Code", "User")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Code", "User")
	default:
		return filepath.Join(home, ".config", "Code", "User")
	}
}

func zedConfigPath() string {
	home := homeDir()
	if runtime.GOOS == "windows" {
		return filepath.Join(appDataDir(), "Zed", "settings.json")
	}
	p := filepath.Join(home, ".config", "zed", "settings.json")
	if !exists(p) {
		alt := filepath.Join(appDataDir(), "Zed", "settings.json")
		if exists(alt) {
			return alt
		}
	}
	return p
}

func gooseConfigPath() string {
	home := homeDir()
	p := filepath.Join(home, ".config", "goose", "config.yaml")
	if runtime.GOOS == "windows" {
		alt := filepath.Join(appDataDir(), "Block", "goose", "config", "config.yaml")
		if exists(alt) || !exists(p) {
			if exists(filepath.Dir(alt)) {
				return alt
			}
		}
	}
	return p
}
