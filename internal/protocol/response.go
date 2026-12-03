package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)
// ---------- 非流式响应解码与编码 ----------

func decodeResponse(proto Protocol, raw []byte, fallbackModel string) (CanonicalResponse, error) {
	switch proto {
	case ProtoAnthropic:
		return decodeAnthropicResponse(raw, fallbackModel)
	case ProtoOpenAIResponses:
		return decodeResponsesResponse(raw, fallbackModel)
	case ProtoGemini:
		return decodeGeminiResponse(raw, fallbackModel)
	default:
		return decodeOpenAIChatResponse(raw, fallbackModel)
	}
}

func decodeOpenAIChatResponse(raw []byte, fallbackModel string) (CanonicalResponse, error) {
	var in map[string]any
	if err := json.Unmarshal(raw, &in); err != nil {
		return CanonicalResponse{}, err
	}
	resp := CanonicalResponse{
		ID:    firstNonEmpty(strOf(in["id"]), "chatcmpl-"+newRequestID()[:8]),
		Model: firstNonEmpty(strOf(in["model"]), fallbackModel),
	}
	if choices, ok := in["choices"].([]any); ok && len(choices) > 0 {
		ch, _ := choices[0].(map[string]any)
		resp.StopReason = normalizeStopReason(strOf(ch["finish_reason"]))
		if msg, ok := ch["message"].(map[string]any); ok {
			if rc := strOf(msg["reasoning_content"]); rc != "" {
				resp.Blocks = append(resp.Blocks, CanonicalBlock{Type: "thinking", Thinking: rc})
			}
			if txt := strOf(msg["content"]); txt != "" {
				resp.Blocks = append(resp.Blocks, CanonicalBlock{Type: "text", Text: txt})
			}
			if tcs, ok := msg["tool_calls"].([]any); ok {
				for _, rawTC := range tcs {
					tc, ok := rawTC.(map[string]any)
					if !ok {
						continue
					}
					fn, _ := tc["function"].(map[string]any)
					resp.Blocks = append(resp.Blocks, CanonicalBlock{
						Type:          "tool_use",
						ToolCallID:    strOf(tc["id"]),
						ToolName:      strOf(fn["name"]),
						ToolInputJSON: firstNonEmpty(strOf(fn["arguments"]), "{}"),
					})
				}
			}
		}
	}
	if u, ok := in["usage"].(map[string]any); ok {
		resp.Usage.InputTokens = intOf(u["prompt_tokens"])
		resp.Usage.OutputTokens = intOf(u["completion_tokens"])
		if pd, ok := u["prompt_tokens_details"].(map[string]any); ok {
			resp.Usage.CacheRead = intOf(pd["cached_tokens"])
		}
		if cd, ok := u["completion_tokens_details"].(map[string]any); ok {
			resp.Usage.Reasoning = intOf(cd["reasoning_tokens"])
		}
	}
	return resp, nil
}

func decodeAnthropicResponse(raw []byte, fallbackModel string) (CanonicalResponse, error) {
	var in map[string]any
	if err := json.Unmarshal(raw, &in); err != nil {
		return CanonicalResponse{}, err
	}
	resp := CanonicalResponse{
		ID:         firstNonEmpty(strOf(in["id"]), "msg_"+newRequestID()[:8]),
		Model:      firstNonEmpty(strOf(in["model"]), fallbackModel),
		StopReason: normalizeStopReason(strOf(in["stop_reason"])),
	}
	if content, ok := in["content"].([]any); ok {
		for _, item := range content {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch strOf(m["type"]) {
			case "text":
				resp.Blocks = append(resp.Blocks, CanonicalBlock{Type: "text", Text: strOf(m["text"])})
			case "thinking":
				resp.Blocks = append(resp.Blocks, CanonicalBlock{
					Type:      "thinking",
					Thinking:  strOf(m["thinking"]),
					Signature: strOf(m["signature"]),
				})
			case "redacted_thinking":
				resp.Blocks = append(resp.Blocks, CanonicalBlock{
					Type:         "redacted_thinking",
					RedactedData: strOf(m["data"]),
				})
			case "tool_use":
				b, _ := json.Marshal(m["input"])
				if len(b) == 0 || string(b) == "null" {
					b = []byte("{}")
				}
				resp.Blocks = append(resp.Blocks, CanonicalBlock{
					Type:          "tool_use",
					ToolCallID:    strOf(m["id"]),
					ToolName:      strOf(m["name"]),
					ToolInputJSON: string(b),
				})
			}
		}
	}
	if u, ok := in["usage"].(map[string]any); ok {
		resp.Usage.InputTokens = intOf(u["input_tokens"])
		resp.Usage.OutputTokens = intOf(u["output_tokens"])
		resp.Usage.CacheRead = intOf(u["cache_read_input_tokens"])
		resp.Usage.CacheWrite = intOf(u["cache_creation_input_tokens"])
	}
	return resp, nil
}

