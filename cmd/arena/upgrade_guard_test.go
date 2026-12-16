package main

import (
	"strings"
	"testing"
)

// 开发构建（releaseBuild != "true"）不能自更新：它会覆盖 ~/bin/arena 上用户装好的发布版。
// 守卫必须在任何网络请求之前生效，所以这个测试不需要网络。
func TestSelfUpdateSkipsNonReleaseBuild(t *testing.T) {
	old := releaseBuild
	t.Cleanup(func() { releaseBuild = old })

	for _, v := range []string{"false", "", "1", "TRUE"} {
		releaseBuild = v
		updated, err := selfUpdate()
		if updated || err == nil || !strings.Contains(err.Error(), "开发构建") {
			t.Errorf("releaseBuild=%q：应跳过自更新并说明是开发构建，实际 updated=%v err=%v", v, updated, err)
		}
	}
}
