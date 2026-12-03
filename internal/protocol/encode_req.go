package protocol

import (
	"encoding/json"
	"strings"
)
// ---------- 请求编码 ----------

func encodeRequest(proto Protocol, req CanonicalRequest) []byte {
	switch proto {
	case ProtoAnthropic:
		return encodeAnthropicRequest(req)
	case ProtoOpenAIResponses:
		return encodeResponsesRequest(req)
	case ProtoGemini:
		return encodeGeminiRequest(req)
	default:
		return encodeOpenAIChatRequest(req)
	}
}

func encodeOpenAIChatRequest(req CanonicalRequest) []byte {
	msgs := []any{}
	if req.System != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": req.System})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case "tool":
			for _, b := range m.Blocks {
				if b.Type == "tool_result" {
					msgs = append(msgs, map[string]any{
						"role":         "tool",
						"tool_call_id": b.ToolCallID,
						"content":      b.Text,
					})
				}
			}
		case "assistant":
			var textSB, thinkSB strings.Builder
			toolCalls := []any{}
			for _, b := range m.Blocks {
				switch b.Type {
				case "text":
					textSB.WriteString(b.Text)
				case "thinking":
					thinkSB.WriteString(b.Thinking)
				case "tool_use":
					args := b.ToolInputJSON
					if args == "" {
						args = "{}"
					}
					toolCalls = append(toolCalls, map[string]any{
						"id":   b.ToolCallID,
						"type": "function",
						"function": map[string]any{
							"name":      b.ToolName,
							"arguments": args,
						},
					})
				}
			}
			msg := map[string]any{"role": "assistant"}
			if textSB.Len() > 0 {
				msg["content"] = textSB.String()
			} else if len(toolCalls) > 0 {
				msg["content"] = nil
			} else {
				msg["content"] = ""
			}
			if thinkSB.Len() > 0 {
				msg["reasoning_content"] = thinkSB.String()
			}
			if len(toolCalls) > 0 {
				msg["tool_calls"] = toolCalls
			}
			msgs = append(msgs, msg)
		default: // user
			hasImage := false
			for _, b := range m.Blocks {
				if b.Type == "image" {
					hasImage = true
					break
				}
			}
			if !hasImage {
				var sb strings.Builder
				for _, b := range m.Blocks {
					sb.WriteString(b.Text)
				}
				msgs = append(msgs, map[string]any{"role": "user", "content": sb.String()})
			} else {
				parts := []any{}
				for _, b := range m.Blocks {
					switch b.Type {
					case "text":
						parts = append(parts, map[string]any{"type": "text", "text": b.Text})
					case "image":
						url := b.ImageURL
						if url == "" && b.ImageBase64 != "" {
							mt := firstNonEmpty(b.ImageMediaType, "image/png")
							url = "data:" + mt + ";base64," + b.ImageBase64
						}
						if url != "" {
							parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}})
						}
					}
				}
				msgs = append(msgs, map[string]any{"role": "user", "content": parts})
			}
		}
	}

	out := map[string]any{
		"model":    req.Model,
		"messages": msgs,
		"stream":   req.Stream,
	}
	if req.Stream {
		out["stream_options"] = map[string]any{"include_usage": true}
	}
	if req.MaxTokens > 0 {
		out["max_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if len(req.Stop) > 0 {
		out["stop"] = req.Stop
	}
	if len(req.Tools) > 0 {
		tools := make([]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			fn := map[string]any{"name": t.Name}
			if t.Description != "" {
				fn["description"] = t.Description
			}
			if t.InputSchema != nil {
				fn["parameters"] = t.InputSchema
			} else {
				fn["parameters"] = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, map[string]any{"type": "function", "function": fn})
		}
		out["tools"] = tools
	}
	if req.ToolChoice != nil {
		out["tool_choice"] = mapToolChoiceToOpenAI(req.ToolChoice)
	}
	b, _ := json.Marshal(out)
	return b
}