func decodeResponsesResponse(raw []byte, fallbackModel string) (CanonicalResponse, error) {
	var in map[string]any
	if err := json.Unmarshal(raw, &in); err != nil {
		return CanonicalResponse{}, err
	}
	resp := CanonicalResponse{
		ID:         firstNonEmpty(strOf(in["id"]), "resp_"+newRequestID()[:8]),
		Model:      firstNonEmpty(strOf(in["model"]), fallbackModel),
		StopReason: "stop",
	}
	if items, ok := in["output"].([]any); ok {
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch strOf(m["type"]) {
			case "reasoning":
				if sum, ok := m["summary"].([]any); ok {
					for _, s := range sum {
						if sm, ok := s.(map[string]any); ok {
							if t := strOf(sm["text"]); t != "" {
								resp.Blocks = append(resp.Blocks, CanonicalBlock{Type: "thinking", Thinking: t})
							}
						}
					}
				}
			case "message":
				if content, ok := m["content"].([]any); ok {
					for _, c := range content {
						if cm, ok := c.(map[string]any); ok {
							if t := strOf(cm["text"]); t != "" {
								resp.Blocks = append(resp.Blocks, CanonicalBlock{Type: "text", Text: t})
							}
						}
					}
				}
			case "function_call":
				resp.StopReason = "tool_use"
				resp.Blocks = append(resp.Blocks, CanonicalBlock{
					Type:          "tool_use",
					ToolCallID:    strOf(m["call_id"]),
					ToolName:      strOf(m["name"]),
					ToolInputJSON: firstNonEmpty(strOf(m["arguments"]), "{}"),
				})
			}
		}
	}
	if u, ok := in["usage"].(map[string]any); ok {
		resp.Usage.InputTokens = intOf(u["input_tokens"])
		resp.Usage.OutputTokens = intOf(u["output_tokens"])
		if id, ok := u["input_tokens_details"].(map[string]any); ok {
			resp.Usage.CacheRead = intOf(id["cached_tokens"])
		}
		if od, ok := u["output_tokens_details"].(map[string]any); ok {
			resp.Usage.Reasoning = intOf(od["reasoning_tokens"])
		}
	}
	return resp, nil
}

func decodeGeminiResponse(raw []byte, fallbackModel string) (CanonicalResponse, error) {
	var in map[string]any
	if err := json.Unmarshal(raw, &in); err != nil {
		return CanonicalResponse{}, err
	}
	resp := CanonicalResponse{
		ID:    "gem_" + newRequestID()[:8],
		Model: firstNonEmpty(strOf(in["modelVersion"]), fallbackModel),
	}
	if cands, ok := in["candidates"].([]any); ok && len(cands) > 0 {
		c, _ := cands[0].(map[string]any)
		resp.StopReason = normalizeStopReason(strOf(c["finishReason"]))
		if content, ok := c["content"].(map[string]any); ok {
			if parts, ok := content["parts"].([]any); ok {
				for idx, p := range parts {
					pm, ok := p.(map[string]any)
					if !ok {
						continue
					}
					tsig := firstNonEmpty(strOf(pm["thoughtSignature"]), strOf(pm["thought_signature"]))
					if txt := strOf(pm["text"]); txt != "" {
						if boolOf(pm["thought"]) {
							resp.Blocks = append(resp.Blocks, CanonicalBlock{Type: "thinking", Thinking: txt, ThoughtSignature: tsig})
						} else {
							resp.Blocks = append(resp.Blocks, CanonicalBlock{Type: "text", Text: txt})
						}
					}
					if fc, ok := pm["functionCall"].(map[string]any); ok {
						b, _ := json.Marshal(fc["args"])
						if len(b) == 0 || string(b) == "null" {
							b = []byte("{}")
						}
						resp.StopReason = "tool_use"
						resp.Blocks = append(resp.Blocks, CanonicalBlock{
							Type:             "tool_use",
							ToolCallID:       firstNonEmpty(strOf(fc["id"]), fmt.Sprintf("call_%s_%d", strOf(fc["name"]), idx)),
							ToolName:         strOf(fc["name"]),
							ToolInputJSON:    string(b),
							ThoughtSignature: tsig,
						})
					}
				}
			}
		}
	}
	if um, ok := in["usageMetadata"].(map[string]any); ok {
		resp.Usage.InputTokens = intOf(um["promptTokenCount"])
		resp.Usage.OutputTokens = intOf(um["candidatesTokenCount"])
		resp.Usage.CacheRead = intOf(um["cachedContentTokenCount"])
		resp.Usage.Reasoning = intOf(um["thoughtsTokenCount"])
	}
	return resp, nil
}

