package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const maxBody = 32 << 20

type Gateway struct {
	cfg     func() *Config
	store   *Store
	router  *Router
	client  *http.Client
	mu      sync.Mutex
	srv     *http.Server
	ln      net.Listener
	port    int
	webApp  *App
	webUI   bool
	uiToken string
}

func newGateway(cfg func() *Config, store *Store, router *Router) *Gateway {
	if router == nil {
		router = NewRouter("")
	}
	return &Gateway{
		cfg:    cfg,
		store:  store,
		router: router,
		// 不设整体 Timeout：流式响应不能被总时长截断，等响应头的超时由 dispatch 单独控。
		client: &http.Client{Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
		}},
	}
}

func (g *Gateway) Start() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ln != nil {
		return nil
	}
	base := g.cfg().Port
	for i := 0; i < 10; i++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+i))
		if err != nil {
			continue
		}
		g.ln, g.port = ln, base+i
		srv := &http.Server{Handler: g, ReadHeaderTimeout: 15 * time.Second}
		g.srv = srv
		go func() { _ = srv.Serve(ln) }()
		return nil
	}
	return fmt.Errorf("127.0.0.1:%d 起的 10 个端口都被占用", base)
}

func (g *Gateway) Stop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.srv != nil {
		_ = g.srv.Close()
	}
	g.ln, g.srv = nil, nil
}

func (g *Gateway) Addr() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ln == nil {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d/v1", g.port)
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cfg := g.cfg()
	path := strings.TrimSuffix(r.URL.Path, "/")
	if g.webUI && g.webApp != nil {
		if r.Method == http.MethodGet && path == "/_relay/health" {
			if !isLoopbackHost(r.Host) {
				writeJSON(w, http.StatusForbidden, openAIError("forbidden non-loopback host", "forbidden"))
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": appVersion, "port": g.port, "headless": true})
			return
		}
		if strings.HasPrefix(path, "/_relay/") {
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if r.Method == http.MethodPost && path == "/_relay/invoke" {
				g.handleWebInvoke(w, r, cfg)
				return
			}
			if r.Method == http.MethodPost && strings.HasPrefix(path, "/_relay/call/") {
				g.handleWebCall(w, r, cfg, strings.TrimPrefix(path, "/_relay/call/"))
				return
			}
		}
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !isGatewayAPIRoute(path) {
			g.serveWebAsset(w, r)
			return
		}
	}
	// 仅对受 API Key 保护的 LLM / MCP API 路径放行跨域，不对 /_relay/* 与控制台页面暴露通配 CORS。
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "authorization, x-api-key, x-goog-api-key, content-type, anthropic-version, anthropic-beta, x-relay-agent, x-relay-source, x-relay-session")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ingressProto, pathModel, isLLM := matchLLMRoute(r.Method, path)
	if !authorized(r, cfg.APIKey) {
		writeProtocolError(w, ingressProto, http.StatusUnauthorized, "invalid api key", "authentication_error")
		return
	}
	switch {
	case r.Method == http.MethodGet && (path == "/v1/models" || path == "/models"):
		g.listModels(w, cfg)
	case r.Method == http.MethodPost && path == "/mcp":
		g.handleMCP(w, r, cfg)
	case isLLM:
		g.chatWithProto(w, r, cfg, ingressProto, pathModel)
	default:
		writeJSON(w, http.StatusNotFound, openAIError("unknown route", "invalid_request_error"))
	}
}

func matchLLMRoute(method, path string) (Protocol, string, bool) {
	if method != http.MethodPost {
		return ProtoOpenAIChat, "", false
	}
	switch path {
	case "/v1/chat/completions", "/chat/completions":
		return ProtoOpenAIChat, "", true
	case "/v1/messages", "/messages":
		return ProtoAnthropic, "", true
	case "/v1/responses", "/responses":
		return ProtoOpenAIResponses, "", true
	}
	// Gemini: /v1beta/models/{model}:generateContent 或 :streamGenerateContent
	for _, prefix := range []string{"/v1beta/models/", "/v1/models/", "/models/"} {
		if strings.HasPrefix(path, prefix) {
			rest := strings.TrimPrefix(path, prefix)
			if idx := strings.Index(rest, ":"); idx > 0 {
				model := rest[:idx]
				action := rest[idx+1:]
				if action == "generateContent" || action == "streamGenerateContent" {
					return ProtoGemini, model, true
				}
			}
		}
	}
	return ProtoOpenAIChat, "", false
}

