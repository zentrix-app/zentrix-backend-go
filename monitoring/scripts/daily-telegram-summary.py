#!/usr/bin/env python3
"""Backward-compatible wrapper for daily-ops-summary.py."""

import runpy
from pathlib import Path

if __name__ == "__main__":
    target = Path(__file__).with_name("daily-ops-summary.py")
    runpy.run_path(str(target), run_name="__main__")
