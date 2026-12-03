package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestToAnthropicRequest(t *testing.T) {
	payload := map[string]any{
		"model":      "claude-sonnet-4",
		"max_tokens": float64(1024),
		"messages": []any{
			map[string]any{"role": "system", "content": "You are helpful"},
			map[string]any{"role": "user", "content": "hello"},
		},
	}
	var out map[string]any
	if err := json.Unmarshal(toAnthropicRequest(payload, true), &out); err != nil {
		t.Fatal(err)
	}
	if out["system"] != "You are helpful" {
		t.Fatalf("system = %v", out["system"])
	}
	if out["max_tokens"] != float64(1024) || out["stream"] != true {
		t.Fatalf("unexpected request: %+v", out)
	}
	msgs, _ := out["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("system message should be extracted, got %d messages", len(msgs))
	}
}

func TestFromAnthropic(t *testing.T) {
	in := []byte(`{"id":"msg_1","model":"claude-sonnet-4","content":[{"type":"text","text":"Hi"}],` +
		`"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":4}}`)
	var out map[string]any
	if err := json.Unmarshal(fromAnthropic(in, "fallback"), &out); err != nil {
		t.Fatal(err)
	}
	choices, _ := out["choices"].([]any)
	if len(choices) != 1 {
		t.Fatal("should contain one choice")
	}
	msg := choices[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "Hi" {
		t.Fatalf("content = %v", msg["content"])
	}
	usage := out["usage"].(map[string]any)
	if usage["prompt_tokens"] != float64(10) || usage["completion_tokens"] != float64(4) {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestUsageFromAnthropic(t *testing.T) {
	in := []byte(`{"model":"claude-sonnet-4","usage":{"input_tokens":100,"output_tokens":20,` +
		`"cache_read_input_tokens":30,"cache_creation_input_tokens":5}}`)
	row := usageFromAnthropic("r", time.Now(), "claude", "http", in, defaultConfig())
	if row.InputTokens != 100 || row.OutputTokens != 20 || row.CacheRead != 30 || row.CacheWrite != 5 {
		t.Fatalf("row = %+v", row)
	}
	if row.Total() != 155 || row.Estimated {
		t.Fatalf("total = %d estimated = %v", row.Total(), row.Estimated)
	}
}

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"1.4.0", "1.3.1", true},
		{"v2.0.0", "1.9.9", true},
		{"1.3.1", "1.3.1", false},
		{"1.2.0", "1.3.1", false},
	}
	for _, c := range cases {
		if got := newerVersion(c.latest, c.current); got != c.want {
			t.Errorf("newerVersion(%s, %s) = %v", c.latest, c.current, got)
		}
	}
}

