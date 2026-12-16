package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// buildVersion 决定二进制报告的版本号（issue #24 定稿：版本号可带 -dev，表示"正在开发的同名版本"）。
//
// VERSION 文件只在发版时改，所以两次发版之间 master 上的代码都叫 "<上一个发布版本>-dev"：
// 开发构建不再冒充已发布的那个版本，而按基础版本比较时，它仍能读同版本号的 JSON（0.2.1 ↔ 0.2.1-dev）。
// 发布构建（goreleaser 置 releaseBuild=true）与自带后缀的 VERSION（如 0.2.2-rc1）原样返回。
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
			fmt.Println("  打印程序版本。server.json / client.json 里的 arena_version 与它按基础版本比较（去掉 - 后缀），导入时校验；")
			fmt.Println("  开发构建带 -dev 后缀（如 0.2.1-dev），发布构建没有。--json 的 release_build 字段能看出是哪一种。")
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
