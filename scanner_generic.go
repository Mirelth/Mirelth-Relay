package main

import (
	"path/filepath"
	"strings"
)

// 通用探测位：Claude Code / Codex CLI / Gemini CLI / Cursor。
// 本机没装就自动隐藏，装了无需改代码即可识别。

type genericDef struct {
	id            string
	name          string
	vendor        string
	kind          string
	color         string
	probes        []string
	configPaths   []string
	dataDirs      [][2]string
	skillsDirs    []string
	mcpJSONPaths  []genericMcpSource
	projectDirs   []string
	installProbes []string
	installBins   []string
}

// genericMcpSource 描述「MCP 配置在哪个文件的哪个键下」。
type genericMcpSource struct {
	path string
	root string
}

func genericDefinitions() []genericDef {
	home := homeDir()
	return []genericDef{
		{
			id: "claude-code", name: "Claude Code", vendor: "Anthropic", kind: "cli", color: "#d97706",
			probes:      []string{filepath.Join(home, ".claude"), filepath.Join(home, ".claude.json")},
			installBins: []string{"claude"},
			configPaths: []string{filepath.Join(home, ".claude.json"), filepath.Join(home, ".claude/settings.json")},
			dataDirs: [][2]string{
				{filepath.Join(home, ".claude/projects"), "会话记录"},
				{filepath.Join(home, ".claude/skills"), "技能"},
				{filepath.Join(home, ".claude/plugins"), "插件"},
			},
			skillsDirs:   []string{filepath.Join(home, ".claude/skills")},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(home, ".claude.json"), root: "mcpServers"}},
			projectDirs:  []string{filepath.Join(home, ".claude/projects")},
		},
		{
			id: "codex", name: "Codex CLI", vendor: "OpenAI", kind: "cli", color: "#22c55e",
			probes:      []string{filepath.Join(home, ".codex")},
			installBins: []string{"codex"},
			configPaths: []string{filepath.Join(home, ".codex/config.toml")},
			dataDirs: [][2]string{
				{filepath.Join(home, ".codex/sessions"), "会话记录"},
				{filepath.Join(home, ".codex"), "数据目录"},
			},
		},
		{
			id: "gemini-cli", name: "Gemini CLI", vendor: "Google", kind: "cli", color: "#0ea5e9",
			probes:       []string{filepath.Join(home, ".gemini")},
			installBins:  []string{"gemini"},
			configPaths:  []string{filepath.Join(home, ".gemini/settings.json")},
			dataDirs:     [][2]string{{filepath.Join(home, ".gemini"), "数据目录"}},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(home, ".gemini/settings.json"), root: "mcpServers"}},
		},
		{
			id: "cursor", name: "Cursor", vendor: "Anysphere", kind: "ide", color: "#a3a3a3",
			probes: []string{
				filepath.Join(home, ".cursor"),
				filepath.Join(appDataDir(), "Cursor"),
			},
			installProbes: desktopAppPaths([]string{"Cursor.app"}, []string{"cursor/Cursor.exe", "Cursor/Cursor.exe"}),
			installBins:   []string{"cursor"},
			configPaths:   []string{filepath.Join(home, ".cursor/mcp.json")},
			dataDirs: [][2]string{
				{filepath.Join(home, ".cursor/extensions"), "扩展"},
				{filepath.Join(appDataDir(), "Cursor/User"), "用户数据"},
			},
			skillsDirs:   []string{filepath.Join(home, ".cursor/skills")},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(home, ".cursor/mcp.json"), root: "mcpServers"}},
		},
		{
			id: "kiro", name: "Kiro", vendor: "AWS", kind: "ide", color: "#9333ea",
			probes:        []string{filepath.Join(home, ".kiro"), filepath.Join(appDataDir(), "Kiro")},
			installProbes: desktopAppPaths([]string{"Kiro.app"}, []string{"Kiro/Kiro.exe"}),
			installBins:   []string{"kiro", "kiro-cli"},
			configPaths:   []string{filepath.Join(home, ".kiro/settings/mcp.json")},
			dataDirs: [][2]string{
				{filepath.Join(home, ".kiro"), "配置与技能"},
				{filepath.Join(appDataDir(), "Kiro"), "应用数据"},
			},
			skillsDirs:   []string{filepath.Join(home, ".kiro/skills")},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(home, ".kiro/settings/mcp.json"), root: "mcpServers"}},
		},
		{
			id: "copilot-cli", name: "GitHub Copilot CLI", vendor: "GitHub", kind: "cli", color: "#38bdf8",
			probes:      []string{filepath.Join(home, ".copilot"), filepath.Join(home, ".config/github-copilot")},
			installBins: []string{"copilot", "github-copilot-cli"},
			configPaths: []string{filepath.Join(home, ".copilot/config.json"), filepath.Join(home, ".copilot/mcp-config.json")},
			dataDirs: [][2]string{
				{filepath.Join(home, ".copilot"), "数据目录"},
				{filepath.Join(home, ".config/github-copilot"), "凭证与配置"},
			},
			skillsDirs:   []string{filepath.Join(home, ".copilot/skills")},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(home, ".copilot/mcp-config.json"), root: "mcpServers"}},
		},
		{
			id: "antigravity", name: "Antigravity", vendor: "Google", kind: "ide", color: "#4285f4",
			probes:        []string{filepath.Join(home, ".gemini/antigravity")},
			installProbes: desktopAppPaths([]string{"Antigravity.app"}, []string{"Antigravity/Antigravity.exe"}),
			installBins:   []string{"agy"},
			configPaths:   []string{filepath.Join(home, ".gemini/antigravity/mcp_config.json")},
			dataDirs: [][2]string{
				{filepath.Join(home, ".gemini/antigravity"), "数据目录"},
				{filepath.Join(home, ".agents/skills"), "共享技能"},
			},
			skillsDirs: []string{
				filepath.Join(home, ".agents/skills"),
				filepath.Join(home, ".gemini/antigravity/skills"),
			},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(home, ".gemini/antigravity/mcp_config.json"), root: "mcpServers"}},
		},
		{
			id: "windsurf", name: "Windsurf", vendor: "Codeium", kind: "ide", color: "#06b6d4",
			probes:        []string{filepath.Join(home, ".codeium/windsurf"), filepath.Join(appDataDir(), "Windsurf")},
			installProbes: desktopAppPaths([]string{"Windsurf.app"}, []string{"Windsurf/Windsurf.exe"}),
			installBins:   []string{"windsurf"},
			configPaths:   []string{filepath.Join(home, ".codeium/windsurf/mcp_config.json"), filepath.Join(home, ".codeium/windsurf/settings.json")},
			dataDirs:      [][2]string{{filepath.Join(home, ".codeium/windsurf"), "数据目录"}},
			skillsDirs:    []string{filepath.Join(home, ".codeium/windsurf/skills")},
			mcpJSONPaths:  []genericMcpSource{{path: filepath.Join(home, ".codeium/windsurf/mcp_config.json"), root: "mcpServers"}},
		},
		{
			id: "cline", name: "Cline", vendor: "Cline Bot", kind: "extension", color: "#14b8a6",
			probes:       []string{filepath.Join(vscodeUserDir(), "globalStorage/saoudrizwan.claude-dev")},
			configPaths:  []string{filepath.Join(vscodeUserDir(), "globalStorage/saoudrizwan.claude-dev/settings/cline_mcp_settings.json")},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(vscodeUserDir(), "globalStorage/saoudrizwan.claude-dev/settings/cline_mcp_settings.json"), root: "mcpServers"}},
		},
		{
			id: "roo-code", name: "Roo Code", vendor: "Roo Code", kind: "extension", color: "#8b5cf6",
			probes:       []string{filepath.Join(vscodeUserDir(), "globalStorage/rooveterinaryinc.roo-cline")},
			configPaths:  []string{filepath.Join(vscodeUserDir(), "globalStorage/rooveterinaryinc.roo-cline/settings/mcp_settings.json")},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(vscodeUserDir(), "globalStorage/rooveterinaryinc.roo-cline/settings/mcp_settings.json"), root: "mcpServers"}},
		},
		{
			id: "continue", name: "Continue", vendor: "Continue", kind: "extension", color: "#f43f5e",
			probes:       []string{filepath.Join(home, ".continue")},
			configPaths:  []string{filepath.Join(home, ".continue/config.json")},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(home, ".continue/config.json"), root: "mcpServers"}},
		},
		{
			id: "aider", name: "Aider", vendor: "Aider", kind: "cli", color: "#10b981",
			probes:      []string{filepath.Join(home, ".aider.conf.yml")},
			installBins: []string{"aider"},
			configPaths: []string{filepath.Join(home, ".aider.conf.yml")},
		},
		{
			id: "zed", name: "Zed", vendor: "Zed Industries", kind: "ide", color: "#3b82f6",
			probes:        []string{filepath.Dir(zedConfigPath())},
			installProbes: desktopAppPaths([]string{"Zed.app"}, []string{"Zed/Zed.exe"}),
			installBins:   []string{"zed"},
			configPaths:   []string{zedConfigPath()},
			mcpJSONPaths:  []genericMcpSource{{path: zedConfigPath(), root: "context_servers"}},
		},
		{
			id: "goose", name: "Goose", vendor: "Block", kind: "cli", color: "#eab308",
			probes:      []string{filepath.Dir(gooseConfigPath())},
			installBins: []string{"goose"},
			configPaths: []string{gooseConfigPath()},
		},
		{
			id: "qwen-code", name: "Qwen Code", vendor: "Alibaba", kind: "cli", color: "#7c3aed",
			probes:       []string{filepath.Join(home, ".qwen")},
			installBins:  []string{"qwen"},
			configPaths:  []string{filepath.Join(home, ".qwen/settings.json")},
			mcpJSONPaths: []genericMcpSource{{path: filepath.Join(home, ".qwen/settings.json"), root: "mcpServers"}},
		},
	}
}

