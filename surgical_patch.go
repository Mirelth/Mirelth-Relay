package main

import "relay/internal/patcher"

type jsoncPatch struct {
	path  []string
	value any
}

func patchJSONCKey(content string, path []string, value any) (string, error) {
	return patcher.PatchJSONCKey(content, path, value)
}

func applyJSONCPatches(path string, patches []jsoncPatch) error {
	converted := make([]patcher.JSONCPatch, len(patches))
	for i, p := range patches {
		converted[i] = patcher.JSONCPatch{Path: p.path, Value: p.value}
	}
	return patcher.ApplyJSONCPatches(path, converted)
}

func patchTOML(content string, topKeys map[string]string, sectionName string, sectionKeys map[string]string) string {
	return patcher.PatchTOML(content, topKeys, sectionName, sectionKeys)
}

func readTOMLLite(path string) map[string]any {
	return patcher.ReadTOMLLite(path)
}

func patchEnvFile(content string, kv map[string]string) string {
	return patcher.PatchEnvFile(content, kv)
}

func readEnvMap(path string) map[string]any {
	return patcher.ReadEnvMap(path)
}

func patchYAMLFlat(content string, kv map[string]string) string {
	return patcher.PatchYAMLFlat(content, kv)
}
