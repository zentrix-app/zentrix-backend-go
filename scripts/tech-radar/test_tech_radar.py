#!/usr/bin/env python3
"""Unit tests for Tech Radar collector and analyzer scripts."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import analyze_radar
import collect_context


class TestCollectContext(unittest.TestCase):
    def test_parse_rss_and_atom_feeds(self) -> None:
        atom = """<?xml version="1.0" encoding="utf-8"?>
        <feed xmlns="http://www.w3.org/2005/Atom">
          <entry>
            <title>Go 1.27 Released</title>
            <link href="https://go.dev/blog/go1.27" />
            <updated>2026-10-01T00:00:00Z</updated>
          </entry>
        </feed>"""
        items = collect_context.parse_feed_xml(atom)
        self.assertEqual(len(items), 1)
        self.assertEqual(items[0]["title"], "Go 1.27 Released")
        self.assertEqual(items[0]["link"], "https://go.dev/blog/go1.27")

        rss = """<?xml version="1.0" encoding="utf-8"?>
        <rss version="2.0"><channel>
          <item>
            <title>Actions Cache v5</title>
            <link>https://github.blog/changelog/actions-cache</link>
            <pubDate>Mon, 01 Dec 2026 00:00:00 +0000</pubDate>
          </item>
        </channel></rss>"""
        rss_items = collect_context.parse_feed_xml(rss)
        self.assertEqual(len(rss_items), 1)
        self.assertEqual(rss_items[0]["title"], "Actions Cache v5")

    def test_collect_repo_snapshot_on_real_repo(self) -> None:
        repo_root = Path(__file__).resolve().parents[2]
        snap = collect_context.collect_repo_snapshot(repo_root)
        self.assertTrue(snap["go_work"]["go_version"])
        self.assertIn("services/wallet-svc", snap["go_work"]["modules"])
        self.assertTrue(any(wf["file"] == "ci.yml" for wf in snap["workflows"]))


class TestAnalyzeRadar(unittest.TestCase):
    def test_audit_workflows_detects_unpinned_and_major_upgrade(self) -> None:
        workflows = [
            {
                "file": "ci.yml",
                "actions": [
                    {"action": "actions/checkout", "ref": "v4", "sha_pinned": False},
                    {"action": "actions/setup-go", "ref": "1111111111111111111111111111111111111111", "sha_pinned": True},
                ],
            }
        ]
        releases = {"actions/checkout": {"tag": "v5.0.0", "url": "https://example.com/v5"}}
        audit = analyze_radar.audit_workflows(workflows, releases)
        self.assertEqual(len(audit["unpinned_actions"]), 1)
        self.assertEqual(len(audit["action_upgrades"]), 1)
        self.assertEqual(audit["action_upgrades"][0]["latest"], "v5.0.0")

    def test_render_deterministic_report_end_to_end(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            bundle_path = Path(tmp) / "bundle.json"
            out_path = Path(tmp) / "report.md"
            bundle = {
                "generated_at": "2026-12-12T00:00:00Z",
                "repo_snapshot": {
                    "go_work": {"go_version": "1.27.2", "modules": []},
                    "direct_dependencies": {"github.com/labstack/echo/v4": "v4.13.0"},
                    "workflows": [],
                    "guardrails": {"architecture": "Modular Monolith", "protected_money_paths": ["services/wallet-svc"]},
                },
                "upstream": {
                    "go_releases": [{"version": "go1.27.4", "stable": True}],
                    "github_releases": [
                        {"repo": "labstack/echo", "tag": "v4.13.4", "url": "https://github.com/labstack/echo/releases/tag/v4.13.4"}
                    ],
                    "feeds": [],
                },
            }
            bundle_path.write_text(json.dumps(bundle), encoding="utf-8")
            md, meta = analyze_radar.render_deterministic_report(bundle)
            self.assertIn("v4.13.4", md)
            self.assertEqual(meta["dep_updates"], 1)
            out_path.write_text(md, encoding="utf-8")
            self.assertTrue(out_path.exists())


if __name__ == "__main__":
    unittest.main()