type genericScanner struct{ def genericDef }

func (s genericScanner) Meta() ScannerMeta {
	d := s.def
	return ScannerMeta{
		ID: d.id, Name: d.name, Vendor: d.vendor, Kind: d.kind, Color: d.color,
		Probes: d.probes, InstallProbes: d.installProbes, InstallBins: d.installBins,
	}
}

func (s genericScanner) Scan() AgentSnapshot {
	def := s.def
	meta := s.Meta()
	detected := false
	for _, p := range def.probes {
		if exists(p) {
			detected = true
			break
		}
	}
	snap := emptySnapshot(meta, detected)
	if !detected {
		return snap
	}

	// TOML（Codex）不做解析：文件存在即列出，摘要留空——半吊子解析比不解析更容易误导。
	for _, p := range def.configPaths {
		info := ConfigFileInfo{Path: p}
		if strings.HasSuffix(p, ".toml") {
			info.Exists = exists(p)
			snap.Configs = append(snap.Configs, info)
			continue
		}
		raw := readJSON(p)
		if raw != nil {
			info.Exists = true
			info.Summary = redact(raw).(map[string]any)
		}
		snap.Configs = append(snap.Configs, info)
	}

	snap.DataDirs = dataDirs(def.dataDirs)
	for _, d := range def.skillsDirs {
		snap.Skills = append(snap.Skills, skillsFromDir(meta.ID, d, false)...)
	}

	for _, src := range def.mcpJSONPaths {
		raw := readJSON(src.path)
		if raw == nil {
			continue
		}
		var servers any = raw
		if src.root != "" {
			servers = raw[src.root]
		}
		snap.MCPServers = append(snap.MCPServers, mcpFromMap(servers, false)...)
	}

	for _, dir := range def.projectDirs {
		for _, d := range listDirs(dir) {
			if decoded := decodeEncodedProjectDir(filepath.Base(d)); decoded != "" {
				snap.ProjectDirs = append(snap.ProjectDirs, decoded)
			}
		}
	}
	return finalize(snap)
}

func genericScanners() []Scanner {
	defs := genericDefinitions()
	out := make([]Scanner, 0, len(defs))
	for _, d := range defs {
		out = append(out, genericScanner{def: d})
	}
	return out
}
