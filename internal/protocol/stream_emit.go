package protocol

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)
type streamEmitter struct {
	proto       Protocol
	w           http.ResponseWriter
	flusher     http.Flusher
	reqID       string
	model       string
	created     int64
	started     bool
	finished    bool
	blockOpen   map[int]string
	nextIdx     int
	textIdx     int
	thinkIdx    int
	toolOutIdx  map[int]int
	toolID      map[int]string
	toolName    map[int]string
	toolArgs    map[int]*strings.Builder
	toolSig     map[int]string
	toolDone    map[int]bool
	toolEmitted map[int]bool
	maxToolIdx  int
	textAcc     strings.Builder
	usage       CanonicalUsage
	stopReason  string
}

func newStreamEmitter(proto Protocol, w http.ResponseWriter, reqID, model string) *streamEmitter {
	flusher, _ := w.(http.Flusher)
	return &streamEmitter{
		proto:       proto,
		w:           w,
		flusher:     flusher,
		reqID:       reqID,
		model:       model,
		created:     time.Now().Unix(),
		blockOpen:   map[int]string{},
		textIdx:     -1,
		thinkIdx:    -1,
		toolOutIdx:  map[int]int{},
		toolID:      map[int]string{},
		toolName:    map[int]string{},
		toolArgs:    map[int]*strings.Builder{},
		toolSig:     map[int]string{},
		toolDone:    map[int]bool{},
		toolEmitted: map[int]bool{},
		maxToolIdx:  -1,
	}
}

func (e *streamEmitter) writeSSE(event string, payload any) {
	b, _ := json.Marshal(payload)
	if event != "" {
		_, _ = fmt.Fprintf(e.w, "event: %s\n", event)
	}
	_, _ = fmt.Fprintf(e.w, "data: %s\n\n", b)
	if e.flusher != nil {
		e.flusher.Flush()
	}
}

func (e *streamEmitter) ensureStarted() {
	if e.started {
		return
	}
	e.started = true
	switch e.proto {
	case ProtoAnthropic:
		e.writeSSE("message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id": "msg_" + e.reqID[:8], "type": "message", "role": "assistant",
				"model": e.model, "content": []any{}, "stop_reason": nil,
				"usage": map[string]any{"input_tokens": e.usage.InputTokens, "output_tokens": 0},
			},
		})
	case ProtoOpenAIResponses:
		e.writeSSE("response.created", map[string]any{
			"type": "response.created",
			"response": map[string]any{
				"id": "resp_" + e.reqID[:8], "object": "response", "status": "in_progress", "model": e.model,
			},
		})
	}
}

