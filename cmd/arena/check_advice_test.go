package main

import (
	"strings"
	"testing"
)

// 这些提示以前会把用户引到已删除的 `arena import`，回归测试钉住。
func TestAdviceDoesNotMentionRemovedCommand(t *testing.T) {
	cases := []string{
		"Permission denied (publickey).",
		"Could not resolve hostname target",
		"channel 0: open failed: connect failed: Connection refused",
		"kex_exchange_identification: Connection closed by remote host",
	}
	for _, stderr := range cases {
		_, advice := classify(stderr, "203.0.113.10")
		if strings.Contains(advice, "arena import ") || strings.Contains(advice, "arena import\uff08") ||
			strings.Contains(advice, "`arena import`") {
			t.Errorf("提示仍指向已删除的 arena import：%q → %s", stderr, advice)
		}
	}
}

func TestConfigAdvicePointsToImportClient(t *testing.T) {
	_, advice := classify("Could not resolve hostname target", "203.0.113.10")
	if !strings.Contains(advice, "arena import-client") {
		t.Errorf("配置缺失应提示 arena import-client：%s", advice)
	}
}
