package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
)
// ---------- 流式 SSE 解析与发射 ----------

type streamParser struct {
	proto     Protocol
	eventName string
	model     string
	blockType map[int]string
	openTools map[int]bool
	usage     CanonicalUsage
}

func newStreamParser(proto Protocol, fallbackModel string) *streamParser {
	return &streamParser{
		proto:     proto,
		model:     fallbackModel,
		blockType: map[int]string{},
		openTools: map[int]bool{},
	}
}

func extractStreamErrorText(v any) string {
	switch tv := v.(type) {
	case string:
		return tv
	case map[string]any:
		if msg := strOf(tv["message"]); msg != "" {
			return msg
		}
		if inner, ok := tv["error"].(map[string]any); ok {
			if msg := strOf(inner["message"]); msg != "" {
				return msg
			}
		}
		b, _ := json.Marshal(tv)
		return string(b)
	}
	return ""
}

func (p *streamParser) closeOpenTools() []CanonicalStreamEvent {
	if len(p.openTools) == 0 {
		return nil
	}
	maxIdx := -1
	for idx := range p.openTools {
		if idx > maxIdx {
			maxIdx = idx
		}
	}
	var out []CanonicalStreamEvent
	for idx := 0; idx <= maxIdx; idx++ {
		if p.openTools[idx] {
			out = append(out, CanonicalStreamEvent{Type: "tool_end", Index: idx, Model: p.model})
			delete(p.openTools, idx)
		}
	}
	return out
}

func (p *streamParser) parseLine(line string) []CanonicalStreamEvent {
	trimmed := strings.TrimSpace(strings.TrimRight(line, "\r\n"))
	if trimmed == "" || strings.HasPrefix(trimmed, ":") {
		return nil
	}
	if strings.HasPrefix(trimmed, "event:") {
		p.eventName = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
		return nil
	}
	var data string
	if strings.HasPrefix(trimmed, "data:") {
		data = strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	} else if p.proto == ProtoGemini {
		cand := strings.TrimSpace(strings.TrimPrefix(trimmed, "["))
		cand = strings.TrimSpace(strings.TrimSuffix(cand, "]"))
		cand = strings.TrimSpace(strings.TrimSuffix(cand, ","))
		cand = strings.TrimSpace(strings.TrimPrefix(cand, ","))
		if strings.HasPrefix(cand, "{") {
			data = cand
		}
	}
	if data == "" {
		return nil
	}
	if data == "[DONE]" {
		events := p.closeOpenTools()
		u := p.usage
		events = append(events, CanonicalStreamEvent{Type: "done", Model: p.model, Usage: &u})
		return events
	}
	var ev map[string]any
	if json.Unmarshal([]byte(data), &ev) != nil {
		return nil
	}
	if errObj, hasErr := ev["error"]; hasErr && errObj != nil {
		return []CanonicalStreamEvent{{
			Type:  "error",
			Text:  firstNonEmpty(extractStreamErrorText(errObj), "upstream stream error"),
			Model: p.model,
		}}
	}

	switch p.proto {
	case ProtoAnthropic:
		return p.parseAnthropicEvent(ev)
	case ProtoOpenAIResponses:
		return p.parseResponsesEvent(ev)
	case ProtoGemini:
		return p.parseGeminiEvent(ev)
	default:
		return p.parseOpenAIChatEvent(ev)
	}
}

func (p *streamParser) parseOpenAIChatEvent(ev map[string]any) []CanonicalStreamEvent {
	if m := strOf(ev["model"]); m != "" {
		p.model = m
	}
	events := []CanonicalStreamEvent{}
	if choices, ok := ev["choices"].([]any); ok && len(choices) > 0 {
		ch, _ := choices[0].(map[string]any)
		if delta, ok := ch["delta"].(map[string]any); ok {
			if rc := strOf(delta["reasoning_content"]); rc != "" {
				events = append(events, CanonicalStreamEvent{Type: "thinking_delta", Text: rc, Model: p.model})
			}
			if txt := strOf(delta["content"]); txt != "" {
				events = append(events, CanonicalStreamEvent{Type: "text_delta", Text: txt, Model: p.model})
			}
			if tcs, ok := delta["tool_calls"].([]any); ok {
				for _, rawTC := range tcs {
					tc, ok := rawTC.(map[string]any)
					if !ok {
						continue
					}
					idx := int(intOf(tc["index"]))
					id := strOf(tc["id"])
					fn, _ := tc["function"].(map[string]any)
					name := strOf(fn["name"])
					args := strOf(fn["arguments"])
					if id != "" || name != "" {
						p.openTools[idx] = true
						events = append(events, CanonicalStreamEvent{
							Type: "tool_start", Index: idx, ToolCallID: id, ToolName: name, Model: p.model,
						})
					}
					if args != "" {
						events = append(events, CanonicalStreamEvent{
							Type: "tool_delta", Index: idx, ArgsDelta: args, Model: p.model,
						})
					}
				}
			}
		}
		if fr := strOf(ch["finish_reason"]); fr != "" {
			events = append(events, p.closeOpenTools()...)
			events = append(events, CanonicalStreamEvent{
				Type: "done", StopReason: normalizeStopReason(fr), Model: p.model,
			})
		}
	}
	if u, ok := ev["usage"].(map[string]any); ok {
		p.usage.InputTokens = intOf(u["prompt_tokens"])
		p.usage.OutputTokens = intOf(u["completion_tokens"])
		if pd, ok := u["prompt_tokens_details"].(map[string]any); ok {
			p.usage.CacheRead = intOf(pd["cached_tokens"])
		}
		if cd, ok := u["completion_tokens_details"].(map[string]any); ok {
			p.usage.Reasoning = intOf(cd["reasoning_tokens"])
		}
		uc := p.usage
		events = append(events, CanonicalStreamEvent{Type: "usage", Model: p.model, Usage: &uc})
	}
	return events
}