func (e *streamEmitter) emit(ev CanonicalStreamEvent) {
	if ev.Model != "" {
		e.model = ev.Model
	}
	if ev.Usage != nil {
		if ev.Usage.InputTokens > 0 {
			e.usage.InputTokens = ev.Usage.InputTokens
		}
		if ev.Usage.OutputTokens > 0 {
			e.usage.OutputTokens = ev.Usage.OutputTokens
		}
		if ev.Usage.CacheRead > 0 {
			e.usage.CacheRead = ev.Usage.CacheRead
		}
		if ev.Usage.CacheWrite > 0 {
			e.usage.CacheWrite = ev.Usage.CacheWrite
		}
		if ev.Usage.Reasoning > 0 {
			e.usage.Reasoning = ev.Usage.Reasoning
		}
	}
	switch ev.Type {
	case "start":
		e.ensureStarted()
	case "error":
		e.ensureStarted()
		switch e.proto {
		case ProtoAnthropic:
			e.writeSSE("error", map[string]any{
				"type":  "error",
				"error": map[string]any{"type": "api_error", "message": ev.Text},
			})
		case ProtoGemini:
			e.writeSSE("", map[string]any{
				"error": map[string]any{"code": 502, "message": ev.Text, "status": "INTERNAL"},
			})
		default:
			e.writeSSE("", openAIError(ev.Text, "upstream_error"))
		}
	case "thinking_delta":
		e.ensureStarted()
		switch e.proto {
		case ProtoOpenAIChat:
			e.writeSSE("", map[string]any{
				"id": "chatcmpl-" + e.reqID[:8], "object": "chat.completion.chunk",
				"created": e.created, "model": e.model,
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"reasoning_content": ev.Text}, "finish_reason": nil}},
			})
		case ProtoAnthropic:
			if e.thinkIdx < 0 {
				e.thinkIdx = e.nextIdx
				e.nextIdx++
				e.blockOpen[e.thinkIdx] = "thinking"
				e.writeSSE("content_block_start", map[string]any{
					"type": "content_block_start", "index": e.thinkIdx,
					"content_block": map[string]any{"type": "thinking", "thinking": ""},
				})
			}
			e.writeSSE("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": e.thinkIdx,
				"delta": map[string]any{"type": "thinking_delta", "thinking": ev.Text},
			})
		case ProtoOpenAIResponses:
			e.writeSSE("response.reasoning_summary_text.delta", map[string]any{
				"type": "response.reasoning_summary_text.delta", "delta": ev.Text,
			})
		case ProtoGemini:
			p := map[string]any{"text": ev.Text, "thought": true}
			if ev.ThoughtSignature != "" {
				p["thoughtSignature"] = ev.ThoughtSignature
			}
			e.writeSSE("", map[string]any{
				"candidates": []any{map[string]any{
					"index": 0, "content": map[string]any{"role": "model", "parts": []any{p}},
				}},
			})
		}
	case "signature_delta":
		e.ensureStarted()
		if e.proto == ProtoAnthropic && e.thinkIdx >= 0 && ev.SignatureDelta != "" {
			e.writeSSE("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": e.thinkIdx,
				"delta": map[string]any{"type": "signature_delta", "signature": ev.SignatureDelta},
			})
		}
	case "text_delta":
		e.ensureStarted()
		e.textAcc.WriteString(ev.Text)
		switch e.proto {
		case ProtoOpenAIChat:
			e.writeSSE("", map[string]any{
				"id": "chatcmpl-" + e.reqID[:8], "object": "chat.completion.chunk",
				"created": e.created, "model": e.model,
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": ev.Text}, "finish_reason": nil}},
			})
		case ProtoAnthropic:
			if e.thinkIdx >= 0 && e.blockOpen[e.thinkIdx] != "" {
				e.writeSSE("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.thinkIdx})
				delete(e.blockOpen, e.thinkIdx)
			}
			if e.textIdx < 0 {
				e.textIdx = e.nextIdx
				e.nextIdx++
				e.blockOpen[e.textIdx] = "text"
				e.writeSSE("content_block_start", map[string]any{
					"type": "content_block_start", "index": e.textIdx,
					"content_block": map[string]any{"type": "text", "text": ""},
				})
			}
			e.writeSSE("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": e.textIdx,
				"delta": map[string]any{"type": "text_delta", "text": ev.Text},
			})
		case ProtoOpenAIResponses:
			e.writeSSE("response.output_text.delta", map[string]any{
				"type": "response.output_text.delta", "delta": ev.Text,
			})
		case ProtoGemini:
			e.writeSSE("", map[string]any{
				"candidates": []any{map[string]any{
					"index": 0, "content": map[string]any{"role": "model", "parts": []any{map[string]any{"text": ev.Text}}},
				}},
			})
		}
	case "tool_start":
		e.ensureStarted()
		if ev.Index > e.maxToolIdx {
			e.maxToolIdx = ev.Index
		}
		if ev.ToolCallID != "" {
			e.toolID[ev.Index] = ev.ToolCallID
		} else if e.toolID[ev.Index] == "" {
			e.toolID[ev.Index] = fmt.Sprintf("call_%s_%d", e.reqID[:6], ev.Index)
		}
		if ev.ToolName != "" {
			e.toolName[ev.Index] = ev.ToolName
		}
		if ev.ThoughtSignature != "" {
			e.toolSig[ev.Index] = ev.ThoughtSignature
		}
		if _, ok := e.toolArgs[ev.Index]; !ok {
			e.toolArgs[ev.Index] = &strings.Builder{}
		}
		switch e.proto {
		case ProtoOpenAIChat:
			e.writeSSE("", map[string]any{
				"id": "chatcmpl-" + e.reqID[:8], "object": "chat.completion.chunk",
				"created": e.created, "model": e.model,
				"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{"tool_calls": []any{map[string]any{
						"index": ev.Index, "id": e.toolID[ev.Index], "type": "function",
						"function": map[string]any{"name": e.toolName[ev.Index], "arguments": ""},
					}}},
					"finish_reason": nil,
				}},
			})
		case ProtoAnthropic:
			if e.textIdx >= 0 && e.blockOpen[e.textIdx] != "" {
				e.writeSSE("content_block_stop", map[string]any{"type": "content_block_stop", "index": e.textIdx})
				delete(e.blockOpen, e.textIdx)
			}
			outIdx := e.nextIdx
			e.nextIdx++
			e.toolOutIdx[ev.Index] = outIdx
			e.blockOpen[outIdx] = "tool_use"
			e.writeSSE("content_block_start", map[string]any{
				"type": "content_block_start", "index": outIdx,
				"content_block": map[string]any{
					"type": "tool_use", "id": e.toolID[ev.Index],
					"name": e.toolName[ev.Index], "input": map[string]any{},
				},
			})
		case ProtoOpenAIResponses:
			e.writeSSE("response.output_item.added", map[string]any{
				"type":         "response.output_item.added",
				"output_index": ev.Index,
				"item": map[string]any{
					"type": "function_call", "call_id": e.toolID[ev.Index], "name": e.toolName[ev.Index], "arguments": "",
				},
			})
		}
	case "tool_delta":
		e.ensureStarted()
		if ev.Index > e.maxToolIdx {
			e.maxToolIdx = ev.Index
		}
		if e.toolArgs[ev.Index] == nil {
			e.toolArgs[ev.Index] = &strings.Builder{}
		}
		e.toolArgs[ev.Index].WriteString(ev.ArgsDelta)
		switch e.proto {
		case ProtoOpenAIChat:
			e.writeSSE("", map[string]any{
				"id": "chatcmpl-" + e.reqID[:8], "object": "chat.completion.chunk",
				"created": e.created, "model": e.model,
				"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{"tool_calls": []any{map[string]any{
						"index": ev.Index, "function": map[string]any{"arguments": ev.ArgsDelta},
					}}},
					"finish_reason": nil,
				}},
			})
		case ProtoAnthropic:
			outIdx, ok := e.toolOutIdx[ev.Index]
			if ok {
				e.writeSSE("content_block_delta", map[string]any{
					"type": "content_block_delta", "index": outIdx,
					"delta": map[string]any{"type": "input_json_delta", "partial_json": ev.ArgsDelta},
				})
			}
		case ProtoOpenAIResponses:
			e.writeSSE("response.function_call_arguments.delta", map[string]any{
				"type": "response.function_call_arguments.delta", "output_index": ev.Index, "delta": ev.ArgsDelta,
			})
		}
	case "tool_end":
		switch e.proto {
		case ProtoAnthropic:
			if outIdx, ok := e.toolOutIdx[ev.Index]; ok && e.blockOpen[outIdx] != "" {
				e.writeSSE("content_block_stop", map[string]any{"type": "content_block_stop", "index": outIdx})
				delete(e.blockOpen, outIdx)
			}
		case ProtoOpenAIResponses:
			e.flushResponsesTool(ev.Index)
		case ProtoGemini:
			e.flushGeminiTool(ev.Index)
		}
	case "done":
		if ev.StopReason != "" {
			e.stopReason = ev.StopReason
		}
	}
}

