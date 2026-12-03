package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pkg/browser"
)

var cliCommands = map[string]bool{
	"serve": true, "status": true, "accounts": true, "models": true,
	"use": true, "restore": true, "scan": true, "audit": true,
	"sync": true, "auth": true, "probe": true, "doctor": true,
	"version": true, "help": true,
	"-h": true, "--help": true, "-v": true, "--version": true,
}

func isCLISubcommand(arg string) bool {
	return cliCommands[strings.ToLower(strings.TrimSpace(arg))]
}

func runCLI(args []string) int {
	return runCLIWithOut(args, os.Stdout, os.Stderr)
}

func runCLIWithOut(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printCLIHelp(stdout)
		return 0
	}
	cmd := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]

	switch cmd {
	case "help", "-h", "--help":
		printCLIHelp(stdout)
		return 0
	case "version", "-v", "--version":
		_, _ = fmt.Fprintf(stdout, "Relay v%s\n", appVersion)
		return 0
	case "serve":
		return cliServe(rest, stdout, stderr)
	case "status":
		return cliStatus(stdout)
	case "accounts", "models":
		return cliAccounts(stdout)
	case "use":
		return cliUse(rest, stdout, stderr)
	case "restore":
		return cliRestore(rest, stdout, stderr)
	case "scan":
		return cliScan(stdout)
	case "audit":
		return cliAudit(rest, stdout, stderr)
	case "sync":
		return cliSync(rest, stdout)
	case "auth":
		return cliAuth(rest, stdout, stderr)
	case "probe":
		return cliProbe(rest, stdout, stderr)
	case "doctor":
		return cliDoctor(stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "未知命令: %s\n", cmd)
		printCLIHelp(stderr)
		return 2
	}
}

func printCLIHelp(w io.Writer) {
	_, _ = fmt.Fprintf(w, `Relay v%s — AI 编码智能体治理台与多协议网关

用法:
  relay                                启动桌面应用 (GUI + 系统托盘)
  relay serve [--port N] [--no-ui] [--open]
                                       以前台/无头模式启动多协议网关、MCP Hub 与 Web 控制台
  relay status                         查看网关运行状态、今日用量与路由组
  relay accounts | models              查看上游账号池、配额与冷却状态
  relay probe [account-id]             主动探测账号额度/余额与连通延迟
  relay auth <login|refresh|list>      OAuth 交互式登录 (PKCE/Device)、手动刷新或列举凭证
  relay use <agent> [model]            一键接入指定智能体 (支持 22+ 主流与长尾工具)
  relay restore <agent>                从最近一次备份恢复智能体配置
  relay scan                           扫描本机安装的 AI 编码智能体
  relay audit [repo-path]              执行只读安全体检或本地仓库安全审查 (高危返回码 1)
  relay sync [--agents a,b]            同步团队共享库指令与 Relay MCP Hub 到已安装智能体
  relay doctor                         运行多协议转换、Privacy Shield 与网关闭环自检
  relay version                        显示版本号
`, appVersion)
}

func loadCLIApp() (*App, func()) {
	cfg, _, err := loadConfig()
	if err != nil {
		cfg = defaultConfig()
	}
	st, _ := openStore()
	router := NewRouter(filepath.Join(configDir(), "state.json"))
	app := &App{cfg: cfg, store: st, router: router}
	return app, func() {
		if st != nil {
			_ = st.Close()
		}
	}
}

