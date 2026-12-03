package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/browser"
	"relay/internal/vault"
)

type OAuthCredential struct {
	ID            string   `json:"id"`
	Provider      string   `json:"provider"`
	Label         string   `json:"label"`
	ProviderKind  string   `json:"providerKind"`
	BaseURL       string   `json:"baseURL"`
	DefaultModels []string `json:"defaultModels"`
	AccessToken   string   `json:"accessToken"`
	RefreshToken  string   `json:"refreshToken,omitempty"`
	ExpiresAt     int64    `json:"expiresAt,omitempty"`
	TokenURL      string   `json:"tokenUrl,omitempty"`
	ClientID      string   `json:"clientId,omitempty"`
	ClientSecret  string   `json:"clientSecret,omitempty"`
	Scope         string   `json:"scope,omitempty"`
	AccountHint   string   `json:"accountHint,omitempty"`
	UpdatedAt     int64    `json:"updatedAt"`
}

type oauthProviderPreset struct {
	Provider      string
	Label         string
	Mode          string // pkce | device
	ProviderKind  string
	BaseURL       string
	DefaultModels []string
	AuthURL       string
	DeviceCodeURL string
	TokenURL      string
	ClientID      string
	ClientSecret  string
	Scopes        string
	UseJSONToken  bool
}

type StartOAuthRequest struct {
	Provider      string   `json:"provider"`
	Label         string   `json:"label,omitempty"`
	Group         string   `json:"group,omitempty"`
	ProviderKind  string   `json:"providerKind,omitempty"`
	BaseURL       string   `json:"baseURL,omitempty"`
	DefaultModels []string `json:"defaultModels,omitempty"`
	AuthURL       string   `json:"authUrl,omitempty"`
	DeviceCodeURL string   `json:"deviceCodeUrl,omitempty"`
	TokenURL      string   `json:"tokenUrl,omitempty"`
	ClientID      string   `json:"clientId,omitempty"`
	ClientSecret  string   `json:"clientSecret,omitempty"`
	Scopes        string   `json:"scopes,omitempty"`
	CallbackPort  int      `json:"callbackPort,omitempty"`
	NoBrowser     bool     `json:"noBrowser,omitempty"`
}

type OAuthSessionView struct {
	OK              bool   `json:"ok"`
	SessionID       string `json:"sessionId"`
	Provider        string `json:"provider"`
	Label           string `json:"label"`
	Mode            string `json:"mode"`   // pkce | device
	Status          string `json:"status"` // pending | completed | failed | canceled
	AuthURL         string `json:"authUrl,omitempty"`
	CallbackURL     string `json:"callbackUrl,omitempty"`
	UserCode        string `json:"userCode,omitempty"`
	VerificationURI string `json:"verificationUri,omitempty"`
	IntervalSec     int    `json:"interval,omitempty"`
	UpstreamID      string `json:"upstreamId,omitempty"`
	AccountHint     string `json:"accountHint,omitempty"`
	Error           string `json:"error,omitempty"`
}

type oauthSession struct {
	mu           sync.Mutex
	id           string
	preset       oauthProviderPreset
	group        string
	mode         string
	status       string
	state        string
	codeVerifier string
	callbackURL  string
	authURL      string
	userCode     string
	verifyURI    string
	deviceCode   string
	intervalSec  int
	upstreamID   string
	accountHint  string
	errMsg       string
	srv          *http.Server
	ln           net.Listener
	cancel       context.CancelFunc
	app          *App
}

var (
	oauthVaultMu      sync.Mutex
	oauthSessionsMu   sync.Mutex
	oauthSessions     = map[string]*oauthSession{}
	oauthRefreshMu    sync.Mutex
	oauthRefreshLocks = map[string]*sync.Mutex{}
	oauthHTTPClient   = &http.Client{Timeout: 20 * time.Second}
)

func oauthTokensPath() string {
	return filepath.Join(configDir(), "oauth-tokens.json")
}

func loadOAuthCredentials() []OAuthCredential {
	oauthVaultMu.Lock()
	defer oauthVaultMu.Unlock()
	return loadOAuthCredentialsLocked()
}

func loadOAuthCredentialsLocked() []OAuthCredential {
	b, err := os.ReadFile(oauthTokensPath())
	if err != nil {
		return nil
	}
	var list []OAuthCredential
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	dir := configDir()
	for i := range list {
		list[i].AccessToken = vault.Unseal(dir, list[i].AccessToken)
		list[i].RefreshToken = vault.Unseal(dir, list[i].RefreshToken)
		list[i].ClientSecret = vault.Unseal(dir, list[i].ClientSecret)
	}
	return list
}

func saveOAuthCredentialsLocked(list []OAuthCredential) error {
	dir := configDir()
	if err := os.MkdirAll(filepath.Dir(oauthTokensPath()), 0700); err != nil {
		return err
	}
	sealed := make([]OAuthCredential, len(list))
	for i, c := range list {
		c.AccessToken = vault.Seal(dir, c.AccessToken)
		c.RefreshToken = vault.Seal(dir, c.RefreshToken)
		c.ClientSecret = vault.Seal(dir, c.ClientSecret)
		sealed[i] = c
	}
	b, err := json.MarshalIndent(sealed, "", "  ")
	if err != nil {
		return err
	}
	tmp := oauthTokensPath() + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, oauthTokensPath())
}

