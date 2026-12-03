package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrivacySessionMasksAndRestoresSecretsAndPII(t *testing.T) {
	secret := fakeSecret("sk-ant-", 24)
	cfg := PrivacyConfig{
		Enabled:           true,
		MaskSecrets:       true,
		MaskPII:           true,
		RestoreInResponse: true,
		CustomPatterns:    []string{`INTERNAL-[0-9]{4}`},
	}
	sess := newPrivacySession(cfg)

	req := CanonicalRequest{
		Model:  "m",
		System: "Contact alice@example.com or 13812345678",
		Messages: []CanonicalMessage{{
			Role: "user",
			Blocks: []CanonicalBlock{{
				Type: "text",
				Text: "Key is " + secret + " and ticket INTERNAL-9012",
			}},
		}},
	}
	sess.MaskCanonicalRequest(&req)

	if strings.Contains(req.System, "alice@example.com") || strings.Contains(req.System, "13812345678") {
		t.Fatalf("PII not masked: %s", req.System)
	}
	txt := req.Messages[0].Blocks[0].Text
	if strings.Contains(txt, secret) || strings.Contains(txt, "INTERNAL-9012") {
		t.Fatalf("secret or custom pattern not masked: %s", txt)
	}
	if sess.Count() != 4 {
		t.Fatalf("mask count = %d, want 4", sess.Count())
	}

	// 验证分片流式还原（占位符恰好从中间被切开）
	restorer := newStreamRestorer(sess)
	maskedTok := sess.origToToken[secret]
	mid := len(maskedTok) / 2
	out1 := restorer.Push("echo: " + maskedTok[:mid])
	out2 := restorer.Push(maskedTok[mid:] + " done")
	out3 := restorer.Flush()
	joined := out1 + out2 + out3
	if joined != "echo: "+secret+" done" {
		t.Fatalf("stream restore = %q", joined)
	}
}

func TestGatewayPrivacyAndConstraintIntegration(t *testing.T) {
	home := fakeHome(t)
	_ = home
	secret := fakeSecret("ghp_", 24)
	var seenPrompt string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		seenPrompt, _ = msgs[0].(map[string]any)["content"].(string)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"c1","model":"m","choices":[{"message":{"role":"assistant","content":"got %s"}}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`, seenPrompt)
	}))
	t.Cleanup(upstream.Close)

	g, st, cfg, _ := failoverGateway(t, account("a", upstream.URL))
	cfg.Privacy = PrivacyConfig{Enabled: true, MaskSecrets: true, RestoreInResponse: true}

	// 1. 隐私护盾脱敏出站 + 回填响应
	rec := httptest.NewRecorder()
	req := chatRequest(cfg, `{"model":"m","messages":[{"role":"user","content":"token=`+secret+`"}]}`)
	req.Header.Set("X-Relay-Agent", "claude-code")
	g.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(seenPrompt, secret) {
		t.Fatalf("secret leaked to upstream: %s", seenPrompt)
	}
	if !strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("client response should restore masked secret: %s", rec.Body.String())
	}
	if rec.Header().Get("X-Relay-Privacy-Masks") != "1" {
		t.Fatalf("privacy header missing: %v", rec.Header())
	}

	// 2. 添加阻塞型白名单约束 -> 网关直接拦截并落库违规记录
	app := &App{store: st}
	app.AddConstraint(`{"agentId":"*","type":"model-whitelist","config":{"allowedModels":["gpt"]},"action":"block","enabled":true}`)

	blockedRec := httptest.NewRecorder()
	blockedReq := chatRequest(cfg, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	blockedReq.Header.Set("X-Relay-Agent", "claude-code")
	g.ServeHTTP(blockedRec, blockedReq)
	if blockedRec.Code != http.StatusForbidden {
		t.Fatalf("blocked status = %d, want 403, body=%s", blockedRec.Code, blockedRec.Body.String())
	}

	violations, err := st.RecentViolations(10)
	if err != nil || len(violations) != 1 || violations[0].Action != "block" {
		t.Fatalf("violations = %+v err=%v", violations, err)
	}
}
