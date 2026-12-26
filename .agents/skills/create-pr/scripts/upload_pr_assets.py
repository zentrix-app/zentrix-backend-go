#!/usr/bin/env python3
"""Uploads screenshots to the `pr-assets` branch and prints their Markdown.

Usage: upload_pr_assets.py IMAGE [IMAGE ...]

Goes through the GitHub API, so the working tree and git hooks are not touched. The branch has no
shared history with the code. Links point at a commit, so later uploads never change them.
"""
from __future__ import annotations

import argparse
import base64
import json
import re
import subprocess
import sys
from pathlib import Path

BRANCH = "pr-assets"
IMAGE_TYPES = {".png", ".jpg", ".jpeg", ".gif", ".webp"}
MAX_BYTES = 5 * 1024 * 1024


def run(*command: str, stdin: str | None = None) -> str:
    return subprocess.run(
        command, input=stdin, stdout=subprocess.PIPE, text=True, check=True
    ).stdout.strip()


def api(path: str, payload: dict | None = None, method: str = "POST") -> dict | list:
    if payload is None:
        return json.loads(run("gh", "api", path))
    return json.loads(
        run("gh", "api", path, "--method", method, "--input", "-", stdin=json.dumps(payload))
    )


def branch_head(repo: str) -> str | None:
    refs = api(f"repos/{repo}/git/matching-refs/heads/{BRANCH}")
    return next((r["object"]["sha"] for r in refs if r["ref"] == f"refs/heads/{BRANCH}"), None)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    parser.add_argument("images", nargs="+", type=Path)
    images = parser.parse_args().images

    for image in images:
        if image.suffix.lower() not in IMAGE_TYPES:
            parser.error(f"{image}: not an image")
        if not image.is_file():
            parser.error(f"{image}: not found")
        if image.stat().st_size > MAX_BYTES:
            parser.error(f"{image}: larger than 5 MB")
    if len({image.name for image in images}) != len(images):
        parser.error("file names must be unique")

    info = json.loads(run("gh", "repo", "view", "--json", "nameWithOwner,visibility"))
    repo = info["nameWithOwner"]
    if info["visibility"] == "PUBLIC":
        print(f"{repo} is public: anyone can open these images.", file=sys.stderr)

    folder = re.sub(r"[^A-Za-z0-9._-]+", "-", run("git", "branch", "--show-current") or "detached")
    entries = []
    for image in images:
        blob = api(
            f"repos/{repo}/git/blobs",
            {"content": base64.b64encode(image.read_bytes()).decode(), "encoding": "base64"},
        )
        name = re.sub(r"[^A-Za-z0-9._-]+", "-", image.name)
        path = f"{folder}/{name}"
        entries.append({"path": path, "mode": "100644", "type": "blob", "sha": blob["sha"]})

    head = branch_head(repo)
    tree_payload: dict = {"tree": entries}
    if head:
        tree_payload["base_tree"] = api(f"repos/{repo}/git/commits/{head}")["tree"]["sha"]
    tree = api(f"repos/{repo}/git/trees", tree_payload)
    commit = api(
        f"repos/{repo}/git/commits",
        {
            "message": f"assets: {folder}",
            "tree": tree["sha"],
            "parents": [head] if head else [],
        },
    )["sha"]
    if head:
        api(f"repos/{repo}/git/refs/heads/{BRANCH}", {"sha": commit}, method="PATCH")
    else:
        api(f"repos/{repo}/git/refs", {"ref": f"refs/heads/{BRANCH}", "sha": commit})

    for image, entry in zip(images, entries):
        url = f"https://github.com/{repo}/blob/{commit}/{entry['path']}?raw=true"
        print(f"![{image.stem}]({url})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
