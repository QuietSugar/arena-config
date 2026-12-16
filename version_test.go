package arenaconfig

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// VERSION 文件必须是裸的 x.y.z（可带 -预发布 后缀），不带 v 前缀、不带空白、只有一行。
func TestVersionFileFormat(t *testing.T) {
	raw, err := os.ReadFile("VERSION")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), "\n") > 1 || strings.TrimSpace(string(raw)) != strings.TrimRight(string(raw), "\n") {
		t.Errorf("VERSION 应只有一行、无多余空白：%q", raw)
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`).MatchString(Version()) {
		t.Errorf("VERSION 应形如 0.2.1（不带 v 前缀）：%q", Version())
	}
	if Version() != strings.TrimSpace(string(raw)) {
		t.Errorf("嵌入的版本 %q 与文件 %q 不一致", Version(), raw)
	}
}
