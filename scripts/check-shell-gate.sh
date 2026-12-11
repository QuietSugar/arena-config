#!/usr/bin/env bash
# check-shell-gate.sh —— 复刻 CI 的 shell 门禁，本地先跑一遍再推
#
# 检查：脚本里的 $VAR 后面不能紧跟多字节字符（macOS 的 /bin/sh 是 bash 3.2，
# 会把它们并进变量名 → set -u 下 "unbound variable"，v0.1.4 就是这么装不上的）。
#
# 用法：bash scripts/check-shell-gate.sh
# 退出码：0 = 通过；1 = 发现问题。
set -u
bad=0
for f in scripts/*.sh hooks/pre-commit; do
  # 只看非注释行里的 $VAR 紧跟非 ASCII 字符
  if perl -ne 'next if /^\s*#/; exit 1 if /\$[A-Za-z_][A-Za-z0-9_]*[^\x00-\x7F]/' "$f"; then :; else
    echo "::error file=$f::\$VAR 后紧跟多字节字符，请写成 \${VAR}"
    perl -ne 'next if /^\s*#/; print "$ARGV:$.: $_" if /\$[A-Za-z_][A-Za-z0-9_]*[^\x00-\x7F]/' "$f"
    bad=1
  fi
done
exit $bad
