package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"relay/internal/vault"
)

// Upstream 既是上游连接配置，也是账号池里的一个可路由账号：
// 同一个模型可以挂多条记录（多家供应商、同一家的多个 key），由 router.go 选出候选。
type Upstream struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseURL"`
	APIKey  string `json:"apiKey"`
	Model   string `json:"model"`
	Kind    string `json:"kind"` // openai（默认）| anthropic

	// Models 为该账号可服务的模型列表；留空时回落到 Model，Model 也留空则视为通配。
	Models []string `json:"models,omitempty"`
	// ModelMap 把客户端请求的模型名映射到该上游实际模型名（支持 "*" 通配）。
	ModelMap map[string]string `json:"modelMap,omitempty"`
	// Group 仅用于账号面板归类（同供应商的多条 key 可填同一个值）。
	Group string `json:"group,omitempty"`
	// Weight 为路由权重，0 视为 1；越大越优先被选中。
	Weight int `json:"weight,omitempty"`
	// MaxConcurrent 为单账号并发上限，0 视为不限。
	MaxConcurrent int `json:"maxConcurrent,omitempty"`
	// QuotaLimitTokens / QuotaLimitUSD 为单账号每日配额上限（0 表示不限）。
	QuotaLimitTokens int64   `json:"quotaLimitTokens,omitempty"`
	QuotaLimitUSD    float64 `json:"quotaLimitUsd,omitempty"`
	// AuthSource 标记本机自动导入的凭证来源（如 claude-code/codex/gemini-cli），请求前自动检查刷新。
	AuthSource    string `json:"authSource,omitempty"`
	AuthExpiresAt int64  `json:"authExpiresAt,omitempty"`
	Enabled       bool   `json:"enabled"`
}

// RouteTarget 是路由组里的一条候选目标（可按账号 ID 或账号分组展开，并可重写目标模型）。
type RouteTarget struct {
	AccountID   string `json:"accountId,omitempty"`
	Group       string `json:"group,omitempty"`
	TargetModel string `json:"targetModel,omitempty"`
}

// RoutingGroup 定义虚拟模型/路由组（支持精确名、通配模式或 group/<name>）。
type RoutingGroup struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Pattern  string        `json:"pattern"`
	Strategy string        `json:"strategy"` // priority | round-robin | weighted | quota-aware
	Targets  []RouteTarget `json:"targets"`
	Enabled  bool          `json:"enabled"`
}

// PrivacyConfig 控制网关出站隐私脱敏与响应回填。
type PrivacyConfig struct {
	Enabled           bool     `json:"enabled"`
	MaskSecrets       bool     `json:"maskSecrets"`
	MaskPII           bool     `json:"maskPii"`
	RestoreInResponse bool     `json:"restoreInResponse"`
	CustomPatterns    []string `json:"customPatterns,omitempty"`
}

const appVersion = "1.3.1"

// configSchema 随配置结构升级递增，loadConfig 据此决定是否先备份再迁移。
const configSchema = 3

type Price struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
}

type Config struct {
	SchemaVersion   int              `json:"schemaVersion"`
	Port            int              `json:"port"`
	APIKey          string           `json:"apiKey"`
	Upstreams       []Upstream       `json:"upstreams"`
	Groups          []RoutingGroup   `json:"groups,omitempty"`
	SessionAffinity bool             `json:"sessionAffinity"`
	AffinityTTLSec  int              `json:"affinityTtlSec"`
	Privacy         PrivacyConfig    `json:"privacy"`
	RateUSDCNY      float64          `json:"rateUsdCny"`
	Prices          map[string]Price `json:"prices"`
	UpdateURL       string           `json:"updateUrl"`
}

const defaultUpdateURL = "https://cnb.cool/WeiGuangXunTu/AgentTower/-/releases/latest/download/latest.json"

func defaultPrices() map[string]Price {
	return map[string]Price{
		"gpt-4o":        {Input: 2.5, Output: 10, CacheRead: 1.25},
		"gpt-4o-mini":   {Input: 0.15, Output: 0.6, CacheRead: 0.075},
		"claude-sonnet": {Input: 3, Output: 15, CacheRead: 0.3, CacheWrite: 3.75},
		"deepseek-chat": {Input: 0.27, Output: 1.1, CacheRead: 0.07},
		"qwen":          {Input: 0.3, Output: 0.9},
		"glm":           {Input: 0.3, Output: 1.1},
	}
}

func configDir() string {
	return filepath.Join(homeDir(), ".relay")
}

func configPath() string { return filepath.Join(configDir(), "config.json") }

func newAPIKey() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "atgw-relay-fallback"
	}
	return "atgw-" + base64.RawURLEncoding.EncodeToString(b)
}

