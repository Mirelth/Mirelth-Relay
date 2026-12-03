package patcher

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
)

var (
	tomlSectionRE = regexp.MustCompile(`^\s*\[([^\[\]]+)\]\s*(?:#.*)?$`)
	tomlKVRE      = regexp.MustCompile(`^(\s*)([A-Za-z0-9_.-]+)(\s*=\s*)(.*)$`)
)

func formatTOMLString(v string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// PatchTOML 原地修改顶层键与某个 [sectionName] 内的键，保留所有 # 注释与无关段落。
func PatchTOML(content string, topKeys map[string]string, sectionName string, sectionKeys map[string]string) string {
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	lines := []string{}
	if norm != "" {
		lines = strings.Split(strings.TrimSuffix(norm, "\n"), "\n")
	}

	curSection := ""
	firstSectionIdx := -1
	sectionEndIdx := -1
	sectionFound := false
	seenTop := map[string]bool{}
	seenSec := map[string]bool{}

	for i, line := range lines {
		if m := tomlSectionRE.FindStringSubmatch(line); len(m) == 2 {
			if curSection == sectionName && sectionName != "" {
				sectionEndIdx = i
			}
			curSection = strings.TrimSpace(m[1])
			if firstSectionIdx < 0 {
				firstSectionIdx = i
			}
			if sectionName != "" && curSection == sectionName {
				sectionFound = true
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "#") || strings.TrimSpace(line) == "" {
			continue
		}
		if kv := tomlKVRE.FindStringSubmatch(line); len(kv) == 5 {
			indent, key, eq, rest := kv[1], kv[2], kv[3], kv[4]
			comment := ""
			if idx := tomlInlineCommentIdx(rest); idx >= 0 {
				comment = " " + strings.TrimSpace(rest[idx:])
			}
			if curSection == "" {
				if val, ok := topKeys[key]; ok {
					lines[i] = indent + key + eq + formatTOMLString(val) + comment
					seenTop[key] = true
				}
			} else if sectionName != "" && curSection == sectionName {
				if val, ok := sectionKeys[key]; ok {
					lines[i] = indent + key + eq + formatTOMLString(val) + comment
					seenSec[key] = true
				}
			}
		}
	}
	if sectionFound && sectionEndIdx < 0 {
		sectionEndIdx = len(lines)
	}

	missingTop := sortedMissingTOML(topKeys, seenTop)
	if len(missingTop) > 0 {
		insertAt := len(lines)
		if firstSectionIdx >= 0 {
			insertAt = firstSectionIdx
		}
		lines = insertLines(lines, insertAt, missingTop)
		if sectionFound && sectionEndIdx >= insertAt {
			sectionEndIdx += len(missingTop)
		}
	}

	if sectionName != "" && len(sectionKeys) > 0 {
		missingSec := sortedMissingTOML(sectionKeys, seenSec)
		if len(missingSec) > 0 {
			if sectionFound {
				lines = insertLines(lines, sectionEndIdx, missingSec)
			} else {
				if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
					lines = append(lines, "")
				}
				lines = append(lines, "["+sectionName+"]")
				lines = append(lines, missingSec...)
			}
		}
	}

	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, eol) + eol
}

func tomlInlineCommentIdx(s string) int {
	inDQ, inSQ := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && inDQ {
			i++
			continue
		}
		if c == '"' && !inSQ {
			inDQ = !inDQ
		} else if c == '\'' && !inDQ {
			inSQ = !inSQ
		} else if c == '#' && !inDQ && !inSQ {
			return i
		}
	}
	return -1
}

func sortedMissingTOML(all map[string]string, seen map[string]bool) []string {
	keys := make([]string, 0, len(all))
	for k := range all {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+" = "+formatTOMLString(all[k]))
	}
	return out
}

func insertLines(lines []string, at int, extra []string) []string {
	out := make([]string, 0, len(lines)+len(extra))
	out = append(out, lines[:at]...)
	out = append(out, extra...)
	out = append(out, lines[at:]...)
	return out
}

// ReadTOMLLite 提取顶层键值与各 [section] 键值（用于状态展示与读写校验）。
func ReadTOMLLite(path string) map[string]any {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := string(b)
	out := map[string]any{}
	curSec := ""
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if m := tomlSectionRE.FindStringSubmatch(line); len(m) == 2 {
			curSec = strings.TrimSpace(m[1])
			if _, exists := out[curSec]; !exists {
				out[curSec] = map[string]any{}
			}
			continue
		}
		if kv := tomlKVRE.FindStringSubmatch(line); len(kv) == 5 {
			k := kv[2]
			v := strings.TrimSpace(kv[4])
			if idx := tomlInlineCommentIdx(v); idx >= 0 {
				v = strings.TrimSpace(v[:idx])
			}
			v = strings.Trim(v, `"'`)
			if curSec == "" {
				out[k] = v
			} else {
				secMap, _ := out[curSec].(map[string]any)
				if secMap == nil {
					secMap = map[string]any{}
					out[curSec] = secMap
				}
				secMap[k] = v
			}
		}
	}
	return out
}

// PatchEnvFile 保留注释更新 .env 文件。
func PatchEnvFile(content string, kv map[string]string) string {
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	lines := []string{}
	if norm != "" {
		lines = strings.Split(strings.TrimSuffix(norm, "\n"), "\n")
	}
	seen := map[string]bool{}
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		prefix := ""
		rest := trim
		if strings.HasPrefix(rest, "export ") {
			prefix = "export "
			rest = strings.TrimSpace(strings.TrimPrefix(rest, "export "))
		}
		if eq := strings.IndexByte(rest, '='); eq > 0 {
			key := strings.TrimSpace(rest[:eq])
			if val, ok := kv[key]; ok {
				lines[i] = prefix + key + "=" + val
				seen[key] = true
			}
		}
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		lines = append(lines, k+"="+kv[k])
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, eol) + eol
}

// ReadEnvMap 读取 .env 文件为扁平映射。
func ReadEnvMap(path string) map[string]any {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := string(b)
	out := map[string]any{}
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(rawLine)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		trim = strings.TrimSpace(strings.TrimPrefix(trim, "export "))
		if eq := strings.IndexByte(trim, '='); eq > 0 {
			k := strings.TrimSpace(trim[:eq])
			v := strings.Trim(strings.TrimSpace(trim[eq+1:]), `"'`)
			out[k] = v
		}
	}
	return out
}

func formatYAMLString(v string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// PatchYAMLFlat 原地更新顶层 `key: value` 行，保留 # 注释、空行与其他键/嵌套块。
func PatchYAMLFlat(content string, kv map[string]string) string {
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	lines := []string{}
	if norm != "" {
		lines = strings.Split(strings.TrimSuffix(norm, "\n"), "\n")
	}
	seen := map[string]bool{}
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		if colon := strings.IndexByte(line, ':'); colon > 0 {
			key := strings.TrimSpace(line[:colon])
			if val, ok := kv[key]; ok {
				lines[i] = key + ": " + formatYAMLString(val)
				seen[key] = true
			}
		}
	}
	keys := make([]string, 0, len(kv))
	for k := range kv {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		lines = append(lines, k+": "+formatYAMLString(kv[k]))
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, eol) + eol
}
