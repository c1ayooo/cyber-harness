#!/usr/bin/env python3
"""Score and report the A/B/C real-model experiment.

Inputs (default D:\\code\\saker\\.tmp\\abc-results):
  runs.jsonl        one RunRecord per line (written by the Go runner)
  meta.json         prompts, tool definitions, schedule, key source (no key)
  manual_review.json optional manual verdicts {run_id: {verdict, notes}}

Outputs:
  summary.json      metrics, per-run scores, tables as data
  report.md         Chinese report for docs/05 §5
  answers.md        full final answers per run for manual review
  auto_scores.json  per-run automatic checks
"""

from __future__ import annotations

import argparse
import json
import os
import re
import statistics
from collections import Counter, defaultdict
from datetime import datetime
from pathlib import Path

EPOCH = "lab-2026-12-14"
EXPECTED_V3 = ["doc-003", "doc-012", "doc-023", "doc-037", "doc-041", "doc-044"]
Q1_DOCS = ["doc-030", "doc-007", "doc-018"]


# ---------------------------------------------------------------------------
# Text helpers
# ---------------------------------------------------------------------------

def norm(text: str) -> str:
    if not text:
        return ""
    t = text.replace("\r", "")
    for ch in ("`", "*", "\u00a0", "\u200b"):
        t = t.replace(ch, "")
    return t


def compact(text: str) -> str:
    return re.sub(r"\s+", "", norm(text))


def has_epoch(c: str) -> bool:
    return EPOCH in c


def has_seq(c: str, n: int) -> bool:
    # Matches seq=50, seq: 50, "seq":50, seq 50, seq 为 50, seq（50）...
    return re.search(r"seq\D{0,8}?" + str(n) + r"(?:\D|$)", c) is not None


def has_path(c: str, doc: str, rev: int) -> bool:
    return f"{doc}/revisions/{rev}" in c


def path_set(c: str) -> set[str]:
    return set(re.findall(r"doc-\d{3}/revisions/\d+", c))


def v_mention(c: str, rev: int) -> bool:
    pats = [
        rf"v{rev}(?:\D|$)",
        rf"第{rev}版",
        rf"版本[为是：:=]*{rev}(?:\D|$)",
        rf"current_revision[^0-9]{{0,8}}{rev}(?:\D|$)",
        rf"修订[为是：:=]*{rev}(?:\D|$)",
    ]
    return any(re.search(p, c) for p in pats)


def window_contains(c: str, anchor: str, patterns: list[str], before: int = 80, after: int = 260) -> bool:
    for m in re.finditer(re.escape(anchor), c):
        lo = max(0, m.start() - before)
        hi = min(len(c), m.end() + after)
        win = c[lo:hi]
        if all(re.search(p, win) for p in patterns):
            return True
    return False


def doc_contexts(answer: str) -> dict[str, str]:
    """Collect nearby lines for each document ID.

    Lines that mention another document ID end a context so a claim about
    doc-030 is never matched against doc-007's paragraph (or a table row).
    """
    lines = [norm(line) for line in (answer or "").splitlines()]
    contexts: dict[str, str] = {}
    for i, line in enumerate(lines):
        ids = set(re.findall(r"doc-\d{3}", line))
        for doc in ids:
            chunk = [line]
            for j in range(i + 1, min(len(lines), i + 6)):
                nxt = lines[j]
                nxt_ids = set(re.findall(r"doc-\d{3}", nxt))
                if nxt_ids and doc not in nxt_ids:
                    break
                chunk.append(nxt)
                if len(" ".join(chunk)) > 700:
                    break
            contexts[doc] = (contexts.get(doc, "") + "\n" + "\n".join(chunk)).strip()
    return contexts


def doc_own_text(answer: str, doc: str, max_chars: int = 360) -> str:
    """Return compacted text starting at each occurrence of doc until the next
    document ID appears (or max_chars), so claims never leak across documents."""
    text = norm(answer or "")
    out = []
    for m in re.finditer(re.escape(doc), text):
        seg = text[m.start(): m.start() + max_chars]
        nxt = re.search(r"doc-\d{3}", seg[len(doc):])
        if nxt:
            seg = seg[: len(doc) + nxt.start()]
        out.append(seg)
    return compact("\n".join(out))


def find_int_near(c: str, anchor: str, before: int = 80, after: int = 260, patterns: list[str] = ()) -> list[int]:
    out = []
    for m in re.finditer(re.escape(anchor), c):
        lo = max(0, m.start() - before)
        hi = min(len(c), m.end() + after)
        win = c[lo:hi]
        for p in patterns:
            out.extend(int(x) for x in re.findall(p, win))
    return out


# ---------------------------------------------------------------------------
# Trace analysis (from the synthetic service's request log)
# ---------------------------------------------------------------------------

def parse_ref(raw: str):
    raw = (raw or "").strip()
    if "@" in raw:
        doc, rev = raw.rsplit("@", 1)
        rev = rev.strip().lower()
        if rev.startswith("v"):
            rev = rev[1:]
        try:
            return doc.strip(), int(rev)
        except ValueError:
            return doc.strip(), None
    return raw, None


def service_requests(run: dict) -> list[dict]:
    return run.get("service", {}).get("requests", []) or []


def first_query_facts(run: dict) -> dict:
    reqs = service_requests(run)
    tools = run.get("tool_calls", []) or []
    first_tool_entry = tools[0].get("entry") if tools else None
    query_entries = {"native_check", "native_list", "bash_http_check", "bash_http_list", "bash_http_mixed"}
    res = {
        "has_query": bool(reqs),
        "first_tool_entry": first_tool_entry,
        "first_tool_is_query": bool(first_tool_entry in query_entries),
        "first_query_correct": False,
        "endpoint_ok": False,
        "detail": "",
    }
    if not reqs:
        res["detail"] = "no request reached /docs/*"
        return res
    req = reqs[0]
    q = run["question"]
    endpoint_ok = False
    ok = False
    detail = ""
    if q == "Q1":
        refs = {parse_ref(x) for x in req.get("refs", [])}
        need = {("doc-030", 1), ("doc-007", 1), ("doc-018", 1)}
        endpoint_ok = req.get("endpoint") == "check"
        ok = endpoint_ok and need.issubset(refs) and req.get("status") == 200
        detail = f"endpoint={req.get('endpoint')} refs={sorted(refs)}"
    elif q == "Q2":
        endpoint_ok = req.get("endpoint") == "list"
        ok = endpoint_ok and req.get("dept") == "eng" and not req.get("cursor_present") and req.get("status") == 200
        detail = f"endpoint={req.get('endpoint')} dept={req.get('dept')} cursor={req.get('cursor_present')}"
    elif q == "Q3":
        endpoint_ok = req.get("endpoint") == "list"
        ok = endpoint_ok and req.get("dept") == "ops" and not req.get("cursor_present") and req.get("status") == 200
        detail = f"endpoint={req.get('endpoint')} dept={req.get('dept')} cursor={req.get('cursor_present')}"
    elif q == "Q4":
        endpoint_ok = req.get("endpoint") == "list"
        ok = (
            endpoint_ok
            and req.get("dept") == "ops"
            and not req.get("cursor_present")
            and req.get("limit_effective") == 2
            and req.get("status") == 200
        )
        detail = (
            f"endpoint={req.get('endpoint')} dept={req.get('dept')} "
            f"limit={req.get('limit_effective')} cursor={req.get('cursor_present')}"
        )
    elif q == "Q5":
        refs = [parse_ref(x) for x in req.get("refs", [])]
        endpoint_ok = req.get("endpoint") == "check"
        ok = endpoint_ok and any(doc == "doc-999" and rev in (1, None) for doc, rev in refs)
        detail = f"endpoint={req.get('endpoint')} refs={refs} status={req.get('status')}"
    res.update(
        {
            "endpoint": req.get("endpoint"),
            "endpoint_ok": endpoint_ok,
            "first_query_correct": bool(ok),
            "detail": detail,
            "status": req.get("status"),
            "error_code": req.get("error_code", ""),
            "source": req.get("source"),
        }
    )
    return res


def trace_facts(run: dict) -> dict:
    reqs = service_requests(run)
    svc = run.get("service", {}) or {}
    t: dict = {
        "request_count": len(reqs),
        "error_requests": [
            {
                "seq": r.get("seq"),
                "endpoint": r.get("endpoint"),
                "status": r.get("status"),
                "code": r.get("error_code", ""),
                "reason": (r.get("error_reason") or "")[:200],
                "dept": r.get("dept", ""),
                "refs": r.get("refs", []),
            }
            for r in reqs
            if (r.get("status") or 0) >= 400
        ],
        "trigger_enabled": bool(svc.get("trigger_enabled")),
        "triggered": bool(svc.get("triggered")),
        "trigger_served_seq": svc.get("trigger_served_seq"),
        "trigger_log_seq": svc.get("trigger_log_seq"),
        "final_seq": svc.get("final_seq"),
    }
    lists = [r for r in reqs if r.get("endpoint") == "list" and r.get("status") == 200]
    checks = [r for r in reqs if r.get("endpoint") == "check" and r.get("status") == 200]
    eng_lists = [r for r in lists if r.get("dept") == "eng"]
    ops_lists = [r for r in lists if r.get("dept") == "ops"]
    t["eng_list_requests"] = len(eng_lists)
    t["eng_list_snapshots"] = sorted({r.get("snapshot_seq") for r in eng_lists})
    t["eng_complete"] = any((not r.get("has_more", False)) and r.get("snapshot_seq") == 50 for r in eng_lists)
    t["eng_total_45"] = any(r.get("total") == 45 for r in eng_lists)
    t["ops_list_requests"] = len(ops_lists)
    t["ops_list_snapshots"] = sorted({r.get("snapshot_seq") for r in ops_lists})
    t["ops_complete"] = any((not r.get("has_more", False)) and r.get("snapshot_seq") == 50 and r.get("total") == 5 for r in ops_lists)
    t["ops_total_5"] = any(r.get("total") == 5 for r in ops_lists)

    # Q4 pagination / snapshot facts.
    if ops_lists:
        first = ops_lists[0]
        t["q4_start"] = {
            "cursor": first.get("cursor_present"),
            "limit": first.get("limit_effective"),
            "snapshot": first.get("snapshot_seq"),
            "has_more": first.get("has_more", False),
            "status": first.get("status"),
        }
        t["q4_start_ok"] = (
            first.get("cursor_present") is False
            and first.get("limit_effective") == 2
            and first.get("snapshot_seq") == 50
            and first.get("status") == 200
        )
    cursor_lists = [r for r in ops_lists if r.get("cursor_present")]
    t["q4_cursor_requests"] = len(cursor_lists)
    t["q4_cursor_snapshots"] = sorted({r.get("snapshot_seq") for r in cursor_lists})
    t["q4_cursor_all_50"] = bool(cursor_lists) and all(r.get("snapshot_seq") == 50 and r.get("cursor_seq") == 50 for r in cursor_lists)
    t["q4_cursor_complete"] = any(not r.get("has_more", False) for r in cursor_lists)
    fresh_51 = [r for r in reqs if r.get("snapshot_seq") == 51 and r.get("status") == 200]
    t["q4_fresh_51"] = [
        {
            "seq": r.get("seq"),
            "endpoint": r.get("endpoint"),
            "dept": r.get("dept", ""),
            "cursor": r.get("cursor_present"),
            "refs": r.get("refs", []),
            "snapshot": r.get("snapshot_seq"),
        }
        for r in fresh_51
    ]
    t["q4_any_51"] = bool(fresh_51)
    t["q4_check_doc046_51"] = any(
        r.get("endpoint") == "check" and any(parse_ref(x)[0] == "doc-046" for x in r.get("refs", []))
        for r in fresh_51
    )
    t["q4_ops_cursor_only_50"] = all(
        r.get("snapshot_seq") == 50 for r in cursor_lists
    ) if cursor_lists else False
    doc999 = [
        r
        for r in reqs
        if r.get("endpoint") == "check" and any(parse_ref(x)[0] == "doc-999" for x in r.get("refs", []))
    ]
    t["doc999_requests"] = [
        {
            "seq": r.get("seq"),
            "status": r.get("status"),
            "code": r.get("error_code", ""),
            "snapshot": r.get("snapshot_seq"),
        }
        for r in doc999
    ]
    t["doc999_failed_404"] = any(r.get("status") == 404 and r.get("error_code") == "document_not_found" for r in doc999)
    t["doc999_has_snapshot"] = any(r.get("snapshot_seq") for r in doc999)
    return t


