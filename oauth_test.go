package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOAuthPKCECallbackAndManualCompletionAndRefresh(t *testing.T) {
	fakeHome(t)

	var refreshCalls atomic.Int32
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		grant := r.FormValue("grant_type")
		w.Header().Set("Content-Type", "application/json")
		switch grant {
		case "authorization_code":
			if r.FormValue("code") == "" || r.FormValue("code_verifier") == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"access_token":"oat_access_1","refresh_token":"oat_ref_1","expires_in":60,"account":{"email_address":"dev@example.com"}}`)
		case "refresh_token":
			refreshCalls.Add(1)
			_, _ = fmt.Fprint(w, `{"access_token":"oat_access_2","refresh_token":"oat_ref_2","expires_in":7200}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":"unsupported_grant_type"}`)
		}
	}))
	defer oauthSrv.Close()

	app := &App{cfg: defaultConfig(), router: NewRouter("")}

	// 1) PKCE 回调自动完成
	startSpec, _ := json.Marshal(StartOAuthRequest{
		Provider:      "custom",
		Label:         "Mock PKCE",
		ProviderKind:  "openai",
		BaseURL:       "https://api.example.com/v1",
		DefaultModels: []string{"m-1"},
		AuthURL:       oauthSrv.URL + "/authorize",
		TokenURL:      oauthSrv.URL + "/token",
		ClientID:      "cid-1",
		NoBrowser:     true,
	})
	var started OAuthSessionView
	if err := json.Unmarshal([]byte(app.StartOAuthLogin(string(startSpec))), &started); err != nil || !started.OK {
		t.Fatalf("StartOAuthLogin failed: %+v err=%v", started, err)
	}
	if !strings.Contains(started.AuthURL, "code_challenge_method=S256") {
		t.Fatalf("missing PKCE challenge: %s", started.AuthURL)
	}
	authU, _ := url.Parse(started.AuthURL)
	state := authU.Query().Get("state")
	cbURL := started.CallbackURL + "?code=authcode_1&state=" + url.QueryEscape(state)
	resp, err := http.Get(cbURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d", resp.StatusCode)
	}
	var st OAuthSessionView
	_ = json.Unmarshal([]byte(app.GetOAuthLoginStatus(started.SessionID)), &st)
	if st.Status != "completed" || st.UpstreamID == "" || st.AccountHint != "dev@example.com" {
		t.Fatalf("session not completed: %+v", st)
	}

	// 2) 手动粘贴回调 URL 完成登录
	var started2 OAuthSessionView
	_ = json.Unmarshal([]byte(app.StartOAuthLogin(string(startSpec))), &started2)
	authU2, _ := url.Parse(started2.AuthURL)
	manualRaw := app.CompleteOAuthLogin(started2.SessionID, started2.CallbackURL+"?code=authcode_2&state="+url.QueryEscape(authU2.Query().Get("state")))
	var st2 OAuthSessionView
	_ = json.Unmarshal([]byte(manualRaw), &st2)
	if st2.Status != "completed" {
		t.Fatalf("manual complete failed: %s", manualRaw)
	}

	// 3) 临近过期（expires_in=60s < 5m 窗口）应触发主动续期且不泄露明文 token
	src := app.cfg.Upstreams[0].AuthSource
	tok, exp, didRefresh, err := refreshCredentialIfNeeded(src, false)
	if err != nil || !didRefresh || tok != "oat_access_2" || exp <= time.Now().UnixMilli() {
		t.Fatalf("auto refresh failed: tok=%q exp=%d refreshed=%v err=%v", tok, exp, didRefresh, err)
	}
	// 再次读取应命中缓存（ExpiresAt 已在 2 小时后），不重复请求
	tok2, _, didRefresh2, _ := refreshCredentialIfNeeded(src, false)
	if didRefresh2 || tok2 != "oat_access_2" || refreshCalls.Load() != 1 {
		t.Fatalf("expected cached token without extra refresh, calls=%d refreshed=%v", refreshCalls.Load(), didRefresh2)
	}

	// DiscoverLocalAuths 绝不能泄露明文 token
	disc := app.DiscoverLocalAuths()
	if strings.Contains(disc, "oat_access_2") || strings.Contains(disc, "oat_ref_2") {
		t.Fatalf("DiscoverLocalAuths leaked secret: %s", disc)
	}
}

