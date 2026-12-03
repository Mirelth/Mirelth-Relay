package patcher

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// JSONCPatch 描述一个嵌套键的外科式 JSONC 补丁。
type JSONCPatch struct {
	Path  []string
	Value any
}

func skipJSONCWS(s string, i int) int {
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			i++
		case '/':
			if i+1 < len(s) && s[i+1] == '/' {
				i += 2
				for i < len(s) && s[i] != '\n' {
					i++
				}
				continue
			}
			if i+1 < len(s) && s[i+1] == '*' {
				i += 2
				for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
					i++
				}
				if i+1 < len(s) {
					i += 2
				} else {
					i = len(s)
				}
				continue
			}
			return i
		default:
			return i
		}
	}
	return i
}

func scanJSONCString(s string, i int) (string, int, bool) {
	if i >= len(s) || s[i] != '"' {
		return "", i, false
	}
	j := i + 1
	for j < len(s) {
		if s[j] == '\\' {
			j += 2
			continue
		}
		if s[j] == '"' {
			var decoded string
			if json.Unmarshal([]byte(s[i:j+1]), &decoded) != nil {
				decoded = s[i+1 : j]
			}
			return decoded, j + 1, true
		}
		j++
	}
	return "", i, false
}

func scanJSONCValue(s string, i int) (int, int, bool) {
	i = skipJSONCWS(s, i)
	if i >= len(s) {
		return 0, 0, false
	}
	start := i
	switch s[i] {
	case '"':
		_, end, ok := scanJSONCString(s, i)
		return start, end, ok
	case '{', '[':
		open := s[i]
		closeCh := byte('}')
		if open == '[' {
			closeCh = ']'
		}
		depth := 0
		for i < len(s) {
			i = skipJSONCWS(s, i)
			if i >= len(s) {
				break
			}
			if s[i] == '"' {
				_, end, ok := scanJSONCString(s, i)
				if !ok {
					return 0, 0, false
				}
				i = end
				continue
			}
			if s[i] == open {
				depth++
			} else if s[i] == closeCh {
				depth--
				if depth == 0 {
					return start, i + 1, true
				}
			}
			i++
		}
		return 0, 0, false
	default:
		for i < len(s) {
			switch s[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n', '/':
				return start, i, i > start
			}
			i++
		}
		return start, i, i > start
	}
}

func findObjectMembers(s string, objStart, objEnd int) (map[string][2]int, int, bool) {
	members := map[string][2]int{}
	lastValEnd := -1
	i := skipJSONCWS(s, objStart+1)
	for i < objEnd {
		i = skipJSONCWS(s, i)
		if i >= objEnd || s[i] == '}' {
			break
		}
		if s[i] == ',' {
			i++
			continue
		}
		key, afterKey, ok := scanJSONCString(s, i)
		if !ok {
			return nil, -1, false
		}
		colon := skipJSONCWS(s, afterKey)
		if colon >= objEnd || s[colon] != ':' {
			return nil, -1, false
		}
		vs, ve, ok := scanJSONCValue(s, colon+1)
		if !ok {
			return nil, -1, false
		}
		members[key] = [2]int{vs, ve}
		lastValEnd = ve
		i = ve
	}
	return members, lastValEnd, true
}

func indentJSON(v any, indent string) (string, error) {
	b, err := json.MarshalIndent(v, indent, "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func lineIndentAt(s string, pos int) string {
	lineStart := strings.LastIndexByte(s[:pos], '\n') + 1
	var sb strings.Builder
	for i := lineStart; i < pos; i++ {
		if s[i] == ' ' || s[i] == '\t' {
			sb.WriteByte(s[i])
		} else {
			break
		}
	}
	return sb.String()
}

// PatchJSONCKey 在保留已有 // 与 /* */ 注释的前提下，原地更新或插入指定嵌套键。
func PatchJSONCKey(content string, path []string, value any) (string, error) {
	if len(path) == 0 {
		return content, fmt.Errorf("empty jsonc path")
	}
	if strings.TrimSpace(content) == "" {
		root := map[string]any{}
		cur := root
		for _, k := range path[:len(path)-1] {
			child := map[string]any{}
			cur[k] = child
			cur = child
		}
		cur[path[len(path)-1]] = value
		b, err := json.MarshalIndent(root, "", "  ")
		if err != nil {
			return content, err
		}
		return string(b) + "\n", nil
	}

	objStart, objEnd, ok := scanJSONCValue(content, 0)
	if !ok || objStart >= len(content) || content[objStart] != '{' {
		return content, fmt.Errorf("jsonc root is not an object")
	}

	for depth := 0; depth < len(path); depth++ {
		key := path[depth]
		members, lastValEnd, ok := findObjectMembers(content, objStart, objEnd)
		if !ok {
			return content, fmt.Errorf("invalid jsonc object at %s", key)
		}
		if span, found := members[key]; found {
			if depth == len(path)-1 {
				indent := lineIndentAt(content, span[0])
				rep, err := indentJSON(value, indent)
				if err != nil {
					return content, err
				}
				return content[:span[0]] + rep + content[span[1]:], nil
			}
			if content[span[0]] == '{' {
				objStart, objEnd = span[0], span[1]
				continue
			}
			nested := map[string]any{}
			cur := nested
			for _, remKey := range path[depth+1 : len(path)-1] {
				child := map[string]any{}
				cur[remKey] = child
				cur = child
			}
			cur[path[len(path)-1]] = value
			indent := lineIndentAt(content, span[0])
			rep, err := indentJSON(nested, indent)
			if err != nil {
				return content, err
			}
			return content[:span[0]] + rep + content[span[1]:], nil
		}

		var toInsert any = value
		for d := len(path) - 1; d > depth; d-- {
			toInsert = map[string]any{path[d]: toInsert}
		}
		closeIdx := objEnd - 1
		parentIndent := lineIndentAt(content, objStart)
		propIndent := parentIndent + "  "
		valStr, err := indentJSON(toInsert, propIndent)
		if err != nil {
			return content, err
		}
		keyJSON, _ := json.Marshal(key)
		entry := "\n" + propIndent + string(keyJSON) + ": " + valStr + "\n" + parentIndent

		if lastValEnd >= 0 {
			between := content[lastValEnd:closeIdx]
			hasComma := false
			for idx := 0; idx < len(between); {
				idx = skipJSONCWS(between, idx)
				if idx < len(between) && between[idx] == ',' {
					hasComma = true
					break
				}
				if idx < len(between) {
					idx++
				}
			}
			prefix := content[:lastValEnd]
			if !hasComma {
				prefix += ","
			}
			return prefix + content[lastValEnd:closeIdx] + strings.TrimRight(entry, " \t") + content[closeIdx:], nil
		}
		return content[:closeIdx] + entry + content[closeIdx:], nil
	}
	return content, nil
}

// ApplyJSONCPatches 依次将多条补丁写入指定 JSONC 文件。
func ApplyJSONCPatches(path string, patches []JSONCPatch) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	content := ""
	if err == nil {
		content = string(b)
	}
	for _, p := range patches {
		content, err = PatchJSONCKey(content, p.Path, p.Value)
		if err != nil {
			return err
		}
	}
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return os.WriteFile(path, []byte(content), 0600)
}
