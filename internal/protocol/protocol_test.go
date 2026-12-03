package protocol

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProtocolRoundTripAndStreaming(t *testing.T) {
	rawReq := map[string]any{
		"model": "claude-sonnet-4-5",
		"messages": []any{
			map[string]any{"role": "system", "content": "be concise"},
			map[string]any{"role": "user", "content": "hi"},
		},
		"stream": true,
	}
	canon := DecodeRequest(ProtoOpenAIChat, rawReq, "")
	if canon.System != "be concise" || len(canon.Messages) != 1 || !canon.Stream {
		t.Fatalf("unexpected canonical request: %+v", canon)
	}
	anthBytes := EncodeRequest(ProtoAnthropic, canon)
	if !strings.Contains(string(anthBytes), `"system"`) {
		t.Fatalf("anthropic encode missing system: %s", anthBytes)
	}

	// Stream parse (OpenAI) -> emit (Anthropic)
	parser := NewStreamParser(ProtoOpenAIChat, "claude-sonnet-4-5")
	rec := httptest.NewRecorder()
	emitter := NewStreamEmitter(ProtoAnthropic, rec, "req_12345678", "claude-sonnet-4-5")
	for _, ev := range parser.ParseLine(`data: {"id":"c1","model":"claude-sonnet-4-5","choices":[{"index":0,"delta":{"content":"hello"}}]}`) {
		emitter.Emit(ev)
	}
	emitter.Finish()
	if !strings.Contains(rec.Body.String(), "content_block_delta") || !strings.Contains(rec.Body.String(), "hello") {
		t.Fatalf("unexpected anthropic SSE: %s", rec.Body.String())
	}

	// Schema sanitization
	cleaned := SanitizeGeminiSchema(map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"properties":           map[string]any{"x": map[string]any{"type": "string", "default": "a"}},
	})
	b, _ := json.Marshal(cleaned)
	if strings.Contains(string(b), "additionalProperties") || strings.Contains(string(b), "$schema") {
		t.Fatalf("gemini schema not sanitized: %s", b)
	}
}