func defaultConfig() *Config {
	return &Config{
		SchemaVersion:   configSchema,
		Port:            8790,
		APIKey:          newAPIKey(),
		Upstreams:       []Upstream{},
		Groups:          []RoutingGroup{},
		SessionAffinity: true,
		AffinityTTLSec:  1800,
		Privacy: PrivacyConfig{
			Enabled:           false,
			MaskSecrets:       true,
			MaskPII:           false,
			RestoreInResponse: true,
		},
		RateUSDCNY: 7.2,
		Prices:     defaultPrices(),
		UpdateURL:  defaultUpdateURL,
	}
}

// loadConfig 只在「文件存在但内容无法解析」时返回 error。
// 迁移写盘失败不算致命：已解析的配置照旧返回，failure 以 warning 形式交给调用方提示，
// 否则调用方会退回 defaultConfig()，用空上游 + 新 key 顶掉磁盘上的真实配置。
func loadConfig() (*Config, string, error) {
	b, err := os.ReadFile(configPath())
	if err != nil {
		cfg := defaultConfig()
		return cfg, "", cfg.save()
	}
	// 先解到空结构体，才能区分「字段缺失」与「默认值」——否则旧配置永远看不到 schemaVersion。
	cfg := &Config{}
	if err := json.Unmarshal(b, cfg); err != nil {
		return nil, "", err
	}
	cfg.unsealSecrets(configDir())
	older := cfg.SchemaVersion < configSchema
	cfg.applyDefaults()
	if !older {
		return cfg, "", nil
	}
	// 迁移前留一份原文件快照，写坏也能回退。
	if err := backupConfigFile(b); err != nil {
		return cfg, fmt.Sprintf("配置升级未能备份（%v），当前使用已解析的配置", err), nil
	}
	if err := cfg.save(); err != nil {
		return cfg, fmt.Sprintf("配置升级未能写回（%v），当前使用已解析的配置", err), nil
	}
	return cfg, "", nil
}

// applyDefaults 补齐缺失字段，并把 schema 之前的扁平上游规范化成账号池成员。
func (c *Config) applyDefaults() {
	wasOlder := c.SchemaVersion < configSchema
	if c.Port == 0 {
		c.Port = 8790
	}
	if c.RateUSDCNY == 0 {
		c.RateUSDCNY = 7.2
	}
	if c.APIKey == "" {
		c.APIKey = newAPIKey()
	}
	if c.Prices == nil {
		c.Prices = defaultPrices()
	}
	if c.UpdateURL == "" {
		c.UpdateURL = defaultUpdateURL
	}
	if c.Upstreams == nil {
		c.Upstreams = []Upstream{}
	}
	if c.Groups == nil {
		c.Groups = []RoutingGroup{}
	}
	if c.AffinityTTLSec <= 0 {
		c.AffinityTTLSec = 1800
	}
	if wasOlder {
		c.SessionAffinity = true
		if !c.Privacy.MaskSecrets && !c.Privacy.MaskPII && !c.Privacy.RestoreInResponse {
			c.Privacy.MaskSecrets = true
			c.Privacy.RestoreInResponse = true
		}
	}
	for i := range c.Upstreams {
		u := &c.Upstreams[i]
		if u.Kind == "" {
			u.Kind = "openai"
		}
		if len(u.Models) == 0 && u.Model != "" {
			u.Models = []string{u.Model}
		}
	}
	c.SchemaVersion = configSchema
}

func backupConfigFile(original []byte) error {
	path := filepath.Join(configDir(), fmt.Sprintf("config.json.bak-%d", time.Now().Unix()))
	return os.WriteFile(path, original, 0600)
}

func (c *Config) unsealSecrets(dir string) {
	c.APIKey = vault.Unseal(dir, c.APIKey)
	for i := range c.Upstreams {
		c.Upstreams[i].APIKey = vault.Unseal(dir, c.Upstreams[i].APIKey)
	}
}

func (c *Config) save() error {
	dir := configDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	toDisk := c.clone()
	toDisk.APIKey = vault.Seal(dir, toDisk.APIKey)
	for i := range toDisk.Upstreams {
		toDisk.Upstreams[i].APIKey = vault.Seal(dir, toDisk.Upstreams[i].APIKey)
	}
	b, err := json.MarshalIndent(toDisk, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configPath(), append(b, '\n'), 0600)
}