func cliServe(args []string, stdout, stderr io.Writer) int {
	app, cleanup := loadCLIApp()
	defer cleanup()

	enableUI := true
	openUI := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--port", "-p":
			if i+1 < len(args) {
				if p, err := strconv.Atoi(args[i+1]); err == nil && p > 0 && p < 65536 {
					app.cfg.Port = p
				}
				i++
			}
		case "--no-ui":
			enableUI = false
		case "--open":
			openUI = true
		}
	}
	app.gw = newGateway(func() *Config { return app.configSnapshot() }, app.store, app.router)
	if enableUI {
		app.gw.EnableWebUI(app)
	}
	if err := app.gw.Start(); err != nil {
		_, _ = fmt.Fprintf(stderr, "启动网关失败: %v\n", err)
		return 1
	}
	app.startQueueWorker()
	app.startAuthRefresher()
	defer func() {
		app.stopAuthRefresher()
		app.stopQueueWorker()
		app.gw.Stop()
		if app.router != nil {
			app.router.Flush()
		}
	}()

	base := strings.TrimSuffix(app.gw.Addr(), "/v1")
	_, _ = fmt.Fprintf(stdout, "Relay v%s 网关已启动\n", appVersion)
	if enableUI {
		_, _ = fmt.Fprintf(stdout, "  Web 控制台:       %s/\n", base)
		if openUI {
			go func() { _ = browser.OpenURL(base + "/") }()
		}
	}
	_, _ = fmt.Fprintf(stdout, "  OpenAI Chat:      %s/v1/chat/completions\n", base)
	_, _ = fmt.Fprintf(stdout, "  Anthropic:        %s/v1/messages\n", base)
	_, _ = fmt.Fprintf(stdout, "  OpenAI Responses: %s/v1/responses\n", base)
	_, _ = fmt.Fprintf(stdout, "  Google Gemini:    %s/v1beta/models/{model}:generateContent\n", base)
	_, _ = fmt.Fprintf(stdout, "  MCP Hub:          %s/mcp\n", base)
	_, _ = fmt.Fprintf(stdout, "  API Key:          %s\n", maskKey(app.cfg.APIKey))

	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	_, _ = fmt.Fprintln(stdout, "\n正在优雅退出 Relay 网关...")
	return 0
}

func cliStatus(stdout io.Writer) int {
	app, cleanup := loadCLIApp()
	defer cleanup()

	base := fmt.Sprintf("http://127.0.0.1:%d", app.cfg.Port)
	running := false
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	req, _ := http.NewRequest(http.MethodGet, base+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+app.cfg.APIKey)
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
		running = resp.StatusCode == http.StatusOK
	}

	var tokens int64
	var costUSD float64
	if app.store != nil {
		tokens, costUSD = app.store.TodayUsageSummary("*")
	}
	stateText := "离线"
	if running {
		stateText = "运行中"
	}
	_, _ = fmt.Fprintf(stdout, "Relay v%s · 网关状态: %s (%s)\n", appVersion, stateText, base)
	_, _ = fmt.Fprintf(stdout, "今日网关用量: %d tokens · $%.4f (≈ ¥%.2f)\n", tokens, costUSD, costUSD*app.cfg.RateUSDCNY)
	_, _ = fmt.Fprintf(stdout, "上游账号: %d · 路由组: %d · 隐私护盾: %v · 会话亲和: %v\n",
		len(app.cfg.Upstreams), len(app.cfg.Groups), app.cfg.Privacy.Enabled, app.cfg.SessionAffinity)
	return 0
}

func cliAccounts(stdout io.Writer) int {
	app, cleanup := loadCLIApp()
	defer cleanup()

	var daily map[string]AccountDailyUsage
	if app.store != nil {
		daily = app.store.TodayUsageByAccount()
	}
	snaps := app.router.SnapshotWithUsage(app.cfg, daily)
	if len(snaps) == 0 {
		_, _ = fmt.Fprintln(stdout, "尚未配置上游账号。")
	} else {
		_, _ = fmt.Fprintf(stdout, "%-16s %-16s %-10s %-8s %-12s %s\n", "ID", "名称", "协议", "权重", "状态", "模型")
		for _, s := range snaps {
			status := "可用"
			if !s.Enabled {
				status = "停用"
			} else if s.CoolingForMS > 0 {
				status = fmt.Sprintf("冷却 %ds", (s.CoolingForMS+999)/1000)
			} else if s.AuthFailed {
				status = "鉴权失败"
			}
			_, _ = fmt.Fprintf(stdout, "%-16s %-16s %-10s %-8d %-12s %s\n",
				s.ID, clip(s.Name, 16), s.Kind, s.Weight, status, strings.Join(s.Models, ","))
		}
	}
	if len(app.cfg.Groups) > 0 {
		_, _ = fmt.Fprintln(stdout, "\n路由组:")
		for _, g := range app.cfg.Groups {
			_, _ = fmt.Fprintf(stdout, "  - %s (pattern=%s, strategy=%s, enabled=%v, targets=%d)\n",
				g.Name, g.Pattern, g.Strategy, g.Enabled, len(g.Targets))
		}
	}
	return 0
}

