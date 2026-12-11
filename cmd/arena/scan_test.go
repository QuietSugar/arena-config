package main

import (
	"testing"
	"time"
)

func TestMetadataSkewLimitDefault(t *testing.T) {
	t.Setenv("ARENA_SCAN_METADATA_SKEW_HOURS", "")
	if got := metadataSkewLimit(); got != 24*time.Hour {
		t.Errorf("默认阈值 = %v，期望 24h", got)
	}
}

func TestMetadataSkewLimitOverride(t *testing.T) {
	t.Setenv("ARENA_SCAN_METADATA_SKEW_HOURS", "72")
	if got := metadataSkewLimit(); got != 72*time.Hour {
		t.Errorf("阈值 = %v，期望 72h", got)
	}
	for _, bad := range []string{"0", "-1", "abc", "  "} {
		t.Setenv("ARENA_SCAN_METADATA_SKEW_HOURS", bad)
		if got := metadataSkewLimit(); got != 24*time.Hour {
			t.Errorf("非法值 %q 应回落到默认 24h，实际 %v", bad, got)
		}
	}
}

// 元数据检查的核心口径：amend/rebase 造成的常见偏差不算问题，只有"异常大"或"时间倒流"才算。
func TestMetadataSkewClassification(t *testing.T) {
	limit := 24 * time.Hour
	cases := []struct {
		name      string
		author    time.Time
		committer time.Time
		want      string // "ok" / "skew" / "bad"
	}{
		{"时间一致", time.Unix(1000, 0), time.Unix(1000, 0), "ok"},
		{"amend 几分钟后", time.Unix(1000, 0), time.Unix(1000, 0).Add(5 * time.Minute), "skew"},
		{"rebase 几小时后", time.Unix(1000, 0), time.Unix(1000, 0).Add(13 * time.Hour), "skew"},
		{"跨天但未超阈值", time.Unix(1000, 0), time.Unix(1000, 0).Add(23 * time.Hour), "skew"},
		{"超过阈值", time.Unix(1000, 0), time.Unix(1000, 0).Add(48 * time.Hour), "bad"},
		{"时间倒流", time.Unix(1000, 0), time.Unix(1000, 0).Add(-time.Minute), "bad"},
	}
	for _, c := range cases {
		d := c.committer.Sub(c.author)
		got := "ok"
		if d < 0 || d > limit {
			got = "bad"
		} else if d > 0 {
			got = "skew"
		}
		if got != c.want {
			t.Errorf("%s: 分类 = %s，期望 %s（差 %v）", c.name, got, c.want, d)
		}
	}
}

func TestHumanDuration(t *testing.T) {
	cases := map[time.Duration]string{
		5 * time.Minute:               "5 分钟",
		3 * time.Hour:                 "3 小时",
		72 * time.Hour:                "3 天",
		11*time.Hour + 20*time.Minute: "11 小时",
	}
	for d, want := range cases {
		if got := humanDuration(d); got != want {
			t.Errorf("humanDuration(%v) = %q，期望 %q", d, got, want)
		}
	}
}