func TestProtocolRoundTripToolsThinkingAndImages(t *testing.T) {
	// OpenAI Chat (with tool_calls + tool result + image) -> Anthropic
	rawChat := map[string]any{
		"model":      "claude-sonnet-4",
		"max_tokens": float64(2048),
		"tools": []any{
			map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        "read_file",
					"description": "Read a file",
					"parameters":  map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
				},
			},
		},
		"messages": []any{
			map[string]any{"role": "system", "content": "sys"},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "inspect"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}},
			}},
			map[string]any{
				"role":              "assistant",
				"reasoning_content": "let me read",
				"tool_calls": []any{map[string]any{
					"id": "call_1", "type": "function",
					"function": map[string]any{"name": "read_file", "arguments": `{"path":"a.go"}`},
				}},
			},
			map[string]any{"role": "tool", "tool_call_id": "call_1", "content": "package main"},
		},
	}
	canon := decodeRequest(ProtoOpenAIChat, rawChat, "")
	if len(canon.Tools) != 1 || canon.Tools[0].Name != "read_file" {
		t.Fatalf("tools lost: %+v", canon.Tools)
	}
	anthJSON := encodeRequest(ProtoAnthropic, canon)
	var anth map[string]any
	if err := json.Unmarshal(anthJSON, &anth); err != nil {
		t.Fatal(err)
	}
	if len(anth["tools"].([]any)) != 1 {
		t.Fatalf("anthropic tools missing: %s", anthJSON)
	}
	anthMsgs := anth["messages"].([]any)
	if len(anthMsgs) != 3 {
		t.Fatalf("expected 3 messages (user, assistant, tool_result user), got %d: %s", len(anthMsgs), anthJSON)
	}
	lastContent := anthMsgs[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if lastContent["type"] != "tool_result" || lastContent["tool_use_id"] != "call_1" {
		t.Fatalf("tool_result lost: %+v", lastContent)
	}

	// Anthropic -> OpenAI Responses -> Gemini
	respCanon, err := decodeResponse(ProtoAnthropic, []byte(`{
		"id":"msg_1","model":"claude-sonnet-4","stop_reason":"tool_use",
		"content":[
			{"type":"thinking","thinking":"plan"},
			{"type":"text","text":"calling"},
			{"type":"tool_use","id":"toolu_1","name":"read_file","input":{"path":"b.go"}}
		],
		"usage":{"input_tokens":50,"output_tokens":15,"cache_read_input_tokens":10}
	}`), "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if respCanon.StopReason != "tool_use" || len(respCanon.Blocks) != 3 {
		t.Fatalf("canon resp = %+v", respCanon)
	}
	var respOut map[string]any
	_ = json.Unmarshal(encodeResponse(ProtoOpenAIResponses, respCanon), &respOut)
	if respOut["object"] != "response" || len(respOut["output"].([]any)) != 3 {
		t.Fatalf("responses encode failed: %+v", respOut)
	}
	var gemOut map[string]any
	_ = json.Unmarshal(encodeResponse(ProtoGemini, respCanon), &gemOut)
	parts := gemOut["candidates"].([]any)[0].(map[string]any)["content"].(map[string]any)["parts"].([]any)
	if len(parts) != 3 {
		t.Fatalf("gemini parts = %+v", parts)
	}
}

func TestGatewayAnthropicIngressToOpenAIUpstreamWithTools(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("expected /chat/completions, got %s", r.URL.Path)
		}
		var got map[string]any
		_ = json.NewDecoder(r.Body).Decode(&got)
		if len(got["tools"].([]any)) != 1 {
			t.Errorf("tools not forwarded to openai upstream: %+v", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"c1","model":"deepseek-chat","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":"","tool_calls":[{"id":"call_9","type":"function","function":{"name":"ls","arguments":"{}"}}]}}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`)
	}))
	defer upstream.Close()

	g, _, cfg := testGateway(t, upstream.URL, "openai", "deepseek-chat")
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{
		"model":"deepseek-chat",
		"max_tokens":512,
		"tools":[{"name":"ls","description":"list","input_schema":{"type":"object"}}],
		"messages":[{"role":"user","content":"list files"}]
	}`))
	req.Header.Set("x-api-key", cfg.APIKey)
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["stop_reason"] != "tool_use" {
		t.Fatalf("stop_reason = %v, body = %s", out["stop_reason"], rec.Body.String())
	}
	content := out["content"].([]any)
	if content[0].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("expected tool_use block, got %+v", content)
	}
}

