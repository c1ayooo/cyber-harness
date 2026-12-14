#!/usr/bin/env python3
"""Merge the ov1 run directory back into p2-results after the retry pass.

The overload batch was run in `p2-results-ov1run/` to avoid concurrent writes
to the same runs.jsonl/meta.json while f1 was still running. This script merges:
  - runs.jsonl records (deduplicated by run_id; last complete record wins)
  - runs/<run_id>.json files
  - meta.json invocations (appended) and retry summary
  - runs_failed_attempts.jsonl
  - console logs
It does not delete the source directory; `--remove-source` removes it after a
successful merge.
"""

from __future__ import annotations

import argparse
import json
import shutil
from pathlib import Path


def load_jsonl(path: Path) -> list[dict]:
    out = []
    if not path.exists():
        return out
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            out.append(json.loads(line))
        except json.JSONDecodeError:
            continue
    return out


def is_infra(r: dict) -> bool:
    return r.get("stop") in {"error", "canceled"} or bool(r.get("timed_out")) or bool(r.get("run_error"))


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--into", default=r"D:\code\saker\.tmp\p2-results")
    ap.add_argument("--source", default=r"D:\code\saker\.tmp\p2-results-ov1run")
    ap.add_argument("--remove-source", action="store_true")
    args = ap.parse_args()
    into = Path(args.into)
    src = Path(args.source)

    target_runs = into / "runs.jsonl"
    tail = load_jsonl(target_runs)
    src_runs = load_jsonl(src / "runs.jsonl")
    by_id = {}
    for r in tail:
        by_id[r.get("run_id")] = r
    added = 0
    for r in src_runs:
        rid = r.get("run_id")
        if rid in by_id:
            raise SystemExit(f"duplicate run_id {rid} in target")
        by_id[rid] = r
        added += 1
    if added:
        with target_runs.open("a", encoding="utf-8") as f:
            for r in src_runs:
                f.write(json.dumps(r, ensure_ascii=False) + "\n")

    (into / "runs").mkdir(exist_ok=True)
    copied = 0
    for p in (src / "runs").glob("*.json"):
        shutil.copy2(p, into / "runs" / p.name)
        copied += 1

    # meta: append invocations and add retry summary.
    meta_p = into / "meta.json"
    meta = json.loads(meta_p.read_text(encoding="utf-8")) if meta_p.exists() else {}
    src_meta_p = src / "meta.json"
    if src_meta_p.exists():
        src_meta = json.loads(src_meta_p.read_text(encoding="utf-8"))
        existing = meta.get("invocations", []) or []
        for inv in src_meta.get("invocations", []) or []:
            existing.append(inv)
        meta["invocations"] = existing
    failed_p = into / "runs_failed_attempts.jsonl"
    src_failed_p = src / "runs_failed_attempts.jsonl"
    if src_failed_p.exists():
        with failed_p.open("a", encoding="utf-8") as f:
            f.write(src_failed_p.read_text(encoding="utf-8"))
    failed = load_jsonl(failed_p)
    final_by_id = {r.get("run_id"): r for r in load_jsonl(target_runs)}
    retry = {
        "failed_attempts": len(failed),
        "attempt_run_ids": [r.get("run_id") for r in failed],
        "causes": {},
        "error_examples": sorted({str(r.get("run_error", ""))[:160] for r in failed if r.get("run_error")}),
        "replaced_by_success": {},
        "replaced": [],
        "still_missing": [],
    }
    for r in failed:
        cause = "timed_out" if r.get("timed_out") else (r.get("stop") or "error")
        retry["causes"][cause] = retry["causes"].get(cause, 0) + 1
        rid = r.get("run_id")
        fin = final_by_id.get(rid)
        if fin and not is_infra(fin):
            retry["replaced"].append(rid)
            retry["replaced_by_success"][rid] = {"stop": fin.get("stop"), "turns": fin.get("turns"), "started_at": fin.get("started_at")}
        else:
            retry["still_missing"].append(rid)
    meta["retry"] = retry
    meta["max_result_size"] = meta.get("max_result_size", 51200)
    meta_p.write_text(json.dumps(meta, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    for name in ["overload-ov1-console.log", "overload-ov1-retry1-console.log"]:
        p = src / name
        if p.exists():
            shutil.copy2(p, into / name)

    print(f"merged {added} runs, copied {copied} run files; failed_attempts={len(failed)} replaced={len(retry['replaced'])} still_missing={retry['still_missing']}")
    if args.remove_source:
        shutil.rmtree(src, ignore_errors=True)
        print(f"removed {src}")


if __name__ == "__main__":
    main()