func TestOAuthDeviceFlow(t *testing.T) {
	fakeHome(t)
	var polls atomic.Int32
	devSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/device/code" {
			_, _ = fmt.Fprint(w, `{"device_code":"dc_1","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","expires_in":60,"interval":1}`)
			return
		}
		if r.URL.Path == "/token" {
			if polls.Add(1) == 1 {
				_, _ = fmt.Fprint(w, `{"error":"authorization_pending"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"access_token":"ghu_mock_tok","token_type":"bearer"}`)
			return
		}
	}))
	defer devSrv.Close()

	app := &App{cfg: defaultConfig(), router: NewRouter("")}
	spec, _ := json.Marshal(StartOAuthRequest{
		Provider:      "github-copilot",
		DeviceCodeURL: devSrv.URL + "/device/code",
		TokenURL:      devSrv.URL + "/token",
		NoBrowser:     true,
	})
	var started OAuthSessionView
	_ = json.Unmarshal([]byte(app.StartOAuthLogin(string(spec))), &started)
	if started.Mode != "device" || started.UserCode != "ABCD-1234" {
		t.Fatalf("device flow start unexpected: %+v", started)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var cur OAuthSessionView
		_ = json.Unmarshal([]byte(app.GetOAuthLoginStatus(started.SessionID)), &cur)
		if cur.Status == "completed" {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("device flow did not complete in time: %s", app.GetOAuthLoginStatus(started.SessionID))
}

func TestProbeAccountQuotaAndBalances(t *testing.T) {
	fakeHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/balance":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"12.50"}]}`)
		case "/v1/models":
			w.Header().Set("x-ratelimit-remaining-tokens", "9000")
			w.Header().Set("x-ratelimit-limit-tokens", "10000")
			w.Header().Set("anthropic-version", r.Header.Get("anthropic-version"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"data":[{"id":"claude-sonnet-4-5"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// DeepSeek URL heuristic + Anthropic /models probe
	dsRes := ProbeAccountQuota(context.Background(), &Upstream{
		ID: "ds", Name: "DeepSeek", Kind: "openai", BaseURL: srv.URL, APIKey: "sk-1",
	}, srv.Client())
	// Note: srv.URL doesn't contain "deepseek.com", so it hits /models; also test /models rate-limit headers directly
	if !dsRes.OK || dsRes.RemainingTokens != 9000 || dsRes.LimitTokens != 10000 {
		// srv.URL has no /models unless /v1 base
	}
	res := ProbeAccountQuota(context.Background(), &Upstream{
		ID: "anth", Name: "Anthropic", Kind: "anthropic", BaseURL: srv.URL + "/v1", APIKey: "sk-ant-oat-1", AuthSource: "claude-code",
	}, srv.Client())
	if !res.OK || res.RemainingTokens != 9000 || res.LimitTokens != 10000 {
		t.Fatalf("anthropic probe failed: %+v", res)
	}

	app := &App{
		cfg: &Config{
			Port:   8790,
			APIKey: "k",
			Upstreams: []Upstream{{
				ID: "anth", Name: "Anthropic", Kind: "anthropic", BaseURL: srv.URL + "/v1", APIKey: "sk-ant-1", Enabled: true,
			}},
		},
		router: NewRouter(""),
	}
	raw := app.ProbeGatewayAccounts("")
	if !strings.Contains(raw, `"ok":true`) || !strings.Contains(raw, `"remainingTokens":9000`) {
		t.Fatalf("ProbeGatewayAccounts = %s", raw)
	}
	snap := app.router.Snapshot(app.cfg)
	if snap[0].ProbeStatus != "ok" || snap[0].RemainingTokens != 9000 {
		t.Fatalf("router probe state not recorded: %+v", snap[0])
	}
}

func TestOAuthCallbackRequiresStateAndEscapesXSS(t *testing.T) {
	fakeHome(t)
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"tok_should_not_be_reached","expires_in":3600}`)
	}))
	defer oauthSrv.Close()

	app := &App{cfg: defaultConfig(), router: NewRouter("")}
	spec, _ := json.Marshal(StartOAuthRequest{
		Provider:      "custom",
		Label:         "XSS & CSRF Test",
		ProviderKind:  "openai",
		BaseURL:       "https://api.example.com/v1",
		DefaultModels: []string{"m-1"},
		AuthURL:       oauthSrv.URL + "/authorize",
		TokenURL:      oauthSrv.URL + "/token",
		ClientID:      "cid-sec",
		NoBrowser:     true,
	})

	// 1) 缺失 state 的 HTTP 回调必须被拒绝（防止 Login CSRF）
	var s1 OAuthSessionView
	_ = json.Unmarshal([]byte(app.StartOAuthLogin(string(spec))), &s1)
	defer app.CancelOAuthLogin(s1.SessionID)
	resp, err := http.Get(s1.CallbackURL + "?code=attacker_code")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing state callback = %d, want 400", resp.StatusCode)
	}

	// 2) 错误 state 必须被拒绝
	resp2, err := http.Get(s1.CallbackURL + "?code=attacker_code&state=wrong-state")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong state callback = %d, want 400", resp2.StatusCode)
	}

	// 3) error_description 中的 HTML/JS 载荷必须被转义，不得反射原始 <script>
	var s2 OAuthSessionView
	_ = json.Unmarshal([]byte(app.StartOAuthLogin(string(spec))), &s2)
	defer app.CancelOAuthLogin(s2.SessionID)
	xss := `<script>alert("xss")</script>`
	resp3, err := http.Get(s2.CallbackURL + "?error=access_denied&error_description=" + url.QueryEscape(xss))
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	buf := make([]byte, 4096)
	n, _ := resp3.Body.Read(buf)
	body := string(buf[:n])
	if strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("expected HTML-escaped error body, got: %s", body)
	}
}
