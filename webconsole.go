package main

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
)

func (g *Gateway) EnableWebUI(app *App) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.uiToken == "" {
		g.uiToken = newRequestID() + newRequestID()
	}
	g.webApp = app
	g.webUI = app != nil
}

func isGatewayAPIRoute(p string) bool {
	if p == "/models" || p == "/mcp" || p == "/v1" || p == "/v1beta" {
		return true
	}
	for _, pref := range []string{"/v1/", "/v1beta/", "/chat/", "/messages", "/responses", "/_relay/"} {
		if strings.HasPrefix(p, pref) {
			return true
		}
	}
	return false
}

func isLoopbackHost(hostport string) bool {
	if hostport == "" {
		return false
	}
	h := hostport
	if parsed, _, err := net.SplitHostPort(hostport); err == nil {
		h = parsed
	}
	h = strings.Trim(strings.ToLower(strings.TrimSpace(h)), "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func (g *Gateway) verifyWebConsoleRequest(w http.ResponseWriter, r *http.Request, cfg *Config) bool {
	if !isLoopbackHost(r.Host) {
		writeJSON(w, http.StatusForbidden, openAIError("forbidden non-loopback host", "forbidden"))
		return false
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs == "cross-site" {
		writeJSON(w, http.StatusForbidden, openAIError("cross-site request blocked", "forbidden"))
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) || (u.Scheme != "http" && u.Scheme != "https") {
			writeJSON(w, http.StatusForbidden, openAIError("origin mismatch", "forbidden"))
			return false
		}
	}

	g.mu.Lock()
	tok := g.uiToken
	g.mu.Unlock()

	if c, err := r.Cookie("relay_ui_session"); err == nil && tok != "" &&
		subtle.ConstantTimeCompare([]byte(c.Value), []byte(tok)) == 1 {
		return true
	}
	if cfg != nil && authorized(r, cfg.APIKey) {
		return true
	}
	writeJSON(w, http.StatusUnauthorized, openAIError("missing or invalid relay ui session", "authentication_error"))
	return false
}

func (g *Gateway) handleWebInvoke(w http.ResponseWriter, r *http.Request, cfg *Config) {
	if !g.verifyWebConsoleRequest(w, r, cfg) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, openAIError("cannot read body", "invalid_request_error"))
		return
	}
	var req struct {
		Channel string          `json:"channel"`
		Args    json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Channel == "" {
		writeJSON(w, http.StatusBadRequest, openAIError("invalid invoke payload", "invalid_request_error"))
		return
	}
	argsRaw := "[]"
	if len(req.Args) > 0 && string(req.Args) != "null" {
		argsRaw = string(req.Args)
	}
	res := g.webApp.Invoke(req.Channel, argsRaw)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(res))
}