func upsertOAuthCredential(cred OAuthCredential) error {
	oauthVaultMu.Lock()
	defer oauthVaultMu.Unlock()
	list := loadOAuthCredentialsLocked()
	cred.UpdatedAt = time.Now().UnixMilli()
	replaced := false
	for i := range list {
		if list[i].ID == cred.ID {
			list[i] = cred
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, cred)
	}
	return saveOAuthCredentialsLocked(list)
}

func resolveOAuthPreset(req StartOAuthRequest) (oauthProviderPreset, error) {
	prov := strings.ToLower(strings.TrimSpace(req.Provider))
	if prov == "" {
		prov = "anthropic"
	}
	var p oauthProviderPreset
	switch prov {
	case "anthropic", "claude", "claude-code":
		p = oauthProviderPreset{
			Provider:      "anthropic",
			Label:         "Anthropic Claude OAuth",
			Mode:          "pkce",
			ProviderKind:  "anthropic",
			BaseURL:       "https://api.anthropic.com/v1",
			DefaultModels: []string{"claude-sonnet-4-5", "claude-opus-4-1", "claude-haiku-4-5"},
			AuthURL:       "https://claude.ai/oauth/authorize",
			TokenURL:      "https://console.anthropic.com/v1/oauth/token",
			ClientID:      "9d1c250a-e61b-44d9-88ed-5944d1962f5e",
			Scopes:        "org:create_api_key user:profile user:inference",
			UseJSONToken:  true,
		}
	case "openai", "codex", "chatgpt":
		p = oauthProviderPreset{
			Provider:      "openai",
			Label:         "OpenAI / Codex OAuth",
			Mode:          "pkce",
			ProviderKind:  "openai-responses",
			BaseURL:       "https://api.openai.com/v1",
			DefaultModels: []string{"gpt-5", "gpt-5-codex", "o3"},
			AuthURL:       "https://auth.openai.com/oauth/authorize",
			TokenURL:      "https://auth.openai.com/oauth/token",
			ClientID:      "app_EMoamEEZ73f0CkXaXp7hrann",
			Scopes:        "openid profile email offline_access",
		}
	case "gemini", "google", "gemini-cli":
		p = oauthProviderPreset{
			Provider:      "gemini",
			Label:         "Google Gemini OAuth",
			Mode:          "pkce",
			ProviderKind:  "gemini",
			BaseURL:       "https://generativelanguage.googleapis.com/v1beta",
			DefaultModels: []string{"gemini-2.5-pro", "gemini-2.5-flash"},
			AuthURL:       "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:      "https://oauth2.googleapis.com/token",
			ClientID:      os.Getenv("RELAY_OAUTH_GEMINI_CLIENT_ID"),
			Scopes:        "https://www.googleapis.com/auth/cloud-platform https://www.googleapis.com/auth/userinfo.email",
		}
	case "github-copilot", "copilot":
		p = oauthProviderPreset{
			Provider:      "github-copilot",
			Label:         "GitHub Copilot",
			Mode:          "device",
			ProviderKind:  "openai",
			BaseURL:       "https://api.githubcopilot.com",
			DefaultModels: []string{"gpt-4o", "claude-sonnet-4"},
			DeviceCodeURL: "https://github.com/login/device/code",
			TokenURL:      "https://github.com/login/oauth/access_token",
			ClientID:      "Iv1.b507a08c87ecfe98",
			Scopes:        "read:user",
		}
	case "custom":
		p = oauthProviderPreset{
			Provider:      "custom",
			Label:         "Custom OAuth Provider",
			Mode:          "pkce",
			ProviderKind:  "openai",
			DefaultModels: []string{"default"},
		}
	default:
		return oauthProviderPreset{}, fmt.Errorf("不支持的 OAuth 提供商: %s", req.Provider)
	}

	envKey := strings.ToUpper(strings.ReplaceAll(p.Provider, "-", "_"))
	if v := strings.TrimSpace(os.Getenv("RELAY_OAUTH_" + envKey + "_CLIENT_ID")); v != "" {
		p.ClientID = v
	}
	if v := strings.TrimSpace(os.Getenv("RELAY_OAUTH_" + envKey + "_CLIENT_SECRET")); v != "" {
		p.ClientSecret = v
	}
	if v := strings.TrimSpace(os.Getenv("RELAY_OAUTH_" + envKey + "_AUTH_URL")); v != "" {
		p.AuthURL = v
	}
	if v := strings.TrimSpace(os.Getenv("RELAY_OAUTH_" + envKey + "_TOKEN_URL")); v != "" {
		p.TokenURL = v
	}
	if v := strings.TrimSpace(os.Getenv("RELAY_OAUTH_" + envKey + "_DEVICE_CODE_URL")); v != "" {
		p.DeviceCodeURL = v
	}

	if req.Label != "" {
		p.Label = strings.TrimSpace(req.Label)
	}
	if req.ProviderKind != "" {
		p.ProviderKind = string(normalizeProtocol(req.ProviderKind))
	}
	if req.BaseURL != "" {
		p.BaseURL = strings.TrimSpace(req.BaseURL)
	}
	if len(req.DefaultModels) > 0 {
		p.DefaultModels = req.DefaultModels
	}
	if req.AuthURL != "" {
		p.AuthURL = strings.TrimSpace(req.AuthURL)
	}
	if req.DeviceCodeURL != "" {
		p.DeviceCodeURL = strings.TrimSpace(req.DeviceCodeURL)
	}
	if req.TokenURL != "" {
		p.TokenURL = strings.TrimSpace(req.TokenURL)
	}
	if req.ClientID != "" {
		p.ClientID = strings.TrimSpace(req.ClientID)
	}
	if req.ClientSecret != "" {
		p.ClientSecret = strings.TrimSpace(req.ClientSecret)
	}
	if req.Scopes != "" {
		p.Scopes = strings.TrimSpace(req.Scopes)
	}
	if p.Mode == "pkce" && (p.AuthURL == "" || p.TokenURL == "" || p.ClientID == "") {
		return oauthProviderPreset{}, fmt.Errorf("%s 缺少 AuthURL / TokenURL / ClientID（可通过请求参数或 RELAY_OAUTH_%s_CLIENT_ID 环境变量配置）", p.Label, envKey)
	}
	if p.Mode == "device" && (p.DeviceCodeURL == "" || p.TokenURL == "" || p.ClientID == "") {
		return oauthProviderPreset{}, fmt.Errorf("%s 缺少 DeviceCodeURL / TokenURL / ClientID", p.Label)
	}
	return p, nil
}