func cliUse(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "用法: relay use <agent> [model-or-group]")
		return 2
	}
	app, cleanup := loadCLIApp()
	defer cleanup()
	model := ""
	if len(args) > 1 {
		model = args[1]
	}
	var res ApplyResult
	_ = json.Unmarshal([]byte(app.WireAgentToGateway(args[0], model)), &res)
	if !res.OK {
		_, _ = fmt.Fprintf(stderr, "接入失败 (%s): %s\n", args[0], res.Message)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "已接入 %s: %s\n", res.AgentName, res.Message)
	if res.BackupPath != "" {
		_, _ = fmt.Fprintf(stdout, "原配置已备份至: %s\n", res.BackupPath)
	}
	return 0
}

func cliRestore(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "用法: relay restore <agent>")
		return 2
	}
	app, cleanup := loadCLIApp()
	defer cleanup()
	var res ApplyResult
	_ = json.Unmarshal([]byte(app.RestoreAgentBackup(args[0], "")), &res)
	if !res.OK {
		_, _ = fmt.Fprintf(stderr, "恢复失败 (%s): %s\n", args[0], res.Message)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "已恢复 %s: %s\n", res.AgentName, res.Message)
	return 0
}

func cliScan(stdout io.Writer) int {
	res := scanAll("")
	_, _ = fmt.Fprintf(stdout, "%-14s %-20s %-10s %-10s %-6s %-6s %s\n",
		"ID", "名称", "安装状态", "版本", "Skills", "MCP", "项目数")
	for _, snap := range res.Snapshots {
		if !snap.Info.Detected && snap.Info.InstallState != "installed" {
			continue
		}
		ver := snap.Info.Version
		if ver == "" {
			ver = "-"
		}
		_, _ = fmt.Fprintf(stdout, "%-14s %-20s %-10s %-10s %-6d %-6d %d\n",
			snap.Info.ID, clip(snap.Info.Name, 20), snap.Info.InstallState, ver,
			snap.Info.SkillCount, snap.Info.McpCount, snap.Info.ProjectCount)
	}
	return 0
}

func cliAudit(args []string, stdout, stderr io.Writer) int {
	app, cleanup := loadCLIApp()
	defer cleanup()

	highCount := 0
	if len(args) > 0 {
		repo := args[0]
		res, err := runRepoSecurityScan(repo)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "仓库审查失败: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "仓库审查: %s (扫描 %d 文件, Semgrep=%v)\n", res.Repo, res.ScannedFiles, res.Semgrep.Available)
		for _, f := range res.Findings {
			if f.Severity == "high" || f.Severity == "critical" {
				highCount++
			}
			_, _ = fmt.Fprintf(stdout, "  [%s] %s (%s:%d) — %s\n", strings.ToUpper(f.Severity), f.Kind, f.Path, f.Line, f.Snippet)
		}
		_, _ = fmt.Fprintf(stdout, "共发现 %d 项风险（高危 %d 项）\n", len(res.Findings), highCount)
	} else {
		var res SecurityScanResult
		_ = json.Unmarshal([]byte(app.RunSecurityScan()), &res)
		_, _ = fmt.Fprintf(stdout, "本机配置安全体检 (检查 %d 路径, 扫描 %d 文件)\n", res.CheckedPaths, res.ScannedFiles)
		for _, f := range res.Findings {
			if f.Severity == "high" || f.Severity == "critical" {
				highCount++
			}
			_, _ = fmt.Fprintf(stdout, "  [%s] %s (%s:%d) — %s\n", strings.ToUpper(f.Severity), f.Kind, f.Path, f.Line, f.Snippet)
		}
		_, _ = fmt.Fprintf(stdout, "共发现 %d 项风险（高危 %d 项）\n", len(res.Findings), highCount)
	}
	if highCount > 0 {
		return 1
	}
	return 0
}

