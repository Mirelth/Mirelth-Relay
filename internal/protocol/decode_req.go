package protocol

import (
	"encoding/json"
	"strings"
)
// ---------- 请求解码 ----------

func decodeRequest(proto Protocol, raw map[string]any, pathModel string) CanonicalRequest {
	switch proto {
	case ProtoAnthropic:
		return decodeAnthropicRequest(raw)
	case ProtoOpenAIResponses:
		return decodeResponsesRequest(raw)
	case ProtoGemini:
		return decodeGeminiRequest(raw, pathModel)
	default:
		return decodeOpenAIChatRequest(raw)
	}
}

func decodeOpenAIChatRequest(raw map[string]any) CanonicalRequest {
	req := CanonicalRequest{
		Model:  strOf(raw["model"]),
		Stream: boolOf(raw["stream"]),
	}
	if v, ok := numFloat(raw["max_tokens"]); ok && v > 0 {
		req.MaxTokens = int(v)
	} else if v, ok := numFloat(raw["max_completion_tokens"]); ok && v > 0 {
		req.MaxTokens = int(v)
	}
	if v, ok := numFloat(raw["temperature"]); ok {
		req.Temperature = &v
	}
	if v, ok := numFloat(raw["top_p"]); ok {
		req.TopP = &v
	}
	req.Stop = parseStopSequences(raw["stop"])
	if eff := strOf(raw["reasoning_effort"]); eff != "" {
		req.Thinking = &CanonicalThinking{Type: "enabled", Effort: eff}
	}
	if tc, exists := raw["tool_choice"]; exists {
		req.ToolChoice = tc
	}
	if tools, ok := raw["tools"].([]any); ok {
		for _, item := range tools {
			tm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := tm["function"].(map[string]any)
			if fn == nil {
				fn = tm
			}
			name := strOf(fn["name"])
			if name == "" {
				continue
			}
			params, _ := fn["parameters"].(map[string]any)
			req.Tools = append(req.Tools, CanonicalTool{
				Name:        name,
				Description: strOf(fn["description"]),
				InputSchema: params,
			})
		}
	}

	if msgs, ok := raw["messages"].([]any); ok {
		for _, item := range msgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role := strOf(m["role"])
			switch role {
			case "system", "developer":
				txt := contentToString(m["content"])
				if txt != "" {
					if req.System != "" {
						req.System += "\n"
					}
					req.System += txt
					req.SystemBlocks = append(req.SystemBlocks, map[string]any{"type": "text", "text": txt})
				}
			case "tool":
				req.Messages = append(req.Messages, CanonicalMessage{
					Role: "tool",
					Blocks: []CanonicalBlock{{
						Type:       "tool_result",
						ToolCallID: strOf(m["tool_call_id"]),
						ToolName:   strOf(m["name"]),
						Text:       contentToString(m["content"]),
					}},
				})
			case "assistant":
				blocks := []CanonicalBlock{}
				if rc := strOf(m["reasoning_content"]); rc != "" {
					blocks = append(blocks, CanonicalBlock{Type: "thinking", Thinking: rc})
				}
				blocks = append(blocks, decodeOpenAIContentBlocks(m["content"])...)
				if tcs, ok := m["tool_calls"].([]any); ok {
					for _, rawTC := range tcs {
						tc, ok := rawTC.(map[string]any)
						if !ok {
							continue
						}
						fn, _ := tc["function"].(map[string]any)
						name := strOf(fn["name"])
						args := strOf(fn["arguments"])
						if args == "" {
							args = "{}"
						}
						blocks = append(blocks, CanonicalBlock{
							Type:          "tool_use",
							ToolCallID:    strOf(tc["id"]),
							ToolName:      name,
							ToolInputJSON: args,
						})
					}
				}
				if len(blocks) > 0 {
					req.Messages = append(req.Messages, CanonicalMessage{Role: "assistant", Blocks: blocks})
				}
			default: // user
				blocks := decodeOpenAIContentBlocks(m["content"])
				req.Messages = append(req.Messages, CanonicalMessage{Role: "user", Blocks: blocks})
			}
		}
	}
	return req
}