func randomURLToken(nbytes int) string {
	b := make([]byte, nbytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *oauthSession) view() OAuthSessionView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return OAuthSessionView{
		OK:              s.status != "failed",
		SessionID:       s.id,
		Provider:        s.preset.Provider,
		Label:           s.preset.Label,
		Mode:            s.mode,
		Status:          s.status,
		AuthURL:         s.authURL,
		CallbackURL:     s.callbackURL,
		UserCode:        s.userCode,
		VerificationURI: s.verifyURI,
		IntervalSec:     s.intervalSec,
		UpstreamID:      s.upstreamID,
		AccountHint:     s.accountHint,
		Error:           s.errMsg,
	}
}

func (s *oauthSession) closeServer() {
	s.mu.Lock()
	cancel := s.cancel
	srv := s.srv
	ln := s.ln
	s.cancel = nil
	s.srv = nil
	s.ln = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

func (a *App) StartOAuthLogin(specJSON string) string {
	var req StartOAuthRequest
	if strings.TrimSpace(specJSON) != "" {
		if err := json.Unmarshal([]byte(specJSON), &req); err != nil {
			return toJSON(map[string]any{"ok": false, "error": "OAuth 参数解析失败: " + err.Error()})
		}
	}
	preset, err := resolveOAuthPreset(req)
	if err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error()})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	sess := &oauthSession{
		id:           "oa-" + hex.EncodeToString([]byte(randomURLToken(6)))[:12],
		preset:       preset,
		group:        firstNonEmpty(strings.TrimSpace(req.Group), preset.Provider),
		mode:         preset.Mode,
		status:       "pending",
		state:        randomURLToken(16),
		codeVerifier: randomURLToken(32),
		cancel:       cancel,
		app:          a,
	}

	if preset.Mode == "device" {
		if err := sess.startDeviceFlow(ctx); err != nil {
			cancel()
			return toJSON(map[string]any{"ok": false, "error": err.Error()})
		}
		if !req.NoBrowser && sess.verifyURI != "" {
			u := sess.verifyURI
			go func() { _ = browser.OpenURL(u) }()
		}
	} else {
		if err := sess.startPKCEFlow(req.CallbackPort); err != nil {
			cancel()
			return toJSON(map[string]any{"ok": false, "error": err.Error()})
		}
		if !req.NoBrowser && sess.authURL != "" {
			u := sess.authURL
			go func() { _ = browser.OpenURL(u) }()
		}
	}

	oauthSessionsMu.Lock()
	oauthSessions[sess.id] = sess
	oauthSessionsMu.Unlock()
	return toJSON(sess.view())
}

