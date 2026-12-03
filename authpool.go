package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func init() {
	liveTokenResolver = loadLiveTokenForSource
}

// DiscoveredAuth 描述本机已登录的订阅/OAuth 凭证视图（永不返回明文 token）。
type DiscoveredAuth struct {
	SourceID        string   `json:"sourceId"`
	Label           string   `json:"label"`
	ProviderKind    string   `json:"providerKind"`
	BaseURL         string   `json:"baseURL"`
	DefaultModels   []string `json:"defaultModels"`
	FilePath        string   `json:"filePath"`
	Detected        bool     `json:"detected"`
	TokenMasked     string   `json:"tokenMasked,omitempty"`
	ExpiresAt       int64    `json:"expiresAt,omitempty"`
	Expired         bool     `json:"expired,omitempty"`
	HasRefresh      bool     `json:"hasRefresh,omitempty"`
	AccountHint     string   `json:"accountHint,omitempty"`
	AlreadyImported bool     `json:"alreadyImported"`
}

type rawLocalAuth struct {
	meta  DiscoveredAuth
	token string
}

func firstExistingFile(paths ...string) string {
	for _, p := range paths {
		if p != "" && exists(p) {
			return p
		}
	}
	return ""
}

func parseJWTExpiryMS(tok string) int64 {
	parts := strings.Split(tok, ".")
	if len(parts) < 2 {
		return 0
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(b, &claims) != nil || claims.Exp <= 0 {
		return 0
	}
	return claims.Exp * 1000
}

func discoverRawLocalAuths() []rawLocalAuth {
	home := homeDir()
	now := time.Now().UnixMilli()
	out := []rawLocalAuth{}

	// 1. Claude Code (~/.claude/.credentials.json)
	{
		p := filepath.Join(home, ".claude", ".credentials.json")
		item := rawLocalAuth{
			meta: DiscoveredAuth{
				SourceID: "claude-code", Label: "Claude Code OAuth",
				ProviderKind: "anthropic", BaseURL: "https://api.anthropic.com/v1",
				DefaultModels: []string{"claude-sonnet-4-5", "claude-opus-4-1", "claude-haiku-4-5"},
				FilePath:      p,
			},
		}
		if raw := readJSON(p); raw != nil {
			if oauth, ok := raw["claudeAiOauth"].(map[string]any); ok {
				if tok := strOf(oauth["accessToken"]); tok != "" {
					item.meta.Detected = true
					item.token = tok
					item.meta.TokenMasked = maskKey(tok)
					item.meta.ExpiresAt = intOf(oauth["expiresAt"])
					if item.meta.ExpiresAt > 0 && item.meta.ExpiresAt <= now {
						item.meta.Expired = true
					}
					item.meta.HasRefresh = strOf(oauth["refreshToken"]) != ""
					item.meta.AccountHint = strOf(oauth["subscriptionType"])
				}
			}
		}
		out = append(out, item)
	}

	// 2. Codex CLI (~/.codex/auth.json)
	{
		p := filepath.Join(home, ".codex", "auth.json")
		item := rawLocalAuth{
			meta: DiscoveredAuth{
				SourceID: "codex", Label: "Codex CLI / ChatGPT Plus",
				ProviderKind: "openai-responses", BaseURL: "https://api.openai.com/v1",
				DefaultModels: []string{"gpt-5", "gpt-5-codex", "o3"},
				FilePath:      p,
			},
		}
		if raw := readJSON(p); raw != nil {
			tok := strOf(raw["OPENAI_API_KEY"])
			var exp int64
			var hasRefresh bool
			if toks, ok := raw["tokens"].(map[string]any); ok {
				if t := strOf(toks["access_token"]); t != "" {
					tok = t
					exp = parseJWTExpiryMS(t)
				}
				hasRefresh = strOf(toks["refresh_token"]) != ""
			}
			if tok != "" {
				item.meta.Detected = true
				item.token = tok
				item.meta.TokenMasked = maskKey(tok)
				item.meta.ExpiresAt = exp
				item.meta.Expired = exp > 0 && exp <= now
				item.meta.HasRefresh = hasRefresh
				item.meta.AccountHint = strOf(raw["auth_mode"])
			}
		}
		out = append(out, item)
	}

	// 3. Gemini CLI (~/.gemini/oauth_creds.json)
	{
		p := filepath.Join(home, ".gemini", "oauth_creds.json")
		item := rawLocalAuth{
			meta: DiscoveredAuth{
				SourceID: "gemini-cli", Label: "Gemini CLI OAuth",
				ProviderKind: "gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta",
				DefaultModels: []string{"gemini-2.5-pro", "gemini-2.5-flash"},
				FilePath:      p,
			},
		}
		if raw := readJSON(p); raw != nil {
			if tok := strOf(raw["access_token"]); tok != "" {
				item.meta.Detected = true
				item.token = tok
				item.meta.TokenMasked = maskKey(tok)
				item.meta.ExpiresAt = intOf(raw["expiry_date"])
				item.meta.Expired = item.meta.ExpiresAt > 0 && item.meta.ExpiresAt <= now
				item.meta.HasRefresh = strOf(raw["refresh_token"]) != ""
			}
		}
		out = append(out, item)
	}

	// 4. GitHub Copilot (~/.config/github-copilot/hosts.json | apps.json)
	{
		p := firstExistingFile(
			filepath.Join(home, ".config", "github-copilot", "hosts.json"),
			filepath.Join(home, ".config", "github-copilot", "apps.json"),
			filepath.Join(localAppDataDir(), "github-copilot", "hosts.json"),
			filepath.Join(localAppDataDir(), "github-copilot", "apps.json"),
		)
		if p == "" {
			p = filepath.Join(home, ".config", "github-copilot", "hosts.json")
		}
		item := rawLocalAuth{
			meta: DiscoveredAuth{
				SourceID: "copilot", Label: "GitHub Copilot",
				ProviderKind: "openai", BaseURL: "https://api.githubcopilot.com",
				DefaultModels: []string{"gpt-4o", "claude-sonnet-4"},
				FilePath:      p,
			},
		}
		if raw := readJSON(p); raw != nil {
			for k, v := range raw {
				if entry, ok := v.(map[string]any); ok {
					if tok := strOf(entry["oauth_token"]); tok != "" {
						item.meta.Detected = true
						item.token = tok
						item.meta.TokenMasked = maskKey(tok)
						item.meta.AccountHint = firstNonEmpty(strOf(entry["user"]), k)
						break
					}
				}
			}
		}
		out = append(out, item)
	}

	// 5. OpenCode (~/.local/share/opencode/auth.json)
	{
		p := firstExistingFile(
			filepath.Join(home, ".local", "share", "opencode", "auth.json"),
			filepath.Join(localAppDataDir(), "opencode", "auth.json"),
		)
		if p == "" {
			p = filepath.Join(home, ".local", "share", "opencode", "auth.json")
		}
		item := rawLocalAuth{
			meta: DiscoveredAuth{
				SourceID: "opencode", Label: "OpenCode Auth",
				ProviderKind: "openai", BaseURL: "https://api.openai.com/v1",
				DefaultModels: []string{"gpt-4o"},
				FilePath:      p,
			},
		}
		if raw := readJSON(p); raw != nil {
			for prov, v := range raw {
				if entry, ok := v.(map[string]any); ok {
					tok := firstNonEmpty(strOf(entry["access"]), strOf(entry["key"]), strOf(entry["token"]))
					if tok != "" {
						item.meta.Detected = true
						item.token = tok
						item.meta.TokenMasked = maskKey(tok)
						item.meta.ExpiresAt = intOf(entry["expires"])
						item.meta.Expired = item.meta.ExpiresAt > 0 && item.meta.ExpiresAt <= now
						item.meta.HasRefresh = strOf(entry["refresh"]) != ""
						item.meta.AccountHint = prov
						break
					}
				}
			}
		}
		out = append(out, item)
	}

	// 6. ZCode (~/.zcode/v2/credentials.json)
	{
		p := filepath.Join(home, ".zcode", "v2", "credentials.json")
		item := rawLocalAuth{
			meta: DiscoveredAuth{
				SourceID: "zcode", Label: "ZCode Credentials",
				ProviderKind: "openai", BaseURL: "https://open.bigmodel.cn/api/paas/v4",
				DefaultModels: []string{"glm-4.6"},
				FilePath:      p,
			},
		}
		if raw := readJSON(p); raw != nil {
			tok := firstNonEmpty(strOf(raw["apiKey"]), strOf(raw["api_key"]), strOf(raw["token"]), strOf(raw["accessToken"]))
			if tok != "" {
				item.meta.Detected = true
				item.token = tok
				item.meta.TokenMasked = maskKey(tok)
			}
		}
		out = append(out, item)
	}

	return out
}

// loadLiveTokenForSource 在网关请求调度前优先检查 Relay OAuth Vault 并按需续期，再回退读取本机 CLI 凭证。
func loadLiveTokenForSource(sourceID string) (string, int64, bool) {
	if sourceID == "" {
		return "", 0, false
	}
	if tok, exp, _, err := refreshCredentialIfNeeded(sourceID, false); err == nil && tok != "" {
		return tok, exp, true
	}
	for _, item := range discoverRawLocalAuths() {
		if item.meta.SourceID == sourceID && item.meta.Detected && item.token != "" {
			return item.token, item.meta.ExpiresAt, true
		}
	}
	return "", 0, false
}

func (a *App) DiscoverLocalAuths() string {
	a.mu.Lock()
	cfg := a.cfg
	a.mu.Unlock()
	imported := map[string]bool{}
	if cfg != nil {
		for _, u := range cfg.Upstreams {
			if u.AuthSource != "" {
				imported[u.AuthSource] = true
			}
		}
	}
	now := time.Now().UnixMilli()
	items := discoverRawLocalAuths()
	out := make([]DiscoveredAuth, 0, len(items)+4)
	for _, c := range loadOAuthCredentials() {
		srcID := "oauth:" + c.ID
		out = append(out, DiscoveredAuth{
			SourceID:        srcID,
			Label:           firstNonEmpty(c.Label, c.Provider+" OAuth"),
			ProviderKind:    c.ProviderKind,
			BaseURL:         c.BaseURL,
			DefaultModels:   c.DefaultModels,
			FilePath:        oauthTokensPath(),
			Detected:        c.AccessToken != "",
			TokenMasked:     maskKey(c.AccessToken),
			ExpiresAt:       c.ExpiresAt,
			Expired:         c.ExpiresAt > 0 && c.ExpiresAt <= now,
			HasRefresh:      c.RefreshToken != "",
			AccountHint:     c.AccountHint,
			AlreadyImported: imported[srcID],
		})
	}
	for _, item := range items {
		m := item.meta
		m.AlreadyImported = imported[m.SourceID]
		out = append(out, m)
	}
	return toJSON(out)
}

func (a *App) ImportLocalAuth(sourceID, group string) string {
	var found *rawLocalAuth
	for _, item := range discoverRawLocalAuths() {
		if item.meta.SourceID == sourceID {
			copied := item
			found = &copied
			break
		}
	}
	if found == nil || !found.meta.Detected || found.token == "" {
		return toJSON(map[string]any{"ok": false, "error": "未在本机检测到可用的 " + sourceID + " 登录凭证"})
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	baseCfg := a.cfg
	if baseCfg == nil {
		cfg, _, err := loadConfig()
		if err != nil {
			cfg = defaultConfig()
		}
		baseCfg = cfg
	}
	nextCfg := baseCfg.clone()

	grp := strings.TrimSpace(group)
	if grp == "" {
		grp = found.meta.SourceID
	}
	id := "auth-" + found.meta.SourceID
	updated := Upstream{
		ID:            id,
		Name:          found.meta.Label,
		BaseURL:       found.meta.BaseURL,
		APIKey:        found.token,
		Model:         found.meta.DefaultModels[0],
		Models:        append([]string{}, found.meta.DefaultModels...),
		Kind:          found.meta.ProviderKind,
		Group:         grp,
		Weight:        5,
		AuthSource:    found.meta.SourceID,
		AuthExpiresAt: found.meta.ExpiresAt,
		Enabled:       true,
	}

	replaced := false
	for i := range nextCfg.Upstreams {
		if nextCfg.Upstreams[i].ID == id || nextCfg.Upstreams[i].AuthSource == found.meta.SourceID {
			updated.ID = nextCfg.Upstreams[i].ID
			nextCfg.Upstreams[i] = updated
			replaced = true
			break
		}
	}
	if !replaced {
		nextCfg.Upstreams = append(nextCfg.Upstreams, updated)
	}
	nextCfg.applyDefaults()
	if err := nextCfg.save(); err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error()})
	}
	a.cfg = nextCfg
	if a.router != nil {
		a.router.Save(a.cfg)
	}
	pub := updated
	pub.APIKey = maskKey(pub.APIKey)
	return toJSON(map[string]any{"ok": true, "upstream": pub})
}

var _ = os.Stat
