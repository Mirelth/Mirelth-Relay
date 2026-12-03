package vault

import "strings"

const (
	prefixDPAPI  = "dpapi:v1:"
	prefixAESGCM = "aesgcm:v1:"
)

// IsSealed 判断字符串是否已经过 vault 加密封装。
func IsSealed(s string) bool {
	return strings.HasPrefix(s, prefixDPAPI) || strings.HasPrefix(s, prefixAESGCM)
}

// Seal 将明文凭据加密为带版本前缀的密文；空串或已加密值保持不变。
// 若底层加密不可用则安全回退为原文，避免阻断正常落盘。
func Seal(configDir, plaintext string) string {
	if plaintext == "" || IsSealed(plaintext) {
		return plaintext
	}
	if sealed, err := sealPlatform(configDir, plaintext); err == nil && sealed != "" {
		return sealed
	}
	return plaintext
}

// Unseal 解密 vault 封装的密文；未加密的旧明文直接透传，保证向后兼容。
func Unseal(configDir, value string) string {
	if value == "" || !IsSealed(value) {
		return value
	}
	if plain, err := unsealPlatform(configDir, value); err == nil {
		return plain
	}
	return value
}
