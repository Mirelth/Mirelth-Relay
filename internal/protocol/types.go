package protocol

import "strings"
type Protocol string

const (
	ProtoOpenAIChat      Protocol = "openai"
	ProtoAnthropic       Protocol = "anthropic"
	ProtoOpenAIResponses Protocol = "openai-responses"
	ProtoGemini          Protocol = "gemini"
)

func normalizeProtocol(kind string) Protocol {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "anthropic", "anthropic-messages":
		return ProtoAnthropic
	case "openai-responses", "responses":
		return ProtoOpenAIResponses
	case "gemini", "google", "google-gemini":
		return ProtoGemini
	default:
		return ProtoOpenAIChat
	}
}

type CanonicalThinking struct {
	Type         string `json:"type,omitempty"`
	BudgetTokens int    `json:"budgetTokens,omitempty"`
	Effort       string `json:"effort,omitempty"`
}

type CanonicalTool struct {
	Name         string         `json:"name"`
	Description  string         `json:"description,omitempty"`
	InputSchema  map[string]any `json:"inputSchema,omitempty"`
	CacheControl map[string]any `json:"cacheControl,omitempty"`
	RawTool      map[string]any `json:"rawTool,omitempty"`
}

type CanonicalBlock struct {
	Type             string         `json:"type"` // text | thinking | redacted_thinking | image | tool_use | tool_result
	Text             string         `json:"text,omitempty"`
	Thinking         string         `json:"thinking,omitempty"`
	Signature        string         `json:"signature,omitempty"`
	RedactedData     string         `json:"redactedData,omitempty"`
	ThoughtSignature string         `json:"thoughtSignature,omitempty"`
	EncryptedContent string         `json:"encryptedContent,omitempty"`
	ToolCallID       string         `json:"toolCallId,omitempty"`
	ToolName         string         `json:"toolName,omitempty"`
	ToolInputJSON    string         `json:"toolInputJson,omitempty"`
	IsError          bool           `json:"isError,omitempty"`
	ImageURL         string         `json:"imageUrl,omitempty"`
	ImageMediaType   string         `json:"imageMediaType,omitempty"`
	ImageBase64      string         `json:"imageBase64,omitempty"`
	CacheControl     map[string]any `json:"cacheControl,omitempty"`
}

type CanonicalMessage struct {
	Role   string           `json:"role"` // user | assistant | tool
	Blocks []CanonicalBlock `json:"blocks"`
}

type CanonicalRequest struct {
	Model          string             `json:"model"`
	System         string             `json:"system,omitempty"`
	SystemBlocks   []map[string]any   `json:"systemBlocks,omitempty"`
	Messages       []CanonicalMessage `json:"messages"`
	Tools          []CanonicalTool    `json:"tools,omitempty"`
	ToolChoice     any                `json:"toolChoice,omitempty"`
	MaxTokens      int                `json:"maxTokens,omitempty"`
	Temperature    *float64           `json:"temperature,omitempty"`
	TopP           *float64           `json:"topP,omitempty"`
	Stop           []string           `json:"stop,omitempty"`
	Stream         bool               `json:"stream,omitempty"`
	Thinking       *CanonicalThinking `json:"thinking,omitempty"`
	Metadata       map[string]any     `json:"metadata,omitempty"`
	ResponsesExtra map[string]any     `json:"responsesExtra,omitempty"`
	GeminiThinking map[string]any     `json:"geminiThinking,omitempty"`
}

type CanonicalUsage struct {
	InputTokens  int64 `json:"inputTokens"`
	OutputTokens int64 `json:"outputTokens"`
	CacheRead    int64 `json:"cacheRead"`
	CacheWrite   int64 `json:"cacheWrite"`
	Reasoning    int64 `json:"reasoning"`
}

type CanonicalResponse struct {
	ID         string           `json:"id"`
	Model      string           `json:"model"`
	Blocks     []CanonicalBlock `json:"blocks"`
	StopReason string           `json:"stopReason"` // stop | tool_use | max_tokens
	Usage      CanonicalUsage   `json:"usage"`
}

type CanonicalStreamEvent struct {
	Type             string          `json:"type"` // start | text_delta | thinking_delta | signature_delta | tool_start | tool_delta | tool_end | usage | error | done
	Index            int             `json:"index"`
	Text             string          `json:"text,omitempty"`
	SignatureDelta   string          `json:"signatureDelta,omitempty"`
	ThoughtSignature string          `json:"thoughtSignature,omitempty"`
	ToolCallID       string          `json:"toolCallId,omitempty"`
	ToolName         string          `json:"toolName,omitempty"`
	ArgsDelta        string          `json:"argsDelta,omitempty"`
	StopReason       string          `json:"stopReason,omitempty"`
	Model            string          `json:"model,omitempty"`
	Usage            *CanonicalUsage `json:"usage,omitempty"`
}