func decodeOpenAIContentBlocks(v any) []CanonicalBlock {
	if s, ok := v.(string); ok {
		if s == "" {
			return nil
		}
		return []CanonicalBlock{{Type: "text", Text: s}}
	}
	parts, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []CanonicalBlock{}
	for _, p := range parts {
		m, ok := p.(map[string]any)
		if !ok {
			continue
		}
		switch strOf(m["type"]) {
		case "text", "input_text", "output_text":
			if t := strOf(m["text"]); t != "" {
				out = append(out, CanonicalBlock{Type: "text", Text: t})
			}
		case "image_url", "input_image":
			url := strOf(m["image_url"])
			if url == "" {
				if imgObj, ok := m["image_url"].(map[string]any); ok {
					url = strOf(imgObj["url"])
				}
			}
			if url != "" {
				out = append(out, imageBlockFromURL(url))
			}
		}
	}
	return out
}

func decodeAnthropicRequest(raw map[string]any) CanonicalRequest {
	req := CanonicalRequest{
		Model:  strOf(raw["model"]),
		Stream: boolOf(raw["stream"]),
	}
	if v, ok := numFloat(raw["max_tokens"]); ok && v > 0 {
		req.MaxTokens = int(v)
	}
	if v, ok := numFloat(raw["temperature"]); ok {
		req.Temperature = &v
	}
	if v, ok := numFloat(raw["top_p"]); ok {
		req.TopP = &v
	}
	req.Stop = parseStopSequences(raw["stop_sequences"])
	if tc, exists := raw["tool_choice"]; exists {
		req.ToolChoice = tc
	}
	if md, ok := raw["metadata"].(map[string]any); ok {
		req.Metadata = md
	}
	if th, ok := raw["thinking"].(map[string]any); ok {
		req.Thinking = &CanonicalThinking{
			Type:         strOf(th["type"]),
			BudgetTokens: int(intOf(th["budget_tokens"])),
		}
	}
	switch sys := raw["system"].(type) {
	case string:
		req.System = sys
	case []any:
		var sb strings.Builder
		for _, item := range sys {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			req.SystemBlocks = append(req.SystemBlocks, m)
			if t := strOf(m["text"]); t != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(t)
			}
		}
		req.System = sb.String()
	}

	if tools, ok := raw["tools"].([]any); ok {
		for _, item := range tools {
			tm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name := strOf(tm["name"])
			if name == "" {
				continue
			}
			schema, _ := tm["input_schema"].(map[string]any)
			tl := CanonicalTool{
				Name:        name,
				Description: strOf(tm["description"]),
				InputSchema: schema,
			}
			if cc, ok := tm["cache_control"].(map[string]any); ok {
				tl.CacheControl = cc
			}
			req.Tools = append(req.Tools, tl)
		}
	}

	if msgs, ok := raw["messages"].([]any); ok {
		for _, item := range msgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role := strOf(m["role"])
			if role == "" {
				role = "user"
			}
			switch content := m["content"].(type) {
			case string:
				req.Messages = append(req.Messages, CanonicalMessage{
					Role:   role,
					Blocks: []CanonicalBlock{{Type: "text", Text: content}},
				})
			case []any:
				normalBlocks := []CanonicalBlock{}
				toolResults := []CanonicalBlock{}
				for _, b := range content {
					bm, ok := b.(map[string]any)
					if !ok {
						continue
					}
					switch strOf(bm["type"]) {
					case "text":
						cb := CanonicalBlock{Type: "text", Text: strOf(bm["text"])}
						if cc, ok := bm["cache_control"].(map[string]any); ok {
							cb.CacheControl = cc
						}
						normalBlocks = append(normalBlocks, cb)
					case "thinking":
						normalBlocks = append(normalBlocks, CanonicalBlock{
							Type:      "thinking",
							Thinking:  strOf(bm["thinking"]),
							Signature: strOf(bm["signature"]),
						})
					case "redacted_thinking":
						normalBlocks = append(normalBlocks, CanonicalBlock{
							Type:         "redacted_thinking",
							RedactedData: strOf(bm["data"]),
						})
					case "image":
						if src, ok := bm["source"].(map[string]any); ok {
							if strOf(src["type"]) == "base64" {
								normalBlocks = append(normalBlocks, CanonicalBlock{
									Type:           "image",
									ImageMediaType: strOf(src["media_type"]),
									ImageBase64:    strOf(src["data"]),
								})
							} else if u := strOf(src["url"]); u != "" {
								normalBlocks = append(normalBlocks, CanonicalBlock{Type: "image", ImageURL: u})
							}
						}
					case "tool_use":
						inputBytes, _ := json.Marshal(bm["input"])
						if len(inputBytes) == 0 || string(inputBytes) == "null" {
							inputBytes = []byte("{}")
						}
						normalBlocks = append(normalBlocks, CanonicalBlock{
							Type:          "tool_use",
							ToolCallID:    strOf(bm["id"]),
							ToolName:      strOf(bm["name"]),
							ToolInputJSON: string(inputBytes),
						})
					case "tool_result":
						tr := CanonicalBlock{
							Type:       "tool_result",
							ToolCallID: strOf(bm["tool_use_id"]),
							Text:       anthropicToolResultContent(bm["content"]),
							IsError:    boolOf(bm["is_error"]),
						}
						if cc, ok := bm["cache_control"].(map[string]any); ok {
							tr.CacheControl = cc
						}
						toolResults = append(toolResults, tr)
					}
				}
				for _, tr := range toolResults {
					req.Messages = append(req.Messages, CanonicalMessage{Role: "tool", Blocks: []CanonicalBlock{tr}})
				}
				if len(normalBlocks) > 0 {
					req.Messages = append(req.Messages, CanonicalMessage{Role: role, Blocks: normalBlocks})
				}
			}
		}
	}
	return req
}