func encodeResponse(proto Protocol, resp CanonicalResponse) []byte {
	switch proto {
	case ProtoAnthropic:
		return encodeAnthropicResponse(resp)
	case ProtoOpenAIResponses:
		return encodeResponsesResponse(resp)
	case ProtoGemini:
		return encodeGeminiResponse(resp)
	default:
		return encodeOpenAIChatResponse(resp)
	}
}

func encodeOpenAIChatResponse(resp CanonicalResponse) []byte {
	var textSB, thinkSB strings.Builder
	toolCalls := []any{}
	for _, b := range resp.Blocks {
		switch b.Type {
		case "text":
			textSB.WriteString(b.Text)
		case "thinking":
			thinkSB.WriteString(b.Thinking)
		case "tool_use":
			toolCalls = append(toolCalls, map[string]any{
				"id":   firstNonEmpty(b.ToolCallID, "call_"+newRequestID()[:8]),
				"type": "function",
				"function": map[string]any{
					"name":      b.ToolName,
					"arguments": firstNonEmpty(b.ToolInputJSON, "{}"),
				},
			})
		}
	}
	finish := stopReasonForOpenAI(resp.StopReason, len(toolCalls) > 0)
	msg := map[string]any{"role": "assistant", "content": textSB.String()}
	if thinkSB.Len() > 0 {
		msg["reasoning_content"] = thinkSB.String()
	}
	if len(toolCalls) > 0 {
		msg["tool_calls"] = toolCalls
	}
	usage := map[string]any{
		"prompt_tokens":     resp.Usage.InputTokens,
		"completion_tokens": resp.Usage.OutputTokens,
		"total_tokens":      resp.Usage.InputTokens + resp.Usage.OutputTokens,
	}
	if resp.Usage.CacheRead > 0 {
		usage["prompt_tokens_details"] = map[string]any{"cached_tokens": resp.Usage.CacheRead}
	}
	if resp.Usage.Reasoning > 0 {
		usage["completion_tokens_details"] = map[string]any{"reasoning_tokens": resp.Usage.Reasoning}
	}
	out := map[string]any{
		"id":      firstNonEmpty(resp.ID, "chatcmpl-"+newRequestID()[:8]),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   resp.Model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       msg,
			"finish_reason": finish,
		}},
		"usage": usage,
	}
	b, _ := json.Marshal(out)
	return b
}

func encodeAnthropicResponse(resp CanonicalResponse) []byte {
	content := []any{}
	hasTool := false
	for _, b := range resp.Blocks {
		switch b.Type {
		case "thinking":
			blk := map[string]any{"type": "thinking", "thinking": b.Thinking}
			if b.Signature != "" {
				blk["signature"] = b.Signature
			}
			content = append(content, blk)
		case "redacted_thinking":
			if b.RedactedData != "" {
				content = append(content, map[string]any{"type": "redacted_thinking", "data": b.RedactedData})
			}
		case "text":
			content = append(content, map[string]any{"type": "text", "text": b.Text})
		case "tool_use":
			hasTool = true
			var input any = map[string]any{}
			if b.ToolInputJSON != "" {
				_ = json.Unmarshal([]byte(b.ToolInputJSON), &input)
			}
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    firstNonEmpty(b.ToolCallID, "toolu_"+newRequestID()[:8]),
				"name":  b.ToolName,
				"input": input,
			})
		}
	}
	if len(content) == 0 {
		content = append(content, map[string]any{"type": "text", "text": ""})
	}
	usage := map[string]any{
		"input_tokens":  resp.Usage.InputTokens,
		"output_tokens": resp.Usage.OutputTokens,
	}
	if resp.Usage.CacheRead > 0 {
		usage["cache_read_input_tokens"] = resp.Usage.CacheRead
	}
	if resp.Usage.CacheWrite > 0 {
		usage["cache_creation_input_tokens"] = resp.Usage.CacheWrite
	}
	out := map[string]any{
		"id":          firstNonEmpty(resp.ID, "msg_"+newRequestID()[:8]),
		"type":        "message",
		"role":        "assistant",
		"model":       resp.Model,
		"content":     content,
		"stop_reason": stopReasonForAnthropic(resp.StopReason, hasTool),
		"usage":       usage,
	}
	b, _ := json.Marshal(out)
	return b
}