func (c *Config) clone() *Config {
	if c == nil {
		return defaultConfig()
	}
	out := *c
	if c.Upstreams != nil {
		out.Upstreams = make([]Upstream, len(c.Upstreams))
		for i, u := range c.Upstreams {
			if u.Models != nil {
				u.Models = append([]string(nil), u.Models...)
			}
			if u.ModelMap != nil {
				mm := make(map[string]string, len(u.ModelMap))
				for k, v := range u.ModelMap {
					mm[k] = v
				}
				u.ModelMap = mm
			}
			out.Upstreams[i] = u
		}
	} else {
		out.Upstreams = []Upstream{}
	}
	if c.Groups != nil {
		out.Groups = make([]RoutingGroup, len(c.Groups))
		for i, g := range c.Groups {
			if g.Targets != nil {
				g.Targets = append([]RouteTarget(nil), g.Targets...)
			}
			out.Groups[i] = g
		}
	} else {
		out.Groups = []RoutingGroup{}
	}
	if c.Privacy.CustomPatterns != nil {
		out.Privacy.CustomPatterns = append([]string(nil), c.Privacy.CustomPatterns...)
	}
	if c.Prices != nil {
		prices := make(map[string]Price, len(c.Prices))
		for k, v := range c.Prices {
			prices[k] = v
		}
		out.Prices = prices
	} else {
		out.Prices = defaultPrices()
	}
	return &out
}

func (c *Config) public() Config {
	out := *c.clone()
	out.APIKey = maskKey(out.APIKey)
	for i := range out.Upstreams {
		out.Upstreams[i].APIKey = maskKey(out.Upstreams[i].APIKey)
	}
	return out
}

func maskKey(s string) string {
	if s == "" {
		return ""
	}
	// 短 key 直接全遮：切片到 4 字符会 panic，设置页于是卡在「加载中」。
	if len(s) < 4 {
		return "****"
	}
	if len(s) <= 12 {
		return s[:4] + "****"
	}
	return s[:8] + "****" + s[len(s)-4:]
}

func (c *Config) upstreamByModel(model string) *Upstream {
	for i := range c.Upstreams {
		if c.Upstreams[i].serves(model) {
			return &c.Upstreams[i]
		}
	}
	return nil
}

// serves 判断该账号能否服务某个模型。显式声明的模型列表是权威：只要账号写了 Models，
// 就不再回落到旧的单模型字段与 ID/名称别名，否则用户把某个模型从列表里删掉后流量仍会打过去。
// 未声明任何模型（Models 与 Model 都空）的账号视为通配。
func (u *Upstream) serves(model string) bool {
	if !u.Enabled {
		return false
	}
	if model == "" {
		return true
	}
	for k := range u.ModelMap {
		if k == "*" || strings.EqualFold(k, model) {
			return true
		}
	}
	if len(u.Models) > 0 {
		for _, m := range u.Models {
			if m == "*" || strings.EqualFold(m, model) {
				return true
			}
		}
		return false
	}
	if u.Model != "" {
		return strings.EqualFold(u.Model, model) ||
			strings.EqualFold(u.ID, model) || strings.EqualFold(u.Name, model)
	}
	return true
}

// resolveModel 根据账号的 ModelMap 把请求模型名映射为上游实际模型名。
func (u *Upstream) resolveModel(requested string) string {
	for k, v := range u.ModelMap {
		if strings.EqualFold(k, requested) && v != "" {
			return v
		}
	}
	if v := u.ModelMap["*"]; v != "" {
		return v
	}
	return requested
}

// weight 返回路由权重，0 视为 1，避免权重字段缺失的旧配置被排到所有账号之后。
func (u *Upstream) weight() int {
	if u.Weight <= 0 {
		return 1
	}
	return u.Weight
}

// servedModels 汇总该账号声明的模型（面板与 /v1/models 用）。
func (u *Upstream) servedModels() []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(m string) {
		if m != "" && m != "*" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	if len(u.Models) > 0 {
		for _, m := range u.Models {
			add(m)
		}
	} else if u.Model != "" {
		add(u.Model)
	}
	for k := range u.ModelMap {
		add(k)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// 按模型名最长子串匹配内置单价，返回每百万 token 的美元价格。
func (c *Config) priceFor(model string) (Price, bool) {
	key := strings.ToLower(model)
	best := ""
	for name := range c.Prices {
		if strings.Contains(key, strings.ToLower(name)) && len(name) > len(best) {
			best = name
		}
	}
	if best == "" {
		return Price{}, false
	}
	return c.Prices[best], true
}

func costUSD(c *Config, model string, in, out, cacheRead, cacheWrite int64) float64 {
	p, ok := c.priceFor(model)
	if !ok {
		return 0
	}
	return (float64(in)*p.Input + float64(out)*p.Output + float64(cacheRead)*p.CacheRead + float64(cacheWrite)*p.CacheWrite) / 1_000_000
}
