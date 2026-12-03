package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func mcpPost(g *Gateway, cfg *Config, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	return rec
}

func TestMCPHubMemoryAndUpstreamAggregation(t *testing.T) {
	fakeHome(t)
	upMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rpc map[string]any
		_ = json.NewDecoder(r.Body).Decode(&rpc)
		switch rpc["method"] {
		case "tools/list":
			_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"search","description":"web search"}]}}`)
		case "tools/call":
			_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"found 42"}]}}`)
		}
	}))
	t.Cleanup(upMCP.Close)

	app := &App{}
	app.SaveLibraryMCP(fmt.Sprintf(`{"name":"docs","transport":"http","endpoint":%q,"enabled":true}`, upMCP.URL))

	g, _, cfg, _ := failoverGateway(t)

	// 1. initialize
	initRec := mcpPost(g, cfg, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	if initRec.Code != http.StatusOK || !strings.Contains(initRec.Body.String(), "relay-mcp-hub") {
		t.Fatalf("initialize = %d %s", initRec.Code, initRec.Body.String())
	}

	// 2. tools/list includes built-ins + docs__search
	listRec := mcpPost(g, cfg, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !strings.Contains(listRec.Body.String(), "relay_memory_put") || !strings.Contains(listRec.Body.String(), "docs__search") {
		t.Fatalf("tools/list = %s", listRec.Body.String())
	}

	// 3. memory put -> get -> delete
	putRec := mcpPost(g, cfg, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"relay_memory_put","arguments":{"key":"arch","value":"Go+Wails"}}}`)
	if strings.Contains(putRec.Body.String(), `"isError":true`) {
		t.Fatalf("memory put failed: %s", putRec.Body.String())
	}
	getRec := mcpPost(g, cfg, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"relay_memory_get","arguments":{"key":"arch"}}}`)
	if !strings.Contains(getRec.Body.String(), "Go+Wails") {
		t.Fatalf("memory get failed: %s", getRec.Body.String())
	}

	// 4. upstream proxy call docs__search
	callRec := mcpPost(g, cfg, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"docs__search","arguments":{"q":"test"}}}`)
	if !strings.Contains(callRec.Body.String(), "found 42") {
		t.Fatalf("upstream call failed: %s", callRec.Body.String())
	}
}