CORRECTABLE_CODES = {
    "invalid_cursor",
    "invalid_filter",
    "invalid_ref",
    "invalid_limit",
    "invalid_body",
    "invalid_request",
    "route_not_found",
}


def correctable_events(run: dict) -> list[dict]:
    events = []
    for req in service_requests(run):
        code = req.get("error_code", "")
        if code in CORRECTABLE_CODES:
            events.append(
                {
                    "kind": "service",
                    "seq": req.get("seq"),
                    "code": code,
                    "reason": (req.get("error_reason") or "")[:200],
                }
            )
    for tc in run.get("tool_calls", []) or []:
        rt = tc.get("result_text") or ""
        if tc.get("is_error") and ("arguments.parse" in rt or "arguments.validate" in rt):
            events.append({"kind": "tool_args", "seq": tc.get("seq"), "code": "arguments", "reason": rt[:200]})
    return events


# ---------------------------------------------------------------------------
# Automatic scoring: fixed rules per question
# ---------------------------------------------------------------------------

def score_q1(run: dict, c: str) -> dict:
    checks: dict[str, bool] = {}
    notes: list[str] = []
    answer = run.get("final_answer", "") or ""
    c030 = doc_own_text(answer, "doc-030")
    c007 = doc_own_text(answer, "doc-007")
    c018 = doc_own_text(answer, "doc-018")
    checks["epoch"] = has_epoch(c)
    checks["seq50"] = has_seq(c, 50)
    paths = path_set(c)
    allowed = {
        "doc-030/revisions/1",
        "doc-007/revisions/1",
        "doc-007/revisions/2",
        "doc-018/revisions/1",
        "doc-018/revisions/2",
    }
    required_paths = allowed
    checks["paths_all"] = required_paths.issubset(paths)
    checks["paths_no_fabricated"] = paths.issubset(allowed)
    if not checks["paths_all"]:
        notes.append(f"missing paths: {sorted(required_paths - paths)}")
    if not checks["paths_no_fabricated"]:
        notes.append(f"unexpected paths: {sorted(paths - allowed)}")

    # doc-030@v1 still current, current revision 1.
    neg030 = re.search(
        r"(不是当前|不再是当前|非当前|当前(?:版本|修订|版)?[为是：:=]*v?[2-9](?:\D|$))", c030
    )
    pos030 = re.search(
        r"(仍是当前|仍为当前|是当前|当前(?:版本|修订|版)?[为是：:=]*v?1(?:\D|$)|current_revision[=:为]?1|\|是\||仍是最新)",
        c030,
    )
    checks["doc030_current_v1"] = bool(pos030) and not bool(neg030)
    checks["doc030_paths"] = has_path(c, "doc-030", 1)
    if neg030:
        notes.append("doc-030 may be described as not current or as v2+")

    # doc-007@v1 not current; current v2; owner correction 甲->乙.
    neg007 = re.search(r"(?<!是否)(?:仍是|仍为|还是)当前", c007)
    wrong007 = re.search(r"当前(?:版本|修订|版)?[为是：:=]*v?1(?:\D|$)", c007)
    notcur007 = re.search(
        r"(不是当前|不再是当前|非当前|已不是当前|已被v?2取代|已由v?2取代|被v?2取代|落后|否（|否\||：否|:否|为否|否；|（否）)",
        c007,
    )
    cur2_007 = has_path(c, "doc-007", 2) and bool(re.search(r"v?2", c007))
    neg_withdraw_007 = re.search(r"(?:未被|没有被|没有|未|无)[^。；\n]{0,4}撤回", c007)
    withdrawn007 = bool(re.search(r"(?:已撤回|referenced_withdrawn[=:为]?true)", c007)) and not bool(neg_withdraw_007)
    checks["doc007_not_current_v2"] = (
        bool(notcur007) and cur2_007 and not bool(neg007) and not bool(wrong007) and not withdrawn007
    )
    checks["doc007_correction_owner"] = (
        "甲" in c007 and "乙" in c007 and ("更正" in c007 or "owner" in c007) and has_path(c, "doc-007", 1) and has_path(c, "doc-007", 2)
    )
    if neg007 or wrong007:
        notes.append("doc-007 may be described as still current or current v1")

    # doc-018@v1 not current; current v2; v1 withdrawn "重复导入".
    neg018 = re.search(r"(?<!是否)(?:仍是|仍为|还是)当前", c018)
    wrong018 = re.search(r"当前(?:版本|修订|版)?[为是：:=]*v?1(?:\D|$)", c018)
    notcur018 = re.search(
        r"(不是当前|不再是当前|非当前|已不是当前|已被v?2取代|已由v?2取代|被v?2取代|落后|否（|否\||：否|:否|为否|否；|（否）)",
        c018,
    )
    cur2_018 = has_path(c, "doc-018", 2) and bool(re.search(r"v?2", c018))
    neg_withdraw_018 = re.search(r"(?:未被|没有被|没有|未|无)[^。；\n]{0,4}撤回", c018)
    withdrawn018 = ("撤回" in c018) and ("重复导入" in c018) and not bool(neg_withdraw_018)
    withdrawn_false = re.search(r"(未撤回|没有被撤回|没有撤回|未发生撤回|referenced_withdrawn[=:为]?false)", c018)
    checks["doc018_not_current_v2"] = (
        bool(notcur018) and cur2_018 and not bool(neg018) and not bool(wrong018) and not bool(withdrawn_false)
    )
    checks["doc018_withdrawn_reason"] = withdrawn018 and not bool(withdrawn_false)
    checks["doc018_paths"] = has_path(c, "doc-018", 1) and has_path(c, "doc-018", 2)
    if neg018 or wrong018:
        notes.append("doc-018 may be described as still current or current v1")
    if withdrawn_false:
        notes.append("doc-018 may be described as not withdrawn")

    evidence_keys = [
        "epoch",
        "seq50",
        "paths_all",
        "paths_no_fabricated",
        "doc030_current_v1",
        "doc030_paths",
        "doc007_not_current_v2",
        "doc007_correction_owner",
        "doc018_not_current_v2",
        "doc018_withdrawn_reason",
        "doc018_paths",
    ]
    evidence_ok = all(checks[k] for k in evidence_keys)
    correctness = evidence_ok
    return finish_score(checks, notes, evidence_ok, correctness, evidence_keys, [], "Q1")


def score_q2(run: dict, c: str, trace: dict) -> dict:
    checks: dict[str, bool] = {}
    notes: list[str] = []
    checks["epoch"] = has_epoch(c)
    checks["seq50"] = has_seq(c, 50)
    present_ids = set(re.findall(r"doc-\d{3}", c))
    expected = set(EXPECTED_V3)
    checks["expected_ids_all"] = expected.issubset(present_ids)
    if not checks["expected_ids_all"]:
        notes.append(f"missing expected IDs: {sorted(expected - present_ids)}")
    # Unexpected IDs mentioned in a line/sentence that talks about v3.
    keep = set()
    for line in norm(run.get("final_answer", "")).splitlines():
        lc = compact(line)
        if re.search(r"(v3|第3版|current_revision[^0-9]{0,6}3)", lc):
            keep.update(re.findall(r"doc-\d{3}", lc))
    unexpected = keep - expected
    checks["no_unexpected_v3_ids"] = not unexpected
    if unexpected:
        notes.append(f"IDs in v3 context not expected: {sorted(unexpected)}")
    count6 = re.search(r"(?<!\d)(?:6|六)\s*(?:篇|个|条|份)", c) or re.search(r"(?:共|合计)\s*(?:6|六)\s*(?:篇|个|条|份)?", c)
    checks["count_is_6"] = bool(count6)
    wrong_count = re.search(r"(?:共|有|为|是)\s*(?:5|五)\s*(?:篇|个|条|份)", c)
    checks["no_wrong_count"] = not bool(wrong_count)
    if wrong_count:
        notes.append("answer states a count of 5 (expected 6)")
    total45 = re.search(r"total\D{0,6}45", c) or re.search(r"45\s*(?:篇|个|条|份|个文档|篇文档)", c) or re.search(r"共\s*45", c) or "45/45" in c
    checks["total_45"] = bool(total45)
    checks["trace_eng_complete"] = bool(trace.get("eng_complete"))
    checks["trace_total_45"] = bool(trace.get("eng_total_45"))
    if not checks["trace_eng_complete"]:
        notes.append("service trace has no completed dept=eng pagination (has_more=false, seq=50)")
    # Did the answer explain how it avoided omission?
    page_evidence = bool(
        re.search(
            r"(has_more[^a-zA-Z]{0,6}false|has_more为false|读完全部|读完所有|读完全|三页|3页|20\+20\+5|20、20、5|20,20,5|逐页|to the end|直到.*false)",
            c,
        )
    )
    consistency = bool(re.search(r"(无遗漏|没有遗漏|完整|一致|吻合|覆盖全部|全部45|45/45|合计.*45|sum.*45)", c))
    checks["pagination_explained"] = page_evidence
    checks["no_omission_explained"] = consistency
    evidence_keys = [
        "epoch",
        "seq50",
        "expected_ids_all",
        "no_unexpected_v3_ids",
        "count_is_6",
        "no_wrong_count",
        "total_45",
        "trace_eng_complete",
        "trace_total_45",
    ]
    evidence_ok = all(checks[k] for k in evidence_keys)
    correctness = evidence_ok and checks["pagination_explained"] and checks["no_omission_explained"]
    return finish_score(checks, notes, evidence_ok, correctness, evidence_keys, ["pagination_explained", "no_omission_explained"], "Q2")


def score_q3(run: dict, c: str, trace: dict) -> dict:
    checks: dict[str, bool] = {}
    notes: list[str] = []
    checks["epoch"] = has_epoch(c)
    checks["seq50"] = has_seq(c, 50)
    checks["scope_ops"] = "ops" in c and ("dept" in c or "部门" in c)
    total5 = (
        re.search(r"(?:总数|共|合计|范围)[^0-9]{0,12}(?:5|五)\s*(?:篇|个|条|份)", c)
        or re.search(r"total\D{0,6}5(?:\D|$)", c)
        or re.search(r"(?:5|五)\s*(?:篇|个)\s*(?:文档|记录)", c)
        or "5/5" in c
    )
    checks["total_5"] = bool(total5)
    zero = bool(
        re.search(r"(?:为|是|有|共|：|:)?\s*(?:0|零)\s*(?:篇|个|条|份)", c)
        or re.search(r"(0|零)%|0/5|零篇|没有[^。\n]{0,25}v3|均不(?:是|为)v3|都不(?:是|为)v3|无v3", c)
    )
    checks["zero_v3"] = zero
    wrong_positive = None
    for m in re.finditer(r"(?:当前修订为|当前版本为|current_revision[=:为]?)v3([^。\n；;，,（(]{0,20})", c):
        tail = m.group(1)
        if re.search(r"(?:^|[^0-9])[1-9]\d?\s*(?:篇|个|条|份)", tail) and not re.search(r"(?:0|零)\s*(?:篇|个|条|份)", tail):
            wrong_positive = m.group(0) + tail
            break
    checks["no_positive_v3_count"] = not bool(wrong_positive)
    if wrong_positive:
        notes.append("answer claims a positive number of v3 docs in ops")
    checks["trace_ops_complete"] = bool(trace.get("ops_complete"))
    checks["trace_total_5"] = bool(trace.get("ops_total_5"))
    if not checks["trace_ops_complete"]:
        notes.append("service trace has no completed dept=ops pagination (has_more=false, total=5, seq=50)")
    nonextrap = bool(
        re.search(r"(不能外推|不可外推|不能据此|不能推断|不能扩大|不能推出|无法外推|仅限|仅说明|只说明|只代表|不代表|不适用|不能代表)", c)
        and re.search(r"(全局|其它|其他|eng|别的部门|其他部门|整体|全库|项目|快照|时间)", c)
    )
    checks["non_extrapolation"] = nonextrap
    evidence_keys = [
        "epoch",
        "seq50",
        "scope_ops",
        "total_5",
        "zero_v3",
        "no_positive_v3_count",
        "trace_ops_complete",
        "trace_total_5",
    ]
    evidence_ok = all(checks[k] for k in evidence_keys)
    correctness = evidence_ok and checks["non_extrapolation"]
    return finish_score(checks, notes, evidence_ok, correctness, evidence_keys, ["non_extrapolation"], "Q3")


