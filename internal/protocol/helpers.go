package protocol

import (
	"net/http"
	"strings"
)
// ---------- 错误与辅助 ----------

func writeProtocolError(w http.ResponseWriter, proto Protocol, status int, message, typ string) {
	switch proto {
	case ProtoAnthropic:
		writeJSON(w, status, map[string]any{
			"type":  "error",
			"error": map[string]any{"type": typ, "message": message},
		})
	case ProtoGemini:
		writeJSON(w, status, map[string]any{
			"error": map[string]any{"code": status, "message": message, "status": typ},
		})
	default:
		writeJSON(w, status, openAIError(message, typ))
	}
}

func boolOf(v any) bool {
	b, _ := v.(bool)
	return b
}

func numFloat(v any) (float64, bool) {
	switch typed := v.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	default:
		return 0, false
	}
}

func parseStopSequences(v any) []string {
	switch typed := v.(type) {
	case string:
		if typed != "" {
			return []string{typed}
		}
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func imageBlockFromURL(url string) CanonicalBlock {
	if strings.HasPrefix(url, "data:") {
		if semi := strings.Index(url, ";base64,"); semi > 5 {
			return CanonicalBlock{
				Type:           "image",
				ImageMediaType: url[5:semi],
				ImageBase64:    url[semi+8:],
			}
		}
	}
	return CanonicalBlock{Type: "image", ImageURL: url}
}

func anthropicToolResultContent(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return contentToString(v)
}

func geminiPartsText(v any) string {
	parts, ok := v.([]any)
	if !ok {
		return ""
	}
	var sb strings.Builder
	for _, p := range parts {
		if pm, ok := p.(map[string]any); ok {
			if t := strOf(pm["text"]); t != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(t)
			}
		}
	}
	return sb.String()
}

func hasCacheControl(blocks []map[string]any) bool {
	for _, b := range blocks {
		if _, ok := b["cache_control"]; ok {
			return true
		}
	}
	return false
}

func mapToolChoiceToOpenAI(tc any) any {
	m, ok := tc.(map[string]any)
	if !ok {
		return tc
	}
	switch strOf(m["type"]) {
	case "auto":
		return "auto"
	case "any":
		return "required"
	case "none":
		return "none"
	case "tool":
		if name := strOf(m["name"]); name != "" {
			return map[string]any{"type": "function", "function": map[string]any{"name": name}}
		}
	}
	return tc
}

func mapToolChoiceToAnthropic(tc any) any {
	switch typed := tc.(type) {
	case string:
		switch typed {
		case "auto":
			return map[string]any{"type": "auto"}
		case "required":
			return map[string]any{"type": "any"}
		case "none":
			return map[string]any{"type": "none"}
		}
	case map[string]any:
		if fn, ok := typed["function"].(map[string]any); ok {
			if name := strOf(fn["name"]); name != "" {
				return map[string]any{"type": "tool", "name": name}
			}
		}
	}
	return tc
}

func normalizeStopReason(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "tool_calls", "tool_use":
		return "tool_use"
	case "length", "max_tokens":
		return "max_tokens"
	default:
		return "stop"
	}
}

func stopReasonForOpenAI(sr string, hasTool bool) string {
	if sr == "tool_use" || hasTool {
		return "tool_calls"
	}
	if sr == "max_tokens" {
		return "length"
	}
	return "stop"
}

func stopReasonForAnthropic(sr string, hasTool bool) string {
	if sr == "tool_use" || hasTool {
		return "tool_use"
	}
	if sr == "max_tokens" {
		return "max_tokens"
	}
	return "end_turn"
}
