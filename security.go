package main

import (
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"relay/internal/secretscan"
)

// 安全体检（只读）：从 Electron 的 src/main/security.ts 移植。
// 检查智能体配置与常见凭证文件里的明文密钥与过宽权限；输出永不含完整密钥。

type SecretHit = secretscan.SecretHit

type SecurityFinding struct {
	ID        string `json:"id"`
	Severity  string `json:"severity"`
	Category  string `json:"category"`
	AgentID   string `json:"agentId,omitempty"`
	AgentName string `json:"agentName,omitempty"`
	Path      string `json:"path"`
	Line      int    `json:"line,omitempty"`
	Kind      string `json:"kind"`
	Snippet   string `json:"snippet"`
	Advice    string `json:"advice"`
}

type SecurityScanResult struct {
	At           string            `json:"at"`
	ScannedFiles int               `json:"scannedFiles"`
	Findings     []SecurityFinding `json:"findings"`
	CheckedPaths int               `json:"checkedPaths"`
}

// CandidateFile 是一条待检查的文件（带上来源智能体便于定位）。
type CandidateFile struct {
	Path      string
	AgentID   string
	AgentName string
}

var (
	namedPatterns = secretscan.NamedPatterns
	kvPattern     = secretscan.KVPattern
)

func looksSecret(v string) bool             { return secretscan.LooksSecret(v) }
func maskSecret(v string) string            { return secretscan.MaskSecret(v) }
func detectSecrets(text string) []SecretHit { return secretscan.DetectSecrets(text) }
func maskSecretsInText(text string) string  { return secretscan.MaskSecretsInText(text) }

const maxSecurityFileBytes = 2 * 1024 * 1024

func inSyncedFolder(p string) bool {
	home := homeDir()
	return strings.HasPrefix(p, filepath.Join(home, "Documents")+string(os.PathSeparator)) ||
		strings.HasPrefix(p, filepath.Join(home, "Desktop")+string(os.PathSeparator))
}

func isShellRc(p string) bool {
	switch p {
	case filepath.Join(homeDir(), ".zshrc"),
		filepath.Join(homeDir(), ".bashrc"),
		filepath.Join(homeDir(), ".bash_profile"),
		filepath.Join(homeDir(), ".zprofile"),
		filepath.Join(homeDir(), ".profile"):
		return true
	}
	return false
}

// runSecurityScan 执行体检：智能体登记的配置文件 + 固定的一组 shell rc 与凭证文件。
func runSecurityScan(agentFiles []CandidateFile) SecurityScanResult {
	candidates := append([]CandidateFile{}, agentFiles...)
	for _, rc := range []string{
		".zshrc", ".bashrc", ".bash_profile", ".zprofile", ".profile",
		".npmrc", ".netrc", ".git-credentials",
	} {
		candidates = append(candidates, CandidateFile{Path: filepath.Join(homeDir(), rc)})
	}

	result := SecurityScanResult{
		At:           time.Now().Format(time.RFC3339),
		CheckedPaths: len(candidates),
		Findings:     []SecurityFinding{},
	}
	done := map[string]bool{}
	seq := 0

	for _, c := range candidates {
		if done[c.Path] {
			continue
		}
		done[c.Path] = true

		info, err := os.Stat(c.Path)
		if err != nil {
			continue // 文件不存在：checkedPaths 计过，scannedFiles 不计
		}
		if info.IsDir() {
			continue
		}
		result.ScannedFiles++

		perm := info.Mode().Perm()
		text, ok := readText(c.Path)
		hits := []SecretHit{}
		if ok && len(text) <= maxSecurityFileBytes {
			hits = detectSecrets(text)
		}

		synced := inSyncedFolder(c.Path)
		rc := isShellRc(c.Path)
		for _, h := range hits {
			severity := "medium"
			advice := "密钥以明文保存在本地配置文件中，这是多数智能体的常规做法，但请确保文件权限为 600，且不要将该文件提交到 Git 仓库或截图外发。"
			if rc || synced {
				severity = "high"
				if rc {
					advice = "Shell 配置文件常被截图分享、同步到 dotfiles 仓库，密钥放这里泄露面很大。建议移到专用凭证文件并从 rc 中删除，然后到供应商后台轮换该密钥。"
				} else {
					advice = "该文件位于 iCloud 同步目录（文稿/桌面），密钥可能已随同步上传云端。建议移出同步目录并轮换密钥。"
				}
			}
			seq++
			result.Findings = append(result.Findings, SecurityFinding{
				ID: "sec-" + itoa(int64(seq)), Severity: severity, Category: "plaintext-secret",
				AgentID: c.AgentID, AgentName: c.AgentName, Path: c.Path, Line: h.Line,
				Kind: h.Kind, Snippet: h.Masked, Advice: advice,
			})
		}

		if goruntime.GOOS != "windows" {
			if perm&0002 != 0 {
				seq++
				result.Findings = append(result.Findings, SecurityFinding{
					ID: "sec-" + itoa(int64(seq)), Severity: "high", Category: "loose-permissions",
					AgentID: c.AgentID, AgentName: c.AgentName, Path: c.Path,
					Kind: "任意用户可写", Snippet: "mode " + permOctal(perm),
					Advice: "任何本机用户/进程都能篡改该文件，若为配置还可能导致命令注入。执行 chmod 600 收紧权限。",
				})
			} else if len(hits) > 0 && (perm&0004 != 0 || perm&0040 != 0) {
				seq++
				result.Findings = append(result.Findings, SecurityFinding{
					ID: "sec-" + itoa(int64(seq)), Severity: "high", Category: "loose-permissions",
					AgentID: c.AgentID, AgentName: c.AgentName, Path: c.Path,
					Kind: "含明文密钥且权限过宽", Snippet: "mode " + permOctal(perm),
					Advice: "该文件含明文密钥但组内/其他用户可读。执行 chmod 600 收紧权限。",
				})
			}
		}
	}

	rank := map[string]int{"high": 0, "medium": 1, "info": 2}
	sort.SliceStable(result.Findings, func(i, j int) bool {
		a, b := result.Findings[i], result.Findings[j]
		if rank[a.Severity] != rank[b.Severity] {
			return rank[a.Severity] < rank[b.Severity]
		}
		return a.Path < b.Path
	})
	return result
}

func permOctal(perm os.FileMode) string {
	return fmt.Sprintf("0%o", perm)
}

// RunSecurityScan 是绑定入口：从扫描缓存里取已检测智能体的配置文件，再补固定凭证文件。
func (a *App) RunSecurityScan() string {
	candidates := []CandidateFile{}
	if a.store != nil {
		agents, err := a.store.ListAgents()
		if err == nil {
			for _, ag := range agents {
				if !ag.Detected {
					continue
				}
				detail, err := a.store.AgentDetail(ag.ID)
				if err != nil || detail == nil {
					continue
				}
				for _, cfg := range detail.Configs {
					candidates = append(candidates, CandidateFile{
						Path: cfg.Path, AgentID: ag.ID, AgentName: ag.Name,
					})
				}
			}
		}
	}
	return toJSON(runSecurityScan(candidates))
}

// PickRepoDir 弹出目录选择框（仓库审查用）。
func (a *App) PickRepoDir() string {
	if a.ctx == nil {
		return toJSON(nil)
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "选择要审查的仓库目录"})
	if err != nil || dir == "" {
		return toJSON(nil)
	}
	return toJSON(dir)
}
