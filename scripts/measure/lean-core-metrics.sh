#!/usr/bin/env bash
# lean-core 结构与资产度量：把提案里的指标变成可重复采集的基线。
# 用法：bash scripts/measure/lean-core-metrics.sh [--write docs/reviews/2026-12-10-lean-core-baseline.md]
# 只读采集，不修改仓库内容；不依赖 Go 工具链，Docker 编译检查另行执行。

set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

OUT=""
if [ "${1:-}" = "--write" ] && [ -n "${2:-}" ]; then
  OUT="$2"
fi

collect() {
  local head
  head="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
  local branch
  branch="$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)"
  local dirty
  dirty="$(git status --porcelain 2>/dev/null | wc -l | tr -d ' ')"

  echo "# lean-core 度量基线"
  echo
  echo "- 采集时间：$(date '+%Y-%m-%d %H:%M:%S %z')"
  echo "- 仓库：$(basename "$ROOT")"
  echo "- 分支 / 提交：$branch / $head"
  echo "- 未提交条目：$dirty"
  echo

  echo "## 一、Go 规模"
  echo
  echo "| 指标 | 数值 |"
  echo "| --- | --- |"
  local all_files all_lines test_files test_lines prod_files prod_lines
  all_files=$(find cmd internal native -name '*.go' | wc -l | tr -d ' ')
  all_lines=$(find cmd internal native -name '*.go' -exec cat {} + | wc -l | tr -d ' ')
  test_files=$(find cmd internal native -name '*_test.go' | wc -l | tr -d ' ')
  test_lines=$(find cmd internal native -name '*_test.go' -exec cat {} + | wc -l | tr -d ' ')
  prod_files=$((all_files - test_files))
  prod_lines=$((all_lines - test_lines))
  echo "| Go 文件总数 | $all_files |"
  echo "| Go 总行数 | $all_lines |"
  echo "| 其中测试文件 / 行数 | $test_files / $test_lines |"
  echo "| 非测试文件 / 行数 | $prod_files / $prod_lines |"
  echo

  echo "## 二、包与集中度"
  echo
  local pkg_count
  pkg_count=$(find cmd internal -name '*.go' -exec dirname {} + | sort -u | wc -l | tr -d ' ')
  echo "- Go 包（目录）数：$pkg_count"
  echo "- internal/server 文件数：$(find internal/server -maxdepth 1 -name '*.go' | wc -l | tr -d ' ')（其中测试 $(find internal/server -maxdepth 1 -name '*_test.go' | wc -l | tr -d ' ')）"
  echo "- internal/server 非测试行数：$(find internal/server -maxdepth 1 -name '*.go' ! -name '*_test.go' -exec cat {} + | wc -l | tr -d ' ')"
  echo
  echo "单文件行数 Top 10："
  echo
  echo "| 文件 | 行数 |"
  echo "| --- | --- |"
  find cmd internal -name '*.go' -exec wc -l {} + | sort -rn | sed -n '2,11p' | awk '{printf "| %s | %s |\n", $2, $1}'
  echo

  echo "## 三、前端与静态资产"
  echo
  local web_size
  web_size=$(du -sh internal/server/web 2>/dev/null | awk '{print $1}')
  echo "- internal/server/web 体积：${web_size:-n/a}"
  echo "- TS 行数：$(find internal/server/web -name '*.ts' ! -name '*.d.ts' -exec cat {} + | wc -l | tr -d ' ')"
  echo
  echo "| vendor 子目录 | 体积 |"
  echo "| --- | --- |"
  du -sh internal/server/web/vendor/* 2>/dev/null | sort -rh | head -8 | awk '{printf "| %s | %s |\n", $2, $1}'
  echo

  echo "## 四、文档与脚本"
  echo
  echo "- docs Markdown 篇数 / 行数：$(find docs -name '*.md' | wc -l | tr -d ' ') / $(find docs -name '*.md' -exec cat {} + | wc -l | tr -d ' ')"
  echo "- scripts 根目录条目：$(ls scripts | wc -l | tr -d ' ')"
  echo "- scripts 测试脚本（*.test.cjs）：$(find scripts -maxdepth 1 -name '*.test.cjs' | wc -l | tr -d ' ')"
  echo

  echo "## 五、仓库体积"
  echo
  echo "- 工作副本：$(du -sh . 2>/dev/null | awk '{print $1}')"
  echo "- .git：$(du -sh .git 2>/dev/null | awk '{print $1}')"
  echo "- 已跟踪文件数：$(git ls-files | wc -l | tr -d ' ')"
  echo
  echo "> 运行时指标（首 token、墙钟、重试率、压缩耗时、空闲请求数）需要启动实例与真实会话，"
  echo "> 由 scripts/measure/runtime-baseline.md 的口径单独采集；本脚本只覆盖结构与资产。"
}

if [ -n "$OUT" ]; then
  mkdir -p "$(dirname "$OUT")"
  collect >"$OUT"
  echo "written: $OUT"
else
  collect
fi