func cliSync(args []string, stdout io.Writer) int {
	app, cleanup := loadCLIApp()
	defer cleanup()
	var agents []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--agents" && i+1 < len(args) {
			for _, part := range strings.Split(args[i+1], ",") {
				if p := strings.TrimSpace(part); p != "" {
					agents = append(agents, p)
				}
			}
			i++
		}
	}
	lib := loadLibrary()
	if strings.TrimSpace(lib.SharedInstructions) != "" {
		var instrRes []ApplyResult
		_ = json.Unmarshal([]byte(app.SyncInstructionsToAgents(agents, lib.SharedInstructions)), &instrRes)
		for _, r := range instrRes {
			_, _ = fmt.Fprintf(stdout, "[指令] %s: ok=%v %s\n", r.AgentID, r.OK, r.Message)
		}
	}
	var hubRes []ApplyResult
	_ = json.Unmarshal([]byte(app.WireRelayMcpHub(agents)), &hubRes)
	for _, r := range hubRes {
		_, _ = fmt.Fprintf(stdout, "[MCP Hub] %s: ok=%v %s\n", r.AgentID, r.OK, r.Message)
	}
	return 0
}

func cliAuth(args []string, stdout, stderr io.Writer) int {
	app, cleanup := loadCLIApp()
	defer cleanup()

	sub := "list"
	if len(args) > 0 {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
	}
	switch sub {
	case "list", "ls":
		var list []DiscoveredAuth
		_ = json.Unmarshal([]byte(app.DiscoverLocalAuths()), &list)
		_, _ = fmt.Fprintf(stdout, "%-20s %-18s %-10s %-10s %s\n", "来源ID", "名称", "协议", "状态", "账号提示")
		for _, a := range list {
			st := "未登录"
			if a.Detected {
				if a.Expired {
					st = "已过期"
				} else if a.AlreadyImported {
					st = "已入池"
				} else {
					st = "已检测"
				}
			}
			_, _ = fmt.Fprintf(stdout, "%-20s %-18s %-10s %-10s %s\n",
				a.SourceID, clip(a.Label, 18), a.ProviderKind, st, a.AccountHint)
		}
		return 0
	case "refresh":
		var res struct {
			OK        bool `json:"ok"`
			Refreshed int  `json:"refreshed"`
		}
		_ = json.Unmarshal([]byte(app.RefreshAllAuths()), &res)
		_, _ = fmt.Fprintf(stdout, "已刷新凭证：更新 %d 项\n", res.Refreshed)
		return 0
	case "login":
		if len(args) < 2 {
			_, _ = fmt.Fprintln(stderr, "用法: relay auth login <anthropic|openai|gemini|github-copilot> [--no-browser]")
			return 2
		}
		provider := args[1]
		noBrowser := false
		for _, a := range args[2:] {
			if a == "--no-browser" {
				noBrowser = true
			}
		}
		spec, _ := json.Marshal(StartOAuthRequest{Provider: provider, NoBrowser: noBrowser})
		var sess OAuthSessionView
		_ = json.Unmarshal([]byte(app.StartOAuthLogin(string(spec))), &sess)
		if !sess.OK {
			_, _ = fmt.Fprintf(stderr, "启动 OAuth 登录失败: %s\n", sess.Error)
			return 1
		}
		if sess.Mode == "device" {
			_, _ = fmt.Fprintf(stdout, "请打开 %s 并输入设备码: %s\n等待授权中...\n", sess.VerificationURI, sess.UserCode)
		} else {
			_, _ = fmt.Fprintf(stdout, "请在浏览器中完成授权:\n  %s\n本地回调监听: %s\n等待回调中...\n", sess.AuthURL, sess.CallbackURL)
		}
		deadline := time.Now().Add(3 * time.Minute)
		for time.Now().Before(deadline) {
			var cur OAuthSessionView
			_ = json.Unmarshal([]byte(app.GetOAuthLoginStatus(sess.SessionID)), &cur)
			if cur.Status == "completed" {
				_, _ = fmt.Fprintf(stdout, "授权成功！已添加上游账号 %s\n", cur.UpstreamID)
				return 0
			}
			if cur.Status == "failed" || cur.Status == "canceled" {
				_, _ = fmt.Fprintf(stderr, "授权未完成 (%s): %s\n", cur.Status, cur.Error)
				return 1
			}
			time.Sleep(time.Second)
		}
		_ = app.CancelOAuthLogin(sess.SessionID)
		_, _ = fmt.Fprintln(stderr, "OAuth 登录超时")
		return 1
	default:
		_, _ = fmt.Fprintln(stderr, "用法: relay auth <list|refresh|login <provider>>")
		return 2
	}
}

