package protocol

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Exported API for relay/internal/protocol.

func NormalizeProtocol(kind string) Protocol { return normalizeProtocol(kind) }

func DecodeRequest(proto Protocol, raw map[string]any, pathModel string) CanonicalRequest {
	return decodeRequest(proto, raw, pathModel)
}
func DecodeOpenAIChatRequest(raw map[string]any) CanonicalRequest {
	return decodeOpenAIChatRequest(raw)
}
func DecodeAnthropicRequest(raw map[string]any) CanonicalRequest {
	return decodeAnthropicRequest(raw)
}
func DecodeResponsesRequest(raw map[string]any) CanonicalRequest {
	return decodeResponsesRequest(raw)
}
func DecodeGeminiRequest(raw map[string]any, pathModel string) CanonicalRequest {
	return decodeGeminiRequest(raw, pathModel)
}

func EncodeRequest(proto Protocol, req CanonicalRequest) []byte { return encodeRequest(proto, req) }
func EncodeOpenAIChatRequest(req CanonicalRequest) []byte       { return encodeOpenAIChatRequest(req) }
func EncodeAnthropicRequest(req CanonicalRequest) []byte        { return encodeAnthropicRequest(req) }
func EncodeResponsesRequest(req CanonicalRequest) []byte        { return encodeResponsesRequest(req) }
func EncodeGeminiRequest(req CanonicalRequest) []byte           { return encodeGeminiRequest(req) }
func SanitizeGeminiSchema(schema map[string]any) map[string]any { return sanitizeGeminiSchema(schema) }

func DecodeResponse(proto Protocol, raw []byte, fallbackModel string) (CanonicalResponse, error) {
	return decodeResponse(proto, raw, fallbackModel)
}
func DecodeAnthropicResponse(raw []byte, fallbackModel string) (CanonicalResponse, error) {
	return decodeAnthropicResponse(raw, fallbackModel)
}
func EncodeResponse(proto Protocol, resp CanonicalResponse) []byte { return encodeResponse(proto, resp) }
func EncodeOpenAIChatResponse(resp CanonicalResponse) []byte       { return encodeOpenAIChatResponse(resp) }
func EncodeAnthropicResponse(resp CanonicalResponse) []byte        { return encodeAnthropicResponse(resp) }
func EncodeResponsesResponse(resp CanonicalResponse) []byte        { return encodeResponsesResponse(resp) }
func EncodeGeminiResponse(resp CanonicalResponse) []byte           { return encodeGeminiResponse(resp) }

type StreamParser = streamParser
type StreamEmitter = streamEmitter

func NewStreamParser(proto Protocol, fallbackModel string) *StreamParser {
	return newStreamParser(proto, fallbackModel)
}
func (p *streamParser) ParseLine(line string) []CanonicalStreamEvent { return p.parseLine(line) }

func NewStreamEmitter(proto Protocol, w http.ResponseWriter, reqID, model string) *StreamEmitter {
	return newStreamEmitter(proto, w, reqID, model)
}
func (e *streamEmitter) Emit(ev CanonicalStreamEvent) { e.emit(ev) }
func (e *streamEmitter) Finish()                      { e.finish() }

func WriteProtocolError(w http.ResponseWriter, proto Protocol, status int, message, typ string) {
	writeProtocolError(w, proto, status, message, typ)
}

// Package-local utility helpers (decoupled from package main).

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

func intOf(v any) int64 {
	switch typed := v.(type) {
	case float64:
		return int64(typed)
	case int:
		return int64(typed)
	case int64:
		return typed
	case json.Number:
		n, _ := typed.Int64()
		return n
	default:
		return 0
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func contentToString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if parts, ok := v.([]any); ok {
		var sb strings.Builder
		for _, p := range parts {
			if m, ok := p.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					sb.WriteString(t)
				}
			}
		}
		return sb.String()
	}
	return ""
}

func openAIError(message, typ string) map[string]any {
	return map[string]any{"error": map[string]any{"message": message, "type": typ}}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func newRequestID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("relay-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