func encodeAnthropicRequest(req CanonicalRequest) []byte {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	msgs := []any{}
	pendingToolResults := []any{}
	flushToolResults := func() {
		if len(pendingToolResults) == 0 {
			return
		}
		msgs = append(msgs, map[string]any{"role": "user", "content": pendingToolResults})
		pendingToolResults = nil
	}

	for _, m := range req.Messages {
		if m.Role == "tool" {
			for _, b := range m.Blocks {
				if b.Type == "tool_result" {
					tr := map[string]any{
						"type":        "tool_result",
						"tool_use_id": b.ToolCallID,
						"content":     b.Text,
					}
					if b.IsError {
						tr["is_error"] = true
					}
					if b.CacheControl != nil {
						tr["cache_control"] = b.CacheControl
					}
					pendingToolResults = append(pendingToolResults, tr)
				}
			}
			continue
		}
		flushToolResults()

		if len(m.Blocks) == 1 && m.Blocks[0].Type == "text" && m.Blocks[0].CacheControl == nil {
			msgs = append(msgs, map[string]any{"role": m.Role, "content": m.Blocks[0].Text})
			continue
		}
		content := make([]any, 0, len(m.Blocks))
		for _, b := range m.Blocks {
			switch b.Type {
			case "text":
				blk := map[string]any{"type": "text", "text": b.Text}
				if b.CacheControl != nil {
					blk["cache_control"] = b.CacheControl
				}
				content = append(content, blk)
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
			case "image":
				if b.ImageBase64 != "" {
					content = append(content, map[string]any{
						"type": "image",
						"source": map[string]any{
							"type":       "base64",
							"media_type": firstNonEmpty(b.ImageMediaType, "image/png"),
							"data":       b.ImageBase64,
						},
					})
				} else if b.ImageURL != "" {
					content = append(content, map[string]any{
						"type":   "image",
						"source": map[string]any{"type": "url", "url": b.ImageURL},
					})
				}
			case "tool_use":
				var input any = map[string]any{}
				if b.ToolInputJSON != "" {
					_ = json.Unmarshal([]byte(b.ToolInputJSON), &input)
				}
				content = append(content, map[string]any{
					"type":  "tool_use",
					"id":    b.ToolCallID,
					"name":  b.ToolName,
					"input": input,
				})
			}
		}
		if len(content) > 0 {
			msgs = append(msgs, map[string]any{"role": m.Role, "content": content})
		}
	}
	flushToolResults()

	out := map[string]any{
		"model":      req.Model,
		"messages":   msgs,
		"max_tokens": maxTokens,
		"stream":     req.Stream,
	}
	if len(req.SystemBlocks) > 0 && hasCacheControl(req.SystemBlocks) {
		out["system"] = req.SystemBlocks
	} else if strings.TrimSpace(req.System) != "" {
		out["system"] = strings.TrimSpace(req.System)
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if len(req.Stop) > 0 {
		out["stop_sequences"] = req.Stop
	}
	if req.Thinking != nil && req.Thinking.Type != "" {
		th := map[string]any{"type": req.Thinking.Type}
		if req.Thinking.BudgetTokens > 0 {
			th["budget_tokens"] = req.Thinking.BudgetTokens
		}
		out["thinking"] = th
	}
	if len(req.Tools) > 0 {
		tools := make([]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			if t.RawTool != nil || t.Name == "" {
				continue
			}
			schema := t.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tl := map[string]any{
				"name":         t.Name,
				"input_schema": schema,
			}
			if t.Description != "" {
				tl["description"] = t.Description
			}
			if t.CacheControl != nil {
				tl["cache_control"] = t.CacheControl
			}
			tools = append(tools, tl)
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	if req.ToolChoice != nil {
		out["tool_choice"] = mapToolChoiceToAnthropic(req.ToolChoice)
	}
	b, _ := json.Marshal(out)
	return b
}

func encodeResponsesRequest(req CanonicalRequest) []byte {
	input := []any{}
	for _, m := range req.Messages {
		if m.Role == "tool" {
			for _, b := range m.Blocks {
				if b.Type == "tool_result" {
					input = append(input, map[string]any{
						"type":    "function_call_output",
						"call_id": b.ToolCallID,
						"output":  b.Text,
					})
				}
			}
			continue
		}
		if m.Role == "assistant" {
			var textSB strings.Builder
			for _, b := range m.Blocks {
				switch b.Type {
				case "thinking":
					if b.EncryptedContent != "" {
						item := map[string]any{
							"type":              "reasoning",
							"encrypted_content": b.EncryptedContent,
						}
						if b.Thinking != "" {
							item["summary"] = []any{map[string]any{"type": "summary_text", "text": b.Thinking}}
						}
						input = append(input, item)
					}
				case "text":
					textSB.WriteString(b.Text)
				case "tool_use":
					if textSB.Len() > 0 {
						input = append(input, map[string]any{
							"type": "message", "role": "assistant",
							"content": []any{map[string]any{"type": "output_text", "text": textSB.String()}},
						})
						textSB.Reset()
					}
					args := b.ToolInputJSON
					if args == "" {
						args = "{}"
					}
					input = append(input, map[string]any{
						"type":      "function_call",
						"call_id":   b.ToolCallID,
						"name":      b.ToolName,
						"arguments": args,
					})
				}
			}
			if textSB.Len() > 0 {
				input = append(input, map[string]any{
					"type": "message", "role": "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": textSB.String()}},
				})
			}
			continue
		}
		parts := []any{}
		for _, b := range m.Blocks {
			switch b.Type {
			case "text":
				parts = append(parts, map[string]any{"type": "input_text", "text": b.Text})
			case "image":
				url := b.ImageURL
				if url == "" && b.ImageBase64 != "" {
					url = "data:" + firstNonEmpty(b.ImageMediaType, "image/png") + ";base64," + b.ImageBase64
				}
				if url != "" {
					parts = append(parts, map[string]any{"type": "input_image", "image_url": url})
				}
			}
		}
		if len(parts) > 0 {
			input = append(input, map[string]any{"type": "message", "role": "user", "content": parts})
		}
	}

	out := map[string]any{
		"model":  req.Model,
		"input":  input,
		"stream": req.Stream,
	}
	for k, v := range req.ResponsesExtra {
		out[k] = v
	}
	if strings.TrimSpace(req.System) != "" {
		out["instructions"] = strings.TrimSpace(req.System)
	}
	if req.MaxTokens > 0 {
		out["max_output_tokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		out["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		out["top_p"] = *req.TopP
	}
	if _, hasReasoning := out["reasoning"]; !hasReasoning && req.Thinking != nil && req.Thinking.Effort != "" {
		out["reasoning"] = map[string]any{"effort": req.Thinking.Effort}
	}
	if len(req.Tools) > 0 {
		tools := make([]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			if t.RawTool != nil {
				tools = append(tools, t.RawTool)
				continue
			}
			tl := map[string]any{
				"type": "function",
				"name": t.Name,
			}
			if t.Description != "" {
				tl["description"] = t.Description
			}
			if t.InputSchema != nil {
				tl["parameters"] = t.InputSchema
			} else {
				tl["parameters"] = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, tl)
		}
		out["tools"] = tools
	}
	if req.ToolChoice != nil {
		out["tool_choice"] = mapToolChoiceToOpenAI(req.ToolChoice)
	}
	b, _ := json.Marshal(out)
	return b
}

// sanitizeGeminiSchema 清洗 Gemini 不支持的 JSON Schema 字段，确保工具声明可被各版本 Gemini 接受。
func sanitizeGeminiSchema(schema map[string]any) map[string]any {
	if schema == nil {
		return nil
	}
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		switch k {
		case "$schema", "$id", "$defs", "definitions", "$ref", "additionalProperties",
			"exclusiveMinimum", "exclusiveMaximum", "const", "default", "title", "examples",
			"minLength", "maxLength":
			continue
		case "type":
			if arr, ok := v.([]any); ok {
				var chosen string
				hasNull := false
				for _, item := range arr {
					s := strings.TrimSpace(strOf(item))
					if s == "null" {
						hasNull = true
					} else if chosen == "" && s != "" {
						chosen = s
					}
				}
				if chosen != "" {
					out["type"] = chosen
					if hasNull {
						out["nullable"] = true
					}
				}
				continue
			}
			out["type"] = v
		case "required":
			if arr, ok := v.([]any); ok && len(arr) == 0 {
				continue
			}
			if arr, ok := v.([]string); ok && len(arr) == 0 {
				continue
			}
			out["required"] = v
		case "properties":
			if props, ok := v.(map[string]any); ok {
				cleaned := make(map[string]any, len(props))
				for pk, pv := range props {
					if pm, ok := pv.(map[string]any); ok {
						cleaned[pk] = sanitizeGeminiSchema(pm)
					} else {
						cleaned[pk] = pv
					}
				}
				out["properties"] = cleaned
			}
		case "items":
			if im, ok := v.(map[string]any); ok {
				out["items"] = sanitizeGeminiSchema(im)
			} else {
				out["items"] = v
			}
		case "anyOf", "oneOf", "allOf":
			if arr, ok := v.([]any); ok {
				cleaned := make([]any, 0, len(arr))
				for _, item := range arr {
					if im, ok := item.(map[string]any); ok {
						cleaned = append(cleaned, sanitizeGeminiSchema(im))
					} else {
						cleaned = append(cleaned, item)
					}
				}
				out[k] = cleaned
			}
		default:
			out[k] = v
		}
	}
	return out
}

func encodeGeminiRequest(req CanonicalRequest) []byte {
	toolNames := map[string]string{}
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if b.Type == "tool_use" && b.ToolCallID != "" && b.ToolName != "" {
				toolNames[b.ToolCallID] = b.ToolName
			}
		}
	}

	contents := []any{}
	for _, m := range req.Messages {
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		parts := []any{}
		for _, b := range m.Blocks {
			switch b.Type {
			case "text":
				parts = append(parts, map[string]any{"text": b.Text})
			case "thinking":
				p := map[string]any{"text": b.Thinking, "thought": true}
				if b.ThoughtSignature != "" {
					p["thoughtSignature"] = b.ThoughtSignature
				}
				parts = append(parts, p)
			case "image":
				if b.ImageBase64 != "" {
					parts = append(parts, map[string]any{
						"inlineData": map[string]any{
							"mimeType": firstNonEmpty(b.ImageMediaType, "image/png"),
							"data":     b.ImageBase64,
						},
					})
				} else if b.ImageURL != "" {
					parts = append(parts, map[string]any{
						"fileData": map[string]any{"fileUri": b.ImageURL},
					})
				}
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
			case "tool_result":
				name := firstNonEmpty(b.ToolName, toolNames[b.ToolCallID], "tool")
				var respObj any
				if json.Unmarshal([]byte(b.Text), &respObj) != nil {
					respObj = map[string]any{"result": b.Text}
				} else if _, ok := respObj.(map[string]any); !ok {
					respObj = map[string]any{"result": respObj}
				}
				parts = append(parts, map[string]any{
					"functionResponse": map[string]any{"name": name, "response": respObj},
				})
			}
		}
		if len(parts) > 0 {
			contents = append(contents, map[string]any{"role": role, "parts": parts})
		}
	}

	out := map[string]any{"contents": contents}
	if strings.TrimSpace(req.System) != "" {
		out["systemInstruction"] = map[string]any{
			"parts": []any{map[string]any{"text": strings.TrimSpace(req.System)}},
		}
	}
	gc := map[string]any{}
	if req.MaxTokens > 0 {
		gc["maxOutputTokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		gc["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		gc["topP"] = *req.TopP
	}
	if len(req.Stop) > 0 {
		gc["stopSequences"] = req.Stop
	}
	if len(req.GeminiThinking) > 0 {
		gc["thinkingConfig"] = req.GeminiThinking
	}
	if len(gc) > 0 {
		out["generationConfig"] = gc
	}
	if len(req.Tools) > 0 {
		decls := make([]any, 0, len(req.Tools))
		extraTools := make([]any, 0)
		for _, t := range req.Tools {
			if t.RawTool != nil {
				extraTools = append(extraTools, t.RawTool)
				continue
			}
			d := map[string]any{"name": t.Name}
			if t.Description != "" {
				d["description"] = t.Description
			}
			if t.InputSchema != nil {
				d["parameters"] = sanitizeGeminiSchema(t.InputSchema)
			}
			decls = append(decls, d)
		}
		tools := make([]any, 0, 1+len(extraTools))
		if len(decls) > 0 {
			tools = append(tools, map[string]any{"functionDeclarations": decls})
		}
		tools = append(tools, extraTools...)
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	b, _ := json.Marshal(out)
	return b
}