func cliProbe(args []string, stdout, stderr io.Writer) int {
	app, cleanup := loadCLIApp()
	defer cleanup()
	target := ""
	if len(args) > 0 {
		target = args[0]
	}
	var results []QuotaProbeResult
	_ = json.Unmarshal([]byte(app.ProbeGatewayAccounts(target)), &results)
	if len(results) == 0 {
		_, _ = fmt.Fprintln(stdout, "无可探测的上游账号。")
		return 0
	}
	allOK := true
	_, _ = fmt.Fprintf(stdout, "%-16s %-16s %-8s %-8s %s\n", "账号ID", "名称", "结果", "延迟", "详情/余额")
	for _, r := range results {
		st := "OK"
		if !r.OK {
			st = fmt.Sprintf("FAIL(%d)", r.Status)
			allOK = false
		}
		note := firstNonEmpty(r.QuotaNote, r.Error, "—")
		_, _ = fmt.Fprintf(stdout, "%-16s %-16s %-8s %-8s %s\n",
			r.AccountID, clip(r.AccountName, 16), st, fmt.Sprintf("%dms", r.LatencyMS), note)
	}
	if !allOK {
		_, _ = fmt.Fprintln(stderr, "部分账号探测失败")
		return 1
	}
	return 0
}

func cliDoctor(stdout, stderr io.Writer) int {
	passed := 0
	failed := 0
	check := func(name string, ok bool, detail string) {
		if ok {
			passed++
			_, _ = fmt.Fprintf(stdout, "[PASS] %s (%s)\n", name, detail)
		} else {
			failed++
			_, _ = fmt.Fprintf(stderr, "[FAIL] %s (%s)\n", name, detail)
		}
	}

	// 1. 配置与状态文件检查
	cfg, warn, err := loadConfig()
	if err != nil {
		cfg = defaultConfig()
	}
	check("配置加载", err == nil, fmt.Sprintf("port=%d, upstreams=%d, groups=%d, warning=%q",
		cfg.Port, len(cfg.Upstreams), len(cfg.Groups), warn))

	// 2. 四协议双向编解码自检
	sampleChat := map[string]any{
		"model": "claude-sonnet-4-5",
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{
			"name": "ping", "parameters": map[string]any{"type": "object", "$schema": "http://json-schema.org/draft-07/schema#", "properties": map[string]any{}},
		}}},
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	}
	canon := decodeRequest(ProtoOpenAIChat, sampleChat, "")
	var anthOut, respOut, gemOut map[string]any
	_ = json.Unmarshal(encodeRequest(ProtoAnthropic, canon), &anthOut)
	_ = json.Unmarshal(encodeRequest(ProtoOpenAIResponses, canon), &respOut)
	_ = json.Unmarshal(encodeRequest(ProtoGemini, canon), &gemOut)
	gemDecl := gemOut["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)["parameters"].(map[string]any)
	_, hasSchemaField := gemDecl["$schema"]
	protoOK := len(anthOut["tools"].([]any)) == 1 && len(respOut["tools"].([]any)) == 1 && !hasSchemaField
	check("多协议 IR 互转 & Gemini Schema 清洗", protoOK, "openai -> anthropic / responses / gemini")

	// 3. Privacy Shield 脱敏与还原自检
	priv := newPrivacySession(PrivacyConfig{Enabled: true, MaskSecrets: true, RestoreInResponse: true})
	secTok := "sk-proj-doctor1234567890abcdef"
	privCanon := CanonicalRequest{
		Model:    "m",
		Messages: []CanonicalMessage{{Role: "user", Blocks: []CanonicalBlock{{Type: "text", Text: "token=" + secTok}}}},
	}
	priv.MaskCanonicalRequest(&privCanon)
	maskedText := privCanon.Messages[0].Blocks[0].Text
	restoredText := priv.RestoreString(maskedText)
	privOK := !strings.Contains(maskedText, secTok) && restoredText == "token="+secTok
	check("Privacy Shield 出站脱敏/流式还原", privOK, fmt.Sprintf("masks=%d", priv.Count()))

	// 4. Ephemeral Loopback 网关转发自检（Anthropic -> OpenAI）
	mockLn, mErr := net.Listen("tcp", "127.0.0.1:0")
	loopOK := false
	loopDetail := ""
	if mErr == nil {
		mockSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"id":"c1","model":"m1","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"pong"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
		})}
		go func() { _ = mockSrv.Serve(mockLn) }()
		defer func() { _ = mockSrv.Close() }()

		testCfg := defaultConfig()
		testCfg.APIKey = "doctor-key"
		testCfg.Upstreams = []Upstream{{ID: "m", Name: "Mock", Kind: "openai", BaseURL: "http://" + mockLn.Addr().String() + "/v1", Model: "m1", Enabled: true}}
		gw := newGateway(func() *Config { return testCfg }, nil, NewRouter(""))
		gwLn, gErr := net.Listen("tcp", "127.0.0.1:0")
		if gErr == nil {
			gwSrv := &http.Server{Handler: gw}
			go func() { _ = gwSrv.Serve(gwLn) }()
			defer func() { _ = gwSrv.Close() }()

			req, _ := http.NewRequest(http.MethodPost, "http://"+gwLn.Addr().String()+"/v1/messages",
				strings.NewReader(`{"model":"m1","max_tokens":64,"messages":[{"role":"user","content":"ping"}]}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-api-key", testCfg.APIKey)
			client := &http.Client{Timeout: 5 * time.Second}
			resp, rErr := client.Do(req)
			if rErr == nil {
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				loopOK = resp.StatusCode == http.StatusOK && strings.Contains(string(body), "pong") && resp.Header.Get("X-Relay-Protocol") == "anthropic"
				loopDetail = fmt.Sprintf("HTTP %d", resp.StatusCode)
			} else {
				loopDetail = rErr.Error()
			}
		} else {
			loopDetail = gErr.Error()
		}
	} else {
		loopDetail = mErr.Error()
	}
	check("网关闭环代理 (/v1/messages -> OpenAI)", loopOK, loopDetail)

	_, _ = fmt.Fprintf(stdout, "自检汇总：%d 通过，%d 失败\n", passed, failed)
	if failed > 0 {
		return 1
	}
	return 0
}
