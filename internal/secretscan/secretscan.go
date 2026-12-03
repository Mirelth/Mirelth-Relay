package secretscan

import (
	"regexp"
	"strconv"
	"strings"
)

type SecretHit struct {
	Line   int    `json:"line"`
	Masked string `json:"masked"`
	Kind   string `json:"kind"`
}

type NamedPattern struct {
	Kind string
	RE   *regexp.Regexp
}

var NamedPatterns = []NamedPattern{
	{"Anthropic 密钥", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{16,}\b`)},
	{"OpenAI 风格密钥", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`)},
	{"GitHub Token", regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`)},
	{"GitHub 细粒度 Token", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}\b`)},
	{"AWS AccessKey", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"阿里云 AccessKey", regexp.MustCompile(`\bLTAI[A-Za-z0-9]{12,22}\b`)},
	{"Slack Token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)},
	{"Google API Key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{"Stripe 密钥", regexp.MustCompile(`\b[ps]k_(?:live|test)_[A-Za-z0-9]{20,}\b`)},
	{"GitLab Token", regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`)},
}

// KVPattern 抓 key: "value" / key = 'value' 形态，且键名本身暗示凭证。
var KVPattern = regexp.MustCompile(`(?i)["']?(api[-_]?key|access[-_]?key|access[-_]?token|auth[-_]?token|secret[-_]?key|client[-_]?secret|private[-_]?token|password|passwd)["']?\s*[:=]\s*["']([^"']{16,})["']`)

var placeholderPattern = regexp.MustCompile(`(?i)(your[_-]|_?example|placeholder|changeme|dummy|test[-_]?key|x{4,}|\$\{|<[a-z_ ]*>|process\.env|redacted|•+|\*{4,})`)

func LooksSecret(v string) bool {
	if placeholderPattern.MatchString(v) {
		return false
	}
	hasDigit := strings.ContainsAny(v, "0123456789")
	hasAlpha := strings.IndexFunc(v, func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
	}) >= 0
	return hasDigit && hasAlpha
}

// MaskSecret 保留首尾 4 位，中间省略；短值整体掩盖。
func MaskSecret(v string) string {
	if len(v) <= 10 {
		return "••••••••"
	}
	return v[:4] + "……" + v[len(v)-4:]
}

// DetectSecrets 扫描一段文本，返回命中行（行号 1 起），同一行同一片段只报一次。
func DetectSecrets(text string) []SecretHit {
	hits := []SecretHit{}
	seen := map[string]bool{}
	push := func(h SecretHit) {
		key := h.Kind + "|" + strconv.Itoa(h.Line) + "|" + h.Masked
		if seen[key] {
			return
		}
		seen[key] = true
		hits = append(hits, h)
	}

	for i, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		for _, p := range NamedPatterns {
			for _, m := range p.RE.FindAllString(line, -1) {
				push(SecretHit{Line: i + 1, Masked: MaskSecret(m), Kind: p.Kind})
			}
		}
		for _, m := range KVPattern.FindAllStringSubmatch(line, -1) {
			if len(m) < 3 || !LooksSecret(m[2]) {
				continue
			}
			push(SecretHit{
				Line:   i + 1,
				Masked: MaskSecret(m[2]),
				Kind:   "明文凭证（" + strings.ToLower(m[1]) + "）",
			})
		}
	}
	return hits
}

// MaskSecretsInText 就地把文本里的密钥形态掩盖。
func MaskSecretsInText(text string) string {
	out := text
	for _, p := range NamedPatterns {
		out = p.RE.ReplaceAllStringFunc(out, func(m string) string { return MaskSecret(m) })
	}
	matches := KVPattern.FindAllStringSubmatchIndex(out, -1)
	for i := len(matches) - 1; i >= 0; i-- {
		m := matches[i]
		if len(m) < 6 {
			continue
		}
		valueStart, valueEnd := m[4], m[5]
		if valueStart < 0 || valueEnd <= valueStart {
			continue
		}
		value := out[valueStart:valueEnd]
		if !LooksSecret(value) {
			continue
		}
		out = out[:valueStart] + MaskSecret(value) + out[valueEnd:]
	}
	return out
}