func (s *oauthSession) startPKCEFlow(port int) error {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("启动本地 OAuth 回调端口失败: %w", err)
	}
	s.ln = ln
	actualPort := ln.Addr().(*net.TCPAddr).Port
	s.callbackURL = fmt.Sprintf("http://127.0.0.1:%d/oauth/callback", actualPort)

	u, err := url.Parse(s.preset.AuthURL)
	if err != nil {
		_ = ln.Close()
		return err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", s.preset.ClientID)
	q.Set("redirect_uri", s.callbackURL)
	if s.preset.Scopes != "" {
		q.Set("scope", s.preset.Scopes)
	}
	q.Set("state", s.state)
	q.Set("code_challenge", pkceS256Challenge(s.codeVerifier))
	q.Set("code_challenge_method", "S256")
	if s.preset.Provider == "gemini" {
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
	}
	u.RawQuery = q.Encode()
	s.authURL = u.String()

	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if errStr := q.Get("error"); errStr != "" {
			desc := firstNonEmpty(q.Get("error_description"), errStr)
			s.mu.Lock()
			s.status = "failed"
			s.errMsg = desc
			s.mu.Unlock()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<html><body><h3>Relay OAuth 授权失败</h3><p>%s</p></body></html>", html.EscapeString(desc))
			go s.closeServer()
			return
		}
		code := q.Get("code")
		state := q.Get("state")
		if err := s.finishWithCode(code, state, true); err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<html><body><h3>Relay OAuth 换取令牌失败</h3><p>%s</p></body></html>", html.EscapeString(err.Error()))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<html><body style='font-family:sans-serif;padding:24px'><h2>授权成功</h2><p>已将订阅凭证安全导入 Relay 账号池，您可以关闭此窗口返回 Relay。</p></body></html>")
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	s.srv = srv
	go func() { _ = srv.Serve(ln) }()
	return nil
}

func (s *oauthSession) finishWithCode(code, state string, requireState bool) error {
	s.mu.Lock()
	if s.status == "completed" {
		s.mu.Unlock()
		return nil
	}
	expectedState := s.state
	s.mu.Unlock()

	code = strings.TrimSpace(code)
	if idx := strings.Index(code, "#"); idx > 0 {
		if state == "" {
			state = code[idx+1:]
		}
		code = code[:idx]
	}
	if expectedState != "" {
		if requireState && state == "" {
			s.mu.Lock()
			s.status = "failed"
			s.errMsg = "缺少 OAuth state 参数"
			s.mu.Unlock()
			return errors.New("缺少 OAuth state 参数")
		}
		if state != "" && subtle.ConstantTimeCompare([]byte(state), []byte(expectedState)) != 1 {
			s.mu.Lock()
			s.status = "failed"
			s.errMsg = "OAuth state 不匹配"
			s.mu.Unlock()
			return errors.New("OAuth state 不匹配")
		}
	}
	if code == "" {
		return errors.New("授权码 code 为空")
	}

	tokResp, err := exchangeOAuthCode(s.preset, code, s.callbackURL, s.codeVerifier, s.state)
	if err != nil {
		s.mu.Lock()
		s.status = "failed"
		s.errMsg = err.Error()
		s.mu.Unlock()
		return err
	}
	cred, upID, err := persistOAuthCredentialAndUpstream(s.app, s.preset, s.group, tokResp)
	if err != nil {
		s.mu.Lock()
		s.status = "failed"
		s.errMsg = err.Error()
		s.mu.Unlock()
		return err
	}
	s.mu.Lock()
	s.status = "completed"
	s.upstreamID = upID
	s.accountHint = cred.AccountHint
	s.errMsg = ""
	s.mu.Unlock()
	go s.closeServer()
	return nil
}

func (s *oauthSession) startDeviceFlow(ctx context.Context) error {
	form := url.Values{}
	form.Set("client_id", s.preset.ClientID)
	if s.preset.Scopes != "" {
		form.Set("scope", s.preset.Scopes)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.preset.DeviceCodeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := oauthHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("请求设备码失败 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var dv struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
	}
	if err := json.Unmarshal(body, &dv); err != nil || dv.DeviceCode == "" {
		return fmt.Errorf("无效设备码响应: %s", string(body))
	}
	if dv.Interval <= 0 {
		dv.Interval = 5
	}
	s.deviceCode = dv.DeviceCode
	s.userCode = dv.UserCode
	s.verifyURI = dv.VerificationURI
	s.authURL = dv.VerificationURI
	s.intervalSec = dv.Interval

	go s.pollDeviceToken(ctx)
	return nil
}

func (s *oauthSession) pollDeviceToken(ctx context.Context) {
	interval := time.Duration(max(s.intervalSec, 1)) * time.Second
	for {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			if s.status == "pending" {
				s.status = "canceled"
				s.errMsg = "登录超时或已取消"
			}
			s.mu.Unlock()
			return
		case <-time.After(interval):
		}

		form := url.Values{}
		form.Set("client_id", s.preset.ClientID)
		form.Set("device_code", s.deviceCode)
		form.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.preset.TokenURL, strings.NewReader(form.Encode()))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		resp, err := oauthHTTPClient.Do(req)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()

		var tr oauthTokenPayload
		if json.Unmarshal(body, &tr) != nil {
			continue
		}
		if tr.AccessToken != "" {
			cred, upID, err := persistOAuthCredentialAndUpstream(s.app, s.preset, s.group, tr)
			s.mu.Lock()
			if err != nil {
				s.status = "failed"
				s.errMsg = err.Error()
			} else {
				s.status = "completed"
				s.upstreamID = upID
				s.accountHint = cred.AccountHint
			}
			s.mu.Unlock()
			return
		}
		switch tr.Error {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 2 * time.Second
		case "expired_token", "access_denied":
			s.mu.Lock()
			s.status = "failed"
			s.errMsg = firstNonEmpty(tr.ErrorDescription, tr.Error)
			s.mu.Unlock()
			return
		}
	}
}

