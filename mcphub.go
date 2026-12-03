package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type mcpRPCReq struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      any            `json:"id,omitempty"`
	Method  string         `json:"method"`
	Params  map[string]any `json:"params,omitempty"`
}

func (g *Gateway) handleMCP(w http.ResponseWriter, r *http.Request, cfg *Config) {
	var req mcpRPCReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"jsonrpc": "2.0", "id": nil,
			"error": map[string]any{"code": -32700, "message": "invalid json"},
		})
		return
	}
	if req.Method == "notifications/initialized" || req.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	reply := func(result any) {
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	replyErr := func(code int, msg string) {
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0", "id": req.ID,
			"error": map[string]any{"code": code, "message": msg},
		})
	}

	switch req.Method {
	case "initialize":
		reply(map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "relay-mcp-hub", "version": appVersion},
		})
	case "ping":
		reply(map[string]any{})
	case "tools/list":
		reply(map[string]any{"tools": g.hubListTools()})
	case "tools/call":
		name := strOf(req.Params["name"])
		args, _ := req.Params["arguments"].(map[string]any)
		res, isErr, errMsg := g.hubCallTool(cfg, name, args)
		if errMsg != "" && !isErr {
			replyErr(-32601, errMsg)
			return
		}
		reply(map[string]any{
			"content": []any{map[string]any{"type": "text", "text": res}},
			"isError": isErr,
		})
	default:
		replyErr(-32601, "method not found: "+req.Method)
	}
}

func (g *Gateway) hubListTools() []map[string]any {
	tools := []map[string]any{
		{
			"name":        "relay_memory_put",
			"description": "Save or update a shared cross-agent memory entry in Relay.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"key":   map[string]any{"type": "string"},
					"value": map[string]any{"type": "string"},
					"tags":  map[string]any{"type": "string"},
				},
				"required": []string{"key", "value"},
			},
		},
		{
			"name":        "relay_memory_get",
			"description": "Retrieve a shared cross-agent memory entry by key.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"key": map[string]any{"type": "string"}},
				"required":   []string{"key"},
			},
		},
		{
			"name":        "relay_memory_list",
			"description": "List shared cross-agent memory entries stored in Relay.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"prefix": map[string]any{"type": "string"}},
			},
		},
		{
			"name":        "relay_memory_delete",
			"description": "Delete a shared memory entry by key.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"key": map[string]any{"type": "string"}},
				"required":   []string{"key"},
			},
		},
		{
			"name":        "relay_gateway_status",
			"description": "Get live Relay gateway status, active routing groups, and today's usage.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}

	lib := loadLibrary()
	for _, srv := range lib.SharedMCP {
		if !srv.Enabled || srv.Endpoint == "" || (srv.Transport != "http" && srv.Transport != "sse") {
			continue
		}
		for _, t := range listMCPHTTPToolsWithHeaders(srv.Endpoint, srv.Headers) {
			tools = append(tools, map[string]any{
				"name":        srv.Name + "__" + t.Name,
				"description": fmt.Sprintf("[%s] %s", srv.Name, t.Description),
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			})
		}
	}
	return tools
}

func (g *Gateway) hubCallTool(cfg *Config, name string, args map[string]any) (string, bool, string) {
	switch name {
	case "relay_memory_put":
		if g.store == nil {
			return "store unavailable", true, "store unavailable"
		}
		k, v, tags := strOf(args["key"]), strOf(args["value"]), strOf(args["tags"])
		if k == "" {
			return "key is required", true, "key is required"
		}
		if err := g.store.MemoryPut(k, v, tags); err != nil {
			return err.Error(), true, err.Error()
		}
		return "saved memory key: " + k, false, ""
	case "relay_memory_get":
		if g.store == nil {
			return "store unavailable", true, "store unavailable"
		}
		entry, err := g.store.MemoryGet(strOf(args["key"]))
		if err != nil {
			return "not found", true, "not found"
		}
		return toJSON(entry), false, ""
	case "relay_memory_list":
		if g.store == nil {
			return "[]", false, ""
		}
		list, err := g.store.MemoryList(strOf(args["prefix"]))
		if err != nil {
			return err.Error(), true, err.Error()
		}
		return toJSON(list), false, ""
	case "relay_memory_delete":
		if g.store == nil {
			return "store unavailable", true, "store unavailable"
		}
		if err := g.store.MemoryDelete(strOf(args["key"])); err != nil {
			return err.Error(), true, err.Error()
		}
		return "deleted", false, ""
	case "relay_gateway_status":
		var tokens int64
		var costUSD float64
		if g.store != nil {
			tokens, costUSD = g.store.TodayUsageSummary("*")
		}
		groups := []string{}
		if cfg != nil {
			for _, grp := range cfg.Groups {
				if grp.Enabled {
					groups = append(groups, grp.Name)
				}
			}
		}
		return toJSON(map[string]any{
			"addr": g.Addr(), "todayTokens": tokens, "todayCostUsd": costUSD, "groups": groups,
		}), false, ""
	}

	if sep := strings.Index(name, "__"); sep > 0 {
		srvName := name[:sep]
		toolName := name[sep+2:]
		lib := loadLibrary()
		for _, srv := range lib.SharedMCP {
			if srv.Name == srvName && srv.Enabled && srv.Endpoint != "" {
				return callUpstreamHTTPMCP(srv.Endpoint, srv.Headers, toolName, args)
			}
		}
	}
	return "", false, "unknown tool: " + name
}

func listMCPHTTPToolsWithHeaders(endpoint string, headers map[string]string) []McpTool {
	body := []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "application/json, text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := mcpClient.Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	text := string(raw)
	start := strings.Index(text, "{")
	if start < 0 {
		return nil
	}
	var parsed struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"tools"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(text[start:]), &parsed) != nil {
		return nil
	}
	out := make([]McpTool, 0, len(parsed.Result.Tools))
	for _, t := range parsed.Result.Tools {
		out = append(out, McpTool{Name: firstNonEmpty(t.Name, "unknown"), Description: t.Description})
	}
	return out
}

func callUpstreamHTTPMCP(endpoint string, headers map[string]string, toolName string, args map[string]any) (string, bool, string) {
	if args == nil {
		args = map[string]any{}
	}
	payload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": time.Now().UnixNano(), "method": "tools/call",
		"params": map[string]any{"name": toolName, "arguments": args},
	})
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err.Error(), true, err.Error()
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "application/json, text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err.Error(), true, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	text := string(raw)
	if start := strings.Index(text, "{"); start >= 0 {
		text = text[start:]
	}
	var parsed struct {
		Result struct {
			Content []map[string]any `json:"content"`
			IsError bool             `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(text), &parsed) != nil {
		return text, resp.StatusCode >= 400, ""
	}
	if parsed.Error != nil {
		return parsed.Error.Message, true, ""
	}
	var sb strings.Builder
	for _, c := range parsed.Result.Content {
		if t := strOf(c["text"]); t != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(t)
		}
	}
	if sb.Len() == 0 {
		return toJSON(parsed.Result.Content), parsed.Result.IsError, ""
	}
	return sb.String(), parsed.Result.IsError, ""
}