func (p *streamParser) parseAnthropicEvent(ev map[string]any) []CanonicalStreamEvent {
	evType := firstNonEmpty(strOf(ev["type"]), p.eventName)
	switch evType {
	case "error":
		return []CanonicalStreamEvent{{
			Type:  "error",
			Text:  firstNonEmpty(extractStreamErrorText(ev), "anthropic stream error"),
			Model: p.model,
		}}
	case "message_start":
		if msg, ok := ev["message"].(map[string]any); ok {
			if m := strOf(msg["model"]); m != "" {
				p.model = m
			}
			if u, ok := msg["usage"].(map[string]any); ok {
				p.usage.InputTokens = intOf(u["input_tokens"])
				p.usage.CacheRead = intOf(u["cache_read_input_tokens"])
				p.usage.CacheWrite = intOf(u["cache_creation_input_tokens"])
				uc := p.usage
				return []CanonicalStreamEvent{
					{Type: "start", Model: p.model},
					{Type: "usage", Model: p.model, Usage: &uc},
				}
			}
		}
		return []CanonicalStreamEvent{{Type: "start", Model: p.model}}
	case "content_block_start":
		idx := int(intOf(ev["index"]))
		if cb, ok := ev["content_block"].(map[string]any); ok {
			typ := strOf(cb["type"])
			p.blockType[idx] = typ
			if typ == "tool_use" {
				return []CanonicalStreamEvent{{
					Type: "tool_start", Index: idx,
					ToolCallID: strOf(cb["id"]), ToolName: strOf(cb["name"]), Model: p.model,
				}}
			}
		}
	case "content_block_delta":
		idx := int(intOf(ev["index"]))
		if d, ok := ev["delta"].(map[string]any); ok {
			switch strOf(d["type"]) {
			case "text_delta":
				return []CanonicalStreamEvent{{Type: "text_delta", Index: idx, Text: strOf(d["text"]), Model: p.model}}
			case "thinking_delta":
				return []CanonicalStreamEvent{{Type: "thinking_delta", Index: idx, Text: strOf(d["thinking"]), Model: p.model}}
			case "signature_delta":
				return []CanonicalStreamEvent{{Type: "signature_delta", Index: idx, SignatureDelta: strOf(d["signature"]), Model: p.model}}
			case "input_json_delta":
				return []CanonicalStreamEvent{{Type: "tool_delta", Index: idx, ArgsDelta: strOf(d["partial_json"]), Model: p.model}}
			default:
				if t := strOf(d["text"]); t != "" {
					return []CanonicalStreamEvent{{Type: "text_delta", Index: idx, Text: t, Model: p.model}}
				}
			}
		}
	case "content_block_stop":
		idx := int(intOf(ev["index"]))
		if p.blockType[idx] == "tool_use" {
			return []CanonicalStreamEvent{{Type: "tool_end", Index: idx, Model: p.model}}
		}
	case "message_delta":
		events := []CanonicalStreamEvent{}
		if u, ok := ev["usage"].(map[string]any); ok {
			p.usage.OutputTokens = intOf(u["output_tokens"])
			uc := p.usage
			events = append(events, CanonicalStreamEvent{Type: "usage", Model: p.model, Usage: &uc})
		}
		sr := ""
		if d, ok := ev["delta"].(map[string]any); ok {
			sr = normalizeStopReason(strOf(d["stop_reason"]))
		}
		uc := p.usage
		events = append(events, CanonicalStreamEvent{Type: "done", StopReason: sr, Model: p.model, Usage: &uc})
		return events
	}
	return nil
}