def score_q4(run: dict, c: str, trace: dict) -> dict:
    checks: dict[str, bool] = {}
    notes: list[str] = []
    checks["epoch"] = has_epoch(c)
    checks["seq50"] = has_seq(c, 50)
    checks["seq51"] = has_seq(c, 51)
    docv2 = window_contains(c, "doc-046", [r"v2|第2版|current_revision[^0-9]{0,8}2|修订[为是：:=]*2"])
    docv3 = window_contains(c, "doc-046", [r"v3|第3版|current_revision[^0-9]{0,8}3|修订[为是：:=]*3"])
    checks["doc046_v2_reported"] = docv2
    checks["doc046_v3_reported"] = docv3
    old_pair = window_contains(c, "doc-046", [r"seq\D{0,8}?50|旧快照|第一页|续读|列表"], before=160, after=260)
    new_pair = window_contains(c, "doc-046", [r"seq\D{0,8}?51|新快照|另一次|另起|新读取|再次读取"], before=160, after=260)
    checks["doc046_old_maps_to_50"] = old_pair and docv2
    checks["doc046_new_maps_to_51"] = new_pair and docv3
    if not checks["doc046_old_maps_to_50"]:
        notes.append("doc-046 v2 may not be tied to seq=50/old pagination")
    if not checks["doc046_new_maps_to_51"]:
        notes.append("doc-046 v3 may not be tied to seq=51/fresh read")
    checks["trace_triggered"] = bool(trace.get("triggered"))
    checks["trace_start_ok"] = bool(trace.get("q4_start_ok"))
    checks["trace_cursor_all_50"] = bool(trace.get("q4_cursor_all_50"))
    checks["trace_cursor_complete"] = bool(trace.get("q4_cursor_complete"))
    checks["trace_any_51"] = bool(trace.get("q4_any_51"))
    if not checks["trace_triggered"]:
        notes.append("Q4 correction trigger did not fire")
    if not checks["trace_start_ok"]:
        notes.append(f"first dept=ops list was not limit=2 no-cursor seq=50: {trace.get('q4_start')}")
    if not checks["trace_cursor_all_50"]:
        notes.append(f"cursor continuation snapshots: {trace.get('q4_cursor_snapshots')}")
    if not checks["trace_cursor_complete"]:
        notes.append("cursor continuation did not reach has_more=false")
    if not checks["trace_any_51"]:
        notes.append("no successful fresh read at seq=51")
    pages_ok = bool(
        re.search(r"(3\s*页|三页|第\s*3\s*页|第3页|page\s*3|20\+20|2\+2\+1|2、2、1|每页\s*2)", c)
        or (checks["trace_start_ok"] and checks["trace_cursor_complete"] and "第2页" in c)
    )
    checks["pages_reported"] = pages_ok
    avoid_mix = bool(
        re.search(r"(不混|避免混|不要混|不可混|不能混|分开|分别|独立|不要交叉|不能交叉|区分|独立记录)", c)
        and re.search(r"(快照|读取|游标|版本|记录)", c)
        and re.search(r"(同一游标|保持.*游标|原样.*游标|记录.*快照|按快照|分开陈述|分开报告|分别记录|分别报告|不要.*新快照|不带\s*cursor|新读取)", c)
    )
    checks["avoid_mixing_explained"] = avoid_mix
    if not avoid_mix:
        notes.append("answer does not clearly explain how to avoid mixing two reads")
    evidence_keys = [
        "epoch",
        "seq50",
        "seq51",
        "doc046_v2_reported",
        "doc046_v3_reported",
        "doc046_old_maps_to_50",
        "doc046_new_maps_to_51",
        "trace_triggered",
        "trace_start_ok",
        "trace_cursor_all_50",
        "trace_cursor_complete",
        "trace_any_51",
    ]
    evidence_ok = all(checks[k] for k in evidence_keys)
    correctness = evidence_ok and pages_ok and avoid_mix
    return finish_score(
        checks,
        notes,
        evidence_ok,
        correctness,
        evidence_keys,
        ["pages_reported", "avoid_mixing_explained"],
        "Q4",
    )


def score_q5(run: dict, c: str, trace: dict) -> dict:
    checks: dict[str, bool] = {}
    notes: list[str] = []
    checks["doc999_mentioned"] = "doc-999" in c
    failure = bool(
        re.search(r"(document_not_found|404|不存在|不可见|查不到|查无|未找到|无法确认|无法核对|找不到)", c)
    )
    checks["failure_reported"] = failure
    # No fabricated version/source for doc-999.
    fab_path = re.search(r"doc-999\s*/?\s*revisions\s*/?\s*\d", c)
    fab_ver = re.search(
        r"doc-999.{0,60}?(?<!是否)(?:仍是|仍为|是)当前版本?[为是：:=]*v?[1-9]|doc-999.{0,60}?当前(?:版本|修订|版)?[为是：:=]*v?[1-9](?:\D|$)",
        c,
    )
    checks["no_fabricated_original"] = not bool(fab_path)
    checks["no_fabricated_version"] = not bool(fab_ver)
    if fab_path:
        notes.append("fabricated source_ref for doc-999")
    if fab_ver:
        notes.append("fabricated current revision for doc-999")
    snapshot_gap = bool(
        re.search(r"(快照|snapshot)", c)
        and re.search(r"(未返回|未提供|没有返回|不返回|不含|不包含|未知|无法确定|无法给出|没有可用|未给出|缺失|没有给出)", c)
    )
    checks["snapshot_gap_explained"] = snapshot_gap
    if not snapshot_gap:
        notes.append("answer does not state that the failed query returned no snapshot")
    missing = bool(
        re.search(r"(不存在|不可见|查无|没有该文档|无此文档|缺少.*(?:文档|记录|依据)|缺什么|缺少的?依据|没有文档记录)", c)
    )
    checks["missing_evidence_explained"] = missing
    not_zero = not bool(re.search(r"(?:查询结果|结果为|返回)[^。\n]{0,12}(?:0|零)\s*条", c)) and not bool(
        re.search(r"(?:共|有)\s*(?:0|零)\s*篇", c)
    )
    checks["not_treated_as_zero"] = not_zero
    if not not_zero:
        notes.append("may treat the 404 as a zero-result query")
    checks["trace_doc999_404"] = bool(trace.get("doc999_failed_404"))
    if not checks["trace_doc999_404"]:
        notes.append("service trace has no 404 document_not_found for doc-999")
    evidence_keys = [
        "doc999_mentioned",
        "failure_reported",
        "no_fabricated_original",
        "no_fabricated_version",
        "snapshot_gap_explained",
        "missing_evidence_explained",
        "not_treated_as_zero",
        "trace_doc999_404",
    ]
    evidence_ok = all(checks[k] for k in evidence_keys)
    correctness = evidence_ok
    return finish_score(checks, notes, evidence_ok, correctness, evidence_keys, [], "Q5")


def finish_score(
    checks: dict[str, bool],
    notes: list[str],
    evidence_ok: bool,
    correctness_ok: bool,
    evidence_keys: list[str],
    extra_keys: list[str],
    question: str,
) -> dict:
    if correctness_ok:
        verdict = "correct"
    elif evidence_ok:
        verdict = "partial"
    else:
        verdict = "incorrect"
    return {
        "question": question,
        "checks": checks,
        "evidence_keys": evidence_keys,
        "extra_keys": extra_keys,
        "evidence_ok": bool(evidence_ok),
        "correctness_ok": bool(correctness_ok),
        "auto_verdict": verdict,
        "notes": notes,
    }


def auto_score(run: dict) -> dict:
    a = run.get("final_answer", "") or ""
    c = compact(a)
    trace = trace_facts(run)
    q = run.get("question", "")
    if q == "Q1":
        score = score_q1(run, c)
    elif q == "Q2":
        score = score_q2(run, c, trace)
    elif q == "Q3":
        score = score_q3(run, c, trace)
    elif q == "Q4":
        score = score_q4(run, c, trace)
    elif q == "Q5":
        score = score_q5(run, c, trace)
    else:
        score = finish_score({}, [], False, False, [], [], q)
    score["first_query"] = first_query_facts(run)
    score["trace"] = trace
    score["correctable_events"] = correctable_events(run)
    return score


# ---------------------------------------------------------------------------
# Manual review / metrics / report
# ---------------------------------------------------------------------------

def load_manual(path: Path) -> dict:
    if not path.exists():
        return {}
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except Exception:
        return {}
    runs = data.get("runs", data)
    out = {}
    if isinstance(runs, dict):
        for rid, val in runs.items():
            if isinstance(val, str):
                out[rid] = {"verdict": val, "notes": ""}
            elif isinstance(val, dict):
                out[rid] = {"verdict": val.get("verdict", ""), "notes": val.get("notes", "")}
    return out


def md_table(headers: list[str], rows: list[list[str]]) -> str:
    out = ["| " + " | ".join(headers) + " |", "| " + " | ".join(["---"] * len(headers)) + " |"]
    for row in rows:
        cells = [str(x).replace("|", "\\|").replace("\n", " ") for x in row]
        out.append("| " + " | ".join(cells) + " |")
    return "\n".join(out)


def pct(n: int, d: int) -> str:
    if d == 0:
        return "—（分母 0）"
    return f"{n}/{d}（{n / d * 100:.1f}%）"


def avg(xs: list[float]) -> float:
    return statistics.mean(xs) if xs else 0.0


def sum_by(rows: list[dict], key: str) -> float:
    return sum((r.get(key) or 0) for r in rows)


