#!/usr/bin/env python3
"""Move infrastructure-failed runs out of runs.jsonl before a retry pass.

Infrastructure failure = stop in {error, canceled}, timed_out, or a non-empty
run_error. Model-behaviour stops (stop=stopped, i.e. MaxTurns) are kept and
scored as model results.

Removed records are appended to runs_failed_attempts.jsonl (with the original
run_id, stop, run_error, started_at/ended_at) so the retry history is auditable;
runs/<run_id>.json is deleted so the runner writes a fresh record on retry.

The runner skips run_ids already present in runs.jsonl, so re-running the same
tag/command afterwards executes exactly the removed runs (same seed -> same
schedule).

Usage:
  python -X utf8 retry_clean.py --out D:\\code\\saker\\.tmp\\p2-results
  python -X utf8 retry_clean.py --out <dir> --dry-run
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path

INFRA_STOPS = {"error", "canceled"}


def is_infra(r: dict) -> bool:
    return r.get("stop") in INFRA_STOPS or bool(r.get("timed_out")) or bool(r.get("run_error"))


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", required=True)
    ap.add_argument("--dry-run", action="store_true")
    args = ap.parse_args()
    out = Path(args.out)
    runs_path = out / "runs.jsonl"
    failed_path = out / "runs_failed_attempts.jsonl"
    if not runs_path.exists():
        raise SystemExit(f"missing {runs_path}")
    records: list[dict] = []
    for line in runs_path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            records.append(json.loads(line))
        except json.JSONDecodeError:
            continue
    by_id: dict[str, list[dict]] = {}
    order: list[str] = []
    for r in records:
        rid = r.get("run_id", "")
        if rid not in by_id:
            by_id[rid] = []
            order.append(rid)
        by_id[rid].append(r)
    kept: list[dict] = []
    removed: list[dict] = []
    for rid in order:
        rs = by_id[rid]
        ok = [r for r in rs if not is_infra(r)]
        bad = [r for r in rs if is_infra(r)]
        if ok:
            kept.append(ok[-1])
        removed.extend(bad)
    print(f"records={len(records)} kept={len(kept)} infra_removed={len(removed)}")
    for r in removed:
        print(f"  REMOVE {r.get('run_id')} stop={r.get('stop')} timed_out={r.get('timed_out')} err={str(r.get('run_error', ''))[:110]}")
    if args.dry_run:
        return
    if removed:
        with failed_path.open("a", encoding="utf-8") as f:
            for r in removed:
                f.write(json.dumps(r, ensure_ascii=False) + "\n")
    runs_path.write_text("\n".join(json.dumps(r, ensure_ascii=False) for r in kept) + ("\n" if kept else ""), encoding="utf-8")
    for r in removed:
        rid = r.get("run_id", "")
        p = out / "runs" / f"{rid}.json"
        if p.exists():
            p.unlink()
    print(f"wrote {runs_path} ({len(kept)} runs); backups appended to {failed_path}")


if __name__ == "__main__":
    main()