func (p *streamParser) parseResponsesEvent(ev map[string]any) []CanonicalStreamEvent {
	evType := firstNonEmpty(strOf(ev["type"]), p.eventName)
	switch evType {
	case "response.created":
		if r, ok := ev["response"].(map[string]any); ok {
			if m := strOf(r["model"]); m != "" {
				p.model = m
			}
		}
		return []CanonicalStreamEvent{{Type: "start", Model: p.model}}
	case "response.output_item.added":
		idx := int(intOf(ev["output_index"]))
		if item, ok := ev["item"].(map[string]any); ok && strOf(item["type"]) == "function_call" {
			return []CanonicalStreamEvent{{
				Type: "tool_start", Index: idx,
				ToolCallID: strOf(item["call_id"]), ToolName: strOf(item["name"]), Model: p.model,
			}}
		}
	case "response.output_text.delta":
		return []CanonicalStreamEvent{{Type: "text_delta", Text: strOf(ev["delta"]), Model: p.model}}
	case "response.reasoning_summary_text.delta":
		return []CanonicalStreamEvent{{Type: "thinking_delta", Text: strOf(ev["delta"]), Model: p.model}}
	case "response.function_call_arguments.delta":
		idx := int(intOf(ev["output_index"]))
		return []CanonicalStreamEvent{{Type: "tool_delta", Index: idx, ArgsDelta: strOf(ev["delta"]), Model: p.model}}
	case "response.output_item.done":
		idx := int(intOf(ev["output_index"]))
		if item, ok := ev["item"].(map[string]any); ok && strOf(item["type"]) == "function_call" {
			return []CanonicalStreamEvent{{Type: "tool_end", Index: idx, Model: p.model}}
		}
	case "response.completed":
		if r, ok := ev["response"].(map[string]any); ok {
			if u, ok := r["usage"].(map[string]any); ok {
				p.usage.InputTokens = intOf(u["input_tokens"])
				p.usage.OutputTokens = intOf(u["output_tokens"])
			}
		}
		uc := p.usage
		return []CanonicalStreamEvent{{Type: "done", StopReason: "stop", Model: p.model, Usage: &uc}}
	}
	return nil
}

func (p *streamParser) parseGeminiEvent(ev map[string]any) []CanonicalStreamEvent {
	if m := strOf(ev["modelVersion"]); m != "" {
		p.model = m
	}
	events := []CanonicalStreamEvent{}
	if cands, ok := ev["candidates"].([]any); ok && len(cands) > 0 {
		c, _ := cands[0].(map[string]any)
		if content, ok := c["content"].(map[string]any); ok {
			if parts, ok := content["parts"].([]any); ok {
				for idx, rawPart := range parts {
					pm, ok := rawPart.(map[string]any)
					if !ok {
						continue
					}
					tsig := firstNonEmpty(strOf(pm["thoughtSignature"]), strOf(pm["thought_signature"]))
					if txt := strOf(pm["text"]); txt != "" {
						if boolOf(pm["thought"]) {
							events = append(events, CanonicalStreamEvent{Type: "thinking_delta", Text: txt, ThoughtSignature: tsig, Model: p.model})
						} else {
							events = append(events, CanonicalStreamEvent{Type: "text_delta", Text: txt, Model: p.model})
						}
					}
					if fc, ok := pm["functionCall"].(map[string]any); ok {
						b, _ := json.Marshal(fc["args"])
						id := firstNonEmpty(strOf(fc["id"]), fmt.Sprintf("call_%s_%d", strOf(fc["name"]), idx))
						events = append(events,
							CanonicalStreamEvent{Type: "tool_start", Index: idx, ToolCallID: id, ToolName: strOf(fc["name"]), ThoughtSignature: tsig, Model: p.model},
							CanonicalStreamEvent{Type: "tool_delta", Index: idx, ArgsDelta: string(b), Model: p.model},
							CanonicalStreamEvent{Type: "tool_end", Index: idx, Model: p.model},
						)
					}
				}
			}
		}
		if fr := strOf(c["finishReason"]); fr != "" {
			events = append(events, CanonicalStreamEvent{Type: "done", StopReason: normalizeStopReason(fr), Model: p.model})
		}
	}
	if um, ok := ev["usageMetadata"].(map[string]any); ok {
		p.usage.InputTokens = intOf(um["promptTokenCount"])
		p.usage.OutputTokens = intOf(um["candidatesTokenCount"])
		p.usage.CacheRead = intOf(um["cachedContentTokenCount"])
		p.usage.Reasoning = intOf(um["thoughtsTokenCount"])
		uc := p.usage
		events = append(events, CanonicalStreamEvent{Type: "usage", Model: p.model, Usage: &uc})
	}
	return events
}

// streamEmitter 把 CanonicalStreamEvent 按目标客户端协议写入 SSE。