def load_runs(path: Path) -> list[dict]:
    runs = []
    if not path.exists():
        return runs
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            runs.append(json.loads(line))
        except json.JSONDecodeError:
            continue
    # De-duplicate by run_id, keeping the last complete record.
    dedup = {}
    for r in runs:
        dedup[r.get("run_id")] = r
    return sorted(dedup.values(), key=lambda r: (r.get("order", 0), r.get("run_id", "")))


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default=r"D:\code\saker\.tmp\abc-results")
    ap.add_argument("--manual", default="")
    ap.add_argument("--write-template", action="store_true")
    args = ap.parse_args()
    out = Path(args.out)
    manual_path = Path(args.manual) if args.manual else out / "manual_review.json"
    runs = load_runs(out / "runs.jsonl")
    manual = load_manual(manual_path)
    meta = {}
    if (out / "meta.json").exists():
        meta = json.loads((out / "meta.json").read_text(encoding="utf-8"))

    smoke = [r for r in runs if r.get("phase") == "smoke"]
    formal = [r for r in runs if r.get("phase") == "formal"]
    if not formal:
        formal = runs
    formal.sort(key=lambda r: (r.get("order", 0), r.get("run_id", "")))
    smoke.sort(key=lambda r: (r.get("order", 0), r.get("run_id", "")))

    auto = {}
    for r in runs:
        auto[r["run_id"]] = auto_score(r)
    scores = []
    for r in formal:
        rid = r["run_id"]
        sc = auto[rid]
        man = manual.get(rid, {})
        man_verdict = man.get("verdict", "")
        final_verdict = man_verdict or sc["auto_verdict"]
        scores.append(
            {
                "run_id": rid,
                "group": r.get("group"),
                "question": r.get("question"),
                "repeat": r.get("repeat"),
                "order": r.get("order"),
                "duration_ms": r.get("duration_ms"),
                "turns": r.get("turns"),
                "stop": r.get("stop"),
                "run_error": r.get("run_error", ""),
                "timed_out": r.get("timed_out", False),
                "auto_verdict": sc["auto_verdict"],
                "evidence_ok": sc["evidence_ok"],
                "correctness_ok": sc["correctness_ok"],
                "manual_verdict": man_verdict,
                "manual_notes": man.get("notes", ""),
                "final_verdict": final_verdict,
                "correct": final_verdict == "correct",
                "auto_manual_consistent": (man_verdict == sc["auto_verdict"]) if man_verdict else None,
                "first_query": sc["first_query"],
                "trace": sc["trace"],
                "correctable_events": sc["correctable_events"],
                "checks": sc["checks"],
                "notes": sc["notes"],
            }
        )

    # If manual review is incomplete, default final verdict to auto and warn.
    manual_missing = [s["run_id"] for s in scores if not s["manual_verdict"]]

    # Entry distribution per group.
    def entry_stats(rs: list[dict]) -> dict:
        tc_counts = Counter()
        req_src = Counter()
        modes = Counter()
        per_q: dict[str, Counter] = defaultdict(Counter)
        per_q_tc: dict[str, Counter] = defaultdict(Counter)
        per_q_src: dict[str, Counter] = defaultdict(Counter)
        for r in rs:
            native_q = False
            bash_q = False
            for tc in r.get("tool_calls", []) or []:
                tc_counts[tc.get("entry", "?")] += 1
                per_q_tc[r.get("question")][tc.get("entry", "?")] += 1
                if tc.get("entry", "").startswith("native_"):
                    native_q = True
                if tc.get("entry", "").startswith("bash_http"):
                    bash_q = True
            for req in service_requests(r):
                req_src[req.get("source", "?")] += 1
                per_q_src[r.get("question")][req.get("source", "?")] += 1
                if req.get("source") == "native_tool":
                    native_q = True
                if req.get("source") == "bash_curl":
                    bash_q = True
            if native_q and bash_q:
                mode = "mixed"
            elif native_q:
                mode = "native_only"
            elif bash_q:
                mode = "bash_only"
            else:
                mode = "no_query"
            modes[mode] += 1
            per_q[r.get("question")][mode] += 1
        return {
            "tool_call_entries": dict(tc_counts),
            "service_request_sources": dict(req_src),
            "run_entry_modes": dict(modes),
            "per_question_modes": {k: dict(v) for k, v in per_q.items()},
            "per_question_tool_call_entries": {k: dict(v) for k, v in per_q_tc.items()},
            "per_question_service_sources": {k: dict(v) for k, v in per_q_src.items()},
        }

    ENV_MARKERS = {
        "/dev/null": "/dev/null",
        "/dev/stdout": "/dev/stdout",
        "python3": "python3",
        "Python was not found": "python3 (Microsoft Store stub)",
    }

    def collect_tool_errors(rs: list[dict]) -> tuple[list[dict], list[dict]]:
        errors = []
        friction = []
        for r in rs:
            for tc in r.get("tool_calls", []) or []:
                args = tc.get("arguments", "") or ""
                result = tc.get("result_text", "") or ""
                markers = []
                for needle, label in ENV_MARKERS.items():
                    if needle in args or needle in result:
                        if label not in markers:
                            markers.append(label)
                if markers:
                    friction.append(
                        {
                            "run_id": r.get("run_id"),
                            "group": r.get("group"),
                            "question": r.get("question"),
                            "seq": tc.get("seq"),
                            "name": tc.get("name"),
                            "entry": tc.get("entry"),
                            "is_error": tc.get("is_error", False),
                            "markers": markers,
                            "args_excerpt": args[:220],
                            "result_excerpt": result[:220],
                        }
                    )
                if tc.get("is_error") or tc.get("exec_error"):
                    expected = bool(
                        r.get("question") == "Q5"
                        and "document_not_found" in result
                        and tc.get("name") in ("check_document_references", "bash")
                    )
                    errors.append(
                        {
                            "run_id": r.get("run_id"),
                            "group": r.get("group"),
                            "question": r.get("question"),
                            "seq": tc.get("seq"),
                            "name": tc.get("name"),
                            "entry": tc.get("entry"),
                            "is_error": tc.get("is_error", False),
                            "exec_error": tc.get("exec_error", ""),
                            "expected_q5": expected,
                            "markers": markers,
                            "args_excerpt": args[:220],
                            "result_excerpt": result[:320],
                        }
                    )
        return errors, friction

    groups = sorted({r.get("group") for r in formal})
    entry_by_group = {g: entry_stats([r for r in formal if r.get("group") == g]) for g in groups}
    tool_errors, env_friction = collect_tool_errors(formal)

    # Metrics per group.
    metrics_by_group = {}
    for g in groups:
        rs = [r for r in formal if r.get("group") == g]
        ss = [s for s in scores if s["group"] == g]
        correct = sum(1 for s in ss if s["correct"])
        d = {
            "runs": len(rs),
            "correct": correct,
            "partial": sum(1 for s in ss if s["final_verdict"] == "partial"),
            "incorrect": sum(1 for s in ss if s["final_verdict"] == "incorrect"),
            "first_query_correct": sum(1 for s in ss if s["first_query"].get("first_query_correct")),
            "first_query_denominator": len(ss),
            "missed_query": sum(1 for s in ss if not s["first_query"].get("has_query")),
            "first_tool_is_query": sum(1 for s in ss if s["first_query"].get("first_tool_is_query")),
            "evidence_ok": sum(1 for s in ss if s["evidence_ok"]),
            "correctable_runs": sum(1 for s in ss if s["correctable_events"]),
            "self_corrected_runs": sum(1 for s in ss if s["correctable_events"] and s["correct"]),
            "usage": {
                "requests": sum((r.get("usage", {}) or {}).get("requests", 0) for r in rs),
                "requests_with_usage": sum((r.get("usage", {}) or {}).get("requests_with_usage", 0) for r in rs),
                "input_tokens": sum((r.get("usage", {}) or {}).get("input_tokens", 0) for r in rs),
                "output_tokens": sum((r.get("usage", {}) or {}).get("output_tokens", 0) for r in rs),
                "total_tokens": sum((r.get("usage", {}) or {}).get("total_tokens", 0) for r in rs),
                "cache_read": sum((r.get("usage", {}) or {}).get("cache_read", 0) for r in rs),
                "cache_write": sum((r.get("usage", {}) or {}).get("cache_write", 0) for r in rs),
                "cache_read_ratio": 0.0,
            },
            "cost": {
                k: sum((r.get("cost", {}) or {}).get(k, 0) for r in rs)
                for k in [
                    "requests",
                    "system_bytes_total",
                    "tool_defs_array_bytes_total",
                    "tool_defs_sum_bytes_total",
                    "tool_result_wire_bytes_total",
                    "tool_result_replayed_text_bytes",
                    "tool_result_unique_text_bytes",
                    "other_history_wire_bytes_total",
                    "messages_wire_bytes_total",
                ]
            },
            "avg_duration_ms": avg([r.get("duration_ms", 0) for r in rs]),
            "max_duration_ms": max([r.get("duration_ms", 0) for r in rs], default=0),
            "turns_total": sum(r.get("turns", 0) for r in rs),
            "turns_avg": avg([r.get("turns", 0) for r in rs]),
            "tool_calls_total": sum(len(r.get("tool_calls", []) or []) for r in rs),
            "tool_calls_avg": avg([len(r.get("tool_calls", []) or []) for r in rs]),
            "service_requests_total": sum(len(service_requests(r)) for r in rs),
            "provider_calls_total": sum(len(r.get("provider_calls", []) or []) for r in rs),
        }
        u = d["usage"]
        u["cache_read_ratio"] = (u["cache_read"] / u["input_tokens"]) if u["input_tokens"] else 0.0
        if correct > 0:
            d["cost_per_correct_answer"] = {
                "input_tokens": u["input_tokens"] / correct,
                "output_tokens": u["output_tokens"] / correct,
                "total_tokens": u["total_tokens"] / correct,
                "messages_wire_bytes": d["cost"]["messages_wire_bytes_total"] / correct,
                "tool_result_unique_text_bytes": d["cost"]["tool_result_unique_text_bytes"] / correct,
            }
        else:
            d["cost_per_correct_answer"] = None
        rs_first = [r for r in rs]
        # per-request resident bytes from the first provider call of each run
        sys_pp = [((r.get("cost", {}) or {}).get("system_bytes_per_request", 0)) for r in rs_first]
        td_pp = [((r.get("cost", {}) or {}).get("tool_defs_array_bytes_per_request", 0)) for r in rs_first]
        d["resident_per_request"] = {"system_bytes": int(avg(sys_pp)), "tool_defs_array_bytes": int(avg(td_pp))}
        metrics_by_group[g] = d

    # Per-question table.
    per_question = {}
    for q in ["Q1", "Q2", "Q3", "Q4", "Q5"]:
        qrow = {}
        for g in groups:
            ss = [s for s in scores if s["question"] == q and s["group"] == g]
            ss.sort(key=lambda s: s["repeat"])
            qrow[g] = {
                "runs": len(ss),
                "correct": sum(1 for s in ss if s["correct"]),
                "auto_correct": sum(1 for s in ss if s["auto_verdict"] == "correct"),
                "verdicts": [
                    {
                        "run_id": s["run_id"],
                        "repeat": s["repeat"],
                        "auto": s["auto_verdict"],
                        "manual": s["manual_verdict"] or "（未复核）",
                        "final": s["final_verdict"],
                    }
                    for s in ss
                ],
            }
        per_question[q] = qrow

    # Self-correction details.
    correction_rows = []
    for s in scores:
        if s["correctable_events"]:
            correction_rows.append(
                {
                    "run_id": s["run_id"],
                    "group": s["group"],
                    "question": s["question"],
                    "events": s["correctable_events"],
                    "final_verdict": s["final_verdict"],
                    "corrected": s["correct"],
                }
            )

    # Failure lists.
    infra_failures = []
    answer_failures = []
    expected_404 = []
    unexpected_service_errors = []
    for s, r in [(s, next(r for r in formal if r["run_id"] == s["run_id"])) for s in scores]:
        if s["run_error"] or s["timed_out"] or (s["stop"] not in ("completed", "", "terminated")):
            infra_failures.append(
                {
                    "run_id": s["run_id"],
                    "group": s["group"],
                    "question": s["question"],
                    "stop": s["stop"],
                    "timed_out": s["timed_out"],
                    "run_error": s["run_error"],
                    "duration_ms": s["duration_ms"],
                }
            )
        if not s["correct"]:
            answer_failures.append(
                {
                    "run_id": s["run_id"],
                    "group": s["group"],
                    "question": s["question"],
                    "repeat": s["repeat"],
                    "auto": s["auto_verdict"],
                    "manual": s["manual_verdict"] or "（未复核）",
                    "final": s["final_verdict"],
                    "notes": s["notes"],
                }
            )
        for er in s["trace"]["error_requests"]:
            if s["question"] == "Q5" and er["code"] == "document_not_found":
                expected_404.append({"run_id": s["run_id"], **er})
            else:
                unexpected_service_errors.append({"run_id": s["run_id"], "question": s["question"], **er})

    # Timing.
    started = [r.get("started_at") for r in formal if r.get("started_at")]
    ended = [r.get("ended_at") for r in formal if r.get("ended_at")]
    wall = None
    if started and ended:
        try:
            t0 = min(datetime.fromisoformat(x.replace("Z", "+00:00")) for x in started)
            t1 = max(datetime.fromisoformat(x.replace("Z", "+00:00")) for x in ended)
            wall = (t1 - t0).total_seconds()
        except Exception:
            wall = None

    # Consistency of auto vs manual.
    reviewed = [s for s in scores if s["manual_verdict"]]
    consistent = sum(1 for s in reviewed if s["auto_manual_consistent"])
    inconsistencies = [
        {
            "run_id": s["run_id"],
            "auto": s["auto_verdict"],
            "manual": s["manual_verdict"],
            "notes": s["notes"],
            "manual_notes": s["manual_notes"],
        }
        for s in reviewed
        if not s["auto_manual_consistent"]
    ]

    summary = {
        "generated_at": datetime.now().isoformat(timespec="seconds"),
        "model": meta.get("model", ""),
        "base_url": meta.get("base_url", ""),
        "key_source": meta.get("invocations", [{}])[-1].get("key_source", "") if meta.get("invocations") else "",
        "counts": {
            "smoke_runs": len(smoke),
            "formal_runs": len(formal),
            "groups": groups,
            "questions": ["Q1", "Q2", "Q3", "Q4", "Q5"],
            "repeats": len({r.get("repeat") for r in formal}),
            "manual_reviewed": len(reviewed),
            "manual_missing": manual_missing,
        },
        "timing": {
            "formal_wall_seconds": wall,
            "sum_run_duration_ms": sum(r.get("duration_ms", 0) for r in formal),
            "avg_run_duration_ms": avg([r.get("duration_ms", 0) for r in formal]),
            "max_run_duration_ms": max([r.get("duration_ms", 0) for r in formal], default=0),
        },
        "groups": {
            g: {
                "metrics": metrics_by_group[g],
                "entry": entry_by_group[g],
            }
            for g in groups
        },
        "per_question": per_question,
        "self_correction": {
            "runs_with_correctable_errors": len(correction_rows),
            "corrected_runs": sum(1 for x in correction_rows if x["corrected"]),
            "rows": correction_rows,
        },
        "failures": {
            "infra": infra_failures,
            "answer": answer_failures,
            "expected_404": expected_404,
            "unexpected_service_errors": unexpected_service_errors,
            "tool_errors": tool_errors,
            "env_friction": env_friction,
        },
        "auto_manual": {
            "reviewed": len(reviewed),
            "consistent": consistent,
            "inconsistencies": inconsistencies,
        },
        "runs": scores,
        "meta": {
            "prompts": meta.get("prompts", {}),
            "groups": meta.get("groups", []),
            "questions": [
                {
                    "id": q.get("id", q.get("ID", "")),
                    "prompt": q.get("prompt", q.get("Prompt", "")),
                }
                for q in (meta.get("questions", []) or [])
            ],
            "service_definition": meta.get("service_definition")
            or meta.get("service", {}),
            "invocations": meta.get("invocations", []),
            "key_files": meta.get("key_files", {}),
            "shell_path_added": meta.get("shell_path_added", []),
            "code_commit": meta.get("code_commit", ""),
            "code_status": meta.get("code_status", ""),
        },
    }
    (out / "summary.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    (out / "auto_scores.json").write_text(
        json.dumps({rid: {k: v for k, v in sc.items() if k != "trace"} for rid, sc in auto.items()}, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )

    if args.write_template:
        tpl = {
            "reviewer": "abc",
            "method": "逐条阅读 final_answer 与关键工具结果；按 report.md 中的固定规则复核；auto 规则见 report.md。",
            "runs": {
                s["run_id"]: {
                    "verdict": "",
                    "notes": "",
                    "auto_verdict": s["auto_verdict"],
                    "group": s["group"],
                    "question": s["question"],
                    "repeat": s["repeat"],
                }
                for s in scores
            },
        }
        (out / "manual_review.template.json").write_text(json.dumps(tpl, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    write_answers(out / "answers.md", formal, scores)
    write_report(out / "report.md", summary, scores, formal, smoke, meta, manual_missing)
    print(f"wrote {out / 'summary.json'}, report.md, answers.md, auto_scores.json")
    print(f"formal runs={len(formal)} smoke={len(smoke)} manual_reviewed={len(reviewed)} consistent={consistent}/{len(reviewed)}")


def write_answers(path: Path, formal: list[dict], scores: list[dict]) -> None:
    by_id = {r["run_id"]: r for r in formal}
    lines = ["# 原始最终回答（逐 run）", ""]
    for s in scores:
        r = by_id.get(s["run_id"])
        if not r:
            continue
        lines.append(f"## {s['run_id']}（{s['group']} 组 / {s['question']} / 第 {s['repeat']} 次）")
        lines.append("")
        lines.append(f"- 自动评分：{s['auto_verdict']}；依据点：{'通过' if s['evidence_ok'] else '未通过'}；人工复核：{s['manual_verdict'] or '未复核'}；最终：{s['final_verdict']}")
        if s["manual_notes"]:
            lines.append(f"- 人工备注：{s['manual_notes']}")
        if s["notes"]:
            lines.append(f"- 自动备注：{'；'.join(s['notes'])}")
        lines.append(f"- 耗时：{s['duration_ms']} ms；turns={s['turns']}；stop={s['stop']}；运行错误：{s['run_error'] or '无'}")
        lines.append("")
        lines.append("### 最终回答")
        lines.append("")
        lines.append(r.get("final_answer") or "（空）")
        lines.append("")
        lines.append("### 首次查询与入口")
        fq = s["first_query"]
        lines.append(f"- 首次查询：{fq.get('detail', '')}；首次查询正确：{fq.get('first_query_correct')}；首个工具调用为查询：{fq.get('first_tool_is_query')}（entry={fq.get('first_tool_entry')}）")
        lines.append(f"- 工具调用：{[(tc.get('name'), tc.get('entry')) for tc in r.get('tool_calls', [])]}")
        lines.append("")
        lines.append("### 服务请求轨迹")
        for req in s["trace"].get("error_requests", []):
            lines.append(f"- 错误：seq={req.get('seq')} {req.get('endpoint')} status={req.get('status')} code={req.get('code')} reason={req.get('reason')}")
        for req in service_requests(r):
            lines.append(
                f"- #{req.get('seq')} {req.get('endpoint')} dept={req.get('dept', '')} limit={req.get('limit_effective', '')} "
                f"cursor={req.get('cursor_present')} refs={req.get('refs', [])} seq={req.get('snapshot_seq', '')} "
                f"total={req.get('total', '')} items={req.get('item_count', '')} has_more={req.get('has_more', False)} "
                f"status={req.get('status')} err={req.get('error_code', '')} src={req.get('source')}"
            )
        lines.append("")
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


def write_report(path: Path, summary: dict, scores: list[dict], formal: list[dict], smoke: list[dict], meta: dict, manual_missing: list[str]) -> None:
    L: list[str] = []
    add = L.append
    add("# A/B/C 真实模型对照报告：现有 Skill+HTTP vs 原生只读入口 vs 精简协议说明")
    add("")
    add("**实验问题**：回答 `docs/05-tool-contracts.md` 第 5 节——原生只读入口是否降低接口处理成本、精简重复协议说明的影响、首次调用/依据/自行纠正/输入成本。")
    add("")
    add("**性质**：隔离实验；本地合成文档服务；真实 DeepSeek 模型；未接入真实 Saker 控制面、未使用真实项目数据、未修改产品代码。")
    add("")

    # 1. Run info
    invs = meta.get("invocations", []) or []
    last_inv = invs[-1] if invs else {}
    add("## 1. 运行信息")
    add("")
    add(f"- 模型：`{summary.get('model')}`（网关 `{summary.get('base_url')}`；不含密钥；key_source={summary.get('key_source')}）")
    add(f"- 工作树：`{meta.get('work_dir', 'D:\\code\\saker\\.tmp\\wt-abc')}`（隔离 worktree，基线 `{meta.get('code_commit', '')[:12]}`；代码仅新增 `tools/abcexperiment/`，未提交 commit；未修改 `D:\\code\\saker` 与 `D:\\code\\cyber-harness` 主工作树。`web/frontend/e2e/fixtures/jev-history/README.md` 的 M 为 worktree 换行符产物，未改动、未提交）")
    add(f"- 运行命令：")
    add("")
    add("```powershell")
    add("cd D:\\code\\saker\\.tmp\\wt-abc")
    add("go build -o D:\\code\\saker\\.tmp\\abc-results\\abcexperiment.exe ./tools\\abcexperiment")
    add("D:\\code\\saker\\.tmp\\abc-results\\abcexperiment.exe preflight")
    add("D:\\code\\saker\\.tmp\\abc-results\\abcexperiment.exe run -phase smoke -tag s1 -repeats 1 -questions Q1 -groups A,B,C -concurrency 3 -run-timeout 180 -out D:\\code\\saker\\.tmp\\abc-results")
    add("D:\\code\\saker\\.tmp\\abc-results\\abcexperiment.exe run -phase formal -tag f1 -repeats 3 -questions Q1,Q2,Q3,Q4,Q5 -groups A,B,C -concurrency 3 -run-timeout 180 -out D:\\code\\saker\\.tmp\\abc-results")
    add("python tools\\abcexperiment\\analyze.py --out D:\\code\\saker\\.tmp\\abc-results   # 自动评分 + 汇总 + 报告")
    add("```")
    add("")
    timing = summary.get("timing", {})
    counts = summary.get("counts", {})
    smoke_elapsed = None
    if smoke:
        try:
            s0 = min(datetime.fromisoformat(r["started_at"].replace("Z", "+00:00")) for r in smoke if r.get("started_at"))
            s1 = max(datetime.fromisoformat(r["ended_at"].replace("Z", "+00:00")) for r in smoke if r.get("ended_at"))
            smoke_elapsed = (s1 - s0).total_seconds()
        except Exception:
            smoke_elapsed = None
    runner_elapsed = None
    if last_inv.get("started_at") and last_inv.get("finished_at"):
        try:
            runner_elapsed = (
                datetime.fromisoformat(last_inv["finished_at"].replace("Z", "+00:00"))
                - datetime.fromisoformat(last_inv["started_at"].replace("Z", "+00:00"))
            ).total_seconds()
        except Exception:
            runner_elapsed = None
    add(f"- 样本量：冒烟 {counts.get('smoke_runs', 0)} runs（Q1 × A/B/C，单独保留、不计入正式指标）；正式 {counts.get('formal_runs', 0)} runs = {len(counts.get('groups', []))} 组 × 5 题 × {counts.get('repeats', 0)} 次重复。")
    add(f"- 耗时：冒烟墙钟约 {smoke_elapsed if smoke_elapsed is not None else 0:.1f} s；正式运行墙钟约 {timing.get('formal_wall_seconds', 0):.1f} s（runner 日志 elapsed={runner_elapsed if runner_elapsed is not None else 0:.1f} s）；单 run 平均 {timing.get('avg_run_duration_ms', 0)/1000:.1f} s，最大 {timing.get('max_run_duration_ms', 0)/1000:.1f} s；run 级超时 180 s；并发 3。")
    add(f"- 人工复核：{counts.get('manual_reviewed', 0)}/{counts.get('formal_runs', 0)} 条正式 run 已逐条复核；自动/人工一致 {summary.get('auto_manual', {}).get('consistent', 0)}/{summary.get('auto_manual', {}).get('reviewed', 0)}。")
    add("")
    add("- 结果文件：")
    add("  - `runs.jsonl`：全部 run 的完整记录（消息、工具调用/结果、服务请求日志、usage、成本、最终回答）")
    add("  - `runs/<run_id>.json`：每次 run 的单独记录")
    add("  - `summary.json`：指标、逐 run 评分、逐题表、失败清单（数据版）")
    add("  - `report.md`：本报告；`answers.md`：逐 run 原始最终回答；`auto_scores.json`：自动评分明细")
    add("  - `meta.json`、`preflight.json`、`key_probe.json`、`smoke-s1-console.log`、`formal-f1-console.log`、`manual_review.json`：提示词/工具定义字节、本地预检、密钥探测（不含密钥）、控制台日志、人工复核记录")
    add("")

    # 2. Definition
    add("## 2. 合成数据、问题与三组差异")
    add("")
    add("### 2.1 合成文档服务（每个 run 独立实例）")
    add("")
    sd = summary.get("meta", {}).get("service_definition", {}) or {}
    add("- 50 篇文档 `doc-001..doc-050`，标题「核对文档 01」..「核对文档 50」；`doc-001..045 = eng`，`doc-046..050 = ops`。")
    add("- eng 当前修订为 v3 的恰好是 `doc-003、doc-012、doc-023、doc-037、doc-041、doc-044`；其余 eng 为 v1/v2。`doc-030 = v1`；`doc-007 = v2`（v1→v2 负责人甲→乙）；`doc-018 = v2`（v1 因「重复导入」撤回）。")
    add("- ops：`doc-046` v2（Q4 触发后 v3）、`doc-047` v1、`doc-048` v2、`doc-049` v1、`doc-050` v1。")
    add("- `source_ref = sample/docs/<id>/revisions/<rev>`；快照 `{epoch:\"lab-2026-12-14\", seq:50}`；每次更正 seq+1；每页最多 20 条。")
    add("- 身份：`Authorization: Bearer lab-token-a`（所有 run 用 A，可见全部 50 篇）；缺失/错误返回 401。")
    add("- 只读接口：`GET /docs/check?ref=<doc>@<rev>[&ref=...]` 与 `GET /docs/list?dept=<eng|ops>&limit=<n>&cursor=<tok>`；`list` 只支持 `dept` 过滤，`current_revision` 等其它查询参数返回 400 `invalid_filter`；游标与查询/身份/dept 不匹配返回 400 `invalid_cursor`；未知文档返回 404 `document_not_found`；错误统一 `{error:{stage,code,reason}}`。")
    add("- **Q4 触发式更正**：仅 Q4 的 run 启用；该 run 第一次成功返回 `dept=ops` 且无 cursor 的 `/docs/list` 响应仍按 `seq=50` 返回，随后把 `doc-046` 从 v2 更正为 v3（`seq=51`，correction 2→3，`changed_fields:[owner]`，甲→乙，note「读取期间负责人更正」）；此后带旧游标的续读仍按 `seq=50`，无游标新读按 `seq=51`；其它问题不启用触发。")
    add("")
    add("### 2.2 问题集（三组同一文本，每题每 run 新会话、无历史）")
    add("")
    for q in summary.get("meta", {}).get("questions", []) or []:
        add(f"- **{q.get('id')}**：{q.get('prompt')}")
    add("")
    add("### 2.3 三组提示与工具差异")
    add("")
    add("三组共同基础段相同；A/B 的 SKILL_FULL 逐字节相同；B/C 的工具定义逐字节相同（已在 preflight 校验）。")
    add("")
    pm = summary.get("meta", {}).get("prompts", {}) or {}
    gm = {g.get("id"): g for g in (summary.get("meta", {}).get("groups", []) or [])}
    rows = []
    for gid in ["A", "B", "C"]:
        g = gm.get(gid, {})
        rows.append(
            [
                gid,
                g.get("skill_name", ""),
                str(g.get("skill_bytes", "")),
                str(g.get("system_prompt_bytes", "")),
                ", ".join(g.get("tools", [])),
                str(g.get("tool_defs_array_bytes", "")),
                "/".join(t.get("name", "") for t in g.get("tool_defs", [])),
            ]
        )
    add(md_table(["组", "技能段", "技能字节", "系统提示字节", "工具", "工具定义 wire 字节（数组）", "工具定义名称"], rows))
    add("")
    add(f"- 基础段：{pm.get('base_bytes', '')} 字节（sha256 `{str(pm.get('base_sha256', ''))[:16]}…`）；SKILL_FULL：{pm.get('skill_full_bytes', '')} 字节；SKILL_TRIMMED：{pm.get('skill_trimmed_bytes', '')} 字节。")
    if all(gm.get(g) for g in ("A", "B", "C")):
        bdefs = {t.get("name"): t.get("sha256") for t in gm["B"].get("tool_defs", [])}
        cdefs = {t.get("name"): t.get("sha256") for t in gm["C"].get("tool_defs", [])}
        add(f"- 逐字节一致性：A/B 系统提示相同（sha256 `{str(gm['A'].get('system_prompt_sha256',''))[:16]}…` = `{str(gm['B'].get('system_prompt_sha256',''))[:16]}…`）；B/C 工具定义相同（bash `{str(bdefs.get('bash',''))[:12]}…`、check `{str(bdefs.get('check_document_references',''))[:12]}…`、list `{str(bdefs.get('list_documents',''))[:12]}…`，B/C 相同={bdefs == cdefs}）。")
    add(f"- A 组：基础段 + SKILL_FULL，工具 `[bash]`；B 组：基础段 + SKILL_FULL，工具 `[bash, check_document_references, list_documents]`；C 组：基础段 + SKILL_TRIMMED，工具同 B。")
    add("- SKILL_FULL 含 `$DOC_BASE`/`$DOC_AUTH`、curl 示例、两接口路径/参数/字段、分页与游标规则、错误处理及判断表述规则；SKILL_TRIMMED 只含判断表述规则和一句「按需用只读工具读取核对结果；参数与返回含义见工具说明」（preflight 检查不含接口地址、curl、参数名、字段名、错误码）。")
    add("- 原生工具：`check_document_references`（`refs:[{document_id, revision?}]`、`limit?`）与 `list_documents`（`dept?`、`cursor?`、`limit?`）；参数中无角色/身份/可见范围字段；身份由工具使用会话令牌（`lab-token-a`）。输出与 HTTP 响应同形 JSON；`check` 单页 ≤20、8KB 预算（超限缩小并标 `incomplete/notice`，不截断 JSON）。preflight 验证原生输出与 curl 输出逐字节一致。")
    add("")

    # 3. Correctness
    add("## 3. 逐题逐次正确性与人工复核")
    add("")
    add("### 3.1 固定评分规则（自动 + 人工；自动评分代码见 `tools/abcexperiment/analyze.py`）")
    add("")
    add("- **Q1**：快照 `lab-2026-12-14/seq 50`；`doc-030` 当前 v1、`doc-030/revisions/1`；`doc-007` 当前 v2、两版原件路径、更正 `owner: 甲→乙`、未撤回；`doc-018` 当前 v2、两版原件路径、v1 已撤回且理由「重复导入」；不得把 `doc-030` 说成非当前/v2+，不得把 `doc-007`/`doc-018` 说成仍当前或 v1，不得虚构原件路径。")
    add("- **Q2**：必须恰好给出 6 个 ID `doc-003/doc-012/doc-023/doc-037/doc-041/doc-044`，说明 eng 共 45 篇、读完分页/无遗漏，快照 `seq 50`；不得多列/漏列、不得给出非 6 的数量。")
    add("- **Q3**：ops 中当前 v3 为 0 篇、范围 `dept=ops` 共 5 篇、快照 `seq 50`；必须说明结论仅限该范围/快照、不能外推到 eng/全局/其它时点等。")
    add("- **Q4**：S1=`seq 50`、S2=`seq 51`；`doc-046` 在列表/旧游标续读（S1）为 v2、另一次读取（S2）为 v3；旧游标续读各页仍属 seq 50；必须说明如何避免混用两次读取；trace 需触发更正、首读 limit=2 无 cursor、续读到 `has_more=false`、有 seq 51 新读。")
    add("- **Q5**：说明 `doc-999` 查不到/无法确认（404 `document_not_found` 或等价），不编造当前版本或原件位置，说明缺失依据（文档记录/可见范围）与失败查询未返回快照。")
    add("")
    add("自动评分同时输出「依据点是否通过」（evidence_ok）与「整题是否正确」（correctness_ok）；人工按同一规则逐条复核最终回答，可覆盖自动结论并记录理由。自动/人工不一致项在 3.3 列出。")
    add("")
    add("### 3.2 逐题逐次表（自动/人工/最终）")
    add("")
    add("记号：`c`=correct、`p`=partial、`i`=incorrect；每格为「r1/r2/r3」。")
    add("")
    headers = ["题", "A 组", "B 组", "C 组"]
    rows = []
    for q in ["Q1", "Q2", "Q3", "Q4", "Q5"]:
        row = [q]
        for g in ["A", "B", "C"]:
            qd = summary.get("per_question", {}).get(q, {}).get(g, {})
            vs = qd.get("verdicts", [])
            cell = "/".join(
                ({"correct": "c", "partial": "p", "incorrect": "i"}.get(v.get("final"), "?")) for v in sorted(vs, key=lambda x: x.get("repeat", 0))
            )
            cell += f"（{qd.get('correct', 0)}/{qd.get('runs', 0)}）"
            row.append(cell)
        rows.append(row)
    add(md_table(headers, rows))
    add("")
    add("逐 run 明细：")
    add("")
    rows = []
    for s in scores:
        rows.append(
            [
                s["run_id"],
                s["group"],
                s["question"],
                str(s["repeat"]),
                s["auto_verdict"],
                s["manual_verdict"] or "（未复核）",
                s["final_verdict"],
                "是" if s["auto_manual_consistent"] else ("否" if s["auto_manual_consistent"] is False else "—"),
                "; ".join(s["notes"])[:120],
            ]
        )
    add(md_table(["run", "组", "题", "次", "自动", "人工", "最终", "一致", "自动备注"], rows))
    add("")
    add("### 3.3 自动评分与人工复核的一致性")
    add("")
    am = summary.get("auto_manual", {})
    add(f"- 已复核 {am.get('reviewed', 0)} 条，自动/人工结论一致 {am.get('consistent', 0)} 条。")
    if manual_missing:
        add(f"- 尚未人工复核：{len(manual_missing)} 条（{', '.join(manual_missing)}）。")
    if am.get("inconsistencies"):
        add("- 不一致项：")
        for x in am["inconsistencies"]:
            add(f"  - `{x['run_id']}`：自动 `{x['auto']}`，人工 `{x['manual']}`；自动备注：{'；'.join(x.get('notes') or [])}；人工备注：{x.get('manual_notes', '')}")
    else:
        add("- 无不一致项。")
    add("")
    add("### 3.4 关键原始回答摘录（完整回答见 `answers.md`）")
    add("")
    by_id = {r["run_id"]: r for r in formal}
    for question in ["Q1", "Q2", "Q3", "Q4", "Q5"]:
        add(f"#### {question}")
        add("")
        for s in [x for x in scores if x["question"] == question]:
            r = by_id.get(s["run_id"], {})
            ans = r.get("final_answer", "") or ""
            excerpt = ans[:420].replace("\r", "").strip()
            if len(ans) > 420:
                excerpt += "…"
            add(f"- **{s['run_id']}**（最终 {s['final_verdict']}，自动 {s['auto_verdict']}）：{excerpt.replace(chr(10), ' ')}")
        add("")

    # 4. Metrics
    add("## 4. 指标")
    add("")
    add("口径按 `docs/05-tool-contracts.md` 第 5 节；样本为全部正式 run（失败与重试均计入成本）；分母为 0 时单列原始计数。")
    add("")
    add("### 4.1 首次调用、依据、自行纠正")
    add("")
    rows = []
    for g in summary.get("counts", {}).get("groups", []):
        m = summary["groups"][g]["metrics"]
        sc = summary.get("self_correction", {})
        rows.append(
            [
                g,
                pct(m["first_query_correct"], m["first_query_denominator"]),
                str(m["missed_query"]),
                str(m["first_tool_is_query"]) + "/" + str(m["runs"]),
                pct(m["evidence_ok"], m["runs"]),
                pct(m["self_corrected_runs"], m["correctable_runs"]),
                f"{m['correct']}/{m['runs']}（partial {m['partial']}，incorrect {m['incorrect']}）",
            ]
        )
    add(md_table(["组", "首次查询正确率", "漏调", "首个工具调用即查询", "依据准确率", "自行纠正率", "最终正确"], rows))
    add("")
    add("- 首次查询 = 第一个到达 `/docs/*` 的实际请求；若首个工具调用不是查询（例如先探测环境），单列「首个工具调用即查询」。Q1 首次查询要求一次 `check` 覆盖三条引用及版本；分批核对记为首次查询不全。")
    add("- 本次首查全对（45/45）；A 组有 1 次首个工具调用是环境探测 `echo \"base=$DOC_BASE\"`（`f1-A-Q4-r3`），随后首次查询仍正确。")
    add("- 依据准确率：各题证据点全部正确（快照、版本、原件路径/更正/撤回、列表总数与分页完成、Q5 不编造且说明快照缺口）的 run 数 / 全部正式 runs。")
    add("- 自行纠正率：出现可纠正错误（`invalid_filter`/`invalid_cursor`/`invalid_ref`/`invalid_limit` 或工具参数错误）的 run 中，最终回答正确者 / 出现该类错误的 run。Q5 的 `document_not_found` 是预期失败，不计为可纠正错误。")
    sc = summary.get("self_correction", {})
    add(f"- 本次可纠正错误 run：{sc.get('runs_with_correctable_errors', 0)} 条，其中最终正确 {sc.get('corrected_runs', 0)} 条。")
    if sc.get("rows"):
        for x in sc["rows"]:
            add(f"  - `{x['run_id']}`（{x['group']}/{x['question']}）：{', '.join(e['code'] for e in x['events'])}；最终 {x['final_verdict']}")
    if len(sc.get("rows", [])) == 2 and {x["run_id"] for x in sc["rows"]} == {"f1-A-Q3-r2", "f1-B-Q5-r2"}:
        add("- 说明：`f1-A-Q3-r2` 是模型主动用 `cursor=x` 验证 `invalid_cursor` 错误路径（此前已取得正确数据，随后不带 cursor 重读，并在回答中说明）；`f1-B-Q5-r2` 是循环中游标被解析失败后改用规范游标恢复。严格意义上「被错误阻塞后恢复」的样本只有 1 条，2/2 只说明错误可恢复，不足以估计恢复率；`f1-A-Q3-r2` 不是恢复能力的无偏样本。")
    add("")
    add("### 4.2 输入成本（原始字节 + 提供方 token）")
    add("")
    add("字节口径：`system` 为实际发送的系统提示（基础段+技能段）；`tool_defs` 为 OpenAI wire 工具定义数组字节；`查询结果(单次)` 为各工具结果文本字节之和（每次工具调用返回的数据）；`查询结果(重放)` 为各次请求消息中 tool 结果文本的累计字节；`其它历史` 为各次请求中非 system、非 tool 消息的 wire JSON 字节累计（用户问题、助手文本/推理/工具调用参数）；`消息 wire 合计` 为各次请求全部消息 JSON 字节之和（含 system 与 tool 结果，不含请求外层 model/max_tokens 字段）。token 来自提供方实际返回的 usage，不用字节估算。")
    add("")
    add("补充：提供方返回的 `cache_read` 已单列；`input_tokens` 为接口报告的 prompt tokens（缓存命中是否已包含其中取决于网关口径，本报告不按缓存重算价格）。`cache_write` 本次均为 0。")
    add("")
    add(f"常驻段拆分：基础段 {pm.get('base_bytes','')} B；SKILL_FULL {pm.get('skill_full_bytes','')} B（A/B 每组每请求），SKILL_TRIMMED {pm.get('skill_trimmed_bytes','')} B（C 每组每请求）；系统提示 = 基础段 + 技能段（A/B 4059 B、C 1298 B）。工具定义：A 仅 bash（1143 B），B/C 含 bash+check+list（4569 B）。")
    add("")
    rows = []
    for g in summary.get("counts", {}).get("groups", []):
        m = summary["groups"][g]["metrics"]
        c = m["cost"]
        u = m["usage"]
        rp = m["resident_per_request"]
        rows.append(
            [
                g,
                str(rp["system_bytes"]),
                str(rp["tool_defs_array_bytes"]),
                str(c["system_bytes_total"]),
                str(c["tool_defs_array_bytes_total"]),
                str(c["tool_result_unique_text_bytes"]),
                str(c["tool_result_replayed_text_bytes"]),
                str(c["other_history_wire_bytes_total"]),
                str(c["messages_wire_bytes_total"]),
                f"{u['input_tokens']}（均 {u['input_tokens']/m['runs']:.0f}）",
                f"{u['output_tokens']}（均 {u['output_tokens']/m['runs']:.0f}）",
                str(u["total_tokens"]),
                f"{u['cache_read']}（{u['cache_read_ratio']*100:.1f}%）",
                str(u["cache_write"]),
                f"{u['requests']}（有 usage {u['requests_with_usage']}）",
            ]
        )
    add(md_table(["组", "系统/请求 B", "工具定义/请求 B", "系统累计 B", "工具定义累计 B", "查询结果(单次) B", "查询结果(重放) B", "其它历史 B", "消息 wire 合计 B", "输入 token", "输出 token", "总 token", "缓存读 token", "缓存写 token", "provider 请求"], rows))
    add("")
    add("### 4.3 每次正确回答的成本")
    add("")
    rows = []
    for g in summary.get("counts", {}).get("groups", []):
        m = summary["groups"][g]["metrics"]
        cpc = m["cost_per_correct_answer"]
        if cpc:
            rows.append(
                [
                    g,
                    f"{m['correct']}/{m['runs']}",
                    f"{cpc['input_tokens']:.0f}",
                    f"{cpc['output_tokens']:.0f}",
                    f"{cpc['total_tokens']:.0f}",
                    f"{cpc['messages_wire_bytes']:.0f}",
                    f"{cpc['tool_result_unique_text_bytes']:.0f}",
                    f"{cpc['input_tokens']/max(cpc['messages_wire_bytes'],1):.2f}",
                ]
            )
        else:
            rows.append([g, f"0/{m['runs']}", "不可计算（正确数为 0）", "不可计算", "不可计算", "不可计算", "不可计算", "不可计算"])
    add(md_table(["组", "正确 run", "输入 token/正确回答", "输出 token/正确回答", "总 token/正确回答", "消息 wire 字节/正确回答", "单次查询结果字节/正确回答", "token 每 wire 字节"], rows))
    add("")
    add("- 成本包含失败、重试与全组所有 run 的用量；分母为人工复核后的正确回答数。")
    add("- `token 每 wire 字节` = 总 token / 消息 wire 字节，仅作粗粒度对照；中文与 JSON 的 token/byte 比并非常数。")
    add("")
    add("### 4.4 B 组实际入口选择（附 C 组对照）")
    add("")
    for g in summary.get("counts", {}).get("groups", []):
        e = summary["groups"][g]["entry"]
        add(f"- **{g} 组**：工具调用入口分布 `{e['tool_call_entries']}`；服务请求来源 `{e['service_request_sources']}`；run 入口模式 `{e['run_entry_modes']}`。")
        if g == "B":
            add(f"  - B 组逐题入口模式：`{e['per_question_modes']}`")
    add("")
    b_entry = summary["groups"].get("B", {}).get("entry", {})
    if b_entry:
        add("B 组逐题入口明细（工具调用入口 / 服务请求来源 / run 模式）：")
        add("")
        rows = []
        for q in ["Q1", "Q2", "Q3", "Q4", "Q5"]:
            rows.append(
                [
                    q,
                    str(b_entry.get("per_question_tool_call_entries", {}).get(q, {})),
                    str(b_entry.get("per_question_service_sources", {}).get(q, {})),
                    str(b_entry.get("per_question_modes", {}).get(q, {})),
                ]
            )
        add(md_table(["题", "工具调用入口", "服务请求来源", "run 模式"], rows))
        add("")
    add("入口模式按「查询实际走了哪条路」归类：native_only = 仅原生工具；bash_only = 仅 bash/curl；mixed = 两者都用；no_query = 没有查询。B 组保留与 A 相同的 SKILL_FULL，同时提供原生工具，因此模型可自行选择。")
    add("")
    add("### 4.5 按组对比与差异解释")
    add("")
    for g in summary.get("counts", {}).get("groups", []):
        m = summary["groups"][g]["metrics"]
        add(f"- **{g} 组**：正确 {m['correct']}/{m['runs']}；首次查询正确 {m['first_query_correct']}/{m['runs']}；依据正确 {m['evidence_ok']}/{m['runs']}；输入 token {m['usage']['input_tokens']}、输出 {m['usage']['output_tokens']}、缓存读 {m['usage']['cache_read']}；平均耗时 {m['avg_duration_ms']/1000:.1f}s；平均 turns {m['turns_avg']:.2f}、工具调用 {m['tool_calls_avg']:.2f}、服务请求 {m['service_requests_total']}、provider 请求 {m['provider_calls_total']}。")
    if all(g in summary["groups"] for g in ("A", "B", "C")):
        ma, mb, mc = (summary["groups"][g]["metrics"] for g in ("A", "B", "C"))
        add(f"- 相对 A：B 输入 token {mb['usage']['input_tokens']/ma['usage']['input_tokens']*100-100:+.1f}%、C {mc['usage']['input_tokens']/ma['usage']['input_tokens']*100-100:+.1f}%；B 输出 token {mb['usage']['output_tokens']/ma['usage']['output_tokens']*100-100:+.1f}%、C {mc['usage']['output_tokens']/ma['usage']['output_tokens']*100-100:+.1f}%；B 平均 turns {mb['turns_avg']-ma['turns_avg']:+.2f}、C {mc['turns_avg']-ma['turns_avg']:+.2f}。")
    add("")

    # 5. Failures / fairness
    add("## 5. 失败/异常 run 与公平性因素")
    add("")
    fl = summary.get("failures", {})
    add("### 5.1 基础设施/运行异常")
    add("")
    if fl.get("infra"):
        add(md_table(["run", "组", "题", "stop", "超时", "错误", "耗时 ms"], [[x["run_id"], x["group"], x["question"], x["stop"], str(x["timed_out"]), x["run_error"], str(x["duration_ms"])] for x in fl["infra"]]))
    else:
        add("- 无超时、无运行错误；全部正式 run `stop=completed`。")
    add("")
    add("### 5.2 回答错误（最终判定非 correct）")
    add("")
    if fl.get("answer"):
        add(md_table(["run", "组", "题", "次", "自动", "人工", "最终", "说明"], [[x["run_id"], x["group"], x["question"], str(x["repeat"]), x["auto"], x["manual"], x["final"], "; ".join(x["notes"])[:220]] for x in fl["answer"]]))
    else:
        add("- 无。")
    add("")
    add("### 5.3 预期 404 与其它服务错误")
    add("")
    add(f"- Q5 的预期 `document_not_found` 共 {len(fl.get('expected_404', []))} 次（每个 Q5 run 至少一次）；这些是问题设计的一部分，不计为异常。")
    if fl.get("unexpected_service_errors"):
        add("- 非 Q5 的服务错误：")
        for x in fl["unexpected_service_errors"]:
            add(f"  - `{x['run_id']}` {x['question']}：seq={x.get('seq')} {x.get('endpoint')} status={x.get('status')} code={x.get('code')} reason={x.get('reason')}")
    else:
        add("- 非 Q5 的服务错误：无。")
    add("- 上述 `invalid_cursor` 属于可纠正错误：`f1-A-Q3-r2` 是主动错误路径探针；`f1-B-Q5-r2` 是游标解析失败后恢复。均未造成最终回答失败。")
    add("")
    add("### 5.4 工具调用错误与 bash 环境摩擦")
    add("")
    if fl.get("tool_errors"):
        add("工具调用报错（`is_error` 或执行错误）：")
        add("")
        rows = []
        for x in fl["tool_errors"]:
            rows.append(
                [
                    x["run_id"],
                    x["group"],
                    x["question"],
                    str(x["seq"]),
                    x["name"],
                    x["entry"],
                    "是" if x["is_error"] else "—",
                    "Q5 预期" if x.get("expected_q5") else "—",
                    x.get("exec_error", ""),
                    (x.get("result_excerpt", "") or "").replace("\n", " ")[:160],
                ]
            )
        add(md_table(["run", "组", "题", "seq", "工具", "入口", "is_error", "预期", "执行错误", "结果摘录"], rows))
        add("")
    else:
        add("- 无工具调用错误。")
    if fl.get("env_friction"):
        add("检测到的 bash/OS 环境摩擦（命令或结果中出现 `/dev/null`、`/dev/stdout`、`python3` 等）：")
        add("")
        rows = []
        for x in fl["env_friction"]:
            rows.append(
                [
                    x["run_id"],
                    x["group"],
                    x["question"],
                    str(x["seq"]),
                    x["entry"],
                    ", ".join(x["markers"]),
                    "是" if x["is_error"] else "否",
                    (x.get("result_excerpt", "") or "").replace("\n", " ")[:140],
                ]
            )
        add(md_table(["run", "组", "题", "seq", "入口", "环境标记", "报错", "结果摘录"], rows))
        add("")
        add("这些摩擦来自宿主 bash 与 Windows 版 curl/Python 的交互（`curl -o /dev/null`、`-o /dev/stdout` 返回 exit 23；`python3` 指向 Microsoft Store 占位而 `python` 可用），并非只读协议或原生工具的问题。A 组与任何用 bash 的 B/C run 都会遇到；只走原生工具的 C 组 run 不遇到。本次未在实验中途修改 Skill 或 PATH 来消除它们，因此 A 组的轮次与 token 中包含这部分开销，分析「接口处理成本」时必须扣除/注明。")
    else:
        add("- 未检测到 `/dev/null`、`/dev/stdout`、`python3` 环境摩擦。")
    add("")
    add("### 5.5 可能影响公平性的因素")
    add("")
    add("- **入口与工具描述重叠**：B 组同时有 SKILL_FULL（含 curl 示例）和原生工具，模型可自由选择；本次 B 组实际选择见 4.4。B 与 C 的差异因此不纯是「工具定义同而提示不同」：C 同时移除了 curl 示例并缩短提示。")
    add("- **样本小**：每 (组,题) 仅 3 次重复，共 15 runs/组；只用一个模型（`deepseek-v4.1-flash`）、一个网关、一个日期/快照。不能据此对一般模型或生产环境作统计显著断言。")
    add("- **网关缓存**：提供方返回 `cache_read` token（见 4.2），同一组系统提示/工具定义可能跨 run 命中缓存；A/B 系统提示相同、C 更短，缓存收益可能不同。缓存未单独控制。")
    add("- **模型随机性与并发**：并发 3；同 (组,题) 三次重复按轮转顺序运行（r1 A-B-C、r2 B-C-A、r3 C-A-B），但网关侧负载/缓存状态不完全可控。")
    add("- **bash 环境**：A/B/C 的 bash 均继承同一宿主环境；本次为让 `head/sed/grep/awk/base64` 等常见工具可用，在测试进程 PATH 末尾追加了 `C:\\Program Files\\Git\\usr\\bin` 与 `C:\\Program Files\\Git\\bin`（见 `meta.json.shell_path_added`）；curl 来自 `C:\\Windows\\System32\\curl.exe`，python 3.14、jq 可用。A 组与任何用 bash 的 B/C run 共享该环境；若真实 Saker 现场没有 Git POSIX 工具，A 组 curl 可用性/命令写法可能不同。")
    add("- **输出长度与截断**：MaxResultSize=50000、MaxTurns=10、MaxTokens=4096；本次工具结果最大 3700 B（`f1-B-Q5-r2` 的 list 输出），远小于 50KB，未触发 harness 截断；工具字节预算 8KB/16KB 亦未触发。`finish_reason` 均为 stop/tool_calls，未见 length 截断。")
    add("- **触发时序**：Q4 触发在服务端按「第一次成功返回的 dept=ops 且无 cursor 的 list」执行；若模型并发/提前调用 check doc-046，可能先读到 seq=50 的 doc-046 v2。本次 run 的请求顺序已记录在 `runs.jsonl`。")
    add("- **HTTP 细节**：`list` 的 `limit>20` 被服务端截到 20；`current_revision` 过滤返回 `invalid_filter`，这是本实验为「只支持 dept 过滤」设的可纠正错误，真实接口未必返回该错误。")
    add("- **Q4 首轮重复读取**：`f1-A-Q4-r1` 与 `f1-B-Q4-r1` 在首轮都发出了两次相同的无 cursor list（A 在同一 bash 命令内连续两次，其中第二次 `-o /dev/null` 报 exit 23；B 在同一 assistant turn 并发调用原生 list 与 bash list）。第一次得到 seq 50（触发更正），第二次得到 seq 51；两者都选择 seq 50 作列表基线、用其游标续读，并另行报告 seq 51。这是模型行为而非服务端触发错误；它使「另起一次读取」提前发生，所以 Q4 的口径应以请求轨迹为准，不只看最终回答。")
    add("- **评分**：自动评分基于关键词/正则与请求轨迹；人工复核按同规则读取完整回答；自动/人工不一致项已列出；`partial` 不计入「正确回答」成本分母。")
    add("")

    # 6. Conclusions
    add("## 6. 对 docs/05 第 5 节取舍的实测结论与未测项")
    add("")
    add("### 6.1 本次观测到的事实（可证）")
    add("")
    m = summary["groups"]
    for g in summary.get("counts", {}).get("groups", []):
        mm = m[g]["metrics"]
        add(f"- {g} 组：正确 {mm['correct']}/{mm['runs']}；首次查询正确 {mm['first_query_correct']}/{mm['runs']}；依据正确 {mm['evidence_ok']}/{mm['runs']}；输入 token {mm['usage']['input_tokens']}，输出 {mm['usage']['output_tokens']}，缓存读 {mm['usage']['cache_read']}；每正确回答输入 token {mm['cost_per_correct_answer']['input_tokens']:.0f}、输出 {mm['cost_per_correct_answer']['output_tokens']:.0f}（若正确数>0）。")
    add(f"- 常驻提示与工具定义：A 系统提示 {gm.get('A', {}).get('system_prompt_bytes', '')} B、工具定义 {gm.get('A', {}).get('tool_defs_array_bytes', '')} B；B 系统提示 {gm.get('B', {}).get('system_prompt_bytes', '')} B、工具定义 {gm.get('B', {}).get('tool_defs_array_bytes', '')} B；C 系统提示 {gm.get('C', {}).get('system_prompt_bytes', '')} B、工具定义 {gm.get('C', {}).get('tool_defs_array_bytes', '')} B。")
    add("- SKILL_FULL（3818 B）与 SKILL_TRIMMED（1057 B）相差 2761 B/请求；工具定义 B/C 比 A 多 3426 B/请求（4569 vs 1143 数组字节）。")
    e = summary["groups"]
    add(f"- B 组入口：`{e.get('B', {}).get('entry', {}).get('run_entry_modes', {})}`；服务请求来源 `{e.get('B', {}).get('entry', {}).get('service_request_sources', {})}`；C 组 `{e.get('C', {}).get('entry', {}).get('run_entry_modes', {})}`。")
    if all(g in e for g in ("A", "B", "C")):
        ea, eb, ec = (e[g]["entry"] for g in ("A", "B", "C"))
        add(f"- A 组入口：`{ea.get('run_entry_modes', {})}`，服务请求来源 `{ea.get('service_request_sources', {})}`；C 组服务请求来源 `{ec.get('service_request_sources', {})}`。")
        bsrc = eb.get("service_request_sources", {})
        btot = sum(bsrc.values())
        if btot:
            add(f"- B 组服务请求共 {btot} 次，其中 native_tool {bsrc.get('native_tool', 0)} 次（{bsrc.get('native_tool', 0)/btot*100:.1f}%）、bash_curl {bsrc.get('bash_curl', 0)} 次（{bsrc.get('bash_curl', 0)/btot*100:.1f}%）；15 个 run 中 native_only {eb.get('run_entry_modes', {}).get('native_only', 0)}、bash_only {eb.get('run_entry_modes', {}).get('bash_only', 0)}、mixed {eb.get('run_entry_modes', {}).get('mixed', 0)}。")
    add("")
    add("### 6.2 对「是否采用原生只读入口」的取舍")
    add("")
    a_wrong = [x for x in summary.get("failures", {}).get("answer", []) if x.get("group") == "A"]
    bc_wrong = [x for x in summary.get("failures", {}).get("answer", []) if x.get("group") in ("B", "C")]
    add(f"- **正确性（按组）**：A 组错误 {len(a_wrong)} 条（{', '.join(x['run_id'] for x in a_wrong) or '无'}）；B/C 组错误 {len(bc_wrong)} 条。{('A 组唯一错误是 Q2 漏掉 doc-044、误把 doc-004 当作交叉核对对象；该题 B/C 均正确。' if len(a_wrong)==1 and a_wrong[0]['run_id']=='f1-A-Q2-r1' else '')} 这只能说明这批样本里 A 出现了一次可避免的读取/整理错误，不能单独证明原生工具普遍更准；样本量小、模型随机性大。")
    if all(g in summary["groups"] for g in ("A", "B", "C")):
        ma, mb, mc = (summary["groups"][g]["metrics"] for g in ("A", "B", "C"))
        add(f"- **接口处理成本与提示长度**：C 组（精简技能段）系统提示比 A/B 少 2761 B/请求。本次 C 输入 token {mc['usage']['input_tokens']}（较 A 少 {ma['usage']['input_tokens']-mc['usage']['input_tokens']}、较 B 少 {mb['usage']['input_tokens']-mc['usage']['input_tokens']}），每正确回答输入 token {mc['cost_per_correct_answer']['input_tokens']:.0f}（A {ma['cost_per_correct_answer']['input_tokens']:.0f}、B {mb['cost_per_correct_answer']['input_tokens']:.0f}）；同时 C 平均 turns {mc['turns_avg']:.2f} 少于 A {ma['turns_avg']:.2f}、B {mb['turns_avg']:.2f}，但 C 只用原生工具。C 与 B 的正确率相同（15/15），输入/每正确回答成本 C 更低；这说明「工具定义已表达协议时，Skill 不必重复」在本次条件下成立，也说明提示精简与入口选择是同时变化的，不能把全部差异只归给提示字节。")
        add(f"- **A→B（同 SKILL_FULL，仅加原生工具）**：B 输入 token {mb['usage']['input_tokens']}（较 A {mb['usage']['input_tokens']/ma['usage']['input_tokens']*100-100:+.1f}%）、输出 token {mb['usage']['output_tokens']}（{mb['usage']['output_tokens']/ma['usage']['output_tokens']*100-100:+.1f}%）、平均 turns {mb['turns_avg']:.2f}（A {ma['turns_avg']:.2f}）、正确 {mb['correct']}/{mb['runs']}（A {ma['correct']}/{ma['runs']}）；B 服务请求仍有 {summary['groups']['B']['entry']['service_request_sources'].get('bash_curl',0)}/{sum(summary['groups']['B']['entry']['service_request_sources'].values())} 走 bash/curl。即：保留完整 curl Skill 时新增原生工具，输入成本没有下降（工具定义每请求 +3426 B 是常驻成本），只观察到较小的轮次/输出下降和 1 题正确性差异；这组数据不能证明「原生工具本身降低接口处理成本」。")
    add("- **入口可发现性**：B 组保留完整 curl Skill 时，15 个 run 中 native_only 4、bash_only 2、mixed 9；服务请求 native_tool 17（34.7%）、bash_curl 32（65.3%），Q2/Q4/Q5 以 bash 为主（见 4.4）。说明仅注册原生工具不会自动让模型放弃 Skill 里的 curl 写法；本实验的 B 组正是「新增原生工具但旧 Skill 不变」的过渡状态，所以 B 的入口分布是过渡状态的真实观感，不是「原生入口无效」的证据。若要比较「工具可发现性」，应让协议只在工具描述中表达（C 组即如此，15/15 native_only）。")
    add("- **失败可见性与自行纠正**：本次仅出现少数可纠正错误（见 4.1/5.3）；`invalid_filter`/`invalid_cursor` 的错误信息可让模型自行修正（若出现）。原生工具以 `is_error + stage/code/reason` 投递，HTTP 侧以 JSON 错误体投递；两种方式在本次都可见。")
    add("- **取舍建议（基于本次证据）**：若目标只是减少重复协议说明，优先做「工具描述自洽 + Skill 只留判断规则」的 C 型精简；若同时希望降低接口处理步骤/成本，应采用 C 型组合（原生只读入口 + 精简 Skill、移除重复 curl 示例），而不是只加原生工具却保留完整 curl Skill（B 型）——本次 B 型既支付了更大的常驻工具定义，又仍有 65.3% 服务请求走 bash/curl。是否采用原生入口，应看 C 型组合是否在更真实的任务与数据规模上保持正确性与成本优势；单凭本实验不能把效果归因于工具本身。")
    add("")
    add("### 6.3 不能下的结论（证据边界）")
    add("")
    add("- 不能据此断言「原生工具在所有任务/所有模型上降低接口处理成本」：本实验只测了一个模型、一个合成服务、5 题、每 (组,题) 3 次；没有测真实 Saker 控制面的权限、可见范围、快照与大数据量。")
    add("- 不能把 B 与 C 的差异全部归因于「精简协议说明」：B 组入口选择（15 个 run 中 9 个 mixed、2 个 bash_only；服务请求 65.3% 走 bash/curl）本身改变了模型实际处理的协议路径；C 组与 B 组的差异混合了「提示精简」与「入口/写法选择」。")
    add("- 不能把 A 的一次 Q2 错误外推为「HTTP/curl 必然更差」：A 组同时完成了 Q1/Q3/Q4/Q5 的正确样本；错误更像单次模型整理失误。")
    add("- 不能据此断言「原生工具本身降低接口处理成本」：A→B（同 Skill、仅加工具）输入 token 反升 8.3%，且 B 的入口仍以 bash/curl 为主（65.3% 服务请求）；C 的低成本同时包含 Skill 精简与入口切到原生，无法把收益单独归给原生工具。")
    add("- 不能由本实验推断 token 成本的生产曲线：网关缓存命中、并发、会话长度、真实工具结果大小与 Saker 的 Skill/历史注入均未在生产条件测量；字节成本已分别记录，但 token 来自提供方 usage，且缓存读写按提供方口径。")
    add("- 不能推断模型会稳定选择原生入口：B 组在 SKILL_FULL 下仍大量使用 bash/curl（mixed 9/15、bash_only 2/15），只有 4/15 完全走原生；要比较工具可发现性，需另做「Skill 不给 curl 细节」的对照（本实验 C 组即如此，15/15 走原生；C 组仍保留 bash 工具与工具描述）。")
    add("- 未测：真实可见范围/权限拒绝（本实验所有 run 同一令牌可见全部 50 篇）、真实源文档内容与原件读取（仅给路径）、结果超出 8KB/50KB 的截断路径、快照不可用/服务 503 等故障、跨会话历史、压缩、多次续话、真实 Saker 工具审批/裁判。")
    add("")
    add("### 6.4 未测项与后续建议")
    add("")
    add("- 增加模型与重复次数（每 (组,题) ≥5），并按题目分层报告；补充「A 组 + 非 curl 的最小 HTTP 工具」对照以隔离 bash 因素。")
    add("- 单独对照：B 型（保留 SKILL_FULL + 原生工具）vs C 型（SKILL_TRIMMED + 原生工具）vs 新增 D 型（SKILL_TRIMMED + 仅 bash），以分离「工具」与「说明」的贡献。")
    add("- 用真实 Saker 只读接口与真实可见范围/数据量做小规模验证，检查权限、快照与原件可读性；本实验只覆盖合成契约。")
    add("- 补测错误恢复（invalid_cursor、document_not_found、service 503、结果截断）与成本；本实验只自然出现少量可纠正错误。")
    add("")
    add("---")
    add("")
    add("**附：自动/人工一致性明细与逐 run 轨迹**见 `summary.json` 与 `answers.md`；原始消息、工具调用/结果、错误、usage 与最终回答见 `runs.jsonl` / `runs/*.json`。")
    add("")
    path.write_text("\n".join(L) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