func (e *streamEmitter) flushResponsesTool(idx int) {
	if e.toolDone[idx] || e.toolName[idx] == "" {
		return
	}
	e.toolDone[idx] = true
	args := "{}"
	if sb := e.toolArgs[idx]; sb != nil && sb.Len() > 0 {
		args = sb.String()
	}
	e.writeSSE("response.function_call_arguments.done", map[string]any{
		"type": "response.function_call_arguments.done", "output_index": idx,
		"call_id": e.toolID[idx], "name": e.toolName[idx], "arguments": args,
	})
	e.writeSSE("response.output_item.done", map[string]any{
		"type": "response.output_item.done", "output_index": idx,
		"item": map[string]any{
			"id": fmt.Sprintf("fc_%s_%d", e.reqID[:6], idx), "type": "function_call",
			"call_id": e.toolID[idx], "name": e.toolName[idx], "arguments": args, "status": "completed",
		},
	})
}

func (e *streamEmitter) flushGeminiTool(idx int) {
	if e.toolEmitted[idx] || e.toolName[idx] == "" {
		return
	}
	e.toolEmitted[idx] = true
	var args any = map[string]any{}
	if sb := e.toolArgs[idx]; sb != nil && sb.Len() > 0 {
		_ = json.Unmarshal([]byte(sb.String()), &args)
	}
	part := map[string]any{
		"functionCall": map[string]any{"name": e.toolName[idx], "args": args},
	}
	if sig := e.toolSig[idx]; sig != "" {
		part["thoughtSignature"] = sig
	}
	e.writeSSE("", map[string]any{
		"candidates": []any{map[string]any{
			"index": 0,
			"content": map[string]any{
				"role":  "model",
				"parts": []any{part},
			},
		}},
	})
}

