package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type SkillCopyTarget struct {
	AgentID             string `json:"agentId"`
	AgentName           string `json:"agentName"`
	Color               string `json:"color"`
	SkillsDir           string `json:"skillsDir"`
	Exists              bool   `json:"exists"`
	InstalledSkillCount int    `json:"installedSkillCount"`
	Support             bool   `json:"support"`
	Note                string `json:"note,omitempty"`
}

type SkillCopyResult struct {
	AgentID    string `json:"agentId"`
	AgentName  string `json:"agentName"`
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	BackupPath string `json:"backupPath,omitempty"`
}

type LibraryMCP struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // http | stdio
	Endpoint  string            `json:"endpoint,omitempty"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Enabled   bool              `json:"enabled"`
}

type LibraryState struct {
	SharedMCP          []LibraryMCP `json:"sharedMcp"`
	SharedInstructions string       `json:"sharedInstructions"`
	UpdatedAt          string       `json:"updatedAt,omitempty"`
}

func libraryPath() string { return filepath.Join(configDir(), "library.json") }

func loadLibrary() LibraryState {
	st := LibraryState{SharedMCP: []LibraryMCP{}}
	b, err := os.ReadFile(libraryPath())
	if err != nil {
		return st
	}
	_ = json.Unmarshal(b, &st)
	if st.SharedMCP == nil {
		st.SharedMCP = []LibraryMCP{}
	}
	return st
}

func saveLibrary(st LibraryState) error {
	if st.SharedMCP == nil {
		st.SharedMCP = []LibraryMCP{}
	}
	st.UpdatedAt = time.Now().Format(time.RFC3339)
	if err := os.MkdirAll(configDir(), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(libraryPath(), append(b, '\n'), 0600)
}

func skillTargetDefs() []SkillCopyTarget {
	home := homeDir()
	defs := []struct {
		id, name, color, root, skills string
	}{
		{"claude-code", "Claude Code", "#d97706", filepath.Join(home, ".claude"), filepath.Join(home, ".claude/skills")},
		{"opencode", "OpenCode", "#f97316", filepath.Join(home, ".config/opencode"), filepath.Join(home, ".config/opencode/skills")},
		{"loomy", "Loomy OpenCode", "#06b6d4", filepath.Join(home, ".config/loomy-opencode"), filepath.Join(home, ".config/loomy-opencode/skills")},
		{"zcode", "ZCode", "#6366f1", filepath.Join(home, ".zcode"), filepath.Join(home, ".zcode/skills")},
		{"codebuddy", "CodeBuddy", "#3b82f6", filepath.Join(home, ".codebuddy"), filepath.Join(home, ".codebuddy/skills")},
		{"workbuddy", "WorkBuddy", "#10b981", filepath.Join(home, ".workbuddy"), filepath.Join(home, ".workbuddy/skills")},
		{"qoder", "Qoder", "#f59e0b", filepath.Join(home, ".qoder"), filepath.Join(home, ".qoder/skills")},
		{"cursor", "Cursor", "#a3a3a3", filepath.Join(home, ".cursor"), filepath.Join(home, ".cursor/skills")},
		{"codex", "Codex CLI", "#22c55e", filepath.Join(home, ".codex"), filepath.Join(home, ".codex/skills")},
		{"gemini-cli", "Gemini CLI", "#0ea5e9", filepath.Join(home, ".gemini"), filepath.Join(home, ".gemini/skills")},
		{"windsurf", "Windsurf", "#06b6d4", filepath.Join(home, ".codeium/windsurf"), filepath.Join(home, ".codeium/windsurf/skills")},
		{"kiro", "Kiro", "#9333ea", filepath.Join(home, ".kiro"), filepath.Join(home, ".kiro/skills")},
		{"copilot-cli", "GitHub Copilot CLI", "#38bdf8", filepath.Join(home, ".copilot"), filepath.Join(home, ".copilot/skills")},
		{"antigravity", "Antigravity", "#4285f4", filepath.Join(home, ".agents"), filepath.Join(home, ".agents/skills")},
		{"team-repo", "团队仓库", "#14b8a6", teamRepoDir(), teamSkillsDir()},
	}
	out := make([]SkillCopyTarget, 0, len(defs))
	for _, d := range defs {
		dirExists := exists(d.root) || exists(d.skills)
		out = append(out, SkillCopyTarget{
			AgentID:             d.id,
			AgentName:           d.name,
			Color:               d.color,
			SkillsDir:           d.skills,
			Exists:              dirExists,
			InstalledSkillCount: len(listDirs(d.skills)),
			Support:             true,
		})
	}
	return out
}

func (a *App) ListSkillCopyTargets() string {
	return toJSON(skillTargetDefs())
}

func (a *App) CopySkill(skillID string, agentIDs []string, overwrite bool) string {
	var srcPath, skillName string
	if a.store != nil {
		if skills, err := a.store.ListSkills("", ""); err == nil {
			for _, s := range skills {
				if s.ID == skillID {
					srcPath = s.Source
					skillName = s.Name
					break
				}
			}
		}
	}
	if srcPath == "" && strings.HasPrefix(skillID, "team:") {
		name := strings.TrimPrefix(skillID, "team:")
		cand := filepath.Join(teamSkillsDir(), name+".md")
		if exists(cand) {
			srcPath = cand
			skillName = name
		}
	}
	if srcPath == "" || !exists(srcPath) {
		out := make([]SkillCopyResult, 0, len(agentIDs))
		for _, id := range agentIDs {
			out = append(out, SkillCopyResult{AgentID: id, AgentName: id, OK: false, Message: "未找到源技能路径"})
		}
		return toJSON(out)
	}
	if skillName == "" {
		skillName = strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
	}
	safeName := sanitizeFileSegment(skillName)

	targetsByID := map[string]SkillCopyTarget{}
	for _, t := range skillTargetDefs() {
		targetsByID[t.AgentID] = t
	}
	results := make([]SkillCopyResult, 0, len(agentIDs))
	for _, id := range agentIDs {
		tgt, ok := targetsByID[id]
		if !ok || !tgt.Support {
			results = append(results, SkillCopyResult{AgentID: id, AgentName: id, OK: false, Message: "不支持复制到该目标"})
			continue
		}
		if err := os.MkdirAll(tgt.SkillsDir, 0700); err != nil {
			results = append(results, SkillCopyResult{AgentID: id, AgentName: tgt.AgentName, OK: false, Message: err.Error()})
			continue
		}

		var destPath string
		if id == "team-repo" && !isDir(srcPath) {
			destPath = filepath.Join(tgt.SkillsDir, safeName+".md")
		} else {
			destPath = filepath.Join(tgt.SkillsDir, safeName)
		}

		bak := ""
		if exists(destPath) {
			if !overwrite {
				results = append(results, SkillCopyResult{AgentID: id, AgentName: tgt.AgentName, OK: false, Message: "目标已存在同名技能（未勾选覆盖）"})
				continue
			}
			bak = fmt.Sprintf("%s.agentmgr-bak-%d", destPath, time.Now().UnixMilli())
			if err := os.Rename(destPath, bak); err != nil {
				results = append(results, SkillCopyResult{AgentID: id, AgentName: tgt.AgentName, OK: false, Message: "备份旧技能失败：" + err.Error()})
				continue
			}
		}

		var copyErr error
		if isDir(srcPath) {
			copyErr = copyDirRecursive(srcPath, destPath)
		} else if id == "team-repo" {
			copyErr = copyFile(srcPath, destPath)
		} else {
			if copyErr = os.MkdirAll(destPath, 0700); copyErr == nil {
				copyErr = copyFile(srcPath, filepath.Join(destPath, "SKILL.md"))
			}
		}
		if copyErr != nil {
			results = append(results, SkillCopyResult{AgentID: id, AgentName: tgt.AgentName, OK: false, Message: copyErr.Error(), BackupPath: bak})
			continue
		}
		results = append(results, SkillCopyResult{
			AgentID: id, AgentName: tgt.AgentName, OK: true,
			Message: "已同步到 " + destPath, BackupPath: bak,
		})
	}
	return toJSON(results)
}

func sanitizeFileSegment(s string) string {
	s = strings.TrimSpace(s)
	replacer := strings.NewReplacer("/", "-", "\\", "-", "..", "-", ":", "-", "*", "-", "?", "-", "\"", "-", "<", "-", ">", "-", "|", "-")
	s = replacer.Replace(s)
	if s == "" {
		return "skill"
	}
	return s
}

func copyDirRecursive(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		return copyFile(path, target)
	})
}

// ---------- 统一指令与 MCP 分发 ----------

const (
	managedInstrStart = "<!-- relay:managed:start -->"
	managedInstrEnd   = "<!-- relay:managed:end -->"
)

func upsertManagedBlock(existing, content string) string {
	block := managedInstrStart + "\n" + strings.TrimSpace(content) + "\n" + managedInstrEnd
	sIdx := strings.Index(existing, managedInstrStart)
	eIdx := strings.Index(existing, managedInstrEnd)
	if sIdx >= 0 && eIdx > sIdx {
		before := strings.TrimRight(existing[:sIdx], "\r\n")
		after := strings.TrimLeft(existing[eIdx+len(managedInstrEnd):], "\r\n")
		parts := []string{}
		if before != "" {
			parts = append(parts, before)
		}
		if strings.TrimSpace(content) != "" {
			parts = append(parts, block)
		}
		if after != "" {
			parts = append(parts, after)
		}
		if len(parts) == 0 {
			return ""
		}
		return strings.Join(parts, "\n\n") + "\n"
	}
	if strings.TrimSpace(content) == "" {
		return existing
	}
	if strings.TrimSpace(existing) == "" {
		return block + "\n"
	}
	return strings.TrimRight(existing, "\r\n") + "\n\n" + block + "\n"
}

type instructionTarget struct {
	agentID, agentName, filePath string
}

func instructionTargets() []instructionTarget {
	home := homeDir()
	return []instructionTarget{
		{"claude-code", "Claude Code", filepath.Join(home, ".claude/CLAUDE.md")},
		{"codex", "Codex CLI", filepath.Join(home, ".codex/AGENTS.md")},
		{"gemini-cli", "Gemini CLI", filepath.Join(home, ".gemini/GEMINI.md")},
		{"opencode", "OpenCode", filepath.Join(home, ".config/opencode/AGENTS.md")},
		{"codebuddy", "CodeBuddy", filepath.Join(home, ".codebuddy/CLAUDE.md")},
		{"zcode", "ZCode", filepath.Join(home, ".zcode/CLAUDE.md")},
		{"cursor", "Cursor", filepath.Join(home, ".cursor/rules/relay.mdc")},
		{"windsurf", "Windsurf", filepath.Join(home, ".codeium/windsurf/memories/global_rules.md")},
		{"cline", "Cline", filepath.Join(home, "Documents/Cline/Rules/relay.md")},
		{"roo-code", "Roo Code", filepath.Join(home, ".roo/rules/relay.md")},
		{"continue", "Continue", filepath.Join(home, ".continue/rules/relay.md")},
		{"zed", "Zed", filepath.Join(filepath.Dir(zedConfigPath()), "AGENTS.md")},
		{"goose", "Goose", filepath.Join(filepath.Dir(gooseConfigPath()), ".goosehints")},
		{"qwen-code", "Qwen Code", filepath.Join(home, ".qwen/QWEN.md")},
		{"kiro", "Kiro", filepath.Join(home, ".kiro/steering/relay.md")},
		{"copilot-cli", "GitHub Copilot CLI", filepath.Join(home, ".copilot/copilot-instructions.md")},
		{"antigravity", "Antigravity", filepath.Join(home, ".gemini/GEMINI.md")},
	}
}

func (a *App) GetLibrary() string {
	return toJSON(loadLibrary())
}

func (a *App) SaveLibraryMCP(raw string) string {
	var item LibraryMCP
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error()})
	}
	item.Name = strings.TrimSpace(item.Name)
	if item.Name == "" {
		return toJSON(map[string]any{"ok": false, "error": "MCP 名称不能为空"})
	}
	if item.Transport == "" {
		if item.Endpoint != "" {
			item.Transport = "http"
		} else {
			item.Transport = "stdio"
		}
	}
	st := loadLibrary()
	replaced := false
	for i := range st.SharedMCP {
		if st.SharedMCP[i].Name == item.Name {
			st.SharedMCP[i] = item
			replaced = true
			break
		}
	}
	if !replaced {
		st.SharedMCP = append(st.SharedMCP, item)
	}
	if err := saveLibrary(st); err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error()})
	}
	return toJSON(map[string]any{"ok": true, "library": st})
}

func (a *App) DeleteLibraryMCP(name string) string {
	st := loadLibrary()
	kept := make([]LibraryMCP, 0, len(st.SharedMCP))
	for _, m := range st.SharedMCP {
		if m.Name != name {
			kept = append(kept, m)
		}
	}
	st.SharedMCP = kept
	if err := saveLibrary(st); err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error()})
	}
	return toJSON(map[string]any{"ok": true, "library": st})
}

func (a *App) SyncInstructionsToAgents(agentIDs []string, content string) string {
	st := loadLibrary()
	st.SharedInstructions = content
	_ = saveLibrary(st)

	targets := map[string]instructionTarget{}
	for _, t := range instructionTargets() {
		targets[t.agentID] = t
	}
	if len(agentIDs) == 0 {
		for _, t := range instructionTargets() {
			if exists(filepath.Dir(t.filePath)) {
				agentIDs = append(agentIDs, t.agentID)
			}
		}
	}
	results := []ApplyResult{}
	for _, id := range agentIDs {
		t, ok := targets[id]
		if !ok {
			results = append(results, ApplyResult{AgentID: id, AgentName: id, OK: false, Message: "不支持同步指令"})
			continue
		}
		if err := os.MkdirAll(filepath.Dir(t.filePath), 0700); err != nil {
			results = append(results, ApplyResult{AgentID: id, AgentName: t.agentName, OK: false, Message: err.Error()})
			continue
		}
		orig, _ := readText(t.filePath)
		bak := ""
		if exists(t.filePath) {
			bak = fmt.Sprintf("%s.agentmgr-bak-%d", t.filePath, time.Now().UnixMilli())
			_ = copyFile(t.filePath, bak)
		}
		updated := upsertManagedBlock(orig, content)
		if err := os.WriteFile(t.filePath, []byte(updated), 0600); err != nil {
			results = append(results, ApplyResult{AgentID: id, AgentName: t.agentName, OK: false, Message: err.Error(), BackupPath: bak})
			continue
		}
		results = append(results, ApplyResult{
			AgentID: id, AgentName: t.agentName, OK: true,
			Message: "已更新托管指令段 → " + filepath.Base(t.filePath), BackupPath: bak,
		})
	}
	return toJSON(results)
}

type mcpTargetDef struct {
	agentID, agentName, path, rootKey string
	isJSONC, isOpenCode               bool
}

func mcpTargets() []mcpTargetDef {
	home := homeDir()
	return []mcpTargetDef{
		{"claude-code", "Claude Code", filepath.Join(home, ".claude.json"), "mcpServers", false, false},
		{"gemini-cli", "Gemini CLI", filepath.Join(home, ".gemini/settings.json"), "mcpServers", false, false},
		{"cursor", "Cursor", filepath.Join(home, ".cursor/mcp.json"), "mcpServers", false, false},
		{"windsurf", "Windsurf", filepath.Join(home, ".codeium/windsurf/mcp_config.json"), "mcpServers", false, false},
		{"cline", "Cline", filepath.Join(vscodeUserDir(), "globalStorage/saoudrizwan.claude-dev/settings/cline_mcp_settings.json"), "mcpServers", false, false},
		{"roo-code", "Roo Code", filepath.Join(vscodeUserDir(), "globalStorage/rooveterinaryinc.roo-cline/settings/mcp_settings.json"), "mcpServers", false, false},
		{"continue", "Continue", filepath.Join(home, ".continue/config.json"), "mcpServers", true, false},
		{"zed", "Zed", zedConfigPath(), "context_servers", true, false},
		{"qwen-code", "Qwen Code", filepath.Join(home, ".qwen/settings.json"), "mcpServers", false, false},
		{"kiro", "Kiro", filepath.Join(home, ".kiro/settings/mcp.json"), "mcpServers", false, false},
		{"copilot-cli", "GitHub Copilot CLI", filepath.Join(home, ".copilot/mcp-config.json"), "mcpServers", false, false},
		{"antigravity", "Antigravity", filepath.Join(home, ".gemini/antigravity/mcp_config.json"), "mcpServers", false, false},
		{"codebuddy", "CodeBuddy", filepath.Join(home, ".codebuddy/mcp.json"), "mcpServers", false, false},
		{"workbuddy", "WorkBuddy", filepath.Join(home, ".workbuddy/.mcp.json"), "mcpServers", false, false},
		{"opencode", "OpenCode", opencodeConfigPath(), "mcp", true, true},
	}
}

func (a *App) SyncMcpToAgents(mcpRaw string, agentIDs []string) string {
	var def LibraryMCP
	if err := json.Unmarshal([]byte(mcpRaw), &def); err != nil {
		return toJSON([]ApplyResult{{AgentID: "*", AgentName: "*", OK: false, Message: err.Error()}})
	}
	if strings.TrimSpace(def.Name) == "" {
		return toJSON([]ApplyResult{{AgentID: "*", AgentName: "*", OK: false, Message: "MCP 名称不能为空"}})
	}
	return toJSON(syncMCPDefToTargets(def, agentIDs))
}

func (a *App) WireRelayMcpHub(agentIDs []string) string {
	a.mu.Lock()
	cfg := a.cfg
	gw := a.gw
	a.mu.Unlock()
	if cfg == nil {
		loaded, _, _ := loadConfig()
		cfg = loaded
	}
	port := 8790
	apiKey := ""
	if cfg != nil {
		port = cfg.Port
		apiKey = cfg.APIKey
	}
	if gw != nil && gw.Addr() != "" {
		addr := strings.TrimSuffix(strings.TrimPrefix(gw.Addr(), "http://127.0.0.1:"), "/v1")
		_, _ = fmt.Sscanf(addr, "%d", &port)
	}
	def := LibraryMCP{
		Name:      "relay",
		Transport: "http",
		Endpoint:  fmt.Sprintf("http://127.0.0.1:%d/mcp", port),
		Headers:   map[string]string{"Authorization": "Bearer " + apiKey},
		Enabled:   true,
	}
	return toJSON(syncMCPDefToTargets(def, agentIDs))
}

func syncMCPDefToTargets(def LibraryMCP, agentIDs []string) []ApplyResult {
	byID := map[string]mcpTargetDef{}
	for _, t := range mcpTargets() {
		byID[t.agentID] = t
	}
	if len(agentIDs) == 0 {
		for _, t := range mcpTargets() {
			if exists(t.path) || exists(filepath.Dir(t.path)) {
				agentIDs = append(agentIDs, t.agentID)
			}
		}
	}
	results := make([]ApplyResult, 0, len(agentIDs))
	for _, id := range agentIDs {
		t, ok := byID[id]
		if !ok {
			results = append(results, ApplyResult{AgentID: id, AgentName: id, OK: false, Message: "不支持向该智能体下发 MCP"})
			continue
		}
		var entry map[string]any
		if t.isOpenCode {
			if def.Transport == "http" || def.Endpoint != "" {
				entry = map[string]any{"type": "remote", "url": def.Endpoint, "enabled": def.Enabled}
				if len(def.Headers) > 0 {
					entry["headers"] = def.Headers
				}
			} else {
				cmd := append([]string{def.Command}, def.Args...)
				entry = map[string]any{"type": "local", "command": cmd, "enabled": def.Enabled}
			}
		} else {
			if def.Transport == "http" || def.Endpoint != "" {
				entry = map[string]any{"url": def.Endpoint, "disabled": !def.Enabled}
				if len(def.Headers) > 0 {
					entry["headers"] = def.Headers
				}
			} else {
				entry = map[string]any{"command": def.Command, "args": def.Args, "disabled": !def.Enabled}
			}
		}

		readFn := readJSON
		if t.isJSONC {
			readFn = readJSONC
		}
		if _, err := loadForWrite(t.path, readFn); err != nil {
			results = append(results, ApplyResult{AgentID: id, AgentName: t.agentName, OK: false, Message: err.Error()})
			continue
		}
		bak, err := commitWithVerify(t.path, func() error {
			return applyJSONCPatches(t.path, []jsoncPatch{{path: []string{t.rootKey, def.Name}, value: entry}})
		}, readFn)
		if err != nil {
			results = append(results, ApplyResult{AgentID: id, AgentName: t.agentName, OK: false, Message: err.Error(), BackupPath: bak})
			continue
		}
		results = append(results, ApplyResult{
			AgentID: id, AgentName: t.agentName, OK: true,
			Message: "已写入 MCP " + def.Name, BackupPath: bak,
		})
	}
	return results
}
