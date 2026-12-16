#!/usr/bin/env python3
"""Read-only recomputation check for the historical P2 auto_scores.

This script never writes results: it reads ``runs.jsonl`` and the historical
``auto_scores.json`` from the P2 result directories, re-runs the current
``analyze_p2.auto_score`` rules, and reports any difference. It is the offline
regression guard for "old P2 report recomputation is unchanged" after the P4-a
Q6 paging scoring migration (see README.md §10.6).

Notes:
  - ``p2-results/auto_scores.json`` contains the 20 pre1 entries as well (the
    P2 pipeline wrote all raw runs into that file). Those extra ids are allowed
    and are checked separately against ``p2-pre-results``.
  - The P2 pipeline strips the internal ``trace`` key before writing
    auto_scores.json, so the comparison ignores ``trace`` as well.

Usage:
  python -X utf8 tools/contracteval/verify_p2_recompute.py
  python -X utf8 tools/contracteval/verify_p2_recompute.py --p2-results <dir>
"""

from __future__ import annotations

import argparse
import json
import sys
from collections import Counter
from pathlib import Path

TOOL_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(TOOL_DIR))
import analyze_p2  # noqa: E402


def check_dir(run_dir: Path, label: str, allow_pre1_extras: bool) -> tuple[int, int, list[str]]:
    runs_path = run_dir / "runs.jsonl"
    old_path = run_dir / "auto_scores.json"
    if not runs_path.exists() or not old_path.exists():
        return 0, 0, [f"{label}: missing {runs_path.name} or {old_path.name} in {run_dir}"]
    runs = analyze_p2.load_runs(runs_path)
    old = json.loads(old_path.read_text(encoding="utf-8"))
    new: dict[str, dict] = {}
    for r in runs:
        try:
            sc = analyze_p2.auto_score(r)
        except Exception as exc:  # report as a mismatch, do not hide it
            sc = {"question": r.get("question"), "auto_verdict": "error", "checks": {"scoring_error": str(exc)}}
        new[r["run_id"]] = {k: v for k, v in sc.items() if k != "trace"}

    problems: list[str] = []
    mismatches: list[tuple[str, list[str]]] = []
    for rid in sorted(set(new) & set(old)):
        if new[rid] != old[rid]:
            diffs = sorted(k for k in set(new[rid]) | set(old[rid]) if new[rid].get(k) != old[rid].get(k))
            mismatches.append((rid, diffs))
    for rid, diffs in mismatches:
        problems.append(f"{label}: {rid} differs in {', '.join(diffs)}")

    only_old = sorted(set(old) - set(new))
    only_new = sorted(set(new) - set(old))
    for rid in only_new:
        problems.append(f"{label}: {rid} scored but missing from historical auto_scores.json")
    extra_pre1: list[str] = []
    for rid in only_old:
        if allow_pre1_extras and rid.startswith("pre1-"):
            extra_pre1.append(rid)
        else:
            problems.append(f"{label}: {rid} in historical auto_scores.json but not in runs.jsonl")

    q6_paths = Counter(
        sc.get("path") for rid, sc in new.items() if (sc.get("question") == "Q6")
    )
    p4_paths = sorted(p for p in q6_paths if p in ("paging", "single_record_overflow", "paging_error"))
    if p4_paths:
        problems.append(
            f"{label}: old Q6 runs unexpectedly classified as new P4-a paths: "
            + ", ".join(f"{p}={q6_paths[p]}" for p in p4_paths)
        )

    print(
        f"[{label}] runs={len(runs)} historical_entries={len(old)} compared={len(set(new) & set(old))} "
        f"q6_paths={dict(q6_paths)} only_old={len(only_old)} (allowed pre1 extras={len(extra_pre1)}) "
        f"mismatches={len(mismatches)}"
    )
    return len(runs), len(set(new) & set(old)), problems


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--p2-results", default=r"D:\code\saker\.tmp\p2-results")
    ap.add_argument("--p2-pre-results", default=r"D:\code\saker\.tmp\p2-pre-results")
    args = ap.parse_args()
    problems: list[str] = []
    total_runs = total_compared = 0
    for label, d, allow_extra in [
        ("p2-results", Path(args.p2_results), True),
        ("p2-pre-results", Path(args.p2_pre_results), False),
    ]:
        n, c, probs = check_dir(d, label, allow_extra)
        total_runs += n
        total_compared += c
        problems += probs
    print(f"total runs={total_runs} compared={total_compared} problems={len(problems)} (read-only; no files written)")
    for p in problems:
        print("  - " + p)
    return 1 if problems else 0


if __name__ == "__main__":
    raise SystemExit(main())
