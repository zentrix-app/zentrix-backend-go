#!/usr/bin/env python3
"""Checks a pull request description against .github/pull_request_template.md.

Usage: check_pr_description.py --title TITLE --body-file BODY [--files-from LIST] [--advisory]

LIST holds the changed paths, one per line. Exits 1 when something is missing; with --advisory it
prints GitHub warnings and always exits 0. The same file is used in every Zentrix repository.
"""
from __future__ import annotations

import argparse
import re
import sys
from pathlib import Path

PROBLEM = "Vấn đề"
CAUSE = "Nguyên nhân"
SOLUTION = "Giải pháp"
USE_CASES = "Use case"
TRADE_OFFS = "Đánh đổi"
EVIDENCE = "Bằng chứng"
RISKS = "Rủi ro & chưa kiểm tra"

ALL_SECTIONS = (PROBLEM, CAUSE, SOLUTION, USE_CASES, TRADE_OFFS, EVIDENCE, RISKS)
SHORT_SECTIONS = (PROBLEM, SOLUTION, EVIDENCE)
# Any other title, including one without a type, needs every section
SHORT_TYPES = {"chore", "ci", "docs", "build", "test", "style", "refactor", "revert"}

NO_VISUAL_CHANGE = "không đổi giao diện"
UI_FILE = re.compile(r"\.(tsx|css)$")
BACKEND_FILE = re.compile(r"\.(go|sql)$")
TEST_FILE = re.compile(r"(_test\.go|\.(test|spec)\.tsx?)$")

TITLE_TYPE = re.compile(r"^([a-z]+)(\([^)]*\))?!?:")
IMAGE = re.compile(r"!\[[^\]]*\]\([^)\s]+\)|<img\s[^>]*src=", re.IGNORECASE)
TABLE_RULE = re.compile(r"^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?$")


def parse_sections(body: str) -> dict[str, list[str]]:
    """Maps each `## ` heading to its lines, without comments; headings in code blocks are text."""
    text = re.sub(r"<!--.*?-->", "", body.replace("\r\n", "\n"), flags=re.DOTALL)
    sections: dict[str, list[str]] = {}
    current: list[str] | None = None
    in_code = False
    for line in text.split("\n"):
        if line.lstrip().startswith("```"):
            in_code = not in_code
        if not in_code and line.startswith("## "):
            current = sections.setdefault(line[3:].strip().lower(), [])
        elif current is not None:
            current.append(line)
    return sections


def table_rows(lines: list[str]) -> list[str]:
    """Data rows of every table; header, rule and blank rows are left out."""
    rows: list[str] = []
    in_table = False
    for line in map(str.strip, lines):
        if "|" in line and TABLE_RULE.match(line):
            in_table = True
        elif not line.startswith("|"):
            in_table = False
        elif in_table and line.strip("| \t"):
            rows.append(line)
    return rows


def has_content(lines: list[str]) -> bool:
    prose = [s for s in map(str.strip, lines) if s and not s.startswith(("|", "#"))]
    return bool(prose or table_rows(lines))


def find_problems(title: str, body: str, files: list[str]) -> list[str]:
    match = TITLE_TYPE.match(title)
    required = SHORT_SECTIONS if match and match.group(1) in SHORT_TYPES else ALL_SECTIONS
    sections = parse_sections(body)
    problems = [
        f"Mục '## {name}' còn thiếu hoặc để trống."
        for name in required
        if not has_content(sections.get(name.lower(), []))
    ]

    evidence = sections.get(EVIDENCE.lower(), [])
    evidence_text = "\n".join(evidence)
    changed = [path for path in files if not TEST_FILE.search(path)]
    if (
        any(UI_FILE.search(path) for path in changed)
        and not IMAGE.search(evidence_text)
        and NO_VISUAL_CHANGE not in evidence_text.lower()
    ):
        problems.append(
            f"PR sửa giao diện nhưng '## {EVIDENCE}' chưa có ảnh. "
            "Nếu giao diện không đổi, ghi rõ 'Không đổi giao diện' kèm lý do."
        )
    if any(BACKEND_FILE.search(path) for path in changed) and not table_rows(evidence):
        problems.append(f"PR sửa backend nhưng '## {EVIDENCE}' chưa có bảng test case.")
    return problems


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    parser.add_argument("--title", required=True)
    parser.add_argument("--body-file", required=True, type=Path)
    parser.add_argument("--files-from", type=Path)
    parser.add_argument("--advisory", action="store_true")
    args = parser.parse_args()

    files = args.files_from.read_text("utf-8").splitlines() if args.files_from else []
    problems = find_problems(args.title, args.body_file.read_text("utf-8"), files)
    prefix = "::warning title=Mô tả PR::" if args.advisory else "- "
    for problem in problems:
        print(prefix + problem)
    if not problems:
        print("Mô tả PR đủ mục.")
    return 1 if problems and not args.advisory else 0


if __name__ == "__main__":
    sys.exit(main())
