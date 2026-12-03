package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopySkillAndSyncLibraryToAgents(t *testing.T) {
	home := fakeHome(t)
	st := testStore(t)
	app := &App{store: st, cfg: defaultConfig()}

	// 准备源技能并写入缓存
	srcSkill := filepath.Join(home, ".claude/skills/my-tool")
	mkfile(t, filepath.Join(srcSkill, "SKILL.md"), "---\nname: my-tool\ndescription: demo\n---\nbody")
	mkfile(t, filepath.Join(srcSkill, "helper.txt"), "hi")
	if err := st.SaveSnapshot(AgentSnapshot{
		Info:   AgentInfo{ID: "claude-code", Name: "Claude Code", Kind: "cli", Detected: true, InstallState: "installed"},
		Skills: []SkillInfo{{ID: "claude-code:my-tool:1", AgentID: "claude-code", Name: "my-tool", Source: srcSkill}},
	}); err != nil {
		t.Fatal(err)
	}

	// 目标智能体目录
	mkfile(t, filepath.Join(home, ".cursor/mcp.json"), `{"mcpServers":{}}`)
	mkfile(t, filepath.Join(home, ".claude.json"), `{"mcpServers":{}}`)
	mkfile(t, filepath.Join(home, ".claude/CLAUDE.md"), "# Existing User Rules\nKeep me.\n")

	var copyRes []SkillCopyResult
	_ = json.Unmarshal([]byte(app.CopySkill("claude-code:my-tool:1", []string{"cursor", "team-repo"}, true)), &copyRes)
	if len(copyRes) != 2 || !copyRes[0].OK || !copyRes[1].OK {
		t.Fatalf("copy results = %+v", copyRes)
	}
	if !exists(filepath.Join(home, ".cursor/skills/my-tool/SKILL.md")) || !exists(filepath.Join(home, ".cursor/skills/my-tool/helper.txt")) {
		t.Fatal("skill files not copied to cursor")
	}

	// 同步受管指令段（保留已有用户内容）
	var instrRes []ApplyResult
	_ = json.Unmarshal([]byte(app.SyncInstructionsToAgents([]string{"claude-code"}, "Always run go test.")), &instrRes)
	if len(instrRes) != 1 || !instrRes[0].OK {
		t.Fatalf("instr sync = %+v", instrRes)
	}
	claudeMD, _ := readText(filepath.Join(home, ".claude/CLAUDE.md"))
	if !strings.Contains(claudeMD, "# Existing User Rules") || !strings.Contains(claudeMD, "Always run go test.") {
		t.Fatalf("CLAUDE.md = %s", claudeMD)
	}

	// 一键下发 Relay MCP Hub
	var hubRes []ApplyResult
	_ = json.Unmarshal([]byte(app.WireRelayMcpHub([]string{"claude-code", "cursor"})), &hubRes)
	if len(hubRes) != 2 || !hubRes[0].OK || !hubRes[1].OK {
		t.Fatalf("hub wire = %+v", hubRes)
	}
	curMCP := readJSON(filepath.Join(home, ".cursor/mcp.json"))
	relayEntry := curMCP["mcpServers"].(map[string]any)["relay"].(map[string]any)
	if !strings.HasSuffix(strOf(relayEntry["url"]), "/mcp") {
		t.Fatalf("cursor relay mcp = %+v", relayEntry)
	}
}