func TestGatewayResponsesAndGeminiIngressStreaming(t *testing.T) {
	// OpenAI Chat SSE upstream -> Responses client & Gemini client
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"hi \"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"ping\",\"arguments\":\"{}\"}}]}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":4}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	g, _, cfg := testGateway(t, upstream.URL, "openai", "m1")

	// 1) OpenAI Responses streaming
	rReq := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"m1","input":"hello","stream":true}`))
	rReq.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	rRec := httptest.NewRecorder()
	g.ServeHTTP(rRec, rReq)
	if rRec.Code != http.StatusOK || !strings.Contains(rRec.Body.String(), "response.output_text.delta") ||
		!strings.Contains(rRec.Body.String(), "response.completed") {
		t.Fatalf("responses stream = %d %s", rRec.Code, rRec.Body.String())
	}

	// 2) Gemini streaming with ?key=
	gReq := httptest.NewRequest(http.MethodPost, "/v1beta/models/m1:streamGenerateContent?key="+cfg.APIKey,
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	gRec := httptest.NewRecorder()
	g.ServeHTTP(gRec, gReq)
	if gRec.Code != http.StatusOK || !strings.Contains(gRec.Body.String(), `"functionCall"`) || !strings.Contains(gRec.Body.String(), `"hi "`) {
		t.Fatalf("gemini stream = %d %s", gRec.Code, gRec.Body.String())
	}
}

func TestProtocolHardeningEdgeCases(t *testing.T) {
	// 1) Anthropic redacted_thinking + signature_delta + cache_control + OAuth Bearer & anthropic-beta
	anthReq := map[string]any{
		"model":      "claude-sonnet-4-5",
		"max_tokens": float64(4096),
		"tools": []any{
			map[string]any{
				"name": "bash", "description": "run",
				"input_schema":  map[string]any{"type": "object"},
				"cache_control": map[string]any{"type": "ephemeral"},
			},
		},
		"messages": []any{
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "thinking", "thinking": "step1", "signature": "sig_abc"},
					map[string]any{"type": "redacted_thinking", "data": "enc_xyz"},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "ok", "cache_control": map[string]any{"type": "ephemeral"}},
				},
			},
		},
	}
	canonA := decodeRequest(ProtoAnthropic, anthReq, "")
	var anthOut map[string]any
	_ = json.Unmarshal(encodeRequest(ProtoAnthropic, canonA), &anthOut)
	outTools := anthOut["tools"].([]any)
	if outTools[0].(map[string]any)["cache_control"] == nil {
		t.Fatalf("expected cache_control preserved on anthropic tool: %+v", outTools[0])
	}
	msgs := anthOut["messages"].([]any)
	asstContent := msgs[0].(map[string]any)["content"].([]any)
	if len(asstContent) != 2 || asstContent[1].(map[string]any)["type"] != "redacted_thinking" {
		t.Fatalf("redacted_thinking not preserved: %+v", asstContent)
	}

	// 2) No-space SSE + keepalive comment + CRLF + signature_delta -> Anthropic emitter
	p := newStreamParser(ProtoAnthropic, "claude-sonnet-4-5")
	if evs := p.ParseLine(": keepalive\r"); len(evs) != 0 {
		t.Fatalf("comment should yield 0 events: %+v", evs)
	}
	evs := p.ParseLine("data:{\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"signature_delta\",\"signature\":\"sig_part\"}}\r")
	if len(evs) != 1 || evs[0].Type != "signature_delta" || evs[0].SignatureDelta != "sig_part" {
		t.Fatalf("signature_delta parse failed: %+v", evs)
	}

	// 3) Anthropic OAuth Bearer + anthropic-beta passthrough
	upAnth := &Upstream{ID: "cl", Name: "Claude", Kind: "anthropic", BaseURL: "https://api.anthropic.com/v1", APIKey: "sk-ant-oat-test"}
	clientHdr := http.Header{"Anthropic-Beta": []string{"claude-code-20250219"}}
	reqOut, err := buildUpstreamRequestWithHeaders(t.Context(), upAnth, ProtoAnthropic, canonA, anthReq, "claude-sonnet-4-5", clientHdr)
	if err != nil {
		t.Fatal(err)
	}
	if reqOut.Header.Get("Authorization") != "Bearer sk-ant-oat-test" || reqOut.Header.Get("x-api-key") != "" {
		t.Fatalf("expected OAuth Bearer without x-api-key, got auth=%q x-api-key=%q", reqOut.Header.Get("Authorization"), reqOut.Header.Get("x-api-key"))
	}
	beta := reqOut.Header.Get("anthropic-beta")
	if !strings.Contains(beta, "oauth-2025-04-20") || !strings.Contains(beta, "claude-code-20250219") {
		t.Fatalf("beta merge failed: %q", beta)
	}

	// 4) OpenAI Responses built-in tool + previous_response_id + function_call in response.completed
	respReq := map[string]any{
		"model":                "gpt-5",
		"previous_response_id": "resp_prev_1",
		"tools": []any{
			map[string]any{"type": "web_search_preview"},
		},
		"input": []any{
			map[string]any{"type": "reasoning", "encrypted_content": "enc_r1", "summary": []any{map[string]any{"type": "summary_text", "text": "sum"}}},
			map[string]any{"role": "user", "content": "hi"},
		},
	}
	canonR := decodeRequest(ProtoOpenAIResponses, respReq, "")
	var respEnc map[string]any
	_ = json.Unmarshal(encodeRequest(ProtoOpenAIResponses, canonR), &respEnc)
	if respEnc["previous_response_id"] != "resp_prev_1" || len(respEnc["tools"].([]any)) != 1 {
		t.Fatalf("responses extras/builtin tool lost: %+v", respEnc)
	}

	rec := httptest.NewRecorder()
	em := newStreamEmitter(ProtoOpenAIResponses, rec, "req123456", "gpt-5")
	em.Emit(CanonicalStreamEvent{Type: "tool_start", Index: 0, ToolCallID: "call_1", ToolName: "ls"})
	em.Emit(CanonicalStreamEvent{Type: "tool_delta", Index: 0, ArgsDelta: `{"dir":"."}`})
	em.Finish()
	if !strings.Contains(rec.Body.String(), `"type":"function_call"`) || !strings.Contains(rec.Body.String(), "response.output_item.done") {
		t.Fatalf("responses stream missing completed function_call: %s", rec.Body.String())
	}
}

func TestSanitizeGeminiSchemaAndThoughtSignature(t *testing.T) {
	dirty := map[string]any{
		"$schema":              "http://json-schema.org/draft-07/schema#",
		"additionalProperties": false,
		"type":                 "object",
		"required":             []any{},
		"properties": map[string]any{
			"name": map[string]any{
				"type":        []any{"string", "null"},
				"default":     "x",
				"minLength":   1,
				"description": "item name",
			},
		},
	}
	cleaned := sanitizeGeminiSchema(dirty)
	if _, has := cleaned["$schema"]; has {
		t.Fatalf("$schema should be stripped: %+v", cleaned)
	}
	if _, has := cleaned["additionalProperties"]; has {
		t.Fatalf("additionalProperties should be stripped: %+v", cleaned)
	}
	if _, has := cleaned["required"]; has {
		t.Fatalf("empty required should be stripped: %+v", cleaned)
	}
	nameProp := cleaned["properties"].(map[string]any)["name"].(map[string]any)
	if nameProp["type"] != "string" || nameProp["nullable"] != true {
		t.Fatalf("union type sanitize failed: %+v", nameProp)
	}

	// Gemini thoughtSignature round-trip & non-SSE array chunk parsing
	gemReq := map[string]any{
		"system_instruction": map[string]any{"parts": []any{map[string]any{"text": "be brief"}}},
		"contents": []any{
			map[string]any{
				"role": "model",
				"parts": []any{
					map[string]any{"text": "thinking...", "thought": true, "thoughtSignature": "ts_1"},
					map[string]any{"functionCall": map[string]any{"name": "ls", "args": map[string]any{}}, "thoughtSignature": "ts_2"},
				},
			},
		},
	}
	canonG := decodeRequest(ProtoGemini, gemReq, "gemini-2.5-pro")
	var encG map[string]any
	_ = json.Unmarshal(encodeRequest(ProtoGemini, canonG), &encG)
	parts := encG["contents"].([]any)[0].(map[string]any)["parts"].([]any)
	if parts[0].(map[string]any)["thoughtSignature"] != "ts_1" || parts[1].(map[string]any)["thoughtSignature"] != "ts_2" {
		t.Fatalf("thoughtSignature lost: %+v", parts)
	}

	gp := newStreamParser(ProtoGemini, "gemini-2.5-pro")
	evs := gp.ParseLine(`[{"candidates":[{"content":{"parts":[{"text":"hi"}]}}]},`)
	if len(evs) != 1 || evs[0].Text != "hi" {
		t.Fatalf("raw gemini array chunk parse failed: %+v", evs)
	}
}
