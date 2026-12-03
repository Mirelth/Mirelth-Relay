package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLISubcommands(t *testing.T) {
	home := fakeHome(t)
	mkfile(t, filepath.Join(home, ".claude/settings.json"), `{}`)

	var out, errBuf bytes.Buffer
	if code := runCLIWithOut([]string{"version"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), appVersion) {
		t.Fatalf("version code=%d out=%q", code, out.String())
	}

	out.Reset()
	if code := runCLIWithOut([]string{"help"}, &out, &errBuf); code != 0 ||
		!strings.Contains(out.String(), "relay serve") ||
		!strings.Contains(out.String(), "relay doctor") ||
		!strings.Contains(out.String(), "relay probe") ||
		!strings.Contains(out.String(), "--no-ui") {
		t.Fatalf("help code=%d out=%q", code, out.String())
	}

	out.Reset()
	if code := runCLIWithOut([]string{"doctor"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "[PASS]") {
		t.Fatalf("doctor failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	if code := runCLIWithOut([]string{"auth", "list"}, &out, &errBuf); code != 0 {
		t.Fatalf("auth list failed: code=%d err=%q", code, errBuf.String())
	}

	out.Reset()
	if code := runCLIWithOut([]string{"auth", "refresh"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "刷新") {
		t.Fatalf("auth refresh failed: code=%d out=%q", code, out.String())
	}

	out.Reset()
	if code := runCLIWithOut([]string{"probe"}, &out, &errBuf); code != 0 {
		t.Fatalf("probe failed: code=%d err=%q", code, errBuf.String())
	}

	out.Reset()
	if code := runCLIWithOut([]string{"use", "claude-code", "claude-sonnet-4"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "已接入") {
		t.Fatalf("use code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	if code := runCLIWithOut([]string{"restore", "claude-code"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "已恢复") {
		t.Fatalf("restore code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	if code := runCLIWithOut([]string{"scan"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "claude-code") {
		t.Fatalf("scan code=%d out=%q", code, out.String())
	}

	out.Reset()
	repo := t.TempDir()
	mkfile(t, filepath.Join(repo, ".env"), "OPENAI_API_KEY="+fakeSecret("sk-", 24)+"\n")
	if code := runCLIWithOut([]string{"audit", repo}, &out, &errBuf); code != 1 || !strings.Contains(out.String(), "高危") {
		t.Fatalf("audit repo should exit 1 on .env finding: code=%d out=%q", code, out.String())
	}
}
