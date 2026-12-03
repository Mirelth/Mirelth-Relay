package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebConsoleSPAAndAuthAndCSRFProtection(t *testing.T) {
	fakeHome(t)
	cfg := defaultConfig()
	cfg.Port = 8790
	cfg.APIKey = "atgw-webui-test"
	app := &App{cfg: cfg, router: NewRouter("")}
	g := newGateway(func() *Config { return app.cfg }, nil, app.router)
	g.EnableWebUI(app)
	app.gw = g

	// 1. 静态 SPA 首页返回 200 并下发 HttpOnly session cookie
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8790/", nil)
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(strings.ToLower(rec.Body.String()), "<html") {
		t.Fatalf("expected SPA html 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	var sessCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == "relay_ui_session" {
			sessCookie = c
			break
		}
	}
	if sessCookie == nil || !sessCookie.HttpOnly || sessCookie.Value == "" {
		t.Fatalf("missing HttpOnly relay_ui_session cookie: %+v", cookies)
	}

	// 2. 未鉴权调 /_relay/invoke 必须被拒 401
	unauthReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8790/_relay/invoke",
		strings.NewReader(`{"channel":"gw:get","args":[]}`))
	unauthRec := httptest.NewRecorder()
	g.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated invoke = %d, want 401", unauthRec.Code)
	}

	// 3. 非 loopback Host 或跨站 Origin 必须被拒 403
	evilHostReq := httptest.NewRequest(http.MethodPost, "http://evil.example.com/_relay/invoke",
		strings.NewReader(`{"channel":"gw:get","args":[]}`))
	evilHostReq.AddCookie(sessCookie)
	evilHostRec := httptest.NewRecorder()
	g.ServeHTTP(evilHostRec, evilHostReq)
	if evilHostRec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback host = %d, want 403", evilHostRec.Code)
	}

	csrfReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8790/_relay/invoke",
		strings.NewReader(`{"channel":"gw:get","args":[]}`))
	csrfReq.Header.Set("Origin", "http://evil.example.com")
	csrfReq.AddCookie(sessCookie)
	csrfRec := httptest.NewRecorder()
	g.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin request = %d, want 403", csrfRec.Code)
	}

	// 4. 带同源 Origin + Cookie 调 /_relay/invoke 与 /_relay/call/GetGatewayStatus 成功
	okInvoke := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8790/_relay/invoke",
		strings.NewReader(`{"channel":"gw:get","args":[]}`))
	okInvoke.Header.Set("Origin", "http://127.0.0.1:8790")
	okInvoke.AddCookie(sessCookie)
	okRec := httptest.NewRecorder()
	g.ServeHTTP(okRec, okInvoke)
	if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), `"name":"Relay"`) {
		t.Fatalf("authenticated invoke = %d %s", okRec.Code, okRec.Body.String())
	}

	okCall := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8790/_relay/call/GetGatewayStatus",
		strings.NewReader(`{"args":[]}`))
	okCall.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	callRec := httptest.NewRecorder()
	g.ServeHTTP(callRec, okCall)
	if callRec.Code != http.StatusOK || !strings.Contains(callRec.Body.String(), `"running"`) {
		t.Fatalf("api-key authenticated call = %d %s", callRec.Code, callRec.Body.String())
	}

	// 5. 原 LLM /v1/models 路由仍受 API Key 保护，不受 Web UI Cookie 绕过
	llmNoKey := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8790/v1/models", nil)
	llmNoKey.AddCookie(sessCookie)
	llmRec := httptest.NewRecorder()
	g.ServeHTTP(llmRec, llmNoKey)
	if llmRec.Code != http.StatusUnauthorized {
		t.Fatalf("/v1/models without API key should stay 401, got %d", llmRec.Code)
	}

	// 6. CORS 收窄：/_relay/* 与控制台页不得返回 Access-Control-Allow-Origin: *
	healthReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8790/_relay/health", nil)
	healthRec := httptest.NewRecorder()
	g.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK {
		t.Fatalf("/_relay/health = %d, want 200", healthRec.Code)
	}
	if acao := healthRec.Header().Get("Access-Control-Allow-Origin"); acao != "" {
		t.Fatalf("/_relay/health should not expose CORS header, got %q", acao)
	}
	if acao := rec.Header().Get("Access-Control-Allow-Origin"); acao != "" {
		t.Fatalf("SPA HTML should not expose CORS header, got %q", acao)
	}
	evilHealth := httptest.NewRequest(http.MethodGet, "http://evil.example.com/_relay/health", nil)
	evilHealthRec := httptest.NewRecorder()
	g.ServeHTTP(evilHealthRec, evilHealth)
	if evilHealthRec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback /_relay/health = %d, want 403", evilHealthRec.Code)
	}

	// LLM API OPTIONS 仍正常放行 CORS 预检
	optReq := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:8790/v1/chat/completions", nil)
	optRec := httptest.NewRecorder()
	g.ServeHTTP(optRec, optReq)
	if optRec.Code != http.StatusNoContent || optRec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("LLM OPTIONS preflight failed: code=%d acao=%q", optRec.Code, optRec.Header().Get("Access-Control-Allow-Origin"))
	}
}
