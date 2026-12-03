package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeJWT(exp time.Time) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, exp.Unix())))
	return hdr + "." + payload + ".sig"
}

func TestDiscoverAndImportLocalAuthsNeverLeaksSecretsAndAutoReloads(t *testing.T) {
	home := fakeHome(t)
	claudeTok := fakeSecret("sk-ant-oat01-", 24)
	expFuture := time.Now().Add(2 * time.Hour).UnixMilli()
	mkfile(t, filepath.Join(home, ".claude", ".credentials.json"), fmt.Sprintf(`{
		"claudeAiOauth":{"accessToken":%q,"refreshToken":"rt-1","expiresAt":%d,"subscriptionType":"max"}
	}`, claudeTok, expFuture))

	codexTok := fakeJWT(time.Now().Add(time.Hour))
	mkfile(t, filepath.Join(home, ".codex", "auth.json"), fmt.Sprintf(`{
		"auth_mode":"chatgpt","tokens":{"access_token":%q,"refresh_token":"rt-2"}
	}`, codexTok))

	geminiTok := fakeSecret("ya29.fake_", 20)
	mkfile(t, filepath.Join(home, ".gemini", "oauth_creds.json"), fmt.Sprintf(`{
		"access_token":%q,"refresh_token":"rt-3","expiry_date":%d
	}`, geminiTok, expFuture))

	app := &App{cfg: defaultConfig()}
	rawDisc := app.DiscoverLocalAuths()
	if strings.Contains(rawDisc, claudeTok) || strings.Contains(rawDisc, geminiTok) {
		t.Fatalf("DiscoverLocalAuths leaked raw tokens: %s", rawDisc)
	}
	var list []DiscoveredAuth
	if err := json.Unmarshal([]byte(rawDisc), &list); err != nil {
		t.Fatal(err)
	}
	byID := map[string]DiscoveredAuth{}
	for _, d := range list {
		byID[d.SourceID] = d
	}
	if !byID["claude-code"].Detected || byID["claude-code"].AccountHint != "max" || !byID["claude-code"].HasRefresh {
		t.Fatalf("claude discovery = %+v", byID["claude-code"])
	}
	if !byID["codex"].Detected || byID["codex"].ExpiresAt <= 0 {
		t.Fatalf("codex discovery = %+v", byID["codex"])
	}
	if !byID["gemini-cli"].Detected {
		t.Fatalf("gemini discovery = %+v", byID["gemini-cli"])
	}

	// 导入到账号池，返回值必须脱敏
	impRaw := app.ImportLocalAuth("claude-code", "subs")
	if strings.Contains(impRaw, claudeTok) {
		t.Fatalf("ImportLocalAuth leaked raw token: %s", impRaw)
	}
	if !strings.Contains(impRaw, `"ok":true`) {
		t.Fatalf("import failed: %s", impRaw)
	}

	// 验证网关运行时自动重读磁盘上更新后的 token
	rotatedTok := fakeSecret("sk-ant-oat02-", 24)
	mkfile(t, filepath.Join(home, ".claude", ".credentials.json"), fmt.Sprintf(`{
		"claudeAiOauth":{"accessToken":%q,"refreshToken":"rt-1","expiresAt":%d}
	}`, rotatedTok, expFuture))

	var seenKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenKey = firstNonEmpty(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), r.Header.Get("x-api-key"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"m1","model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	t.Cleanup(upstream.Close)

	app.cfg.Upstreams[0].BaseURL = upstream.URL
	st := testStore(t)
	g := newGateway(func() *Config { return app.cfg }, st, NewRouter(""))
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, chatRequest(app.cfg, `{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`))
	if rec.Code != http.StatusOK || seenKey != rotatedTok {
		t.Fatalf("gateway should use refreshed token %q, got %q (status %d)", rotatedTok, seenKey, rec.Code)
	}
}
