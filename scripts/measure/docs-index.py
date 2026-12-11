#!/usr/bin/env python3
"""生成 docs/INDEX.md：按目录分组的全量文档索引。

用法：
  python3 scripts/measure/docs-index.py           # 重新生成 docs/INDEX.md
  python3 scripts/measure/docs-index.py --check   # 校验索引是否最新（CI/提交前用）

只读 docs/ 下的 Markdown，不移动、不改写任何原文；索引可重复生成，
除文档本身变化外输出稳定（不写时间戳，避免无意义 diff）。
"""

from __future__ import annotations

import argparse
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
DOCS = ROOT / "docs"
OUT = DOCS / "INDEX.md"

SKIP_DIRS = {"images", "archive"}
SUMMARY_LIMIT = 88


def split_front_matter(text: str) -> str:
    if not text.startswith("---"):
        return text
    end = text.find("\n---", 3)
    if end < 0:
        return text
    return text[end + 4 :]


def parse_doc(path: Path) -> tuple[str, str]:
    """返回 (标题, 摘要)。标题取首个 H1；没有 H1 时用文件名。"""
    try:
        raw = path.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return path.stem, ""
    body = split_front_matter(raw)
    title = ""
    summary = ""
    in_code = False
    for line in body.splitlines():
        stripped = line.strip()
        if stripped.startswith("```"):
            in_code = not in_code
            continue
        if in_code:
            continue
        if not title:
            if stripped.startswith("# "):
                title = stripped[2:].strip()
            continue
        if not summary and stripped and not stripped.startswith(("#", "|", ">", "-", "*", "!", "[")):
            summary = stripped
    if not title:
        title = path.stem
    if len(summary) > SUMMARY_LIMIT:
        summary = summary[: SUMMARY_LIMIT - 1] + "…"
    summary = summary.replace("|", "\\|")
    return title, summary


def collect() -> tuple[dict[str, list[tuple[str, str, str]]], int, int]:
    groups: dict[str, list[tuple[str, str, str]]] = {}
    total = 0
    titled = 0
    for path in sorted(DOCS.rglob("*.md")):
        rel = path.relative_to(DOCS)
        if rel.name == "INDEX.md":
            continue
        if any(part in SKIP_DIRS for part in rel.parts[:-1]):
            continue
        if rel.parts[0] in SKIP_DIRS:
            continue
        title, summary = parse_doc(path)
        total += 1
        if title != path.stem:
            titled += 1
        group = rel.parts[0] if len(rel.parts) > 1 else "根目录"
        groups.setdefault(group, []).append((rel.as_posix(), title, summary))
    return groups, total, titled


def render(groups: dict[str, list[tuple[str, str, str]]], total: int, titled: int) -> str:
    lines: list[str] = []
    lines.append("# 文档索引")
    lines.append("")
    lines.append("本页由 `python3 scripts/measure/docs-index.py` 从 `docs/` 全量生成，请勿手工编辑；新增、改名或删除文档后重新生成。")
    lines.append("")
    lines.append(f"共 {total} 篇；带一级标题 {titled} 篇（可检索率 {titled * 100 // max(total, 1)}%）。`images/`、`archive/` 不参与索引，历史证据保留在原处。")
    lines.append("")
    lines.append("人工维护的入口页见 [文档中心](README.md) 与 [文档分层规则](documentation-map.md)。")
    lines.append("")

    ordered = sorted(groups.items(), key=lambda kv: (kv[0] != "根目录", kv[0]))
    lines.append("## 目录")
    lines.append("")
    for group, items in ordered:
        anchor = group.replace(" ", "-").lower()
        lines.append(f"- [{group}](#{anchor})（{len(items)}）")
    lines.append("")

    for group, items in ordered:
        lines.append(f"## {group}")
        lines.append("")
        lines.append("| 文档 | 标题 | 摘要 |")
        lines.append("| --- | --- | --- |")
        for rel, title, summary in items:
            lines.append(f"| [{rel}]({rel}) | {title} | {summary} |")
        lines.append("")
    return "\n".join(lines).rstrip() + "\n"


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--check", action="store_true", help="只校验，不写文件；索引落后时退出码 1")
    args = parser.parse_args()

    groups, total, titled = collect()
    content = render(groups, total, titled)

    if args.check:
        current = OUT.read_text(encoding="utf-8") if OUT.exists() else ""
        if current != content:
            print("docs/INDEX.md 已过期：请运行 python3 scripts/measure/docs-index.py", file=sys.stderr)
            return 1
        print(f"docs/INDEX.md 最新（{total} 篇，可检索率 {titled * 100 // max(total, 1)}%）")
        return 0

    OUT.write_text(content, encoding="utf-8")
    print(f"写入 {OUT.relative_to(ROOT)}：{total} 篇，可检索率 {titled * 100 // max(total, 1)}%")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