func (g *Gateway) handleWebCall(w http.ResponseWriter, r *http.Request, cfg *Config, method string) {
	if !g.verifyWebConsoleRequest(w, r, cfg) {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, openAIError("cannot read body", "invalid_request_error"))
		return
	}
	var payload struct {
		Args []any `json:"args"`
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		_ = json.Unmarshal(body, &payload)
	}
	strArg := func(i int) string {
		if i < len(payload.Args) {
			if s, ok := payload.Args[i].(string); ok {
				return s
			}
			if payload.Args[i] != nil {
				b, _ := json.Marshal(payload.Args[i])
				return string(b)
			}
		}
		return ""
	}
	intArg := func(i int, def int) int {
		if i < len(payload.Args) {
			if n := int(intOf(payload.Args[i])); n > 0 {
				return n
			}
		}
		return def
	}
	sliceArg := func(i int) []string {
		if i < len(payload.Args) {
			return stringSlice(payload.Args[i])
		}
		return nil
	}

	app := g.webApp
	var out string
	contentType := "application/json; charset=utf-8"

	switch method {
	case "GetOverview":
		out = app.GetOverview()
	case "GetConfig":
		out = app.GetConfig()
	case "SaveConfig":
		out = app.SaveConfig(strArg(0))
	case "RevealKey":
		out = app.RevealKey()
		contentType = "text/plain; charset=utf-8"
	case "RegenerateKey":
		out = app.RegenerateKey()
		contentType = "text/plain; charset=utf-8"
	case "GetGatewayStatus":
		out = app.GetGatewayStatus()
	case "GetTraces":
		out = app.GetTraces(intArg(0, 80))
	case "GetTraceStats":
		out = app.GetTraceStats(intArg(0, 60))
	case "GetGatewayAccounts":
		out = app.GetGatewayAccounts()
	case "ExportCSV":
		out = app.ExportCSV(strArg(0), strArg(1), intArg(2, 30))
		contentType = "text/csv; charset=utf-8"
	case "GetUsage":
		out = app.GetUsageStats("day", intArg(0, 30))
	case "GetStats":
		out = app.GetStats(strArg(0), intArg(1, 30))
	case "GetRecords":
		out = app.GetRecords(intArg(0, 100))
	case "DiscoverLocalAuths":
		out = app.DiscoverLocalAuths()
	case "ImportLocalAuth":
		out = app.ImportLocalAuth(strArg(0), strArg(1))
	case "ProbeGatewayAccounts":
		out = app.ProbeGatewayAccounts(strArg(0))
	case "RefreshAllAuths":
		out = app.RefreshAllAuths()
	case "StartOAuthLogin":
		out = app.StartOAuthLogin(strArg(0))
	case "GetOAuthLoginStatus":
		out = app.GetOAuthLoginStatus(strArg(0))
	case "CompleteOAuthLogin":
		out = app.CompleteOAuthLogin(strArg(0), strArg(1))
	case "CancelOAuthLogin":
		out = app.CancelOAuthLogin(strArg(0))
	case "WireAgentToGateway":
		out = app.WireAgentToGateway(strArg(0), strArg(1))
	case "ListAgentBackups":
		out = app.ListAgentBackups(strArg(0))
	case "RestoreAgentBackup":
		out = app.RestoreAgentBackup(strArg(0), strArg(1))
	case "ListConstraintViolations":
		out = app.ListConstraintViolations(intArg(0, 50))
	case "GetLibrary":
		out = app.GetLibrary()
	case "SaveLibraryMCP":
		out = app.SaveLibraryMCP(strArg(0))
	case "DeleteLibraryMCP":
		out = app.DeleteLibraryMCP(strArg(0))
	case "SyncMcpToAgents":
		out = app.SyncMcpToAgents(strArg(0), sliceArg(1))
	case "WireRelayMcpHub":
		out = app.WireRelayMcpHub(sliceArg(0))
	case "SyncInstructionsToAgents":
		out = app.SyncInstructionsToAgents(sliceArg(0), strArg(1))
	default:
		writeJSON(w, http.StatusNotFound, openAIError("unknown rpc method: "+method, "invalid_request_error"))
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(out))
}

func (g *Gateway) serveWebAsset(w http.ResponseWriter, r *http.Request) {
	sub, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		writeJSON(w, http.StatusNotFound, openAIError("web ui assets unavailable", "not_found"))
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}
	data, err := fs.ReadFile(sub, clean)
	isHTML := clean == "index.html" || filepath.Ext(clean) == ".html"
	if err != nil {
		// SPA history fallback（带扩展名的缺失资源返回 404，其余回退 index.html）
		if strings.Contains(path.Base(clean), ".") {
			http.NotFound(w, r)
			return
		}
		data, err = fs.ReadFile(sub, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		clean = "index.html"
		isHTML = true
	}

	if isHTML {
		g.mu.Lock()
		tok := g.uiToken
		g.mu.Unlock()
		if tok != "" {
			http.SetCookie(w, &http.Cookie{
				Name:     "relay_ui_session",
				Value:    tok,
				Path:     "/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			})
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
	} else if ct := mime.TypeByExtension(filepath.Ext(clean)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
