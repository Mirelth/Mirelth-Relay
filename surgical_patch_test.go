package main

import (
	"strings"
	"testing"
)

func TestPatchJSONCKeyPreservesCommentsAndNesting(t *testing.T) {
	orig := `{
  // 用户顶层注释：必须保留
  "model": "old-model",
  /* 多行块注释
     也不能丢 */
  "provider": {
    // 已有供应商
    "existing": { "name": "Keep" }
  }
}`
	out, err := patchJSONCKey(orig, []string{"provider", "relay"}, map[string]any{
		"name":    "Relay",
		"options": map[string]any{"baseURL": "http://127.0.0.1:8790/v1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err = patchJSONCKey(out, []string{"model"}, "relay/deepseek-chat")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "// 用户顶层注释：必须保留") || !strings.Contains(out, "/* 多行块注释") || !strings.Contains(out, "// 已有供应商") {
		t.Fatalf("comments lost:\n%s", out)
	}
	// 确保产出仍能合法解析
	dir := t.TempDir()
	p := writeFile(t, dir, "opencode.jsonc", out)
	parsed := readJSONC(p)
	if parsed == nil || parsed["model"] != "relay/deepseek-chat" {
		t.Fatalf("reparsed failed: %+v\nraw:\n%s", parsed, out)
	}
	provs := parsed["provider"].(map[string]any)
	if provs["existing"] == nil || provs["relay"] == nil {
		t.Fatalf("providers = %+v", provs)
	}
}

func TestPatchTOMLPreservesCommentsAndUnrelatedSections(t *testing.T) {
	orig := `# Codex 个人配置
model = "o3" # 行尾注释
[features]
shell = true
`
	out := patchTOML(orig,
		map[string]string{"model_provider": "relay", "model": "gpt-5"},
		"model_providers.relay",
		map[string]string{"name": "Relay", "base_url": "http://127.0.0.1:8790/v1", "wire_api": "responses"},
	)
	if !strings.Contains(out, "# Codex 个人配置") || !strings.Contains(out, "[features]") || !strings.Contains(out, "shell = true") {
		t.Fatalf("unrelated comments/sections lost:\n%s", out)
	}
	if !strings.Contains(out, `model_provider = "relay"`) || !strings.Contains(out, `[model_providers.relay]`) {
		t.Fatalf("missing patched keys:\n%s", out)
	}
	p := writeFile(t, t.TempDir(), "config.toml", out)
	parsed := readTOMLLite(p)
	if parsed["model_provider"] != "relay" || parsed["model"] != "gpt-5" {
		t.Fatalf("parsed = %+v", parsed)
	}
	if sec, ok := parsed["model_providers.relay"].(map[string]any); !ok || sec["wire_api"] != "responses" {
		t.Fatalf("section = %+v", parsed["model_providers.relay"])
	}
}

func TestPatchEnvFilePreservesComments(t *testing.T) {
	orig := "# Gemini CLI env\nGEMINI_API_KEY=old\nOTHER=keep\n"
	out := patchEnvFile(orig, map[string]string{
		"GEMINI_API_KEY":         "new-key",
		"GOOGLE_GEMINI_BASE_URL": "http://127.0.0.1:8790",
	})
	if !strings.Contains(out, "# Gemini CLI env") || !strings.Contains(out, "OTHER=keep") {
		t.Fatalf("env comments/other lost:\n%s", out)
	}
	if !strings.Contains(out, "GEMINI_API_KEY=new-key") || !strings.Contains(out, "GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:8790") {
		t.Fatalf("env keys missing:\n%s", out)
	}
}

func TestPatchYAMLFlatPreservesCommentsAndNestedBlocks(t *testing.T) {
	orig := "# Aider personal config\nmodel: old-model\nread:\n  - README.md\n"
	out := patchYAMLFlat(orig, map[string]string{
		"openai-api-base": "http://127.0.0.1:8790/v1",
		"model":           "openai/gpt-5",
	})
	if !strings.Contains(out, "# Aider personal config") || !strings.Contains(out, "  - README.md") {
		t.Fatalf("comments or nested list lost:\n%s", out)
	}
	if !strings.Contains(out, `model: "openai/gpt-5"`) || !strings.Contains(out, `openai-api-base: "http://127.0.0.1:8790/v1"`) {
		t.Fatalf("yaml fields not updated:\n%s", out)
	}
	p := writeFile(t, t.TempDir(), ".aider.conf.yml", out)
	parsed := readYAML(p)
	if parsed == nil || parsed["model"] != "openai/gpt-5" {
		t.Fatalf("reparsed yaml = %+v", parsed)
	}
}
