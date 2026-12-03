package secretscan

import (
	"strings"
	"testing"
)

func TestSecretScanDetectAndMask(t *testing.T) {
	sample := "api_key = \"sk-ant-1234567890abcdefghij\"\nplaceholder = \"your_api_key_here_12345\"\n"
	hits := DetectSecrets(sample)
	if len(hits) == 0 {
		t.Fatal("expected secret hit")
	}
	masked := MaskSecretsInText(sample)
	if strings.Contains(masked, "1234567890abcdefghij") {
		t.Fatalf("secret not masked: %s", masked)
	}
}
