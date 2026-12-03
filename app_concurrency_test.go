package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestAppConfigConcurrentReadsAndWrites 验证高频并发读写配置、重置价格表与网关查询无数据竞争。
func TestAppConfigConcurrentReadsAndWrites(t *testing.T) {
	home := fakeHome(t)
	st, err := openStoreAt(filepath.Join(home, ".relay", "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := defaultConfig()
	cfg.Upstreams = []Upstream{{
		ID: "u1", Name: "Alpha", BaseURL: "https://api.example.com/v1", APIKey: "sk-secret-1234567890",
		Model: "gpt-4o", Models: []string{"gpt-4o"}, Kind: "openai", Enabled: true,
	}}
	app := &App{cfg: cfg, store: st, router: NewRouter(filepath.Join(home, ".relay", "state.json"))}
	app.gw = newGateway(func() *Config { return app.configSnapshot() }, st, app.router)
	app.gw.EnableWebUI(app)

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = app.GetOverview()
				_ = app.GetStats("model", 7)
				_ = app.GetConfig()
				_ = app.Invoke("gw:get", "[]")
				_ = app.Invoke("pricing:get", "[]")

				req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8790/v1/models", nil)
				req.Header.Set("Authorization", "Bearer "+app.RevealKey())
				rec := httptest.NewRecorder()
				app.gw.ServeHTTP(rec, req)
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 15; j++ {
			_ = app.Invoke("pricing:save", `[{"rateUsdCny":7.35}]`)
			_ = app.Invoke("pricing:reset", "[]")
			_ = app.RegenerateKey()
			snap := app.configSnapshot().public()
			b, _ := json.Marshal(snap)
			_ = app.SaveConfig(string(b))
		}
	}()
	wg.Wait()

	// SaveConfig 掩码保护：不能把真实 API Key 覆盖成 ****
	if strings.Contains(app.RevealKey(), "****") {
		t.Fatalf("masked key overwrote real APIKey: %q", app.RevealKey())
	}
	if got := app.configSnapshot().Upstreams[0].APIKey; got != "sk-secret-1234567890" {
		t.Fatalf("upstream APIKey corrupted after masked SaveConfig: %q", got)
	}
}

func TestAppBindingsInvokeAndWebCallCoverage(t *testing.T) {
	home := fakeHome(t)
	st, err := openStoreAt(filepath.Join(home, ".relay", "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	nowMS := time.Now().UnixMilli()
	_ = st.Insert(UsageRow{
		RequestID: "r1", TS: nowMS, Model: "gpt-4o", Source: "http", AccountID: "u1",
		InputTokens: 1000, OutputTokens: 500, Requests: 1, CostUSD: 0.01, Status: "HTTP 200", LatencyMS: 120,
	})
	_ = st.InsertTrace(TraceRequest{
		ID: "r1", TS: nowMS, Endpoint: "/v1/chat/completions", Agent: "claude-code", Model: "gpt-4o",
		Status: 200, MS: 120, Tries: 1, TTFTMS: 40, InputTokens: 1000, OutputTokens: 500,
		Attempts: []Attempt{{Index: 1, Account: "u1", Model: "gpt-4o", Status: 200, MS: 120}},
	})
	_ = st.MemoryPut("shared.key", "hello", "test")

	cfg := defaultConfig()
	cfg.Upstreams = []Upstream{{
		ID: "u1", Name: "Primary", BaseURL: "https://api.example.com/v1", APIKey: "sk-1234567890abcdef",
		Model: "gpt-4o", Models: []string{"gpt-4o"}, Kind: "openai", Enabled: true,
	}}
	routerPath := filepath.Join(home, ".relay", "state.json")
	router := NewRouter(routerPath)
	app := &App{cfg: cfg, store: st, router: router}
	app.gw = newGateway(func() *Config { return app.configSnapshot() }, st, router)
	app.gw.EnableWebUI(app)

	// Router Served 防抖落盘 + Flush 验证
	router.Served("u1", 200)
	router.Flush()
	reloaded := NewRouter(routerPath)
	if snaps := reloaded.Snapshot(cfg); len(snaps) != 1 || snaps[0].LastStatus != 200 {
		t.Fatalf("router Flush did not persist state: %+v", snaps)
	}

	// App 核心绑定查询
	var ov Overview
	if err := json.Unmarshal([]byte(app.GetOverview()), &ov); err != nil || ov.TotalTokens != 1500 || ov.ModelCount != 1 {
		t.Fatalf("GetOverview unexpected: %+v err=%v", ov, err)
	}
	if !strings.Contains(app.GetStats("day", 7), "1500") || !strings.Contains(app.GetStats("source", 7), "http") {
		t.Fatalf("GetStats unexpected: %s", app.GetStats("day", 7))
	}
	if !strings.Contains(app.GetRecords(10), `"r1"`) {
		t.Fatalf("GetRecords missing r1: %s", app.GetRecords(10))
	}
	if !strings.Contains(app.GetTraces(10), `"r1"`) {
		t.Fatalf("GetTraces missing r1: %s", app.GetTraces(10))
	}
	if !strings.Contains(app.GetTraceStats(60), `"requests":1`) {
		t.Fatalf("GetTraceStats unexpected: %s", app.GetTraceStats(60))
	}
	if !strings.Contains(app.GetGatewayAccounts(), `"Primary"`) {
		t.Fatalf("GetGatewayAccounts unexpected: %s", app.GetGatewayAccounts())
	}

	// Invoke 关键通道
	if !strings.Contains(app.Invoke("memory:list", `[""]`), "shared.key") {
		t.Fatalf("memory:list failed")
	}
	if app.Invoke("memory:delete", `["shared.key"]`) != "true" {
		t.Fatalf("memory:delete failed")
	}
	if !strings.Contains(app.Invoke("dashboard", "[]"), `"agentCount"`) {
		t.Fatalf("dashboard failed")
	}
	if !strings.Contains(app.Invoke("io:export", "[]"), `"ok":true`) {
		t.Fatalf("io:export failed")
	}
	if app.Invoke("settings:set", `["updateIgnoredVersion","1.4.0"]`) != "true" {
		t.Fatalf("settings:set failed")
	}
	if got := app.Invoke("settings:get", `["updateIgnoredVersion"]`); got != `"1.4.0"` {
		t.Fatalf("settings:get = %s, want \"1.4.0\"", got)
	}

	// Web Console /_relay/call/* 覆盖
	methods := []string{
		"GetOverview", "GetConfig", "GetGatewayStatus", "GetTraces", "GetTraceStats",
		"GetGatewayAccounts", "GetStats", "GetRecords", "GetUsage", "GetLibrary",
		"DiscoverLocalAuths", "ListConstraintViolations", "RevealKey",
	}
	for _, m := range methods {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8790/_relay/call/"+m, strings.NewReader(`{"args":[]}`))
		req.Header.Set("Authorization", "Bearer "+app.RevealKey())
		rec := httptest.NewRecorder()
		app.gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("/_relay/call/%s = %d, want 200", m, rec.Code)
		}
	}
	// 未知 RPC 返回 404
	badReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8790/_relay/call/NoSuchMethod", strings.NewReader(`{}`))
	badReq.Header.Set("Authorization", "Bearer "+app.RevealKey())
	badRec := httptest.NewRecorder()
	app.gw.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusNotFound {
		t.Fatalf("unknown rpc = %d, want 404", badRec.Code)
	}
}
