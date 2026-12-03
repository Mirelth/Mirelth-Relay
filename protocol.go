package main

import (
	"net/http"

	"relay/internal/protocol"
)

// 类型别名与薄封装：协议规范化 IR 与 4 协议双向编解码实现位于 internal/protocol。

type Protocol = protocol.Protocol

const (
	ProtoOpenAIChat      = protocol.ProtoOpenAIChat
	ProtoAnthropic       = protocol.ProtoAnthropic
	ProtoOpenAIResponses = protocol.ProtoOpenAIResponses
	ProtoGemini          = protocol.ProtoGemini
)

type CanonicalThinking = protocol.CanonicalThinking
type CanonicalTool = protocol.CanonicalTool
type CanonicalBlock = protocol.CanonicalBlock
type CanonicalMessage = protocol.CanonicalMessage
type CanonicalRequest = protocol.CanonicalRequest
type CanonicalUsage = protocol.CanonicalUsage
type CanonicalResponse = protocol.CanonicalResponse
type CanonicalStreamEvent = protocol.CanonicalStreamEvent

type streamParser = protocol.StreamParser
type streamEmitter = protocol.StreamEmitter

func normalizeProtocol(kind string) Protocol { return protocol.NormalizeProtocol(kind) }

func decodeRequest(proto Protocol, raw map[string]any, pathModel string) CanonicalRequest {
	return protocol.DecodeRequest(proto, raw, pathModel)
}
func decodeOpenAIChatRequest(raw map[string]any) CanonicalRequest {
	return protocol.DecodeOpenAIChatRequest(raw)
}
func decodeAnthropicRequest(raw map[string]any) CanonicalRequest {
	return protocol.DecodeAnthropicRequest(raw)
}
func decodeResponsesRequest(raw map[string]any) CanonicalRequest {
	return protocol.DecodeResponsesRequest(raw)
}
func decodeGeminiRequest(raw map[string]any, pathModel string) CanonicalRequest {
	return protocol.DecodeGeminiRequest(raw, pathModel)
}

func encodeRequest(proto Protocol, req CanonicalRequest) []byte {
	return protocol.EncodeRequest(proto, req)
}
func encodeOpenAIChatRequest(req CanonicalRequest) []byte {
	return protocol.EncodeOpenAIChatRequest(req)
}
func encodeAnthropicRequest(req CanonicalRequest) []byte {
	return protocol.EncodeAnthropicRequest(req)
}
func encodeResponsesRequest(req CanonicalRequest) []byte {
	return protocol.EncodeResponsesRequest(req)
}
func encodeGeminiRequest(req CanonicalRequest) []byte {
	return protocol.EncodeGeminiRequest(req)
}
func sanitizeGeminiSchema(schema map[string]any) map[string]any {
	return protocol.SanitizeGeminiSchema(schema)
}

func decodeResponse(proto Protocol, raw []byte, fallbackModel string) (CanonicalResponse, error) {
	return protocol.DecodeResponse(proto, raw, fallbackModel)
}
func decodeAnthropicResponse(raw []byte, fallbackModel string) (CanonicalResponse, error) {
	return protocol.DecodeAnthropicResponse(raw, fallbackModel)
}
func encodeResponse(proto Protocol, resp CanonicalResponse) []byte {
	return protocol.EncodeResponse(proto, resp)
}
func encodeOpenAIChatResponse(resp CanonicalResponse) []byte {
	return protocol.EncodeOpenAIChatResponse(resp)
}
func encodeAnthropicResponse(resp CanonicalResponse) []byte {
	return protocol.EncodeAnthropicResponse(resp)
}
func encodeResponsesResponse(resp CanonicalResponse) []byte {
	return protocol.EncodeResponsesResponse(resp)
}
func encodeGeminiResponse(resp CanonicalResponse) []byte {
	return protocol.EncodeGeminiResponse(resp)
}

func newStreamParser(proto Protocol, fallbackModel string) *streamParser {
	return protocol.NewStreamParser(proto, fallbackModel)
}
func newStreamEmitter(proto Protocol, w http.ResponseWriter, reqID, model string) *streamEmitter {
	return protocol.NewStreamEmitter(proto, w, reqID, model)
}
func writeProtocolError(w http.ResponseWriter, proto Protocol, status int, message, typ string) {
	protocol.WriteProtocolError(w, proto, status, message, typ)
}