func authorized(r *http.Request, key string) bool {
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if got == "" {
		got = r.Header.Get("x-api-key")
	}
	if got == "" {
		got = r.Header.Get("x-goog-api-key")
	}
	if got == "" {
		got = r.URL.Query().Get("key")
	}
	if got == "" || key == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(key)) == 1
}

func (g *Gateway) listModels(w http.ResponseWriter, cfg *Config) {
	type item struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		OwnedBy string `json:"owned_by"`
	}
	data := []item{}
	seen := map[string]bool{}
	for _, u := range cfg.Upstreams {
		if !u.Enabled {
			continue
		}
		for _, model := range u.servedModels() {
			if model == "" || seen[model] {
				continue
			}
			seen[model] = true
			data = append(data, item{ID: model, Object: "model", OwnedBy: u.Name})
		}
	}
	for _, grp := range cfg.Groups {
		if !grp.Enabled || grp.Pattern == "" || strings.Contains(grp.Pattern, "*") {
			continue
		}
		if !seen[grp.Pattern] {
			seen[grp.Pattern] = true
			data = append(data, item{ID: grp.Pattern, Object: "model", OwnedBy: "relay-group:" + grp.Name})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

func sessionKeyOf(r *http.Request) string {
	for _, h := range []string{"X-Relay-Session", "X-Session-Id", "X-Opencode-Session"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return clip(v, 64)
		}
	}
	return agentOf(r)
}

// ---------- 请求入口 ----------

func (g *Gateway) chatWithProto(w http.ResponseWriter, r *http.Request, cfg *Config, ingressProto Protocol, pathModel string) {
	start := time.Now()
	reqID := newRequestID()
	source := r.Header.Get("X-Relay-Source")
	if source == "" {
		source = "http"
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		writeProtocolError(w, ingressProto, http.StatusBadRequest, "cannot read request body", "invalid_request_error")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		writeProtocolError(w, ingressProto, http.StatusBadRequest, "invalid json body", "invalid_request_error")
		return
	}
	canonReq := decodeRequest(ingressProto, payload, pathModel)
	if ingressProto == ProtoGemini && strings.Contains(r.URL.Path, ":streamGenerateContent") {
		canonReq.Stream = true
	}
	model := canonReq.Model
	stream := canonReq.Stream
	agent := agentOf(r)

	// 1) 实时约束检查（Token 日限 / 成本上限 / 模型白名单 / 允许时段）
	var cTokens int64
	var cCost float64
	if g.store != nil {
		cTokens, cCost = g.store.TodayUsageSummary(model)
		if cTokens == 0 && agent != "" {
			cTokens, cCost = g.store.TodayUsageSummary(agent)
		}
	}
	cctx := ConstraintContext{
		Model: model, TokensToday: cTokens, CostToday: cCost,
		CurrentHour: time.Now().Hour(), hasHour: true,
	}
	violations := validateConstraints(agent, cctx)
	var warnMsgs []string
	for _, v := range violations {
		if g.store != nil {
			_ = g.store.InsertViolation(ViolationRecord{
				TS: time.Now().UnixMilli(), Agent: agent, Model: model,
				RuleID: v.ConstraintID, Type: v.Type, Action: v.Action, Message: v.Message,
			})
		}
		allowed, msg := handleViolation(v)
		if !allowed {
			code := http.StatusTooManyRequests
			if v.Type == "model-whitelist" || v.Type == "time-window" {
				code = http.StatusForbidden
			}
			elapsed := time.Since(start).Milliseconds()
			g.saveTrace(TraceRequest{
				ID: reqID, TS: start.UnixMilli(), Endpoint: r.URL.Path, Agent: agent,
				Model: model, Protocol: string(ingressProto), ConstraintNote: msg,
				Status: code, MS: elapsed, Error: msg, Attempts: []Attempt{},
			})
			writeProtocolError(w, ingressProto, code, msg, "policy_violation")
			return
		}
		if msg != "" {
			warnMsgs = append(warnMsgs, msg)
		}
	}
	constraintNote := strings.Join(warnMsgs, "；")
	if constraintNote != "" {
		w.Header().Set("X-Relay-Warning", constraintNote)
	}

	// 2) 隐私护盾：脱敏出站文本
	var priv *PrivacySession
	if cfg.Privacy.Enabled {
		priv = newPrivacySession(cfg.Privacy)
		priv.MaskCanonicalRequest(&canonReq)
	}
	maskCount := priv.Count()
	needRestore := maskCount > 0 && cfg.Privacy.RestoreInResponse

	sessionKey := sessionKeyOf(r)
	var todayByAccount map[string]AccountDailyUsage
	if g.store != nil {
		todayByAccount = g.store.TodayUsageByAccount()
	}

	// dispatch 只在拿到可用响应头时才返回，所以以下换账号过程对客户端完全透明。
	hit, attempts, err := g.dispatchProto(r, cfg, model, canonReq, payload, dispatchOpts{
		IngressProto:   ingressProto,
		SessionKey:     sessionKey,
		TodayByAccount: todayByAccount,
		ForceReencode:  maskCount > 0,
		ExtraHeaders:   r.Header,
	})
	if err != nil {
		status := http.StatusServiceUnavailable
		var giveUp *giveUpError
		if errors.As(err, &giveUp) {
			// 4xx 非限流是调用方自己的问题，上游原话比我们的包装有用。
			status = http.StatusBadGateway
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(giveUp.body)
		} else {
			msg := err.Error()
			if errors.Is(err, errNoUpstream) {
				msg = "no enabled upstream for model " + model
			}
			writeProtocolError(w, ingressProto, status, msg, "server_error")
		}
		elapsed := time.Since(start).Milliseconds()
		g.record(UsageRow{RequestID: reqID, TS: start.UnixMilli(), Model: model, Source: source,
			Status: failureStatus(err), Requests: 1, LatencyMS: elapsed})
		g.saveTrace(TraceRequest{ID: reqID, TS: start.UnixMilli(), Endpoint: r.URL.Path,
			Agent: agent, Model: model, Protocol: string(ingressProto),
			PrivacyMasks: maskCount, ConstraintNote: constraintNote,
			Status: status, MS: elapsed, Tries: countTries(attempts), Error: err.Error(), Attempts: attempts})
		return
	}
	defer func() {
		_ = hit.resp.Body.Close()
		hit.cancel()
		g.router.Release(hit.up.ID)
	}()

	g.router.Served(hit.up.ID, hit.resp.StatusCode)
	w.Header().Set("X-Relay-Request-Id", reqID)
	w.Header().Set("X-Relay-Account", hit.up.Name)
	w.Header().Set("X-Relay-Attempts", itoa(int64(hit.trace.Index)))
	w.Header().Set("X-Relay-Protocol", string(ingressProto))
	if hit.group != "" {
		w.Header().Set("X-Relay-Group", hit.group)
	}
	if hit.targetModel != "" && hit.targetModel != model {
		w.Header().Set("X-Relay-Upstream-Model", hit.targetModel)
	}
	if hit.affinityHit {
		w.Header().Set("X-Relay-Affinity", "hit")
	}
	if maskCount > 0 {
		w.Header().Set("X-Relay-Privacy-Masks", itoa(int64(maskCount)))
	}

	upBody := &countingReader{r: hit.resp.Body}
	var row UsageRow
	if stream {
		row = g.chatStreamProto(w, upBody, hit.up, cfg, reqID, start, model, source, ingressProto, &hit.trace, priv, needRestore)
	} else {
		row = g.chatOnceProto(w, upBody, hit.up, cfg, reqID, start, model, source, ingressProto, payload, priv, needRestore)
	}
	row.AccountID = hit.up.ID
	g.record(row)

	trace := TraceRequest{ID: reqID, TS: start.UnixMilli(), Endpoint: r.URL.Path, Agent: agent,
		Model: row.Model, Protocol: string(ingressProto), Group: hit.group,
		UpstreamModel: hit.targetModel, AffinityHit: hit.affinityHit,
		PrivacyMasks: maskCount, ConstraintNote: constraintNote,
		Status: hit.resp.StatusCode, MS: row.LatencyMS,
		Tries: hit.trace.Index, TTFTMS: hit.trace.TTFTMS, FirstByteMS: hit.trace.MS,
		InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CacheRead: row.CacheRead,
		CacheWrite: row.CacheWrite, Reasoning: row.Reasoning, UpBytes: upBody.n,
		Attempts: append(append([]Attempt{}, attempts...), hit.trace)}
	if stream {
		trace.FlowMS = row.LatencyMS - hit.trace.MS
		if trace.FlowMS < 0 {
			trace.FlowMS = 0
		}
	}
	g.saveTrace(trace)
}

// countTries 统计真正发出的尝试次数（并发限流跳过的算跳过，不算一次尝试）。
func countTries(attempts []Attempt) int {
	n := 0
	for _, a := range attempts {
		if !a.Skipped {
			n++
		}
	}
	return n
}

// failureStatus 给用量账本一个可读的失败归类。
func failureStatus(err error) string {
	var giveUp *giveUpError
	if errors.As(err, &giveUp) {
		return fmt.Sprintf("HTTP %d", giveUp.status)
	}
	if errors.Is(err, errNoUpstream) {
		return "no-upstream"
	}
	return "upstream-error"
}

// ---------- 上游请求构造 ----------

func buildUpstreamRequest(ctx context.Context, up *Upstream, payload map[string]any, stream bool) (*http.Request, error) {
	canon := decodeOpenAIChatRequest(payload)
	canon.Stream = stream
	return buildUpstreamRequestForProto(ctx, up, ProtoOpenAIChat, canon, payload, canon.Model)
}

func buildUpstreamRequestForProto(ctx context.Context, up *Upstream, ingressProto Protocol, canon CanonicalRequest, rawPayload map[string]any, targetModel string) (*http.Request, error) {
	return buildUpstreamRequestWithHeaders(ctx, up, ingressProto, canon, rawPayload, targetModel, nil)
}

func mergeHeaderCSV(existing []string, required ...string) string {
	seen := map[string]bool{}
	out := []string{}
	add := func(raw string) {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	for _, s := range existing {
		add(s)
	}
	for _, s := range required {
		add(s)
	}
	return strings.Join(out, ",")
}

func buildUpstreamRequestWithHeaders(ctx context.Context, up *Upstream, ingressProto Protocol, canon CanonicalRequest, rawPayload map[string]any, targetModel string, extraHeaders http.Header) (*http.Request, error) {
	upProto := normalizeProtocol(up.Kind)
	if targetModel == "" {
		targetModel = canon.Model
	}
	reqModel := canon
	reqModel.Model = targetModel

	var url string
	var body []byte
	headers := map[string]string{"Content-Type": "application/json"}
	base := strings.TrimRight(up.BaseURL, "/")

	switch upProto {
	case ProtoAnthropic:
		url = base + "/messages"
		isOAuthBearer := up.AuthSource == "claude-code" ||
			strings.HasPrefix(up.AuthSource, "oauth:anthropic") ||
			strings.HasPrefix(up.APIKey, "sk-ant-oat")
		if up.APIKey != "" {
			if isOAuthBearer {
				headers["Authorization"] = "Bearer " + up.APIKey
			} else {
				headers["x-api-key"] = up.APIKey
			}
		}
		ver := "2023-06-01"
		if extraHeaders != nil {
			if cv := strings.TrimSpace(extraHeaders.Get("anthropic-version")); cv != "" {
				ver = cv
			}
		}
		headers["anthropic-version"] = ver
		var clientBetas []string
		if extraHeaders != nil {
			clientBetas = extraHeaders.Values("anthropic-beta")
		}
		var beta string
		if isOAuthBearer {
			beta = mergeHeaderCSV(clientBetas, "oauth-2025-04-20")
		} else {
			beta = mergeHeaderCSV(clientBetas)
		}
		if beta != "" {
			headers["anthropic-beta"] = beta
		}
		if ingressProto == ProtoAnthropic && rawPayload != nil {
			p := cloneMap(rawPayload)
			p["model"] = targetModel
			p["stream"] = canon.Stream
			body, _ = json.Marshal(p)
		} else {
			body = encodeAnthropicRequest(reqModel)
		}
	case ProtoOpenAIResponses:
		url = base + "/responses"
		if up.APIKey != "" {
			headers["Authorization"] = "Bearer " + up.APIKey
		}
		if ingressProto == ProtoOpenAIResponses && rawPayload != nil {
			p := cloneMap(rawPayload)
			p["model"] = targetModel
			p["stream"] = canon.Stream
			body, _ = json.Marshal(p)
		} else {
			body = encodeResponsesRequest(reqModel)
		}
	case ProtoGemini:
		action := ":generateContent"
		if canon.Stream {
			action = ":streamGenerateContent?alt=sse"
		}
		url = base + "/models/" + targetModel + action
		isOAuthBearer := up.AuthSource == "gemini-cli" ||
			strings.HasPrefix(up.AuthSource, "oauth:gemini") ||
			strings.HasPrefix(up.APIKey, "ya29.")
		if up.APIKey != "" {
			if isOAuthBearer {
				headers["Authorization"] = "Bearer " + up.APIKey
			} else {
				headers["x-goog-api-key"] = up.APIKey
			}
		}
		if ingressProto == ProtoGemini && rawPayload != nil {
			body, _ = json.Marshal(rawPayload)
		} else {
			body = encodeGeminiRequest(reqModel)
		}
	default: // ProtoOpenAIChat
		url = base + "/chat/completions"
		if up.APIKey != "" {
			headers["Authorization"] = "Bearer " + up.APIKey
		}
		if ingressProto == ProtoOpenAIChat && rawPayload != nil {
			p := cloneMap(rawPayload)
			p["model"] = targetModel
			p["stream"] = canon.Stream
			if canon.Stream {
				p["stream_options"] = map[string]any{"include_usage": true}
			}
			body, _ = json.Marshal(p)
		} else {
			body = encodeOpenAIChatRequest(reqModel)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req, nil
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+2)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func toAnthropicRequest(payload map[string]any, stream bool) []byte {
	req := decodeOpenAIChatRequest(payload)
	req.Stream = stream
	return encodeAnthropicRequest(req)
}

func contentToString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if parts, ok := v.([]any); ok {
		var sb strings.Builder
		for _, p := range parts {
			if m, ok := p.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					sb.WriteString(t)
				}
			}
		}
		return sb.String()
	}
	return ""
}

// ---------- 非流式 ----------

func (g *Gateway) chatOnceProto(w http.ResponseWriter, body *countingReader, up *Upstream, cfg *Config,
	reqID string, start time.Time, model, source string, ingressProto Protocol, payload map[string]any,
	priv *PrivacySession, needRestore bool) UsageRow {

	respBytes, err := io.ReadAll(io.LimitReader(body, maxBody))
	if err != nil {
		writeProtocolError(w, ingressProto, http.StatusBadGateway, err.Error(), "server_error")
		return UsageRow{RequestID: reqID, TS: start.UnixMilli(), Model: model, Source: source,
			Requests: 1, Status: "body-error", LatencyMS: time.Since(start).Milliseconds()}
	}
	upProto := normalizeProtocol(up.Kind)
	var row UsageRow
	if upProto == ProtoOpenAIChat {
		row = usageFromResponse(reqID, start, model, source, payload, respBytes, cfg)
	} else if upProto == ProtoAnthropic {
		row = usageFromAnthropic(reqID, start, model, source, respBytes, cfg)
	} else {
		row = usageFromCanonical(reqID, start, model, source, upProto, respBytes, cfg)
	}
	if ingressProto != upProto || needRestore {
		if canon, decErr := decodeResponse(upProto, respBytes, model); decErr == nil {
			if needRestore {
				priv.RestoreCanonicalResponse(&canon)
			}
			respBytes = encodeResponse(ingressProto, canon)
		}
	}
	row.Status = "HTTP 200"
	row.LatencyMS = time.Since(start).Milliseconds()

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Relay-Request-Id", reqID)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
	return row
}

func usageFromCanonical(reqID string, start time.Time, model, source string, proto Protocol, respBytes []byte, cfg *Config) UsageRow {
	row := UsageRow{RequestID: reqID, TS: start.UnixMilli(), Model: model, Source: source, Requests: 1}
	canon, err := decodeResponse(proto, respBytes, model)
	if err == nil {
		if canon.Model != "" {
			row.Model = canon.Model
		}
		row.InputTokens = canon.Usage.InputTokens
		row.OutputTokens = canon.Usage.OutputTokens
		row.CacheRead = canon.Usage.CacheRead
		row.CacheWrite = canon.Usage.CacheWrite
		row.Reasoning = canon.Usage.Reasoning
	}
	if row.InputTokens == 0 && row.OutputTokens == 0 {
		row.Estimated = true
		row.OutputTokens = int64(len(respBytes) / 4)
	}
	row.CostUSD = costUSD(cfg, row.Model, row.InputTokens, row.OutputTokens, row.CacheRead, row.CacheWrite)
	return row
}

func fromAnthropic(respBytes []byte, fallbackModel string) []byte {
	canon, err := decodeAnthropicResponse(respBytes, fallbackModel)
	if err != nil {
		return respBytes
	}
	return encodeOpenAIChatResponse(canon)
}

func usageFromAnthropic(reqID string, start time.Time, model, source string, respBytes []byte, cfg *Config) UsageRow {
	row := UsageRow{RequestID: reqID, TS: start.UnixMilli(), Model: model, Source: source, Requests: 1}
	var in struct {
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBytes, &in); err == nil {
		if in.Model != "" {
			row.Model = in.Model
		}
		if in.Usage != nil {
			row.InputTokens = in.Usage.InputTokens
			row.OutputTokens = in.Usage.OutputTokens
			row.CacheRead = in.Usage.CacheReadInputTokens
			row.CacheWrite = in.Usage.CacheCreationInputTokens
		} else {
			row.Estimated = true
			row.InputTokens = int64(len(string(respBytes)) / 4)
		}
	} else {
		row.Estimated = true
	}
	row.CostUSD = costUSD(cfg, row.Model, row.InputTokens, row.OutputTokens, row.CacheRead, row.CacheWrite)
	return row
}

// 从上游响应提取真实 usage；上游不返回时按字符数估算并明确标记。
func usageFromResponse(reqID string, start time.Time, model, source string,
	payload map[string]any, respBytes []byte, cfg *Config) UsageRow {

	row := UsageRow{RequestID: reqID, TS: start.UnixMilli(), Model: model,
		Source: source, Requests: 1}
	var parsed struct {
		Model string `json:"model"`
		Usage *struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
			PromptDetails    *struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionDetails *struct {
				ReasoningTokens int64 `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err == nil {
		if parsed.Model != "" {
			row.Model = parsed.Model
		}
		if parsed.Usage != nil {
			row.InputTokens = parsed.Usage.PromptTokens
			row.OutputTokens = parsed.Usage.CompletionTokens
			if parsed.Usage.PromptDetails != nil {
				row.CacheRead = parsed.Usage.PromptDetails.CachedTokens
			}
			if parsed.Usage.CompletionDetails != nil {
				row.Reasoning = parsed.Usage.CompletionDetails.ReasoningTokens
			}
		} else {
			row.Estimated = true
			reqChars, _ := json.Marshal(payload)
			row.InputTokens = int64(len(string(reqChars)) / 4)
			row.OutputTokens = int64(len(string(respBytes)) / 4)
		}
	} else {
		row.Estimated = true
	}
	row.CostUSD = costUSD(cfg, row.Model, row.InputTokens, row.OutputTokens, row.CacheRead, row.CacheWrite)
	return row
}

// ---------- 真流式 SSE ----------

func (g *Gateway) chatStreamProto(w http.ResponseWriter, body *countingReader, up *Upstream, cfg *Config,
	reqID string, start time.Time, model, source string, ingressProto Protocol, trace *Attempt,
	priv *PrivacySession, needRestore bool) UsageRow {

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Relay-Request-Id", reqID)
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	markFirstToken := func() {
		if trace != nil && trace.TTFTMS == 0 {
			trace.TTFTMS = time.Since(start).Milliseconds()
		}
	}

	upProto := normalizeProtocol(up.Kind)
	passthrough := ingressProto == upProto && !needRestore
	parser := newStreamParser(upProto, model)
	var emitter *streamEmitter
	var restorer *streamRestorer
	if !passthrough {
		emitter = newStreamEmitter(ingressProto, w, reqID, model)
		if needRestore {
			restorer = newStreamRestorer(priv)
		}
	}

	row := UsageRow{RequestID: reqID, TS: start.UnixMilli(), Model: model, Source: source,
		Requests: 1, Status: "stream"}
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	charCount := 0
	gotUsage := false

	for scanner.Scan() {
		line := scanner.Text()
		events := parser.ParseLine(line)
		for _, ev := range events {
			if ev.Model != "" {
				row.Model = ev.Model
			}
			if ev.Type == "text_delta" || ev.Type == "thinking_delta" || ev.Type == "tool_start" {
				charCount += len(ev.Text) + len(ev.ArgsDelta)
				markFirstToken()
			}
			if ev.Usage != nil {
				row.InputTokens = ev.Usage.InputTokens
				row.OutputTokens = ev.Usage.OutputTokens
				row.CacheRead = ev.Usage.CacheRead
				row.CacheWrite = ev.Usage.CacheWrite
				row.Reasoning = ev.Usage.Reasoning
				if row.InputTokens > 0 || row.OutputTokens > 0 {
					gotUsage = true
				}
			}
			if emitter != nil {
				if restorer != nil {
					if ev.Type == "text_delta" || ev.Type == "thinking_delta" {
						ev.Text = restorer.Push(ev.Text)
						if ev.Text == "" {
							continue
						}
					} else if ev.Type == "tool_delta" {
						ev.ArgsDelta = priv.RestoreString(ev.ArgsDelta)
					} else if ev.Type == "done" {
						if rem := restorer.Flush(); rem != "" {
							emitter.Emit(CanonicalStreamEvent{Type: "text_delta", Text: rem, Model: ev.Model})
						}
					}
				}
				emitter.Emit(ev)
			}
		}
		if passthrough {
			_, _ = fmt.Fprintf(w, "%s\n", line)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}

	if emitter != nil {
		if restorer != nil {
			if rem := restorer.Flush(); rem != "" {
				emitter.Emit(CanonicalStreamEvent{Type: "text_delta", Text: rem, Model: row.Model})
			}
		}
		emitter.Finish()
	}
	if !gotUsage {
		row.Estimated = true
		if row.InputTokens == 0 {
			row.InputTokens = int64(charCount / 4)
		}
		if row.OutputTokens == 0 {
			row.OutputTokens = int64(charCount / 4)
		}
	}
	row.CostUSD = costUSD(cfg, row.Model, row.InputTokens, row.OutputTokens, row.CacheRead, row.CacheWrite)
	row.LatencyMS = time.Since(start).Milliseconds()
	return row
}

func jsonInt(v any) int64 {
	if f, ok := v.(float64); ok {
		return int64(f)
	}
	return 0
}

// ---------- 通用 ----------

func (g *Gateway) record(row UsageRow) {
	if g.store != nil {
		_ = g.store.Insert(row)
	}
	if row.Status == "upstream-error" || row.Status == "no-upstream" {
		notifyThrottled("Relay 网关", "请求失败："+row.Status+" · "+row.Model)
	}
}

func newRequestID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("relay-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func openAIError(message, typ string) map[string]any {
	return map[string]any{"error": map[string]any{"message": message, "type": typ}}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