func decodeResponsesRequest(raw map[string]any) CanonicalRequest {
	req := CanonicalRequest{
		Model:  strOf(raw["model"]),
		System: strOf(raw["instructions"]),
		Stream: boolOf(raw["stream"]),
	}
	if v, ok := numFloat(raw["max_output_tokens"]); ok && v > 0 {
		req.MaxTokens = int(v)
	}
	if v, ok := numFloat(raw["temperature"]); ok {
		req.Temperature = &v
	}
	if v, ok := numFloat(raw["top_p"]); ok {
		req.TopP = &v
	}
	extra := map[string]any{}
	for _, k := range []string{"previous_response_id", "store", "truncation", "parallel_tool_calls", "include", "text"} {
		if v, ok := raw[k]; ok {
			extra[k] = v
		}
	}
	if r, ok := raw["reasoning"].(map[string]any); ok {
		req.Thinking = &CanonicalThinking{Type: "enabled", Effort: strOf(r["effort"])}
		extra["reasoning"] = r
	}
	if len(extra) > 0 {
		req.ResponsesExtra = extra
	}
	if tc, exists := raw["tool_choice"]; exists {
		req.ToolChoice = tc
	}
	if tools, ok := raw["tools"].([]any); ok {
		for _, item := range tools {
			tm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ := strOf(tm["type"])
			if typ != "" && typ != "function" {
				req.Tools = append(req.Tools, CanonicalTool{Name: typ, RawTool: tm})
				continue
			}
			name := strOf(tm["name"])
			if name == "" {
				if fn, ok := tm["function"].(map[string]any); ok {
					name = strOf(fn["name"])
				}
			}
			if name == "" {
				continue
			}
			params, _ := tm["parameters"].(map[string]any)
			req.Tools = append(req.Tools, CanonicalTool{
				Name:        name,
				Description: strOf(tm["description"]),
				InputSchema: params,
			})
		}
	}

	switch inp := raw["input"].(type) {
	case string:
		req.Messages = append(req.Messages, CanonicalMessage{
			Role:   "user",
			Blocks: []CanonicalBlock{{Type: "text", Text: inp}},
		})
	case []any:
		for _, item := range inp {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ := strOf(m["type"])
			switch typ {
			case "reasoning":
				var sumText string
				if sum, ok := m["summary"].([]any); ok {
					for _, s := range sum {
						if sm, ok := s.(map[string]any); ok {
							sumText += strOf(sm["text"])
						}
					}
				}
				req.Messages = append(req.Messages, CanonicalMessage{
					Role: "assistant",
					Blocks: []CanonicalBlock{{
						Type:             "thinking",
						Thinking:         sumText,
						EncryptedContent: strOf(m["encrypted_content"]),
					}},
				})
			case "function_call":
				args := strOf(m["arguments"])
				if args == "" {
					args = "{}"
				}
				req.Messages = append(req.Messages, CanonicalMessage{
					Role: "assistant",
					Blocks: []CanonicalBlock{{
						Type:          "tool_use",
						ToolCallID:    strOf(m["call_id"]),
						ToolName:      strOf(m["name"]),
						ToolInputJSON: args,
					}},
				})
			case "function_call_output":
				req.Messages = append(req.Messages, CanonicalMessage{
					Role: "tool",
					Blocks: []CanonicalBlock{{
						Type:       "tool_result",
						ToolCallID: strOf(m["call_id"]),
						Text:       contentToString(m["output"]),
					}},
				})
			default:
				role := firstNonEmpty(strOf(m["role"]), "user")
				if role == "system" || role == "developer" {
					txt := contentToString(m["content"])
					if txt != "" {
						if req.System != "" {
							req.System += "\n"
						}
						req.System += txt
					}
					continue
				}
				blocks := decodeOpenAIContentBlocks(m["content"])
				if len(blocks) > 0 {
					req.Messages = append(req.Messages, CanonicalMessage{Role: role, Blocks: blocks})
				}
			}
		}
	}
	return req
}

