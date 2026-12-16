package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const releaseRepo = "QuietSugar/arena-config"

// githubToken 返回 GITHUB_TOKEN / GH_TOKEN（私有仓库访问 Release 用）。
func githubToken() string {
	if tok := os.Getenv("GITHUB_TOKEN"); tok != "" {
		return tok
	}
	return os.Getenv("GH_TOKEN")
}

// latestReleaseTag 用 /releases/latest 的重定向解析最新 tag（不走 API，不占配额）。
func latestReleaseTag(repo string) (string, error) {
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequest("GET", "https://github.com/"+repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	if tok := githubToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("响应里没有 Location（私有仓库需要 GITHUB_TOKEN？）")
	}
	return loc[strings.LastIndex(loc, "/")+1:], nil
}

// selfUpdate 检查并安装 GitHub Release 上的更新版本（带 sha256 校验，旧版备份）。
// 任何网络/校验问题都返回 error —— 调用方降级为 WARN，不影响自检主流程。
// selfUpdate 检查并安装最新 Release。
// 返回 updated=true 表示这次真的换掉了二进制（调用方不能再声称"已是最新"）。
func selfUpdate() (updated bool, err error) {
	if releaseBuild != "true" {
		return false, fmt.Errorf("开发构建（非 release 构建，版本号 %s），跳过自更新", version)
	}
	tag, err := latestReleaseTag(releaseRepo)
	if err != nil {
		return false, err
	}
	if tag == "v"+version {
		return false, nil
	}
	ver := strings.TrimPrefix(tag, "v")
	archive := fmt.Sprintf("arena_%s_%s_%s.tar.gz", ver, runtime.GOOS, runtime.GOARCH)
	base := "https://github.com/" + releaseRepo + "/releases/download/" + tag

	tmp, err := os.MkdirTemp("", "arena-update-*")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)

	dl := func(name string) ([]byte, error) {
		client := &http.Client{Timeout: 120 * time.Second}
		req, err := http.NewRequest("GET", base+"/"+name, nil)
		if err != nil {
			return nil, err
		}
		if tok := githubToken(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("下载 %s 返回 %s（私有仓库需要 GITHUB_TOKEN？）", name, resp.Status)
		}
		return io.ReadAll(resp.Body)
	}
	archData, err := dl(archive)
	if err != nil {
		return false, err
	}
	sumsData, err := dl("checksums.txt")
	if err != nil {
		return false, err
	}
	// 期望行先取出来再校验（不要管道空过）
	var expected string
	for _, l := range strings.Split(string(sumsData), "\n") {
		if strings.HasSuffix(l, "  "+archive) || strings.HasSuffix(l, " "+archive) {
			expected = strings.Fields(l)[0]
			break
		}
	}
	if expected == "" {
		return false, fmt.Errorf("checksums.txt 里没有 %s —— 中止", archive)
	}
	sum := sha256.Sum256(archData)
	if got := hex.EncodeToString(sum[:]); got != expected {
		return false, fmt.Errorf("校验和不符（ got %s, want %s）—— 中止", got, expected)
	}

	gz, err := gzip.NewReader(bytes.NewReader(archData))
	if err != nil {
		return false, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var binary []byte
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false, err
		}
		if filepath.Base(hdr.Name) == "arena" {
			binary, err = io.ReadAll(tr)
			if err != nil {
				return false, err
			}
			break
		}
	}
	if binary == nil {
		return false, fmt.Errorf("压缩包里找不到 arena 二进制")
	}
	dst := filepath.Join(os.Getenv("HOME"), "bin", "arena")
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	if _, err := os.Stat(dst); err == nil {
		_ = os.Rename(dst, fmt.Sprintf("%s.bak.%d", dst, time.Now().Unix()))
	}
	if err := os.WriteFile(dst, binary, 0o755); err != nil {
		return false, err
	}
	fmt.Printf("  自更新完成：%s → %s\n", version, tag)
	return false, nil
}

// tryInstallRsync 尽力装 rsync（失败由调用方报 FAIL）。
// CI 在 macOS 上也跑，所以不能只认 apt：Linux 走包管理器，macOS 走 Homebrew；
// 两者都没有时给出可照做的提示，而不是抛一个 "apt-get: command not found"。
func tryInstallRsync() error {
	if runtime.GOOS == "darwin" {
		return brewInstallRsync()
	}
	type pm struct {
		name string
		args []string
	}
	candidates := []pm{
		{"apt-get", []string{"install", "-y", "-qq", "rsync"}},
		{"dnf", []string{"install", "-y", "-q", "rsync"}},
		{"yum", []string{"install", "-y", "-q", "rsync"}},
		{"apk", []string{"add", "-q", "rsync"}},
		{"zypper", []string{"--non-interactive", "install", "rsync"}},
		{"pacman", []string{"-S", "--noconfirm", "rsync"}},
		{"microdnf", []string{"install", "-y", "rsync"}},
	}
	for _, c := range candidates {
		if _, err := exec.LookPath(c.name); err != nil {
			continue
		}
		if c.name == "apt-get" {
			if out, err := runPrivileged("apt-get", "update", "-qq"); err != nil {
				return fmt.Errorf("安装 rsync 需要先刷新软件源，但 apt-get update 失败：%v（%s）", err, strings.TrimSpace(out))
			}
		}
		if out, err := runPrivileged(c.name, c.args...); err != nil {
			return fmt.Errorf("%s 安装 rsync 失败：%v（%s）", c.name, err, strings.TrimSpace(out))
		}
		return nil
	}
	return fmt.Errorf("装不了 rsync：没有可用的包管理器，或没有 root 权限。\n" +
		"  有 sudo 时：apt-get install -y rsync / dnf install -y rsync / apk add rsync / zypper install rsync / pacman -S rsync\n" +
		"  **没有 root 也能装**（不动系统，只取一个可执行文件）：\n" +
		"    mkdir -p \"$HOME/bin\"\n" +
		"    (cd /tmp && curl -fsSLO <发行版官方 rsync 包> && ar x *.deb data.tar.* && tar xf data.tar.* ./usr/bin/rsync\n" +
		"     && install -m 755 ./usr/bin/rsync \"$HOME/bin/rsync\")\n" +
		"    其它格式：rpm2cpio rsync-*.rpm | cpio -idmv ./usr/bin/rsync；apk/Arch 用 tar/bsdtar 解\n" +
		"  详细步骤见仓库 CLIENT.md 第 6 节（含各发行版镜像地址）。")
}

// runPrivileged 有 sudo 就走 sudo，没有就直接跑（沙箱里通常已是 root；
// 直接跑 sudo 会得到 "executable file not found" 这种毫无信息量的错误）。
func runPrivileged(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	if _, err := exec.LookPath("sudo"); err == nil {
		cmd = exec.Command("sudo", append([]string{name}, args...)...)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// brewInstallRsync 在 macOS 上装 rsync；Homebrew 不在时给出明确提示。
func brewInstallRsync() error {
	if _, err := exec.LookPath("brew"); err != nil {
		return fmt.Errorf("未安装 Homebrew，无法自动装 rsync。请先装 Homebrew（https://brew.sh）或 `xcode-select --install`，再运行 `brew install rsync`")
	}
	cmd := exec.Command("brew", "install", "rsync")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("brew install rsync 失败：%v（%s）", err, strings.TrimSpace(string(out)))
	}
	return nil
}
