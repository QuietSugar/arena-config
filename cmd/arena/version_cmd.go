package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// buildVersion 决定二进制报告的版本号（issue #24 定稿：-dev 只是展示标记，表示"正在开发、尚未发布"，不参与版本匹配）。
//
// 约定：master 上的 VERSION 自己就带 -dev（如 0.2.3-dev = 正在开发、尚未发布的 0.2.3），原样返回；
// 发版提交上 VERSION 去掉后缀（0.2.3），goreleaser 的发布构建（releaseBuild=true）原样返回。
// 自带后缀的 VERSION（-dev、0.2.3-rc1、+build）一律原样返回，不叠加。
// 兜底：非发布构建遇到不带后缀的 VERSION（忘了写 -dev，或发版提交上的本地构建）补 "-dev"，
// 本地构建绝不冒充已发布的版本。JSON 与程序只比主.次版本 x.y，所以 0.2.3-dev 能读 0.2.x 的 JSON。
func buildVersion(file string, release bool) string {
	if release || strings.ContainsAny(file, "-+") {
		return file
	}
	return file + "-dev"
}

// runVersion 实现 `arena version [--json]`，`arena --version` 也走这里（输出格式不变：arena <版本>；
// release-smoke 拿发布构建的输出与 tag 做精确比较，发布构建没有后缀）。版本来自仓库根的 VERSION 文件，见 version.go。
func runVersion(args []string) int {
	asJSON := false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "-h", "--help":
			fmt.Println("用法：arena version [--json]")
			fmt.Println("  打印程序版本。server.json / client.json 里的 arena_version 与它只比主.次版本 x.y（补丁号与 -dev 后缀不参与），导入时校验；")
			fmt.Println("  开发构建带 -dev 后缀（如 x.y.z-dev），发布构建没有。--json 的 release_build 字段能看出是哪一种。")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "未知参数：%s\n用法：arena version [--json]\n", a)
			return 2
		}
	}
	if asJSON {
		b, _ := json.Marshal(struct {
			Version      string `json:"version"`
			ReleaseBuild bool   `json:"release_build"`
		}{version, releaseBuild == "true"})
		fmt.Println(string(b))
		return 0
	}
	fmt.Printf("arena %s\n", version)
	return 0
}
