package vault

import (
	"strings"
	"testing"
)

func TestVaultSealUnsealAndLegacyCompatibility(t *testing.T) {
	dir := t.TempDir()
	secret := "sk-ant-super-secret-token-1234567890"

	sealed := Seal(dir, secret)
	if !IsSealed(sealed) {
		t.Fatalf("expected sealed prefix, got %q", sealed)
	}
	if strings.Contains(sealed, secret) {
		t.Fatalf("sealed output leaked plaintext: %q", sealed)
	}
	// 幂等性：重复 Seal 不二次加密
	if Seal(dir, sealed) != sealed {
		t.Fatalf("Seal should be idempotent on already-sealed values")
	}
	// 正常解密还原
	if got := Unseal(dir, sealed); got != secret {
		t.Fatalf("Unseal = %q, want %q", got, secret)
	}
	// 向后兼容：旧明文透传
	if got := Unseal(dir, "sk-legacy-plaintext"); got != "sk-legacy-plaintext" {
		t.Fatalf("legacy plaintext altered: %q", got)
	}
	// 空值安全
	if Seal(dir, "") != "" || Unseal(dir, "") != "" {
		t.Fatal("empty string should round-trip as empty")
	}
}