type oauthTokenPayload struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	TokenType        string `json:"token_type"`
	Scope            string `json:"scope"`
	ExpiresIn        int64  `json:"expires_in"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
	Account          *struct {
		EmailAddress string `json:"email_address"`
	} `json:"account,omitempty"`
}

func exchangeOAuthCode(preset oauthProviderPreset, code, redirectURI, verifier, state string) (oauthTokenPayload, error) {
	var bodyReader io.Reader
	var contentType string
	if preset.UseJSONToken && strings.Contains(preset.TokenURL, "anthropic.com") {
		payload := map[string]any{
			"grant_type":    "authorization_code",
			"code":          code,
			"state":         state,
			"client_id":     preset.ClientID,
			"redirect_uri":  redirectURI,
			"code_verifier": verifier,
		}
		b, _ := json.Marshal(payload)
		bodyReader = bytes.NewReader(b)
		contentType = "application/json"
	} else {
		form := url.Values{}
		form.Set("grant_type", "authorization_code")
		form.Set("code", code)
		form.Set("client_id", preset.ClientID)
		if preset.ClientSecret != "" {
			form.Set("client_secret", preset.ClientSecret)
		}
		if redirectURI != "" {
			form.Set("redirect_uri", redirectURI)
		}
		if verifier != "" {
			form.Set("code_verifier", verifier)
		}
		bodyReader = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	}
	req, err := http.NewRequest(http.MethodPost, preset.TokenURL, bodyReader)
	if err != nil {
		return oauthTokenPayload{}, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	resp, err := oauthHTTPClient.Do(req)
	if err != nil {
		return oauthTokenPayload{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out oauthTokenPayload
	if err := json.Unmarshal(body, &out); err != nil {
		return oauthTokenPayload{}, fmt.Errorf("令牌响应格式错误: %s", string(body))
	}
	if resp.StatusCode >= 300 || out.AccessToken == "" {
		msg := firstNonEmpty(out.ErrorDescription, out.Error, strings.TrimSpace(string(body)))
		return oauthTokenPayload{}, fmt.Errorf("换取 OAuth Token 失败 (HTTP %d): %s", resp.StatusCode, msg)
	}
	return out, nil
}

func persistOAuthCredentialAndUpstream(app *App, preset oauthProviderPreset, group string, tok oauthTokenPayload) (OAuthCredential, string, error) {
	var expAt int64
	if tok.ExpiresIn > 0 {
		expAt = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).UnixMilli()
	} else if exp := parseJWTExpiryMS(tok.AccessToken); exp > 0 {
		expAt = exp
	}
	var hint string
	if tok.Account != nil && tok.Account.EmailAddress != "" {
		hint = tok.Account.EmailAddress
	}
	credID := preset.Provider + "-" + hex.EncodeToString([]byte(randomURLToken(4)))[:6]
	// 若同提供商已存在 vault 凭证，复用同 ID 以免产生重复账号
	for _, existing := range loadOAuthCredentials() {
		if existing.Provider == preset.Provider {
			credID = existing.ID
			break
		}
	}
	cred := OAuthCredential{
		ID:            credID,
		Provider:      preset.Provider,
		Label:         preset.Label,
		ProviderKind:  preset.ProviderKind,
		BaseURL:       preset.BaseURL,
		DefaultModels: append([]string{}, preset.DefaultModels...),
		AccessToken:   tok.AccessToken,
		RefreshToken:  tok.RefreshToken,
		ExpiresAt:     expAt,
		TokenURL:      preset.TokenURL,
		ClientID:      preset.ClientID,
		ClientSecret:  preset.ClientSecret,
		Scope:         firstNonEmpty(tok.Scope, preset.Scopes),
		AccountHint:   hint,
	}
	if err := upsertOAuthCredential(cred); err != nil {
		return OAuthCredential{}, "", err
	}

	sourceID := "oauth:" + cred.ID
	upID := "oauth-" + cred.Provider
	if app == nil {
		return cred, upID, nil
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	baseCfg := app.cfg
	if baseCfg == nil {
		cfg, _, err := loadConfig()
		if err != nil {
			cfg = defaultConfig()
		}
		baseCfg = cfg
	}
	nextCfg := baseCfg.clone()
	models := cred.DefaultModels
	if len(models) == 0 {
		models = []string{"default"}
	}
	updated := Upstream{
		ID:            upID,
		Name:          cred.Label,
		BaseURL:       cred.BaseURL,
		APIKey:        cred.AccessToken,
		Model:         models[0],
		Models:        models,
		Kind:          cred.ProviderKind,
		Group:         firstNonEmpty(group, cred.Provider),
		Weight:        6,
		AuthSource:    sourceID,
		AuthExpiresAt: cred.ExpiresAt,
		Enabled:       true,
	}
	replaced := false
	for i := range nextCfg.Upstreams {
		if nextCfg.Upstreams[i].ID == upID || nextCfg.Upstreams[i].AuthSource == sourceID {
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
		return cred, "", err
	}
	app.cfg = nextCfg
	if app.router != nil {
		app.router.Save(app.cfg)
	}
	return cred, updated.ID, nil
}

func (a *App) GetOAuthLoginStatus(sessionID string) string {
	oauthSessionsMu.Lock()
	sess := oauthSessions[strings.TrimSpace(sessionID)]
	oauthSessionsMu.Unlock()
	if sess == nil {
		return toJSON(map[string]any{"ok": false, "status": "not_found", "error": "未找到登录会话"})
	}
	return toJSON(sess.view())
}

func (a *App) CompleteOAuthLogin(sessionID, codeOrURL string) string {
	oauthSessionsMu.Lock()
	sess := oauthSessions[strings.TrimSpace(sessionID)]
	oauthSessionsMu.Unlock()
	if sess == nil {
		return toJSON(map[string]any{"ok": false, "error": "未找到登录会话"})
	}
	raw := strings.TrimSpace(codeOrURL)
	code, state := raw, ""
	if strings.Contains(raw, "://") || strings.Contains(raw, "code=") {
		toParse := raw
		if !strings.Contains(toParse, "://") {
			toParse = "http://localhost/cb?" + strings.TrimPrefix(toParse, "?")
		}
		if u, err := url.Parse(toParse); err == nil {
			if c := u.Query().Get("code"); c != "" {
				code = c
			}
			state = u.Query().Get("state")
		}
	}
	if err := sess.finishWithCode(code, state, false); err != nil {
		return toJSON(map[string]any{"ok": false, "error": err.Error()})
	}
	return toJSON(sess.view())
}

func (a *App) CancelOAuthLogin(sessionID string) string {
	oauthSessionsMu.Lock()
	sess := oauthSessions[strings.TrimSpace(sessionID)]
	oauthSessionsMu.Unlock()
	if sess == nil {
		return toJSON(map[string]any{"ok": false, "error": "未找到登录会话"})
	}
	sess.mu.Lock()
	if sess.status == "pending" {
		sess.status = "canceled"
		sess.errMsg = "用户取消"
	}
	sess.mu.Unlock()
	sess.closeServer()
	return toJSON(sess.view())
}

// ---------- 自动续期 (Single-Flight) ----------

func lockForRefresh(sourceID string) *sync.Mutex {
	oauthRefreshMu.Lock()
	defer oauthRefreshMu.Unlock()
	m := oauthRefreshLocks[sourceID]
	if m == nil {
		m = &sync.Mutex{}
		oauthRefreshLocks[sourceID] = m
	}
	return m
}

func findVaultCredentialLocked(list []OAuthCredential, sourceID string) int {
	clean := strings.TrimPrefix(sourceID, "oauth:")
	for i := range list {
		if list[i].ID == clean || "oauth:"+list[i].ID == sourceID || list[i].Provider == sourceID {
			return i
		}
	}
	return -1
}

func performRefreshRequest(cred OAuthCredential) (oauthTokenPayload, error) {
	if cred.RefreshToken == "" || cred.TokenURL == "" {
		return oauthTokenPayload{}, errors.New("缺少 refresh_token 或 tokenUrl")
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", cred.RefreshToken)
	if cred.ClientID != "" {
		form.Set("client_id", cred.ClientID)
	}
	if cred.ClientSecret != "" {
		form.Set("client_secret", cred.ClientSecret)
	}
	req, err := http.NewRequest(http.MethodPost, cred.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthTokenPayload{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := oauthHTTPClient.Do(req)
	if err != nil {
		return oauthTokenPayload{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out oauthTokenPayload
	if err := json.Unmarshal(body, &out); err != nil {
		return oauthTokenPayload{}, err
	}
	if resp.StatusCode >= 300 || out.AccessToken == "" {
		return oauthTokenPayload{}, fmt.Errorf("刷新失败 HTTP %d: %s", resp.StatusCode, firstNonEmpty(out.ErrorDescription, out.Error, string(body)))
	}
	return out, nil
}

// refreshCredentialIfNeeded 检查 Vault 中的 OAuth 凭证并在临近过期（5 分钟窗口）时主动续期。
func refreshCredentialIfNeeded(sourceID string, force bool) (token string, expiresAt int64, refreshed bool, err error) {
	if sourceID == "" {
		return "", 0, false, nil
	}
	mu := lockForRefresh(sourceID)
	mu.Lock()
	defer mu.Unlock()

	oauthVaultMu.Lock()
	list := loadOAuthCredentialsLocked()
	idx := findVaultCredentialLocked(list, sourceID)
	var cred *OAuthCredential
	if idx >= 0 {
		copied := list[idx]
		cred = &copied
	}
	oauthVaultMu.Unlock()

	if cred == nil {
		return "", 0, false, nil
	}
	nowMargin := time.Now().Add(5 * time.Minute).UnixMilli()
	if !force && cred.AccessToken != "" && (cred.ExpiresAt == 0 || cred.ExpiresAt > nowMargin) {
		return cred.AccessToken, cred.ExpiresAt, false, nil
	}
	if cred.RefreshToken == "" || cred.TokenURL == "" {
		return cred.AccessToken, cred.ExpiresAt, false, nil
	}
	tr, err := performRefreshRequest(*cred)
	if err != nil {
		return cred.AccessToken, cred.ExpiresAt, false, err
	}
	cred.AccessToken = tr.AccessToken
	if tr.RefreshToken != "" {
		cred.RefreshToken = tr.RefreshToken
	}
	if tr.ExpiresIn > 0 {
		cred.ExpiresAt = time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second).UnixMilli()
	} else if exp := parseJWTExpiryMS(tr.AccessToken); exp > 0 {
		cred.ExpiresAt = exp
	}
	_ = upsertOAuthCredential(*cred)
	return cred.AccessToken, cred.ExpiresAt, true, nil
}

func (a *App) RefreshAllAuths() string {
	a.mu.Lock()
	cfg := a.cfg
	a.mu.Unlock()
	if cfg == nil {
		return toJSON(map[string]any{"ok": true, "refreshed": 0, "items": []any{}})
	}
	results := []map[string]any{}
	refreshedCount := 0
	for i := range cfg.Upstreams {
		u := cfg.Upstreams[i]
		if u.AuthSource == "" {
			continue
		}
		tok, exp, didRefresh, err := refreshCredentialIfNeeded(u.AuthSource, false)
		if tok == "" {
			tok, exp, _ = loadLiveTokenForSource(u.AuthSource)
		}
		item := map[string]any{
			"accountId":  u.ID,
			"authSource": u.AuthSource,
			"refreshed":  didRefresh,
			"expiresAt":  exp,
			"hasToken":   tok != "",
		}
		if err != nil {
			item["error"] = err.Error()
		}
		if didRefresh {
			refreshedCount++
		}
		results = append(results, item)
	}
	return toJSON(map[string]any{"ok": true, "refreshed": refreshedCount, "items": results})
}

var authRefresherStop chan struct{}
var authRefresherMu sync.Mutex

func (a *App) startAuthRefresher() {
	authRefresherMu.Lock()
	defer authRefresherMu.Unlock()
	if authRefresherStop != nil {
		return
	}
	stop := make(chan struct{})
	authRefresherStop = stop
	go func() {
		ticker := time.NewTicker(4 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				_ = a.RefreshAllAuths()
			}
		}
	}()
}

func (a *App) stopAuthRefresher() {
	authRefresherMu.Lock()
	defer authRefresherMu.Unlock()
	if authRefresherStop != nil {
		close(authRefresherStop)
		authRefresherStop = nil
	}
}

// ---------- 上游额度 / 余额 / 连通性主动探测 ----------

func ProbeAccountQuota(ctx context.Context, up *Upstream, client *http.Client) QuotaProbeResult {
	res := QuotaProbeResult{
		AccountID:   up.ID,
		AccountName: up.Name,
		ProbedAt:    time.Now().UnixMilli(),
	}
	if client == nil {
		client = oauthHTTPClient
	}
	apiKey := up.APIKey
	if up.AuthSource != "" && liveTokenResolver != nil {
		if tok, _, ok := liveTokenResolver(up.AuthSource); ok && tok != "" {
			apiKey = tok
		}
	}
	base := strings.TrimRight(up.BaseURL, "/")
	if base == "" {
		res.Error = "未配置 BaseURL"
		return res
	}
	lowerBase := strings.ToLower(base)
	upProto := normalizeProtocol(up.Kind)

	var probeURL string
	headers := map[string]string{"Accept": "application/json"}
	mode := "models"

	switch {
	case strings.Contains(lowerBase, "deepseek.com"):
		mode = "deepseek-balance"
		probeURL = strings.TrimSuffix(base, "/v1") + "/user/balance"
		if apiKey != "" {
			headers["Authorization"] = "Bearer " + apiKey
		}
	case strings.Contains(lowerBase, "openrouter.ai"):
		mode = "openrouter-key"
		probeURL = strings.TrimSuffix(base, "/v1") + "/api/v1/auth/key"
		if apiKey != "" {
			headers["Authorization"] = "Bearer " + apiKey
		}
	case upProto == ProtoAnthropic:
		probeURL = base + "/models"
		headers["anthropic-version"] = "2023-06-01"
		isOAuthBearer := up.AuthSource == "claude-code" ||
			strings.HasPrefix(up.AuthSource, "oauth:anthropic") ||
			strings.HasPrefix(apiKey, "sk-ant-oat")
		if apiKey != "" {
			if isOAuthBearer {
				headers["Authorization"] = "Bearer " + apiKey
				headers["anthropic-beta"] = "oauth-2025-04-20"
			} else {
				headers["x-api-key"] = apiKey
			}
		}
	case upProto == ProtoGemini:
		probeURL = base + "/models"
		isOAuthBearer := up.AuthSource == "gemini-cli" ||
			strings.HasPrefix(up.AuthSource, "oauth:gemini") ||
			strings.HasPrefix(apiKey, "ya29.")
		if apiKey != "" {
			if isOAuthBearer {
				headers["Authorization"] = "Bearer " + apiKey
			} else {
				headers["x-goog-api-key"] = apiKey
			}
		}
	default:
		probeURL = base + "/models"
		if apiKey != "" {
			headers["Authorization"] = "Bearer " + apiKey
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	start := time.Now()
	resp, err := client.Do(req)
	res.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	res.Status = resp.StatusCode

	parseHeaderInt := func(names ...string) int64 {
		for _, n := range names {
			if v := strings.TrimSpace(resp.Header.Get(n)); v != "" {
				if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
					return parsed
				}
			}
		}
		return 0
	}
	res.RemainingRequests = parseHeaderInt("x-ratelimit-remaining-requests", "anthropic-ratelimit-requests-remaining")
	res.RemainingTokens = parseHeaderInt("x-ratelimit-remaining-tokens", "anthropic-ratelimit-tokens-remaining")
	res.LimitTokens = parseHeaderInt("x-ratelimit-limit-tokens", "anthropic-ratelimit-tokens-limit")

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		res.OK = true
		switch mode {
		case "deepseek-balance":
			var ds struct {
				IsAvailable  bool `json:"is_available"`
				BalanceInfos []struct {
					Currency     string `json:"currency"`
					TotalBalance string `json:"total_balance"`
				} `json:"balance_infos"`
			}
			if json.Unmarshal(body, &ds) == nil && len(ds.BalanceInfos) > 0 {
				var parts []string
				for _, bi := range ds.BalanceInfos {
					parts = append(parts, bi.Currency+" "+bi.TotalBalance)
					if bal, err := strconv.ParseFloat(bi.TotalBalance, 64); err == nil {
						res.HasBalance = true
						if strings.EqualFold(bi.Currency, "USD") {
							res.BalanceUSD = bal
						} else if res.BalanceUSD == 0 {
							res.BalanceUSD = bal / 7.2
						}
					}
				}
				res.QuotaNote = "余额: " + strings.Join(parts, " / ")
			}
		case "openrouter-key":
			var or struct {
				Data struct {
					Usage          float64  `json:"usage"`
					Limit          *float64 `json:"limit"`
					LimitRemaining *float64 `json:"limit_remaining"`
					IsFreeTier     bool     `json:"is_free_tier"`
				} `json:"data"`
			}
			if json.Unmarshal(body, &or) == nil {
				if or.Data.LimitRemaining != nil {
					res.HasBalance = true
					res.BalanceUSD = *or.Data.LimitRemaining
					res.QuotaNote = fmt.Sprintf("剩余额度 $%.4f (已用 $%.4f)", *or.Data.LimitRemaining, or.Data.Usage)
				} else {
					res.QuotaNote = fmt.Sprintf("已用 $%.4f", or.Data.Usage)
				}
			}
		default:
			var m struct {
				Data   []any `json:"data"`
				Models []any `json:"models"`
			}
			if json.Unmarshal(body, &m) == nil {
				cnt := len(m.Data) + len(m.Models)
				if cnt > 0 {
					res.QuotaNote = fmt.Sprintf("连通正常 · 可见 %d 个模型", cnt)
				} else {
					res.QuotaNote = "连通正常"
				}
			} else {
				res.QuotaNote = "连通正常"
			}
		}
	} else {
		res.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		res.QuotaNote = res.Error
	}
	return res
}

func (a *App) ProbeGatewayAccounts(accountID string) string {
	a.mu.Lock()
	cfg := a.cfg
	router := a.router
	a.mu.Unlock()
	if cfg == nil {
		loaded, _, err := loadConfig()
		if err != nil {
			loaded = defaultConfig()
		}
		cfg = loaded
	}
	results := []QuotaProbeResult{}
	for i := range cfg.Upstreams {
		u := cfg.Upstreams[i]
		if accountID != "" && u.ID != accountID {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		res := ProbeAccountQuota(ctx, &u, oauthHTTPClient)
		cancel()
		if router != nil {
			hdr := http.Header{}
			if res.RemainingTokens > 0 {
				hdr.Set("x-ratelimit-remaining-tokens", strconv.FormatInt(res.RemainingTokens, 10))
			}
			if res.LimitTokens > 0 {
				hdr.Set("x-ratelimit-limit-tokens", strconv.FormatInt(res.LimitTokens, 10))
			}
			if res.RemainingRequests > 0 {
				hdr.Set("x-ratelimit-remaining-requests", strconv.FormatInt(res.RemainingRequests, 10))
			}
			router.RecordRateLimitHeaders(u.ID, hdr)
			router.RecordProbe(u.ID, res)
		}
		results = append(results, res)
	}
	return toJSON(results)
}