func (e *streamEmitter) finish() {
	if e.finished {
		return
	}
	e.finished = true
	e.ensureStarted()
	hasTools := len(e.toolID) > 0

	switch e.proto {
	case ProtoOpenAIChat:
		e.writeSSE("", map[string]any{
			"id": "chatcmpl-" + e.reqID[:8], "object": "chat.completion.chunk",
			"created": e.created, "model": e.model,
			"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": stopReasonForOpenAI(e.stopReason, hasTools)}},
		})
		e.writeSSE("", map[string]any{
			"id": "chatcmpl-" + e.reqID[:8], "object": "chat.completion.chunk",
			"created": e.created, "model": e.model,
			"choices": []any{},
			"usage": map[string]any{
				"prompt_tokens": e.usage.InputTokens, "completion_tokens": e.usage.OutputTokens,
				"total_tokens": e.usage.InputTokens + e.usage.OutputTokens,
			},
		})
		_, _ = fmt.Fprint(e.w, "data: [DONE]\n\n")
		if e.flusher != nil {
			e.flusher.Flush()
		}
	case ProtoAnthropic:
		for idx := range e.blockOpen {
			e.writeSSE("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx})
		}
		e.blockOpen = map[int]string{}
		e.writeSSE("message_delta", map[string]any{
			"type":  "message_delta",
			"delta": map[string]any{"stop_reason": stopReasonForAnthropic(e.stopReason, hasTools)},
			"usage": map[string]any{"output_tokens": e.usage.OutputTokens},
		})
		e.writeSSE("message_stop", map[string]any{"type": "message_stop"})
	case ProtoOpenAIResponses:
		output := []any{}
		if e.textAcc.Len() > 0 {
			output = append(output, map[string]any{
				"id": "msg_" + e.reqID[:8], "type": "message", "role": "assistant", "status": "completed",
				"content": []any{map[string]any{"type": "output_text", "text": e.textAcc.String()}},
			})
		}
		for idx := 0; idx <= e.maxToolIdx; idx++ {
			if e.toolName[idx] == "" {
				continue
			}
			e.flushResponsesTool(idx)
			args := "{}"
			if sb := e.toolArgs[idx]; sb != nil && sb.Len() > 0 {
				args = sb.String()
			}
			output = append(output, map[string]any{
				"id": fmt.Sprintf("fc_%s_%d", e.reqID[:6], idx), "type": "function_call",
				"call_id": e.toolID[idx], "name": e.toolName[idx], "arguments": args, "status": "completed",
			})
		}
		e.writeSSE("response.completed", map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id": "resp_" + e.reqID[:8], "object": "response", "status": "completed",
				"model": e.model, "output": output,
				"usage": map[string]any{
					"input_tokens": e.usage.InputTokens, "output_tokens": e.usage.OutputTokens,
					"total_tokens": e.usage.InputTokens + e.usage.OutputTokens,
				},
			},
		})
	case ProtoGemini:
		for idx := 0; idx <= e.maxToolIdx; idx++ {
			if e.toolName[idx] != "" {
				e.flushGeminiTool(idx)
			}
		}
		e.writeSSE("", map[string]any{
			"candidates": []any{map[string]any{
				"index": 0, "finishReason": "STOP",
				"content": map[string]any{"role": "model", "parts": []any{}},
			}},
			"usageMetadata": map[string]any{
				"promptTokenCount":     e.usage.InputTokens,
				"candidatesTokenCount": e.usage.OutputTokens,
				"totalTokenCount":      e.usage.InputTokens + e.usage.OutputTokens,
			},
		})
	}
}

