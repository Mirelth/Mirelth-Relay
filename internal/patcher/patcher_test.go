package patcher

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPatcherJSONCTOMLEnvYAML(t *testing.T) {
	dir := t.TempDir()
	jc := filepath.Join(dir, "cfg.jsonc")
	_ = os.WriteFile(jc, []byte("{\n  // keep\n  \"a\": 1\n}\n"), 0600)
	if err := ApplyJSONCPatches(jc, []JSONCPatch{{Path: []string{"nested", "key"}, Value: "ok"}}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(jc)
	if !strings.Contains(string(b), "// keep") || !strings.Contains(string(b), `"key": "ok"`) {
		t.Fatalf("unexpected jsonc: %s", b)
	}

	tomlOut := PatchTOML("# head\nk = \"old\"\n", map[string]string{"k": "new"}, "sec", map[string]string{"x": "1"})
	tp := filepath.Join(dir, "a.toml")
	_ = os.WriteFile(tp, []byte(tomlOut), 0600)
	parsed := ReadTOMLLite(tp)
	if parsed["k"] != "new" {
		t.Fatalf("toml parsed = %+v", parsed)
	}

	envOut := PatchEnvFile("# c\nA=1\n", map[string]string{"A": "2", "B": "3"})
	ep := filepath.Join(dir, ".env")
	_ = os.WriteFile(ep, []byte(envOut), 0600)
	envMap := ReadEnvMap(ep)
	if envMap["A"] != "2" || envMap["B"] != "3" {
		t.Fatalf("env = %+v", envMap)
	}

	yamlOut := PatchYAMLFlat("# y\nmodel: old\n", map[string]string{"model": "gpt-5"})
	if !strings.Contains(yamlOut, "# y") || !strings.Contains(yamlOut, `model: "gpt-5"`) {
		t.Fatalf("yaml = %s", yamlOut)
	}
}