func decodeGeminiRequest(raw map[string]any, pathModel string) CanonicalRequest {
	req := CanonicalRequest{
		Model: firstNonEmpty(pathModel, strOf(raw["model"])),
	}
	if sys, ok := raw["systemInstruction"].(map[string]any); ok {
		req.System = geminiPartsText(sys["parts"])
	} else if sys, ok := raw["system_instruction"].(map[string]any); ok {
		req.System = geminiPartsText(sys["parts"])
	}
	if gc, ok := raw["generationConfig"].(map[string]any); ok {
		if v, ok := numFloat(gc["maxOutputTokens"]); ok && v > 0 {
			req.MaxTokens = int(v)
		}
		if v, ok := numFloat(gc["temperature"]); ok {
			req.Temperature = &v
		}
		if v, ok := numFloat(gc["topP"]); ok {
			req.TopP = &v
		}
		req.Stop = parseStopSequences(gc["stopSequences"])
		if tc, ok := gc["thinkingConfig"].(map[string]any); ok {
			req.GeminiThinking = tc
		}
	}
	if tools, ok := raw["tools"].([]any); ok {
		for _, item := range tools {
			tm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if decls, ok := tm["functionDeclarations"].([]any); ok {
				for _, d := range decls {
					dm, ok := d.(map[string]any)
					if !ok {
						continue
					}
					name := strOf(dm["name"])
					if name == "" {
						continue
					}
					params, _ := dm["parameters"].(map[string]any)
					req.Tools = append(req.Tools, CanonicalTool{
						Name:        name,
						Description: strOf(dm["description"]),
						InputSchema: params,
					})
				}
			} else if len(tm) > 0 {
				req.Tools = append(req.Tools, CanonicalTool{RawTool: tm})
			}
		}
	}
	if contents, ok := raw["contents"].([]any); ok {
		for _, item := range contents {
			cm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role := strOf(cm["role"])
			if role == "model" {
				role = "assistant"
			} else if role == "" {
				role = "user"
			}
			parts, _ := cm["parts"].([]any)
			normal := []CanonicalBlock{}
			toolResults := []CanonicalBlock{}
			for _, p := range parts {
				pm, ok := p.(map[string]any)
				if !ok {
					continue
				}
				tsig := firstNonEmpty(strOf(pm["thoughtSignature"]), strOf(pm["thought_signature"]))
				if txt := strOf(pm["text"]); txt != "" {
					if boolOf(pm["thought"]) {
						normal = append(normal, CanonicalBlock{Type: "thinking", Thinking: txt, ThoughtSignature: tsig})
					} else {
						normal = append(normal, CanonicalBlock{Type: "text", Text: txt})
					}
				}
				if inl, ok := pm["inlineData"].(map[string]any); ok {
					normal = append(normal, CanonicalBlock{
						Type:           "image",
						ImageMediaType: strOf(inl["mimeType"]),
						ImageBase64:    strOf(inl["data"]),
					})
				}
				if fc, ok := pm["functionCall"].(map[string]any); ok {
					argsBytes, _ := json.Marshal(fc["args"])
					if len(argsBytes) == 0 || string(argsBytes) == "null" {
						argsBytes = []byte("{}")
					}
					normal = append(normal, CanonicalBlock{
						Type:             "tool_use",
						ToolCallID:       firstNonEmpty(strOf(fc["id"]), "call_"+strOf(fc["name"])),
						ToolName:         strOf(fc["name"]),
						ToolInputJSON:    string(argsBytes),
						ThoughtSignature: tsig,
					})
				}
				if fr, ok := pm["functionResponse"].(map[string]any); ok {
					respBytes, _ := json.Marshal(fr["response"])
					toolResults = append(toolResults, CanonicalBlock{
						Type:       "tool_result",
						ToolCallID: firstNonEmpty(strOf(fr["id"]), "call_"+strOf(fr["name"])),
						ToolName:   strOf(fr["name"]),
						Text:       string(respBytes),
					})
				}
			}
			for _, tr := range toolResults {
				req.Messages = append(req.Messages, CanonicalMessage{Role: "tool", Blocks: []CanonicalBlock{tr}})
			}
			if len(normal) > 0 {
				req.Messages = append(req.Messages, CanonicalMessage{Role: role, Blocks: normal})
			}
		}
	}
	return req
}

