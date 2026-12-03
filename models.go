package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// 模型配置：Profile 本地存储 + 各智能体写入器（对应 src/main/models/{store,appliers}.ts）。
// 写入原则与 hooks 一致：解析失败拒写、写前备份、写后回读校验、失败自动回滚。

type ModelDef struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"contextWindow,omitempty"`
	MaxTokens     int    `json:"maxTokens,omitempty"`
}

type ModelProfile struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Kind         string     `json:"kind"` // anthropic | openai-compatible
	BaseURL      string     `json:"baseURL"`
	APIKey       string     `json:"apiKey"`
	Models       []ModelDef `json:"models"`
	DefaultModel string     `json:"defaultModel,omitempty"`
	UpdatedAt    string     `json:"updatedAt"`
}

type ModelProfileView struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Kind         string     `json:"kind"`
	BaseURL      string     `json:"baseURL"`
	Models       []ModelDef `json:"models"`
	DefaultModel string     `json:"defaultModel,omitempty"`
	UpdatedAt    string     `json:"updatedAt"`
	APIKeyMasked string     `json:"apiKeyMasked"`
	HasAPIKey    bool       `json:"hasApiKey"`
}

type ApplierInfo struct {
	AgentID   string `json:"agentId"`
	AgentName string `json:"agentName"`
	Color     string `json:"color"`
	Support   string `json:"support"` // full | partial | none
	Note      string `json:"note,omitempty"`
	Current   string `json:"current"`
}

type ApplyOptions struct {
	SetDefault bool `json:"setDefault"`
}

type ApplyResult struct {
	AgentID    string `json:"agentId"`
	AgentName  string `json:"agentName"`
	OK         bool   `json:"ok"`
	Message    string `json:"message"`
	BackupPath string `json:"backupPath,omitempty"`
}

func modelProfilesPath() string { return filepath.Join(configDir(), "model-profiles.json") }

func loadModelProfiles() []ModelProfile {
	var raw struct {
		Profiles []ModelProfile `json:"profiles"`
	}
	b, err := os.ReadFile(modelProfilesPath())
	if err != nil {
		return []ModelProfile{}
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return []ModelProfile{}
	}
	if raw.Profiles == nil {
		return []ModelProfile{}
	}
	return raw.Profiles
}

func saveModelProfiles(profiles []ModelProfile) error {
	if err := os.MkdirAll(configDir(), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(map[string]any{"profiles": profiles}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(modelProfilesPath(), b, 0600)
}

func maskProfileKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return "••••••••"
	}
	return key[:4] + "••••••••" + key[len(key)-4:]
}

func toProfileView(p ModelProfile) ModelProfileView {
	return ModelProfileView{
		ID: p.ID, Name: p.Name, Kind: p.Kind, BaseURL: p.BaseURL, Models: p.Models,
		DefaultModel: p.DefaultModel, UpdatedAt: p.UpdatedAt,
		APIKeyMasked: maskProfileKey(p.APIKey), HasAPIKey: p.APIKey != "",
	}
}

func (a *App) ListModelProfiles() string {
	profiles := loadModelProfiles()
	sort.SliceStable(profiles, func(i, j int) bool { return profiles[i].UpdatedAt > profiles[j].UpdatedAt })
	out := make([]ModelProfileView, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, toProfileView(p))
	}
	return toJSON(out)
}

// SaveModelProfile 落库；前端回传的 apiKey 若为空或已脱敏，保留原值。
func (a *App) SaveModelProfile(raw string) string {
	var incoming ModelProfile
	if err := json.Unmarshal([]byte(raw), &incoming); err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error()})
	}
	if strings.TrimSpace(incoming.ID) == "" {
		return toJSON(map[string]any{"ok": false, "error": "缺少 profile id"})
	}
	profiles := loadModelProfiles()
	replaced := false
	for i := range profiles {
		if profiles[i].ID != incoming.ID {
			continue
		}
		if incoming.APIKey == "" || strings.Contains(incoming.APIKey, "••") {
			incoming.APIKey = profiles[i].APIKey
		}
		incoming.UpdatedAt = time.Now().Format(time.RFC3339)
		profiles[i] = incoming
		replaced = true
	}
	if !replaced {
		incoming.UpdatedAt = time.Now().Format(time.RFC3339)
		profiles = append(profiles, incoming)
	}
	if err := saveModelProfiles(profiles); err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error()})
	}
	return toJSON(map[string]any{"ok": true})
}

func (a *App) DeleteModelProfile(id string) string {
	profiles := loadModelProfiles()
	kept := make([]ModelProfile, 0, len(profiles))
	for _, p := range profiles {
		if p.ID != id {
			kept = append(kept, p)
		}
	}
	if err := saveModelProfiles(kept); err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error()})
	}
	return toJSON(map[string]any{"ok": true})
}

// ---------- 写入器 ----------

type applier struct {
	agentID     string
	agentName   string
	color       string
	support     string
	note        string
	configPath  string
	installHint func() bool
	read        func(string) map[string]any
	write       func(string, map[string]any) error
	rawApply    func(path string, profile ModelProfile, opts ApplyOptions) (string, error)
	current     func(map[string]any) string
	apply       func(a *applier, cfg map[string]any, profile ModelProfile, opts ApplyOptions) string
}

func writeJSONFile(path string, data map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0600)
}

func writeYAMLFile(path string, data map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := yaml.Marshal(data)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0600)
}

func appliers() []*applier {
	home := homeDir()
	return []*applier{
		{
			agentID: "zcode", agentName: "ZCode", color: "#6366f1", support: "full",
			configPath: filepath.Join(home, ".zcode/v2/config.json"),
			read:       readJSON, write: writeJSONFile,
			current: func(cfg map[string]any) string {
				providers, _ := cfg["provider"].(map[string]any)
				if len(providers) == 0 {
					return "未配置自定义供应商"
				}
				names := make([]string, 0, len(providers))
				for k, raw := range providers {
					entry, _ := raw.(map[string]any)
					if on, ok := entry["enabled"].(bool); ok && !on {
						k += "（停用）"
					}
					names = append(names, k)
				}
				sort.Strings(names)
				return strings.Join(names, "、")
			},
			apply: func(ap *applier, cfg map[string]any, profile ModelProfile, opts ApplyOptions) string {
				providers, _ := cfg["provider"].(map[string]any)
				if providers == nil {
					providers = map[string]any{}
				}
				key := "agentmgr:" + profile.ID
				kind := "openai"
				if profile.Kind == "anthropic" {
					kind = "anthropic"
				}
				models := map[string]any{}
				for _, m := range profile.Models {
					entry := map[string]any{}
					if m.Name != "" && m.Name != m.ID {
						entry["name"] = m.Name
					}
					if m.ContextWindow > 0 {
						output := m.MaxTokens
						if output == 0 {
							output = 8192
						}
						entry["limit"] = map[string]any{"context": m.ContextWindow, "output": output}
					}
					models[m.ID] = entry
				}
				providers[key] = map[string]any{
					"name":    profile.Name,
					"kind":    kind,
					"options": map[string]any{"baseURL": profile.BaseURL, "apiKey": profile.APIKey},
					"enabled": true,
					"source":  "custom",
					"models":  models,
				}
				cfg["provider"] = providers
				msg := "已写入供应商 " + key
				if opts.SetDefault && profile.DefaultModel != "" {
					msg += "，默认模型设为 " + profile.DefaultModel + "（请在 ZCode 设置中选择该供应商）"
				}
				return msg
			},
		},
		{
			agentID: "claude-code", agentName: "Claude Code", color: "#d97706", support: "full",
			note:       "外科手术式更新 ~/.claude/settings.json 的 env 段，保留已有 hooks/permissions 与注释",
			configPath: filepath.Join(home, ".claude/settings.json"),
			installHint: func() bool {
				return exists(filepath.Join(home, ".claude")) || resolveBin("claude") != ""
			},
			read: readJSONC, write: writeJSONFile,
			current: func(cfg map[string]any) string {
				env, _ := cfg["env"].(map[string]any)
				base := strOf(env["ANTHROPIC_BASE_URL"])
				model := strOf(cfg["model"])
				if base == "" && model == "" {
					return "官方默认（未接管）"
				}
				return firstNonEmpty(base, "默认端点") + func() string {
					if model != "" {
						return " · " + model
					}
					return ""
				}()
			},
			rawApply: func(path string, profile ModelProfile, opts ApplyOptions) (string, error) {
				base := strings.TrimRight(profile.BaseURL, "/")
				base = strings.TrimSuffix(base, "/v1")
				patches := []jsoncPatch{
					{path: []string{"env", "ANTHROPIC_BASE_URL"}, value: base},
					{path: []string{"env", "ANTHROPIC_AUTH_TOKEN"}, value: profile.APIKey},
				}
				msg := "已写入 env.ANTHROPIC_BASE_URL=" + base
				if opts.SetDefault && profile.DefaultModel != "" {
					patches = append(patches, jsoncPatch{path: []string{"model"}, value: profile.DefaultModel})
					msg += "，默认模型设为 " + profile.DefaultModel
				}
				if err := applyJSONCPatches(path, patches); err != nil {
					return "", err
				}
				return msg, nil
			},
		},
		{
			agentID: "codex", agentName: "Codex CLI", color: "#22c55e", support: "full",
			note:       "保留 # 注释与无关段落，向 ~/.codex/config.toml 写入 model_provider 与 [model_providers.*]",
			configPath: filepath.Join(home, ".codex/config.toml"),
			installHint: func() bool {
				return exists(filepath.Join(home, ".codex")) || resolveBin("codex") != ""
			},
			read: readTOMLLite, write: writeJSONFile,
			current: func(cfg map[string]any) string {
				prov := strOf(cfg["model_provider"])
				model := strOf(cfg["model"])
				if prov == "" && model == "" {
					return "OpenAI 官方默认"
				}
				return firstNonEmpty(prov, "default") + " / " + firstNonEmpty(model, "默认")
			},
			rawApply: func(path string, profile ModelProfile, opts ApplyOptions) (string, error) {
				orig, _ := readText(path)
				topKeys := map[string]string{"model_provider": profile.ID}
				if opts.SetDefault && profile.DefaultModel != "" {
					topKeys["model"] = profile.DefaultModel
				}
				secKeys := map[string]string{
					"name":                      profile.Name,
					"base_url":                  strings.TrimRight(profile.BaseURL, "/"),
					"wire_api":                  "responses",
					"experimental_bearer_token": profile.APIKey,
				}
				updated := patchTOML(orig, topKeys, "model_providers."+profile.ID, secKeys)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					return "", err
				}
				if err := os.WriteFile(path, []byte(updated), 0600); err != nil {
					return "", err
				}
				msg := "已写入 [model_providers." + profile.ID + "]（保留注释）"
				if opts.SetDefault && profile.DefaultModel != "" {
					msg += "，默认模型设为 " + profile.DefaultModel
				}
				return msg, nil
			},
		},
		{
			agentID: "gemini-cli", agentName: "Gemini CLI", color: "#0ea5e9", support: "full",
			note:       "写入 ~/.gemini/.env 的 GOOGLE_GEMINI_BASE_URL 与 GEMINI_API_KEY，保留已有注释与其他环境变量",
			configPath: filepath.Join(home, ".gemini/.env"),
			installHint: func() bool {
				return exists(filepath.Join(home, ".gemini")) || resolveBin("gemini") != ""
			},
			read: readEnvMap, write: writeJSONFile,
			current: func(cfg map[string]any) string {
				base := strOf(cfg["GOOGLE_GEMINI_BASE_URL"])
				if base == "" {
					return "Google 官方默认"
				}
				return base
			},
			rawApply: func(path string, profile ModelProfile, opts ApplyOptions) (string, error) {
				orig, _ := readText(path)
				base := strings.TrimRight(profile.BaseURL, "/")
				base = strings.TrimSuffix(base, "/v1beta")
				base = strings.TrimSuffix(base, "/v1")
				updated := patchEnvFile(orig, map[string]string{
					"GOOGLE_GEMINI_BASE_URL": base,
					"GEMINI_API_KEY":         profile.APIKey,
				})
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					return "", err
				}
				if err := os.WriteFile(path, []byte(updated), 0600); err != nil {
					return "", err
				}
				return "已写入 ~/.gemini/.env（保留注释）", nil
			},
		},
		{
			agentID: "opencode", agentName: "OpenCode", color: "#f97316", support: "full",
			note:       "外科手术式写入 ~/.config/opencode/opencode.jsonc，保留原文件中的注释与格式",
			configPath: opencodeConfigPath(),
			installHint: func() bool {
				return exists(filepath.Dir(opencodeConfigPath())) || resolveBin("opencode") != ""
			},
			read: readJSONC, write: writeJSONFile,
			current:  opencodeCurrent,
			apply:    opencodeApply,
			rawApply: opencodeRawApply,
		},
		{
			agentID: "loomy", agentName: "Loomy OpenCode", color: "#06b6d4", support: "full",
			configPath: filepath.Join(home, ".config/loomy-opencode/opencode.json"),
			read:       readJSON, write: writeJSONFile,
			current:  opencodeCurrent,
			apply:    opencodeApply,
			rawApply: opencodeRawApply,
		},
		{
			agentID: "ycli", agentName: "ycli", color: "#64748b", support: "full",
			note:       "单供应商配置，写入会替换当前 provider/model/api_key/base_url（已自动备份）",
			configPath: filepath.Join(home, ".ycli/config.yaml"),
			read:       readYAML, write: writeYAMLFile,
			current: func(cfg map[string]any) string {
				provider := strOf(cfg["provider"])
				if provider == "" {
					return "未配置"
				}
				return provider + " / " + firstNonEmpty(strOf(cfg["model"]), "?") +
					"（" + firstNonEmpty(strOf(cfg["base_url"]), "?") + "）"
			},
			apply: func(ap *applier, cfg map[string]any, profile ModelProfile, opts ApplyOptions) string {
				model := profile.DefaultModel
				if model == "" && len(profile.Models) > 0 {
					model = profile.Models[0].ID
				}
				cfg["provider"] = "openai"
				cfg["model"] = model
				cfg["api_key"] = profile.APIKey
				cfg["base_url"] = profile.BaseURL
				return "已写入 provider=openai, model=" + model
			},
		},
		dshApplier("dsh-web", "DSH Web", filepath.Join(home, ".dsh/settings.yaml")),
		dshApplier("dsh-desktop", "DSH Desktop", filepath.Join(home, ".dsh-desktop/settings.yaml")),
		{
			agentID: "cursor", agentName: "Cursor", color: "#a3a3a3", support: "partial",
			note:       "写入 ~/.cursor/cli-config.json；编辑器 UI 侧自定义 Base URL 可在 Cursor Settings → Models 同步填入",
			configPath: filepath.Join(home, ".cursor/cli-config.json"),
			installHint: func() bool {
				return exists(filepath.Join(home, ".cursor")) || exists(filepath.Join(appDataDir(), "Cursor")) || resolveBin("cursor") != ""
			},
			read: readJSONC, write: writeJSONFile,
			current: func(cfg map[string]any) string {
				if prov, ok := cfg["modelProvider"].(map[string]any); ok {
					return firstNonEmpty(strOf(prov["baseURL"]), strOf(prov["model"]), "已接管")
				}
				return "默认配置"
			},
			rawApply: func(path string, profile ModelProfile, opts ApplyOptions) (string, error) {
				err := applyJSONCPatches(path, []jsoncPatch{{
					path: []string{"modelProvider"},
					value: map[string]any{
						"name": profile.Name, "baseURL": profile.BaseURL,
						"apiKey": profile.APIKey, "model": firstNonEmpty(profile.DefaultModel, "default"),
					},
				}})
				if err != nil {
					return "", err
				}
				return "已写入 ~/.cursor/cli-config.json（保留注释）", nil
			},
		},
		jsoncGatewayApplier("windsurf", "Windsurf", "#06b6d4",
			filepath.Join(home, ".codeium/windsurf/settings.json"),
			[]string{"relay"},
			func() bool { return exists(filepath.Join(home, ".codeium/windsurf")) || resolveBin("windsurf") != "" },
			func(p ModelProfile) any {
				return map[string]any{"baseURL": p.BaseURL, "apiKey": p.APIKey, "model": p.DefaultModel}
			}),
		jsoncGatewayApplier("cline", "Cline", "#14b8a6",
			filepath.Join(vscodeUserDir(), "globalStorage/saoudrizwan.claude-dev/settings/relay-profile.json"),
			[]string{"relay"},
			func() bool { return exists(filepath.Join(vscodeUserDir(), "globalStorage/saoudrizwan.claude-dev")) },
			func(p ModelProfile) any {
				return map[string]any{"apiProvider": "openai", "openAiBaseUrl": p.BaseURL, "openAiApiKey": p.APIKey, "openAiModelId": p.DefaultModel}
			}),
		jsoncGatewayApplier("roo-code", "Roo Code", "#8b5cf6",
			filepath.Join(vscodeUserDir(), "globalStorage/rooveterinaryinc.roo-cline/settings/relay-profile.json"),
			[]string{"relay"},
			func() bool { return exists(filepath.Join(vscodeUserDir(), "globalStorage/rooveterinaryinc.roo-cline")) },
			func(p ModelProfile) any {
				return map[string]any{"apiProvider": "openai", "openAiBaseUrl": p.BaseURL, "openAiApiKey": p.APIKey, "openAiModelId": p.DefaultModel}
			}),
		jsoncGatewayApplier("continue", "Continue", "#f43f5e",
			filepath.Join(home, ".continue/config.json"),
			[]string{"models"},
			func() bool { return exists(filepath.Join(home, ".continue")) },
			func(p ModelProfile) any {
				m := firstNonEmpty(p.DefaultModel, "default")
				return []any{map[string]any{"title": "Relay (" + m + ")", "provider": "openai", "model": m, "apiBase": p.BaseURL, "apiKey": p.APIKey}}
			}),
		yamlFlatGatewayApplier("aider", "Aider", "#10b981",
			filepath.Join(home, ".aider.conf.yml"),
			func() bool { return exists(filepath.Join(home, ".aider.conf.yml")) || resolveBin("aider") != "" },
			func(p ModelProfile) map[string]string {
				m := firstNonEmpty(p.DefaultModel, "gpt-4o")
				return map[string]string{
					"openai-api-base": p.BaseURL,
					"openai-api-key":  p.APIKey,
					"model":           "openai/" + m,
				}
			}),
		jsoncGatewayApplier("zed", "Zed", "#3b82f6",
			zedConfigPath(),
			[]string{"language_models", "openai"},
			func() bool { return exists(filepath.Dir(zedConfigPath())) || resolveBin("zed") != "" },
			func(p ModelProfile) any {
				return map[string]any{"api_url": p.BaseURL, "api_key": p.APIKey}
			}),
		yamlFlatGatewayApplier("goose", "Goose", "#eab308",
			gooseConfigPath(),
			func() bool { return exists(filepath.Dir(gooseConfigPath())) || resolveBin("goose") != "" },
			func(p ModelProfile) map[string]string {
				return map[string]string{
					"GOOSE_PROVIDER": "openai",
					"GOOSE_MODEL":    firstNonEmpty(p.DefaultModel, "gpt-4o"),
					"OPENAI_HOST":    p.BaseURL,
					"OPENAI_API_KEY": p.APIKey,
				}
			}),
		jsoncGatewayApplier("amp", "Amp", "#ec4899",
			filepath.Join(home, ".config/amp/settings.json"),
			[]string{"amp.url"},
			func() bool { return exists(filepath.Join(home, ".config/amp")) || resolveBin("amp") != "" },
			func(p ModelProfile) any { return strings.TrimSuffix(strings.TrimRight(p.BaseURL, "/"), "/v1") }),
		{
			agentID: "qwen-code", agentName: "Qwen Code", color: "#7c3aed", support: "full",
			note:       "写入 ~/.qwen/.env 的 OPENAI_BASE_URL 与 OPENAI_API_KEY，保留已有注释",
			configPath: filepath.Join(home, ".qwen/.env"),
			installHint: func() bool {
				return exists(filepath.Join(home, ".qwen")) || resolveBin("qwen") != ""
			},
			read: readEnvMap, write: writeJSONFile,
			current: func(cfg map[string]any) string {
				return firstNonEmpty(strOf(cfg["OPENAI_BASE_URL"]), "未配置")
			},
			rawApply: func(path string, profile ModelProfile, opts ApplyOptions) (string, error) {
				orig, _ := readText(path)
				kv := map[string]string{
					"OPENAI_BASE_URL": profile.BaseURL,
					"OPENAI_API_KEY":  profile.APIKey,
				}
				if profile.DefaultModel != "" {
					kv["OPENAI_MODEL"] = profile.DefaultModel
				}
				updated := patchEnvFile(orig, kv)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					return "", err
				}
				if err := os.WriteFile(path, []byte(updated), 0600); err != nil {
					return "", err
				}
				return "已写入 ~/.qwen/.env（保留注释）", nil
			},
		},
		jsoncGatewayApplier("kiro", "Kiro", "#9333ea",
			filepath.Join(home, ".kiro/settings/cli.json"),
			[]string{"relayGateway"},
			func() bool { return exists(filepath.Join(home, ".kiro")) || resolveBin("kiro") != "" },
			func(p ModelProfile) any {
				return map[string]any{"baseURL": p.BaseURL, "apiKey": p.APIKey, "model": p.DefaultModel}
			}),
		jsoncGatewayApplier("copilot-cli", "GitHub Copilot CLI", "#38bdf8",
			filepath.Join(home, ".copilot/config.json"),
			[]string{"relayGateway"},
			func() bool { return exists(filepath.Join(home, ".copilot")) || resolveBin("copilot") != "" },
			func(p ModelProfile) any {
				return map[string]any{"baseURL": p.BaseURL, "apiKey": p.APIKey, "model": p.DefaultModel}
			}),
		jsoncGatewayApplier("antigravity", "Antigravity", "#4285f4",
			filepath.Join(home, ".gemini/antigravity/relay-gateway.json"),
			[]string{"relayGateway"},
			func() bool { return exists(filepath.Join(home, ".gemini/antigravity")) || resolveBin("agy") != "" },
			func(p ModelProfile) any {
				return map[string]any{"baseURL": p.BaseURL, "apiKey": p.APIKey, "model": p.DefaultModel}
			}),
	}
}

func jsoncGatewayApplier(agentID, agentName, color, cfgPath string, patchPath []string, hint func() bool, buildVal func(ModelProfile) any) *applier {
	return &applier{
		agentID: agentID, agentName: agentName, color: color, support: "full",
		note:        "外科手术式更新 JSON/JSONC 配置，保留原注释与其余键",
		configPath:  cfgPath,
		installHint: hint,
		read:        readJSONC,
		write:       writeJSONFile,
		current: func(cfg map[string]any) string {
			var cur any = cfg
			for _, k := range patchPath {
				m, ok := cur.(map[string]any)
				if !ok {
					return "未配置"
				}
				cur = m[k]
			}
			if cur == nil {
				return "默认配置"
			}
			if s, ok := cur.(string); ok {
				return s
			}
			if m, ok := cur.(map[string]any); ok {
				return firstNonEmpty(strOf(m["baseURL"]), strOf(m["api_url"]), strOf(m["openAiBaseUrl"]), "已配置")
			}
			return "已配置"
		},
		rawApply: func(path string, profile ModelProfile, opts ApplyOptions) (string, error) {
			if err := applyJSONCPatches(path, []jsoncPatch{{path: patchPath, value: buildVal(profile)}}); err != nil {
				return "", err
			}
			return "已写入 " + strings.Join(patchPath, ".") + "（保留注释）", nil
		},
	}
}

func yamlFlatGatewayApplier(agentID, agentName, color, cfgPath string, hint func() bool, buildKV func(ModelProfile) map[string]string) *applier {
	return &applier{
		agentID: agentID, agentName: agentName, color: color, support: "full",
		note:        "保留 # 注释与其余配置，原地更新顶层 YAML 字段",
		configPath:  cfgPath,
		installHint: hint,
		read:        readYAML,
		write:       writeYAMLFile,
		current: func(cfg map[string]any) string {
			return firstNonEmpty(strOf(cfg["openai-api-base"]), strOf(cfg["OPENAI_HOST"]), strOf(cfg["model"]), strOf(cfg["GOOSE_MODEL"]), "默认配置")
		},
		rawApply: func(path string, profile ModelProfile, opts ApplyOptions) (string, error) {
			orig, _ := readText(path)
			updated := patchYAMLFlat(orig, buildKV(profile))
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return "", err
			}
			if err := os.WriteFile(path, []byte(updated), 0600); err != nil {
				return "", err
			}
			return "已写入 YAML 配置（保留注释）", nil
		},
	}
}

func opencodeConfigPath() string {
	home := homeDir()
	p := filepath.Join(home, ".config/opencode/opencode.jsonc")
	if !exists(p) {
		alt := filepath.Join(appDataDir(), "opencode/opencode.jsonc")
		if exists(alt) {
			return alt
		}
	}
	return p
}

func opencodeRawApply(path string, profile ModelProfile, opts ApplyOptions) (string, error) {
	npm := "@ai-sdk/openai-compatible"
	if profile.Kind == "anthropic" {
		npm = "@ai-sdk/anthropic"
	}
	models := map[string]any{}
	for _, m := range profile.Models {
		entry := map[string]any{}
		if m.Name != "" && m.Name != m.ID {
			entry["name"] = m.Name
		}
		models[m.ID] = entry
	}
	patches := []jsoncPatch{{
		path: []string{"provider", profile.ID},
		value: map[string]any{
			"npm": npm, "name": profile.Name,
			"options": map[string]any{"baseURL": profile.BaseURL, "apiKey": profile.APIKey},
			"models":  models,
		},
	}}
	msg := "已写入供应商 " + profile.ID + "（保留注释）"
	if opts.SetDefault && profile.DefaultModel != "" {
		patches = append(patches, jsoncPatch{
			path:  []string{"model"},
			value: profile.ID + "/" + profile.DefaultModel,
		})
		msg += "，默认模型设为 " + profile.ID + "/" + profile.DefaultModel
	}
	if err := applyJSONCPatches(path, patches); err != nil {
		return "", err
	}
	return msg, nil
}

func opencodeCurrent(cfg map[string]any) string {
	providers, _ := cfg["provider"].(map[string]any)
	ids := make([]string, 0, len(providers))
	for k := range providers {
		ids = append(ids, k)
	}
	if len(ids) == 0 {
		return "未配置自定义供应商"
	}
	sort.Strings(ids)
	text := strings.Join(ids, "、")
	if model := strOf(cfg["model"]); model != "" {
		text += "（默认 " + model + "）"
	}
	return text
}

func opencodeApply(ap *applier, cfg map[string]any, profile ModelProfile, opts ApplyOptions) string {
	providers, _ := cfg["provider"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
	}
	npm := "@ai-sdk/openai-compatible"
	if profile.Kind == "anthropic" {
		npm = "@ai-sdk/anthropic"
	}
	models := map[string]any{}
	for _, m := range profile.Models {
		entry := map[string]any{}
		if m.Name != "" && m.Name != m.ID {
			entry["name"] = m.Name
		}
		models[m.ID] = entry
	}
	providers[profile.ID] = map[string]any{
		"npm": npm, "name": profile.Name,
		"options": map[string]any{"baseURL": profile.BaseURL, "apiKey": profile.APIKey},
		"models":  models,
	}
	cfg["provider"] = providers
	msg := "已写入供应商 " + profile.ID
	if opts.SetDefault && profile.DefaultModel != "" {
		cfg["model"] = profile.ID + "/" + profile.DefaultModel
		msg += "，默认模型设为 " + profile.ID + "/" + profile.DefaultModel
	}
	return msg
}

func dshApplier(agentID, agentName, cfgPath string) *applier {
	return &applier{
		agentID: agentID, agentName: agentName, color: "#8b5cf6", support: "partial",
		note:       "DSH 通过环境变量读取 API key：写入后需设置环境变量并在启动 DSH 前导出",
		configPath: cfgPath,
		read:       readYAML, write: writeYAMLFile,
		current: func(cfg map[string]any) string {
			llm, _ := cfg["llm-pi-ai"].(map[string]any)
			providers, _ := llm["providers"].(map[string]any)
			ids := make([]string, 0, len(providers))
			for k := range providers {
				ids = append(ids, k)
			}
			if len(ids) == 0 {
				return "未配置自定义供应商"
			}
			sort.Strings(ids)
			text := strings.Join(ids, "、")
			if def, ok := cfg["agent-default-model"].(map[string]any); ok {
				if p := strOf(def["provider"]); p != "" {
					text += "（默认 " + p + "/" + strOf(def["model"]) + "）"
				}
			}
			return text
		},
		apply: func(ap *applier, cfg map[string]any, profile ModelProfile, opts ApplyOptions) string {
			envName := "AGENTMGR_" + envKeyPart(profile.ID) + "_API_KEY"
			llm, _ := cfg["llm-pi-ai"].(map[string]any)
			if llm == nil {
				llm = map[string]any{}
			}
			providers, _ := llm["providers"].(map[string]any)
			if providers == nil {
				providers = map[string]any{}
			}
			models := []any{}
			for _, m := range profile.Models {
				entry := map[string]any{"id": m.ID}
				if m.Name != "" {
					entry["name"] = m.Name
				}
				if m.ContextWindow > 0 {
					entry["contextWindow"] = m.ContextWindow
				}
				if m.MaxTokens > 0 {
					entry["maxTokens"] = m.MaxTokens
				}
				models = append(models, entry)
			}
			providers[profile.ID] = map[string]any{
				"displayName": profile.Name,
				"apiKeyEnv":   envName,
				"api":         "openai-completions",
				"baseURL":     profile.BaseURL,
				"models":      models,
			}
			llm["providers"] = providers
			cfg["llm-pi-ai"] = llm
			if opts.SetDefault && profile.DefaultModel != "" {
				cfg["agent-default-model"] = map[string]any{"provider": profile.ID, "model": profile.DefaultModel}
			}
			hint := ""
			if profile.APIKey != "" {
				hint = "=" + maskProfileKey(profile.APIKey)
			}
			return "已写入供应商 " + profile.ID + "；请设置环境变量 " + envName + hint + " 后重启 DSH 生效"
		},
	}
}

// envKeyPart 把 profile id 变成合法环境变量片段。
func envKeyPart(id string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(id) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

var unsupportedAppliers = []ApplierInfo{
	{AgentID: "trae-cn", AgentName: "Trae CN", Color: "#ef4444", Support: "none", Note: "模型配置存在应用内部数据库，无法安全写入", Current: "—"},
	{AgentID: "qoder", AgentName: "Qoder", Color: "#f59e0b", Support: "none", Note: "模型配置由应用账号体系管理", Current: "—"},
	{AgentID: "codebuddy", AgentName: "CodeBuddy", Color: "#3b82f6", Support: "none", Note: "模型配置存在应用内部数据库", Current: "—"},
	{AgentID: "workbuddy", AgentName: "WorkBuddy", Color: "#10b981", Support: "none", Note: "模型配置存在应用内部数据库", Current: "—"},
	{AgentID: "agnes", AgentName: "AgnesCode", Color: "#ec4899", Support: "none", Note: "使用平台内置 OAuth 供应商体系", Current: "—"},
}

func (a *App) ListAppliers() string {
	out := []ApplierInfo{}
	for _, ap := range appliers() {
		info := ApplierInfo{
			AgentID: ap.agentID, AgentName: ap.agentName, Color: ap.color,
			Support: ap.support, Note: ap.note, Current: "未检测到配置文件",
		}
		if exists(ap.configPath) {
			info.Current = "读取失败"
			if cfg := ap.read(ap.configPath); cfg != nil {
				info.Current = ap.current(cfg)
			}
		} else {
			info.Support = "none"
			if ap.installHint != nil && ap.installHint() {
				info.Note = "已安装程序，点击「一键接入 Relay」可创建配置"
			} else {
				info.Note = "未检测到该智能体"
			}
		}
		out = append(out, info)
	}
	return toJSON(append(out, unsupportedAppliers...))
}

func applyProfileToApplier(ap *applier, profile ModelProfile, opts ApplyOptions) ApplyResult {
	cfg, err := loadForWrite(ap.configPath, ap.read)
	if err != nil {
		return ApplyResult{AgentID: ap.agentID, AgentName: ap.agentName, OK: false, Message: err.Error()}
	}
	if ap.rawApply != nil {
		var message string
		bak, err := commitWithVerify(ap.configPath, func() error {
			var e error
			message, e = ap.rawApply(ap.configPath, profile, opts)
			return e
		}, ap.read)
		if err != nil {
			return ApplyResult{AgentID: ap.agentID, AgentName: ap.agentName, OK: false, Message: err.Error(), BackupPath: bak}
		}
		return ApplyResult{AgentID: ap.agentID, AgentName: ap.agentName, OK: true, Message: message, BackupPath: bak}
	}
	message := ap.apply(ap, cfg, profile, opts)
	bak, err := commitWithVerify(ap.configPath, func() error { return ap.write(ap.configPath, cfg) }, ap.read)
	if err != nil {
		return ApplyResult{AgentID: ap.agentID, AgentName: ap.agentName, OK: false, Message: err.Error(), BackupPath: bak}
	}
	return ApplyResult{AgentID: ap.agentID, AgentName: ap.agentName, OK: true, Message: message, BackupPath: bak}
}

// ApplyModelProfile 下发到多个智能体；每个目标独立成败，单点失败不影响其他。
func (a *App) ApplyModelProfile(profileID string, agentIDs []string, optsJSON string) string {
	var opts ApplyOptions
	if optsJSON != "" {
		_ = json.Unmarshal([]byte(optsJSON), &opts)
	}

	var profile *ModelProfile
	for _, p := range loadModelProfiles() {
		if p.ID == profileID {
			copied := p
			profile = &copied
			break
		}
	}
	results := []ApplyResult{}
	if profile == nil {
		for _, id := range agentIDs {
			results = append(results, ApplyResult{AgentID: id, AgentName: id, OK: false, Message: "未找到模型配置"})
		}
		return toJSON(results)
	}

	byID := map[string]*applier{}
	for _, ap := range appliers() {
		byID[ap.agentID] = ap
	}
	for _, id := range agentIDs {
		ap, ok := byID[id]
		if !ok {
			results = append(results, ApplyResult{AgentID: id, AgentName: id, OK: false, Message: "不支持自动配置"})
			continue
		}
		if !exists(ap.configPath) {
			results = append(results, ApplyResult{AgentID: id, AgentName: ap.agentName, OK: false, Message: "未检测到配置文件"})
			continue
		}
		results = append(results, applyProfileToApplier(ap, *profile, opts))
	}
	return toJSON(results)
}

// WireAgentToGateway 一键把指定智能体接入本机 Relay 网关（支持新建缺失配置与备份）。
func (a *App) WireAgentToGateway(agentID, modelOrGroup string) string {
	var target *applier
	for _, ap := range appliers() {
		if ap.agentID == agentID {
			target = ap
			break
		}
	}
	if target == nil {
		return toJSON(ApplyResult{AgentID: agentID, AgentName: agentID, OK: false, Message: "不支持自动接入该智能体"})
	}
	if !exists(target.configPath) && (target.installHint == nil || !target.installHint()) {
		return toJSON(ApplyResult{AgentID: agentID, AgentName: target.agentName, OK: false, Message: "未检测到该智能体"})
	}

	a.mu.Lock()
	cfg := a.cfg
	gw := a.gw
	a.mu.Unlock()
	if cfg == nil {
		loaded, _, err := loadConfig()
		if err != nil {
			loaded = defaultConfig()
		}
		cfg = loaded
	}
	port := cfg.Port
	if gw != nil && gw.Addr() != "" {
		// 从 http://127.0.0.1:PORT/v1 提取真实监听端口
		addr := strings.TrimPrefix(gw.Addr(), "http://127.0.0.1:")
		addr = strings.TrimSuffix(addr, "/v1")
		if p := strings.TrimSpace(addr); p != "" {
			if n, err := fmt.Sscanf(p, "%d", &port); n == 0 || err != nil {
				port = cfg.Port
			}
		}
	}

	kind := "openai-compatible"
	baseURL := fmt.Sprintf("http://127.0.0.1:%d/v1", port)
	if agentID == "claude-code" {
		kind = "anthropic"
		baseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	} else if agentID == "gemini-cli" {
		baseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	}

	models := []ModelDef{}
	seen := map[string]bool{}
	addM := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			models = append(models, ModelDef{ID: id})
		}
	}
	if modelOrGroup != "" {
		addM(modelOrGroup)
	}
	for _, grp := range cfg.Groups {
		if grp.Enabled && grp.Pattern != "" && !strings.Contains(grp.Pattern, "*") {
			addM(grp.Pattern)
		}
	}
	for _, u := range cfg.Upstreams {
		if u.Enabled {
			for _, m := range u.servedModels() {
				addM(m)
			}
		}
	}
	if len(models) == 0 {
		addM("default")
	}

	prof := ModelProfile{
		ID:           "relay",
		Name:         "Relay Gateway",
		Kind:         kind,
		BaseURL:      baseURL,
		APIKey:       cfg.APIKey,
		Models:       models,
		DefaultModel: strings.TrimSpace(modelOrGroup),
	}
	res := applyProfileToApplier(target, prof, ApplyOptions{SetDefault: strings.TrimSpace(modelOrGroup) != ""})
	return toJSON(res)
}

type AgentBackupInfo struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
}

func (a *App) ListAgentBackups(agentID string) string {
	var target *applier
	for _, ap := range appliers() {
		if ap.agentID == agentID {
			target = ap
			break
		}
	}
	if target == nil {
		return "[]"
	}
	matches, err := filepath.Glob(target.configPath + ".agentmgr-bak-*")
	if err != nil || len(matches) == 0 {
		return "[]"
	}
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	out := make([]AgentBackupInfo, 0, len(matches))
	for _, p := range matches {
		out = append(out, AgentBackupInfo{
			Path:      p,
			Name:      filepath.Base(p),
			CreatedAt: mtimeISO(p),
		})
	}
	return toJSON(out)
}

func (a *App) RestoreAgentBackup(agentID, backupPath string) string {
	var target *applier
	for _, ap := range appliers() {
		if ap.agentID == agentID {
			target = ap
			break
		}
	}
	if target == nil {
		return toJSON(ApplyResult{AgentID: agentID, AgentName: agentID, OK: false, Message: "不支持该智能体"})
	}
	if backupPath == "" {
		matches, _ := filepath.Glob(target.configPath + ".agentmgr-bak-*")
		if len(matches) == 0 {
			return toJSON(ApplyResult{AgentID: agentID, AgentName: target.agentName, OK: false, Message: "没有可恢复的备份文件"})
		}
		sort.Strings(matches)
		backupPath = matches[len(matches)-1]
	}
	expectedPrefix := filepath.Clean(target.configPath) + ".agentmgr-bak-"
	cleanBak := filepath.Clean(backupPath)
	if !strings.HasPrefix(cleanBak, expectedPrefix) || !exists(cleanBak) {
		return toJSON(ApplyResult{AgentID: agentID, AgentName: target.agentName, OK: false, Message: "备份路径无效或不存在"})
	}
	if target.read(cleanBak) == nil {
		return toJSON(ApplyResult{AgentID: agentID, AgentName: target.agentName, OK: false, Message: "备份文件无法解析，已拒绝恢复"})
	}
	if err := copyFile(cleanBak, target.configPath); err != nil {
		return toJSON(ApplyResult{AgentID: agentID, AgentName: target.agentName, OK: false, Message: err.Error()})
	}
	return toJSON(ApplyResult{
		AgentID: agentID, AgentName: target.agentName, OK: true,
		Message: "已从备份恢复：" + filepath.Base(cleanBak), BackupPath: cleanBak,
	})
}

// FetchModelCatalog 拉取供应商的模型清单（只读，用于填充 Profile 的模型列表）。
func (a *App) FetchModelCatalog(baseURL, apiKey, kind string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return toJSON(map[string]any{"ok": false, "error": "缺少 Base URL", "models": []any{}})
	}
	req, err := http.NewRequest(http.MethodGet, base+"/models", nil)
	if err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error(), "models": []any{}})
	}
	if kind == "anthropic" {
		req.Header.Set("x-api-key", apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error(), "models": []any{}})
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return toJSON(map[string]any{
			"ok": false, "error": fmt.Sprintf("上游返回 HTTP %d", resp.StatusCode), "models": []any{},
		})
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Models []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return toJSON(map[string]any{"ok": false, "error": "无法解析模型清单", "models": []any{}})
	}
	models := []map[string]any{}
	seen := map[string]bool{}
	for _, m := range parsed.Data {
		if m.ID != "" && !seen[m.ID] {
			seen[m.ID] = true
			models = append(models, map[string]any{"id": m.ID})
		}
	}
	for _, m := range parsed.Models {
		if m.ID != "" && !seen[m.ID] {
			seen[m.ID] = true
			models = append(models, map[string]any{"id": m.ID, "name": m.DisplayName})
		}
	}
	sort.SliceStable(models, func(i, j int) bool { return strOf(models[i]["id"]) < strOf(models[j]["id"]) })
	return toJSON(map[string]any{"ok": true, "models": models})
}
