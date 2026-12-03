package main

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	privacyPEMRE = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	privacyJWTRE = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	privacyEmail = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
	privacyPhone = regexp.MustCompile(`\b1[3-9]\d{9}\b`)
	privacyIDCN  = regexp.MustCompile(`\b[1-9]\d{5}(?:19|20)\d{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])\d{3}[\dXx]\b`)
)

const (
	maskPrefix = "__RELAY_MASK_"
	maskSuffix = "__"
)

// PrivacySession 在单次网关请求生命周期内把敏感信息替换为确定性占位符，并在响应侧还原。
type PrivacySession struct {
	cfg           PrivacyConfig
	origToToken   map[string]string
	tokenToOrig   map[string]string
	seq           int
	customRegexes []*regexp.Regexp
}

func newPrivacySession(cfg PrivacyConfig) *PrivacySession {
	s := &PrivacySession{
		cfg:         cfg,
		origToToken: map[string]string{},
		tokenToOrig: map[string]string{},
	}
	for _, pat := range cfg.CustomPatterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if re, err := regexp.Compile(pat); err == nil {
			s.customRegexes = append(s.customRegexes, re)
		}
	}
	return s
}

func (s *PrivacySession) Count() int {
	if s == nil {
		return 0
	}
	return len(s.tokenToOrig)
}

func (s *PrivacySession) tokenFor(secret string) string {
	if tok, ok := s.origToToken[secret]; ok {
		return tok
	}
	s.seq++
	tok := fmt.Sprintf("%s%d%s", maskPrefix, s.seq, maskSuffix)
	s.origToToken[secret] = tok
	s.tokenToOrig[tok] = secret
	return tok
}

func (s *PrivacySession) MaskString(input string) string {
	if s == nil || !s.cfg.Enabled || input == "" {
		return input
	}
	out := input
	if s.cfg.MaskSecrets {
		out = privacyPEMRE.ReplaceAllStringFunc(out, s.tokenFor)
		out = privacyJWTRE.ReplaceAllStringFunc(out, s.tokenFor)
		for _, p := range namedPatterns {
			out = p.RE.ReplaceAllStringFunc(out, s.tokenFor)
		}
		matches := kvPattern.FindAllStringSubmatchIndex(out, -1)
		for i := len(matches) - 1; i >= 0; i-- {
			m := matches[i]
			if len(m) < 6 {
				continue
			}
			vs, ve := m[4], m[5]
			if vs < 0 || ve <= vs {
				continue
			}
			val := out[vs:ve]
			if !looksSecret(val) || strings.HasPrefix(val, maskPrefix) {
				continue
			}
			out = out[:vs] + s.tokenFor(val) + out[ve:]
		}
	}
	if s.cfg.MaskPII {
		out = privacyEmail.ReplaceAllStringFunc(out, s.tokenFor)
		out = privacyPhone.ReplaceAllStringFunc(out, s.tokenFor)
		out = privacyIDCN.ReplaceAllStringFunc(out, s.tokenFor)
	}
	for _, re := range s.customRegexes {
		out = re.ReplaceAllStringFunc(out, func(m string) string {
			if strings.HasPrefix(m, maskPrefix) {
				return m
			}
			return s.tokenFor(m)
		})
	}
	return out
}

func (s *PrivacySession) MaskCanonicalRequest(req *CanonicalRequest) {
	if s == nil || !s.cfg.Enabled || req == nil {
		return
	}
	req.System = s.MaskString(req.System)
	for i := range req.SystemBlocks {
		if t, ok := req.SystemBlocks[i]["text"].(string); ok {
			req.SystemBlocks[i]["text"] = s.MaskString(t)
		}
	}
	for mi := range req.Messages {
		for bi := range req.Messages[mi].Blocks {
			b := &req.Messages[mi].Blocks[bi]
			if b.Text != "" {
				b.Text = s.MaskString(b.Text)
			}
			if b.Thinking != "" {
				b.Thinking = s.MaskString(b.Thinking)
			}
			if b.ToolInputJSON != "" {
				b.ToolInputJSON = s.MaskString(b.ToolInputJSON)
			}
		}
	}
}

func (s *PrivacySession) RestoreString(input string) string {
	if s == nil || len(s.tokenToOrig) == 0 || !strings.Contains(input, maskPrefix) {
		return input
	}
	out := input
	for tok, orig := range s.tokenToOrig {
		out = strings.ReplaceAll(out, tok, orig)
	}
	return out
}

func (s *PrivacySession) RestoreCanonicalResponse(resp *CanonicalResponse) {
	if s == nil || len(s.tokenToOrig) == 0 || resp == nil {
		return
	}
	for i := range resp.Blocks {
		b := &resp.Blocks[i]
		b.Text = s.RestoreString(b.Text)
		b.Thinking = s.RestoreString(b.Thinking)
		b.ToolInputJSON = s.RestoreString(b.ToolInputJSON)
	}
}

// streamRestorer 用小型尾部缓冲防止占位符被 SSE 分片截断而无法还原。
type streamRestorer struct {
	session *PrivacySession
	pending string
}

func newStreamRestorer(session *PrivacySession) *streamRestorer {
	return &streamRestorer{session: session}
}

func (r *streamRestorer) Push(chunk string) string {
	if r == nil || r.session == nil || len(r.session.tokenToOrig) == 0 {
		return chunk
	}
	buf := r.pending + chunk
	buf = r.session.RestoreString(buf)

	// 检查末尾是否可能正处于 "__RELAY_MASK_..." 未闭合前缀中
	hold := 0
	for n := min(len(buf), 24); n >= 1; n-- {
		tail := buf[len(buf)-n:]
		if strings.HasPrefix(maskPrefix, tail) || (strings.HasPrefix(tail, maskPrefix) && !strings.HasSuffix(tail, maskSuffix)) {
			hold = n
			break
		}
	}
	if hold > 0 {
		r.pending = buf[len(buf)-hold:]
		return buf[:len(buf)-hold]
	}
	r.pending = ""
	return buf
}

func (r *streamRestorer) Flush() string {
	if r == nil || r.pending == "" {
		return ""
	}
	out := r.session.RestoreString(r.pending)
	r.pending = ""
	return out
}