func encodeResponsesResponse(resp CanonicalResponse) []byte {
	output := []any{}
	var textSB, thinkSB strings.Builder
	for _, b := range resp.Blocks {
		switch b.Type {
		case "thinking":
			thinkSB.WriteString(b.Thinking)
		case "text":
			textSB.WriteString(b.Text)
		case "tool_use":
			output = append(output, map[string]any{
				"id":        "fc_" + newRequestID()[:8],
				"type":      "function_call",
				"call_id":   firstNonEmpty(b.ToolCallID, "call_"+newRequestID()[:8]),
				"name":      b.ToolName,
				"arguments": firstNonEmpty(b.ToolInputJSON, "{}"),
				"status":    "completed",
			})
		}
	}
	if thinkSB.Len() > 0 {
		output = append([]any{map[string]any{
			"id":      "rs_" + newRequestID()[:8],
			"type":    "reasoning",
			"summary": []any{map[string]any{"type": "summary_text", "text": thinkSB.String()}},
		}}, output...)
	}
	if textSB.Len() > 0 || len(output) == 0 {
		output = append(output, map[string]any{
			"id":     "msg_" + newRequestID()[:8],
			"type":   "message",
			"role":   "assistant",
			"status": "completed",
			"content": []any{map[string]any{
				"type": "output_text",
				"text": textSB.String(),
			}},
		})
	}
	out := map[string]any{
		"id":     firstNonEmpty(resp.ID, "resp_"+newRequestID()[:8]),
		"object": "response",
		"status": "completed",
		"model":  resp.Model,
		"output": output,
		"usage": map[string]any{
			"input_tokens":  resp.Usage.InputTokens,
			"output_tokens": resp.Usage.OutputTokens,
			"total_tokens":  resp.Usage.InputTokens + resp.Usage.OutputTokens,
			"input_tokens_details": map[string]any{
				"cached_tokens": resp.Usage.CacheRead,
			},
			"output_tokens_details": map[string]any{
				"reasoning_tokens": resp.Usage.Reasoning,
			},
		},
	}
	b, _ := json.Marshal(out)
	return b
}

func encodeGeminiResponse(resp CanonicalResponse) []byte {
	parts := []any{}
	for _, b := range resp.Blocks {
		switch b.Type {
		case "thinking":
			p := map[string]any{"text": b.Thinking, "thought": true}
			if b.ThoughtSignature != "" {
				p["thoughtSignature"] = b.ThoughtSignature
			}
			parts = append(parts, p)
		case "text":
			parts = append(parts, map[string]any{"text": b.Text})
		case "tool_use":
			var args any = map[string]any{}
			if b.ToolInputJSON != "" {
				_ = json.Unmarshal([]byte(b.ToolInputJSON), &args)
			}
			p := map[string]any{
				"functionCall": map[string]any{"name": b.ToolName, "args": args},
			}
			if b.ThoughtSignature != "" {
				p["thoughtSignature"] = b.ThoughtSignature
			}
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	finish := "STOP"
	if resp.StopReason == "max_tokens" {
		finish = "MAX_TOKENS"
	}
	out := map[string]any{
		"candidates": []any{map[string]any{
			"index":        0,
			"content":      map[string]any{"role": "model", "parts": parts},
			"finishReason": finish,
		}},
		"modelVersion": resp.Model,
		"usageMetadata": map[string]any{
			"promptTokenCount":        resp.Usage.InputTokens,
			"candidatesTokenCount":    resp.Usage.OutputTokens,
			"cachedContentTokenCount": resp.Usage.CacheRead,
			"thoughtsTokenCount":      resp.Usage.Reasoning,
			"totalTokenCount":         resp.Usage.InputTokens + resp.Usage.OutputTokens,
		},
	}
	b, _ := json.Marshal(out)
	return b
}

