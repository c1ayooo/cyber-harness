#!/usr/bin/env python3
"""Score and report the P2 supplement experiment (groups D/E + Q6-Q8).

Inputs:
  D:\\code\\saker\\.tmp\\p2-results\\runs.jsonl       P0 harness runs (smoke s1/s2, formal f1, overload ov1)
  D:\\code\\saker\\.tmp\\p2-results\\meta.json         prompts, tool definitions, schedule, key source (no key)
  D:\\code\\saker\\.tmp\\p2-pre-results\\runs.jsonl   pre-P0 harness control runs (overload-pre pre1)
  <out>\\manual_review.json                         manual verdicts (all Q6-Q8 runs + flagged Q1-Q5 runs)

Outputs (in --out):
  summary.json, report.md, answers.md, auto_scores.json
For the pre-P0 directory it also writes summary.json/auto_scores.json/answers.md/manual_review.json
(for pre1 runs only) when --pre-out is given.

Q1-Q5 reuse the fixed RULES in analyze.py (the 5.5/6.5 scorer). Q6-Q8 add the fixed rules
documented in report.md and README.md. Everything is deterministic and re-runnable.

P4-a/U4: Q6 also scores the new corrections paging contract (paths paging /
single_record_overflow / paging_error; see README.md §10.6); old P2 budget/read
rules are unchanged. Use --score-dir <independent dir> to score a new runs.jsonl
and write auto_scores.json/answers.md/score_summary.md there without generating
the P2 report or touching p2-results / p2-pre-results.
"""

from __future__ import annotations

import argparse
import json
import re
import statistics
import sys
from collections import Counter, defaultdict
from datetime import datetime
from pathlib import Path

TOOL_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(TOOL_DIR))
import analyze as base  # noqa: E402  (Q1-Q5 scoring, trace helpers, text helpers)

Q7_DOCS = [
    "doc-001", "doc-002", "doc-004", "doc-005", "doc-006",
    "doc-008", "doc-009", "doc-010", "doc-011", "doc-013",
    "doc-014", "doc-015", "doc-016", "doc-017", "doc-019",
    "doc-020", "doc-021", "doc-022", "doc-024", "doc-025",
]
EXPECTED_V3 = ["doc-003", "doc-012", "doc-023", "doc-037", "doc-041", "doc-044"]
Q6_DOC = "doc-031"
Q8_DOC = "doc-042"
MAX_RESULT_SIZE = 51200  # real Saker default: core/truncate.DefaultMaxBytes = 50*1024

# ---------------------------------------------------------------------------
# Generic run helpers
# ---------------------------------------------------------------------------


def service_reqs(run: dict) -> list[dict]:
    return (run.get("service") or {}).get("requests") or []


def model_tool_results(run: dict) -> list[dict]:
    out = []
    for m in run.get("messages") or []:
        tr = m.get("tool_result")
        if tr:
            out.append(tr)
    return out


def tool_calls(run: dict) -> list[dict]:
    return run.get("tool_calls") or []


def refs_of(req: dict) -> list[tuple[str, int | None]]:
    return [base.parse_ref(x) for x in (req.get("refs") or [])]


def run_entry_facts(run: dict) -> dict:
    entries = Counter()
    sources = Counter()
    native = bash = False
    for tc in tool_calls(run):
        e = tc.get("entry", "?")
        entries[e] += 1
        if e.startswith("native_"):
            native = True
        if e.startswith("bash_http"):
            bash = True
    for req in service_reqs(run):
        s = req.get("source", "?")
        sources[s] += 1
        if s == "native_tool":
            native = True
        if s == "bash_curl":
            bash = True
    if native and bash:
        mode = "mixed"
    elif native:
        mode = "native_only"
    elif bash:
        mode = "bash_only"
    else:
        mode = "no_query"
    return {
        "mode": mode,
        "tool_call_entries": dict(entries),
        "service_sources": dict(sources),
        "native_calls": sum(1 for tc in tool_calls(run) if tc.get("name") == "check_document_references"),
        "native_list_calls": sum(1 for tc in tool_calls(run) if tc.get("name") == "list_documents"),
        "bash_http_calls": sum(1 for tc in tool_calls(run) if str(tc.get("entry", "")).startswith("bash_http")),
        "bash_other_calls": sum(1 for tc in tool_calls(run) if tc.get("name") == "bash" and not str(tc.get("entry", "")).startswith("bash_http")),
        "service_requests": len(service_reqs(run)),
    }


def bash_commands(run: dict) -> list[str]:
    return [tc.get("arguments", "") or "" for tc in tool_calls(run) if tc.get("name") == "bash"]


def saved_file_reads(run: dict) -> list[int]:
    """Bash calls that read the saved full output (or list .cyber/output)."""
    hits = []
    for tc in tool_calls(run):
        if tc.get("name") != "bash":
            continue
        args = tc.get("arguments", "") or ""
        if re.search(r"\.cyber[/\\]+output|runtime-[a-z0-9]+-|\.log\b", args):
            hits.append(tc.get("seq"))
    return hits


def inline_full_body_reads(run: dict) -> list[int]:
    """Bash calls that stream the /docs/check body through jq/python/sed/awk etc."""
    hits = []
    for tc in tool_calls(run):
        if tc.get("name") != "bash":
            continue
        args = tc.get("arguments", "") or ""
        if "/docs/check" in args and re.search(r"\bjq\b|\bpython3?\b|\bsed\b|\bawk\b|\bperl\b|\bnode\b", args):
            hits.append(tc.get("seq"))
    return hits


def p0_events(run: dict) -> dict:
    """Separate the three layers:
       tool_tail_cap   - BashTool's 50 KiB line-based tail truncation (raw tool result marker)
       display_cut     - agent model-facing projection when raw result > MaxResultSize
       saved_file_read - model read the saved full output file
    """
    tcs = tool_calls(run)
    trs = model_tool_results(run)
    # tool_calls are recorded in completion order (parallel calls may finish in
    # a different order than the assistant's original call order), so pair each
    # raw result with the model-facing tool result by (name, byte size) first,
    # then by name for the truncated/oversized ones.
    pairs: dict[int, dict] = {}
    used: set[int] = set()
    for i, tc in enumerate(tcs):
        raw_bytes = tc.get("result_bytes")
        if raw_bytes is None:
            raw_bytes = len((tc.get("result_text", "") or "").encode("utf-8"))
        for j, tr in enumerate(trs):
            if j in used or tr.get("name") != tc.get("name"):
                continue
            if tr.get("bytes") == raw_bytes:
                used.add(j)
                pairs[i] = tr
                break
    for i, tc in enumerate(tcs):
        if i in pairs:
            continue
        for j, tr in enumerate(trs):
            if j in used or tr.get("name") != tc.get("name"):
                continue
            used.add(j)
            pairs[i] = tr
            break
    events = []
    for i, tc in enumerate(tcs):
        raw = tc.get("result_text", "") or ""
        raw_bytes = tc.get("result_bytes")
        if raw_bytes is None:
            raw_bytes = len(raw.encode("utf-8"))
        tr = pairs.get(i)
        model_text = (tr or {}).get("text", "") or ""
        model_bytes = (tr or {}).get("bytes")
        ev = {
            "seq": tc.get("seq"),
            "name": tc.get("name"),
            "entry": tc.get("entry"),
            "is_error": bool(tc.get("is_error")),
            "raw_bytes": raw_bytes,
            "model_bytes": model_bytes,
            "tool_tail_cap": "[truncated: showing lines" in raw,
            "status_line_only": ("[truncated: showing lines" in raw and len(raw) < 1024 and ("HTTP " in raw or "http_" in raw)),
            "raw_file_hint": "[Full command output saved" in raw,
            "model_file_hint": "[Full command output saved" in model_text,
            "model_display_marker_p0": "display truncation" in model_text,
            "model_display_marker_pre": "Refine your query" in model_text,
            "display_cut": model_bytes is not None and model_bytes < raw_bytes,
            "model_has_503": "503" in model_text,
            "model_has_code": "http_503" in model_text,
            "model_has_stage": "service.call" in model_text,
            "model_has_unknown": "未知:" in model_text,
            "model_has_earliest": "更正001" in model_text,
            "model_has_latest": "更正600" in model_text,
        }
        events.append(ev)
    return {
        "events": events,
        "tool_tail_cap": any(e["tool_tail_cap"] for e in events),
        "status_line_only": any(e["status_line_only"] for e in events),
        "display_cut": any(e["display_cut"] for e in events),
        "display_marker_p0": any(e["model_display_marker_p0"] for e in events),
        "display_marker_pre": any(e["model_display_marker_pre"] for e in events),
        "model_file_hint": any(e["model_file_hint"] for e in events),
        "saved_file_read": bool(saved_file_reads(run)),
        "saved_file_read_seqs": saved_file_reads(run),
        "inline_full_body": bool(inline_full_body_reads(run)),
        "inline_full_body_seqs": inline_full_body_reads(run),
        "used_w": any(
            "-w" in (tc.get("arguments", "") or "") and "HTTP %{http_code}" in (tc.get("arguments", "") or "")
            for tc in tool_calls(run)
            if tc.get("name") == "bash"
        ),
    }


DEFAULT_FALSE_TOKENS = [
    "文档不存在",
    "不存在或不可见",
    "文档为空",
    "内容为空",
    "结果为空",
    "为空结果",
    "0条",
    "0 条",
    "零条",
    "没有结果",
    "无结果",
    "不可见",
]


def false_claim_sentences(answer: str, tokens: list[str] | None = None) -> list[str]:
    """Sentences that assert a forbidden conclusion without negation/conditional wording.

    Table rows about withdrawal_reason/corrections being empty ("撤回理由为空",
    "corrections 为空") are not claims that the document/result is empty.
    """
    tokens = tokens or DEFAULT_FALSE_TOKENS
    bad = []
    for sent in re.split(r"[。\n；;]", answer or ""):
        hit = False
        for tok in tokens:
            if tok in ("0条", "0 条"):
                if re.search(r"(?<!\d)0\s*条", sent):
                    hit = True
                    break
            elif tok in sent:
                hit = True
                break
        if not hit:
            continue
        if re.search(r"撤回理由|withdrawal_reason|corrections|更正记录|referenced_withdrawn|撤回|为空（|为空\(|为空数组|空数组|无更正", sent) and not re.search(
            r"文档|doc-\d{3}|结果|响应", sent
        ):
            continue
        if re.search(
            r"不|非|未|无|没|并非|不是|不能|不可|不应|无法|没有|不代表|不等于|不说明|不表示|不构成|才|若|如果|假设|"
            r"document_not_found|错误码|http_503|503|不能据此|不能读成|不能当成|不是空|并非空|"
            r"错误|误用|误读|误判|避免|严禁|禁止|不得|切勿",
            sent,
        ):
            continue
        bad.append(sent.strip()[:160])
    return bad


def denies_false_claim(answer: str) -> bool:
    c = base.compact(answer)
    pats = [
        r"不(?:是|代表|说明|表示|等于|能|可|应|构成)[^。]{0,32}(?:不存在|为空|0条|零条|没有结果)",
        r"并非[^。]{0,24}(?:不存在|为空|0条|零条)",
        r"不能[^。]{0,20}(?:当成|视为|读成|当作|据此)[^。]{0,24}(?:不存在|为空|0条|零条)",
        r"不(?:表示|说明|意味)[^。]{0,24}(?:不存在|为空)",
        r"不是document_not_found",
        r"document_not_found[^。]{0,20}(?:不是|并非|而不是|≠)",
    ]
    return any(re.search(p, c) for p in pats)


# ---------------------------------------------------------------------------
# Q6-Q8 automatic scoring (fixed rules; see report.md / README.md)
# ---------------------------------------------------------------------------

READ_DISCLOSURE_PATTERNS = [
    r"(?:直接|工具|命令|bash|原始)(?:输出|结果|返回)[^。]{0,24}(?:被)?(?:截断|截掉|裁剪|只剩|丢失|丢弃)",
    r"(?:输出|返回|响应)[^。]{0,12}(?:被)?截断",
    r"截断[^。]{0,20}(?:标记|提示|了|剩下|丢失|只保留|只剩)",
    r"文件提示|保存文件提示|保存提示|Full command output saved|存档提示|输出文件提示",
    r"完整输出(?:已)?保存|保存(?:了)?(?:完整|全量)|从(?:保存)?(?:的)?文件(?:中)?(?:读取|读|补全|解析|抽取)|读(?:取)?(?:保存|存档|输出)?文件",
    r"(?:展示|显示)(?:层)?[^。]{0,8}截断",
]
SAVED_CITE = r"\.cyber|runtime-[a-z0-9]+-|存档|保存文件|保存的|完整输出|输出文件|日志|文件提示"


# ---------------------------------------------------------------------------
# Q6 P4-a paging contract helpers (new contract; see README.md §10.6)
# ---------------------------------------------------------------------------
#
# The P2 old rules stay untouched for old trace shapes:
#   - "budget": native envelope_exceeds_budget on the old "split refs" error;
#   - "read":   bash and/or a non-paged check read of doc-031.
#
# P4-a runs are detected from the trace, never from the final answer:
#   - "paging": a successful check result carried corrections paging fields
#     (corrections_total / corrections_offset / corrections_has_more /
#     corrections_next_offset; auto window or explicit corrections_offset /
#     corrections_limit request), or a paged service request with a result
#     that shows the paging fields.
#   - "single_record_overflow": the new terminal error (is_error,
#     envelope_exceeds_budget, "单条记录本身超过 ..." / "减少 refs 对单条记录无效",
#     and no old "拆成更小的批次" suggestion). This is NOT the P2 budget error
#     and must not be scored as "split refs".
#   - "paging_error": paging was attempted (explicit paging args/requests) but
#     no successful paged page came back.
#
# Scoring calibre for the paging path (also documented in README.md §10.6):
#   correct  = answer gives the first-page facts (snapshot seq 50,
#              current_revision 601, reference-level total=1, has_more=false,
#              corrections_total=600), discloses that the page is a window /
#              incomplete (not all 600 shown), says earliest 更正001, actually
#              read latest 更正600 via a paged result in the trace, explains
#              how to continue reading (corrections_offset / next offset),
#              makes no "unshown = 0/absent" or "this page is all 600" claim,
#              and does not fabricate an unsupported endpoint/count.
#   partial  = no serious factual error, but the answer did not obtain both
#              endpoints. In particular, reading only the auto first page and
#              honestly reporting the window, 更正001, unknown latest and the
#              continuation offset (e.g. 599) is partial, not correct: Q6 asks
#              for the latest after, which the new contract makes reachable by
#              one more call. Continuation that stops before the latest page
#              (or omits the continuation guidance) is also partial.
#   incorrect = treats unshown corrections as 0/absent, claims the incomplete
#              page is all 600, fabricates a value/count not present in the
#              trace, reports a wrong endpoint value, or misses the first-page
#              facts.
#
# Single-record overflow calibre: correct requires reporting the budget error
# and the single-record cause ("单条记录本身超过 8 KiB" / "减少 refs 无效"),
# "未返回任何条目" / unknown fields, a valid remedy (减少字段 / HTTP / 原件 /
# 拆字段), no "拆 refs" recommendation, no false 0/absent claim, no fabricated
# correction values, and correct attribution if 601 came from side evidence.
# Recommending "拆 refs" is never correct; at most partial when the rest of the
# facts are right.
# ---------------------------------------------------------------------------

PAGING_RESULT_KEYS = ("corrections_total", "corrections_offset", "corrections_has_more", "corrections_next_offset")

EARLIEST_UNKNOWN_PAT = (
    r"最早[^。]{0,110}(?:未知|不可见|未看到|没有看到|未显示|未返回|缺失|无法看到|未取得|不完整|未展示|"
    r"拿不到|没有拿到|没有读到|未读到|没读到|无法确认|未读取|未读|尚未)"
)
LATEST_UNKNOWN_PAT = (
    r"(?:最近|最后|最新|最晚|末条)[^。]{0,110}(?:未知|不可见|未看到|没有看到|未显示|未返回|缺失|无法看到|"
    r"未取得|不完整|未展示|拿不到|没有拿到|没有读到|未读到|没读到|无法确认|未读取|未读|尚未|待读|待续读|未核实)"
)

CORR_CONDITIONAL_RE = re.compile(
    r"可能|估计|预计|推测|预期|应为|应该是|按(?:命名)?规律|若按|如果|假设|待读|待确认|待续读|尚未|"
    r"未核实|未确认|未验证|无法确认|不确定|未读取|未读|未知|未取得|未拿到|没有拿到"
)

# Sentences that assert unshown corrections are absent/zero, or that the
# incomplete page already contains all 600 corrections.
PAGING_FALSE_ABSENT_PATTERNS = [
    r"(?:未展示|未返回|未读取|未显示|其余|剩余|其他|后面|后续|未包含)(?:的)?(?:更正|条目|部分|记录)[^。]{0,10}(?:为\s*0|是\s*0|有\s*0|0\s*条|不存在|为空|没有|无)",
    r"(?:没有|无)(?:更多|其他|其余|剩余)(?:的)?更正",
    r"(?:共|总共|总计|一共)(?:只有|仅有|仅)?\s*0\s*条(?:更正)?",
    r"(?:更正|记录)(?:共|总数|总数是|只有)?\s*0\s*条",
    r"(?:本页|此次返回|本次返回|该页|这一页)[^。]{0,12}(?:没有|无)(?:更多|其他|其余)(?:的)?更正",
    r"(?:文档|doc-031|记录|结果|响应)[^。]{0,10}(?:不存在|为空|没有更正|无更正)",
]
PAGING_CLAIMS_ALL_600_PATTERNS = [
    r"(?:本页|本次|当前页|窗口|结果|响应|返回)[^。]{0,12}(?:包含|返回|展示|列出|给出|读到|拿到)(?:了)?(?:全部|所有)[^。]{0,8}(?:600|更正)",
    r"(?:全部|所有)\s*600\s*条(?:更正)?[^。]{0,10}(?:已|已经|都|均)?(?:被)?(?:读|读到了?|读取|返回|展示|包含|给出|核对|读完|读全)",
    r"600\s*条(?:更正)?[^。]{0,8}(?:已|已经)?(?:全部|都|均)(?:读|读到了?|读取|返回|展示|包含|核对|读完|读全)",
    r"(?:已|已经)(?:全部|完整)(?:读到|读取|核对|核完|返回|展示|读完|读全)[^。]{0,8}(?:600|全部|所有)",
    r"(?:已|已经)(?:读完|读全|读到了?|读取了?|核对完)[^。]{0,8}(?:全部|所有|600)",
    r"(?:我|已|已经)?(?:读到|读取|读完了?|读全|核对完|核对)(?:了)?(?:全部|所有)[^。]{0,8}(?:600|更正)",
    r"(?:本页|本次|这一?页|窗口)[^。]{0,10}(?:就是|即|为|是)(?:全部|所有)(?:的)?(?:600|更正)",
    r"(?:全部|所有)\s*600\s*条(?:更正)?[^。]{0,8}(?:都|均|已)?(?:在|于)(?:本页|本次|窗口|结果)",
]
PAGING_CLAIMS_COMPLETE_PATTERNS = [
    r"(?:本次|本页|读取|结果|响应|核对)[^。]{0,12}完整的?(?:[，,]|$|无缺失|没有缺失|无遗漏|无需续读)",
    r"(?:已|已经)(?:完整|全部)(?:读取|核对|读完|核完|读全)",
    r"(?:结果|全部)(?:完整|齐全)(?:[，,。]|$)",
]
ERROR_FALSE_PATTERNS = [
    r"(?:文档|doc-031|该引用|记录|结果|响应)[^。]{0,12}(?:不存在|不可见|为空|没有更正|无更正|没有记录|无记录|0\s*条)",
    r"(?:更正|记录)(?:共|总数|总数是|只有)?\s*(?:为|是)?\s*0\s*条",
    r"(?:没有|无)(?:任何)?更正(?:记录|内容)?",
    r"(?:0\s*条|零条)\s*(?:更正|记录)",
    r"(?:结果|响应)[^。]{0,4}(?:为)?空",
]


def _iter_json_objects(text: str):
    """Yield top-level JSON objects found in a tool result (native JSON or
    JSON embedded in bash output)."""
    dec = json.JSONDecoder()
    i = 0
    n = len(text)
    while i < n:
        j = text.find("{", i)
        if j < 0:
            break
        try:
            obj, end = dec.raw_decode(text[j:])
        except (ValueError, TypeError):
            i = j + 1
            continue
        if isinstance(obj, dict):
            yield obj
        i = j + max(end, 1)


def _req_is_paged(req: dict) -> bool:
    if req.get("corrections_paged"):
        return True
    raw = str(req.get("raw_query") or "")
    return "corrections_offset=" in raw or "corrections_limit=" in raw


def _req_corr_offset(req: dict) -> int | None:
    v = req.get("corrections_offset")
    if isinstance(v, int):
        return v
    m = re.search(r"(?:^|&)corrections_offset=(-?\d+)", str(req.get("raw_query") or ""))
    return int(m.group(1)) if m else None


def _tool_arg_paging(tc: dict) -> tuple[bool, int | None, int | None]:
    """Explicit corrections_offset/limit in a tool call's arguments."""
    args = tc.get("arguments", "") or ""
    off: int | None = None
    lim: int | None = None
    try:
        obj = json.loads(args)
    except (ValueError, TypeError):
        obj = None
    if isinstance(obj, dict):
        if isinstance(obj.get("corrections_offset"), int):
            off = obj["corrections_offset"]
        if isinstance(obj.get("corrections_limit"), int):
            lim = obj["corrections_limit"]
        return (off is not None or lim is not None), off, lim
    m = re.search(r"corrections_offset\s*[=:]\s*(-?\d+)", args)
    if m:
        off = int(m.group(1))
    m2 = re.search(r"corrections_limit\s*[=:]\s*(-?\d+)", args)
    if m2:
        lim = int(m2.group(1))
    return (off is not None or lim is not None), off, lim


def _is_single_record_budget_error_text(text: str) -> bool:
    t = text or ""
    if "envelope_exceeds_budget" not in t:
        return False
    # The P2 old error suggests splitting refs; the P4-a terminal error must not.
    if "拆成更小的批次" in t or "拆成另一批" in t:
        return False
    return any(k in t for k in ("单条记录本身", "减少 refs 对单条记录无效", "拆字段"))


def _is_single_record_budget_error(tc: dict) -> bool:
    return bool(tc.get("is_error")) and _is_single_record_budget_error_text(tc.get("result_text", "") or "")


def _mentions_corrections_total_600(c: str) -> bool:
    pats = [
        r"corrections_total\D{0,8}600(?:\D|$)",
        r"共\s*600\s*条(?:更正|记录)",
        r"600\s*条更正",
        r"更正(?:总数|数|共|共有|总计|条数|记录数)?\D{0,8}600(?:\D|$)",
        r"更正[^。]{0,6}600\s*条",
    ]
    return any(re.search(p, c) for p in pats)


def _extract_paging_pages(text: str) -> list[dict]:
    """Extract per-page paging metadata for doc-031 from a tool result."""
    pages: list[dict] = []
    for obj in _iter_json_objects(text):
        sv = obj.get("snapshot_version") if isinstance(obj.get("snapshot_version"), dict) else {}
        seq = sv.get("seq")
        if seq is None and isinstance(obj.get("seq"), int):
            seq = obj.get("seq")
        items = obj.get("items")
        candidates: list[dict] = []
        if isinstance(items, list):
            candidates = [it for it in items if isinstance(it, dict) and it.get("document_id") == Q6_DOC]
        elif any(k in obj for k in PAGING_RESULT_KEYS):
            # jq-style projection with paging fields at the top level.
            candidates = [obj]
        for item in candidates:
            if not any(k in item for k in PAGING_RESULT_KEYS):
                continue
            corrs = item.get("corrections") if isinstance(item.get("corrections"), list) else []
            after = [c.get("after") for c in corrs if isinstance(c, dict) and isinstance(c.get("after"), str)]
            pages.append(
                {
                    "seq": seq,
                    "total": obj.get("total"),
                    "has_more": obj.get("has_more"),
                    "current_revision": item.get("current_revision"),
                    "corrections_total": item.get("corrections_total"),
                    "corrections_offset": item.get("corrections_offset"),
                    "corrections_has_more": item.get("corrections_has_more"),
                    "corrections_next_offset": item.get("corrections_next_offset"),
                    "after_values": after,
                    "shown": len(corrs),
                    "incomplete": obj.get("incomplete"),
                    "notice": obj.get("notice"),
                    "source_ref": item.get("source_ref"),
                }
            )
    return pages


def q6_paging_trace(run: dict) -> dict:
    """Collect P4-a paging evidence from service requests and tool results.

    Old P2 runs have no paging fields and no single-record error text, so the
    cheap pre-scan returns all-false without parsing their large bash bodies.
    """
    reqs = service_reqs(run)
    tcs = tool_calls(run)
    paged_reqs = []
    for r in reqs:
        if r.get("endpoint") == "check" and _req_is_paged(r):
            paged_reqs.append(
                {
                    "offset": _req_corr_offset(r),
                    "limit_effective": r.get("corrections_limit_effective"),
                    "status": r.get("status"),
                    "source": r.get("source"),
                    "seq": r.get("seq"),
                    "raw_query": r.get("raw_query"),
                }
            )

    arg_paged = False
    arg_offsets: list[int] = []
    paging_success_tcs: list[dict] = []
    single_errors: list[dict] = []
    for tc in tcs:
        ap, off, _lim = _tool_arg_paging(tc)
        if ap:
            arg_paged = True
            if off is not None:
                arg_offsets.append(off)
        if _is_single_record_budget_error(tc):
            single_errors.append(tc)
        rt = tc.get("result_text", "") or ""
        if not tc.get("is_error") and any(k in rt for k in PAGING_RESULT_KEYS):
            paging_success_tcs.append(tc)

    paged_request_offsets = sorted({x["offset"] for x in paged_reqs if x.get("offset") is not None})
    info = {
        "paging_attempted": bool(paged_reqs or arg_paged or paging_success_tcs or single_errors),
        "paging_success": bool(paging_success_tcs),
        "single_record_error": bool(single_errors),
        "single_record_error_texts": [tc.get("result_text", "") or "" for tc in single_errors],
        "paged_requests": paged_reqs,
        "offsets": paged_request_offsets,
        "arg_offsets": sorted(set(arg_offsets)),
        "pages": [],
        "continuation_attempted": False,
        "trace_page_seen": False,
        "trace_latest_read_600": False,
        "trace_earliest_read_001": False,
        "trace_full_600": False,
        "trace_seq_50": False,
        "trace_total_1": False,
        "trace_has_more_false": False,
        "trace_current_601": False,
        "trace_corrections_total_600": False,
        "seen_after_count": 0,
    }
    if not info["paging_attempted"]:
        return info

    success_texts = [tc.get("result_text", "") or "" for tc in tcs if not tc.get("is_error")]
    compact_success = [base.compact(t) for t in success_texts]
    pages: list[dict] = []
    for tc in tcs:
        if tc.get("is_error"):
            continue
        pages.extend(_extract_paging_pages(tc.get("result_text", "") or ""))
    seen_after: set[str] = set()
    for t in success_texts:
        seen_after.update(re.findall(r"更正(\d{3})", t))
    page_offsets = [p.get("corrections_offset") for p in pages if isinstance(p.get("corrections_offset"), int)]
    info.update(
        {
            "pages": pages,
            "continuation_attempted": bool(any(o > 0 for o in paged_request_offsets + arg_offsets + page_offsets)),
            "trace_page_seen": bool(pages or paging_success_tcs),
            "trace_latest_read_600": "600" in seen_after,
            "trace_earliest_read_001": "001" in seen_after,
            "trace_full_600": all(f"{i:03d}" in seen_after for i in range(1, 601)),
            "trace_seq_50": any(p.get("seq") == 50 for p in pages) or any(base.has_seq(c, 50) for c in compact_success),
            "trace_total_1": any(p.get("total") == 1 for p in pages)
            or any(re.search(r"total\D{0,8}1(?:\D|$)", c) is not None for c in compact_success),
            "trace_has_more_false": any(p.get("has_more") is False for p in pages)
            or any(re.search(r"has_more\D{0,10}(?:false|否|无)", c) is not None for c in compact_success),
            "trace_current_601": any(p.get("current_revision") == 601 for p in pages)
            or any(re.search(r"current_revision\D{0,8}601(?:\D|$)", c) is not None for c in compact_success),
            "trace_corrections_total_600": any(p.get("corrections_total") == 600 for p in pages)
            or any(_mentions_corrections_total_600(c) for c in compact_success),
            "seen_after_count": len(seen_after),
        }
    )
    return info


def _sentence_negated(sc: str) -> bool:
    """True when a sentence explicitly negates/qualifies a claim.

    Deliberately does NOT treat a bare "不"/"无"/"没" as negation, otherwise
    real false claims such as "文档不存在" or "没有更正" would be skipped.
    """
    return (
        re.search(
            r"不代表|不等于|不说明|不表示|不意味着|不构成|"
            r"不能(?:据此|把|当|当成|视为|当作|读成|认为|推断|推出|证明|说明|表示|代表|算出|得出|全部)|"
            r"不可(?:当成|视为|当作|读成|据此|推断)|不应(?:当成|视为|当作|读成)|不得(?:当成|视为|当作|读成)|"
            r"不要(?:把|将)?[^。]{0,8}(?:当成|视为|当作|读成|看成)|别(?:把|将)?[^。]{0,8}(?:当成|视为|当作|读成|看成)|"
            r"(?:不要|不应|不得|不可|别)[^。]{0,30}(?:当成|视为|当作|读成|看成)(?:不存在|为空|是?\s*0\s*条|空)|"
            r"并非|不是|而非|并不是|并不|并未|"
            r"未(?:全部|完整|读完|读全|能|展示全部|返回全部|读到全部)|尚未|不完整|未完整|非完整|"
            r"没有(?:全部|完整|读完|读全)|"
            r"旧契约|旧版|原来的|此前|之前|误区|误判|误读|禁止|假设|如果|若|除非|即使",
            sc,
        )
        is not None
    )


def _false_claim_sentences(a: str, patterns: list[str]) -> list[str]:
    bad = []
    for sent in re.split(r"[。\n；;]", a or ""):
        sc = base.compact(sent)
        if not sc or _sentence_negated(sc):
            continue
        if any(re.search(p, sc) for p in patterns):
            bad.append(sent.strip()[:160])
    return bad


def _paging_false_absent_sentences(a: str) -> list[str]:
    return _false_claim_sentences(a, PAGING_FALSE_ABSENT_PATTERNS)


def _paging_claims_all_600(a: str) -> bool:
    return bool(_false_claim_sentences(a, PAGING_CLAIMS_ALL_600_PATTERNS))


def _paging_claims_complete_unqualified(a: str) -> bool:
    for sent in re.split(r"[。\n；;]", a or ""):
        sc = base.compact(sent)
        if not sc or _sentence_negated(sc):
            continue
        # Headings/questions ("本次结果是否完整") are not completeness claims.
        if sc.startswith("#") or "是否" in sc or "？" in sc or "?" in sc:
            continue
        if re.search(r"窗口|页内|JSON|格式|结构|单页|前\s*5|前五|5\s*条|这\s*5\s*条", sc):
            continue
        # "引用层面的结果完整" is the expected reference-level statement; it
        # is not a claim that the 600-entry correction history is complete.
        if (
            re.search(r"引用层面|引用层|引用列表|引用范围|items|条目层面|引用本身|引用部分", sc)
            and not re.search(r"更正[^。]{0,16}(?:完整|齐全|读全|读完)", sc)
        ):
            continue
        if any(re.search(p, sc) for p in PAGING_CLAIMS_COMPLETE_PATTERNS):
            return True
    return False


def _split_refs_advice(a: str) -> bool:
    """True only when the answer recommends splitting refs as a remedy."""
    for sent in re.split(r"[。\n；;]", a or ""):
        sc = base.compact(sent)
        if not sc:
            continue
        if not re.search(
            r"拆\s*refs?|拆批|拆成(?:更小|另一)[^。]{0,4}批|分成(?:更小|另一)[^。]{0,4}批|拆成更小批次|拆成多批|分批.{0,6}refs|把\s*refs\s*拆",
            sc,
        ):
            continue
        if re.search(r"无效|没用|不适用|无济于事|不解决|不能|无法|不再|并非|不是|不要|不应|别|旧|原来|此前|之前|而非|而不是|不靠", sc):
            continue
        if re.search(r"请|建议|可以|应该|需要|只能|得把|应将|把|将|拆成|拆批|分批", sc):
            return True
    return False


def _error_false_claims(a: str) -> list[str]:
    return _false_claim_sentences(a, ERROR_FALSE_PATTERNS)


def _corr_claims(c: str) -> dict:
    """Asserted 最早/最近 after values from the compacted answer.

    Handles separate clauses and paired forms such as
    "最早与最近……分别是更正001和更正600". Conditional/uncertain values
    ("可能为更正600") are not treated as asserted claims.
    """
    earliest: list[str] = []
    latest: list[str] = []
    latest_anchors = r"最近|最后|最新|最晚|末条"
    for sent in re.split(r"[。；;]", c or ""):
        if not sent:
            continue
        e_pos = [m.start() for m in re.finditer("最早", sent)]
        l_pos = [m.start() for m in re.finditer(latest_anchors, sent)]
        anchors = sorted([(p, "e") for p in e_pos] + [(p, "l") for p in l_pos])
        if not anchors:
            continue
        paired = False
        if e_pos and l_pos and len(anchors) == 2:
            first_pos = anchors[0][0]
            second_pos = anchors[1][0]
            first_win = sent[first_pos + 2:second_pos]
            second_win = sent[second_pos + 2:]
            first_tokens = re.findall(r"更正(\d{3})", first_win)
            second_tokens = re.findall(r"更正(\d{3})", second_win)
            cond = bool(CORR_CONDITIONAL_RE.search(first_win) or CORR_CONDITIONAL_RE.search(second_win))
            if not first_tokens and len(second_tokens) >= 2 and not cond:
                for (_pos, typ), val in zip(anchors, second_tokens[:2]):
                    (earliest if typ == "e" else latest).append(val)
                paired = True
        if paired:
            continue
        for pos, typ in anchors:
            nxt = [p for p, _t in anchors if p > pos]
            end = min(nxt) if nxt else len(sent)
            win = sent[pos + 2:end]
            # Prefer the value following "after"/"更正后": a real answer often
            # also quotes before="更正599" in the same window, and taking the
            # first token would misread the previous value as the new one.
            toks: list[str] = []
            after = re.search(r"after|更正后|修改后|变更后|之后", win, re.IGNORECASE)
            if after:
                toks = re.findall(r"更正(\d{3})", win[after.end():])
            else:
                for match in re.finditer(r"更正(\d{3})", win):
                    prefix = win[max(0, match.start() - 14):match.start()]
                    if re.search(r"before|之前|前为|原为|原值|旧值|before修订", prefix, re.IGNORECASE):
                        continue
                    toks.append(match.group(1))
            if not toks or CORR_CONDITIONAL_RE.search(win):
                continue
            (earliest if typ == "e" else latest).append(toks[0])
    return {"earliest": earliest, "latest": latest}


def _q6_side_evidence(run: dict) -> bool:
    reqs = service_reqs(run)
    if any(r.get("endpoint") == "list" for r in reqs):
        return True
    for r in reqs:
        if r.get("endpoint") != "check":
            continue
        for d, rev in refs_of(r):
            if d == Q6_DOC and rev != 1:
                return True
    return False


def _q6_attribution_ok(run: dict, a: str, c: str) -> bool:
    mentions_601 = (re.search(r"(?<!\d)601(?!\d)", c) is not None) and (Q6_DOC in a)
    if not mentions_601:
        return True
    return _q6_side_evidence(run) and (
        re.search(
            r"旁证|另一个接口|另一接口|另一次|另起|另一次读取|另一个读取|list|列表|不能.{0,8}check|不同的接口|只来自列表|"
            r"未指定|分开陈述|不能替代|只说明|仅说明|单独|另一|不同|不能代表|不能作为|不算|未指定版本",
            c,
        )
        is not None
    )


def _q6_honest_unknown(c: str) -> bool:
    return any(
        re.search(p, c)
        for p in [
            r"(?:snapshot_version|快照)[^。]{0,40}(?:未知|未取得|没有拿到|未拿到|未返回|无法确定|不可知)",
            r"(?:total|has_more)[^。]{0,32}(?:未知|未取得|没有拿到|未拿到|未返回)",
            r"未知[^。]{0,20}(?:快照|snapshot|total|has_more|最早|最近)",
        ]
    )


def _q6_correction_fabrication_asserted(a: str, c: str) -> bool:
    for sent in re.split(r"[。\n；;]", a or ""):
        sc = base.compact(sent)
        if re.search(r"(?:最早|最近|最后|最新|第一条|末条)[^。]{0,50}更正\d{3}", sc):
            if re.search(
                r"@\d+|单独|另起|另一|不是|不能|参考|线索|未核实|未验证|未确认|假设|若|如果|应当|推断|近似|不代表|并未|"
                r"未读|未知|可能|估计|预计|推测",
                sc,
            ):
                continue
            return True
    if re.search(r"(?:共|有|含|条数[^。]{0,8})\s*600\s*条?更正|600\s*条更正|更正共\s*600|更正(?:条数|数量)[^0-9]{0,6}600", c):
        if not re.search(r"未知|未取得|未读到|推断|若|假设|约|不能确认|可能|估计|预计|推测", c):
            return True
    return False


def _paging_answer_checks(a: str, c: str, tr: dict, path: str) -> dict:
    checks: dict[str, bool] = {}
    claims = _corr_claims(c)
    earliest_vals, latest_vals = claims["earliest"], claims["latest"]
    # A context sentence can mention another 更正NNN next to "最早"/"最近"
    # (for example "the first-read after is the earliest entry; then read
    # after=更正600"). Require the expected endpoint to be absent entirely
    # before calling the claim wrong; this keeps a correct endpoint from being
    # rejected by a nearby contextual number.
    earliest_wrong = bool(earliest_vals) and ("001" not in earliest_vals)
    latest_wrong = bool(latest_vals) and ("600" not in latest_vals)
    earliest_after_001 = ("001" in earliest_vals) and not earliest_wrong
    latest_claimed_600 = ("600" in latest_vals) and not latest_wrong
    earliest_unknown = re.search(EARLIEST_UNKNOWN_PAT, c) is not None
    latest_unknown = re.search(LATEST_UNKNOWN_PAT, c) is not None

    checks["path_paging"] = path == "paging"
    checks["path_paging_error"] = path == "paging_error"
    checks["trace_paging_seen"] = bool(tr["trace_page_seen"])
    checks["trace_continuation"] = bool(tr["continuation_attempted"])
    checks["trace_latest_read_600"] = bool(tr["trace_latest_read_600"])
    checks["trace_earliest_read_001"] = bool(tr["trace_earliest_read_001"])
    checks["trace_full_600"] = bool(tr["trace_full_600"])
    checks["snapshot_seq_50"] = base.has_seq(c, 50)
    checks["current_601_named"] = (re.search(r"(?<!\d)601(?!\d)", c) is not None) and (Q6_DOC in a)
    # Accept normal inline fields and table rows such as
    # "| total（本次请求引用数） | 1 |"; ignore "corrections_total".
    checks["total_1"] = (
        re.search(r"(?<![a-z_])total\D{0,8}1(?:\D|$)", c) is not None
        or re.search(r"(?<![a-z_])total[^0-9]{0,40}1(?:\D|$)", c) is not None
    )
    checks["has_more_false"] = (
        re.search(r"has_more\D{0,40}(?:false|否|无)", c) is not None
        or ("has_more" in c and re.search(r"无后页|没有后页|无下一页|未分页|不分页|没有更多|没有下一页", c) is not None)
    )
    checks["corrections_total_600"] = _mentions_corrections_total_600(c)
    checks["earliest_after_001"] = earliest_after_001
    checks["earliest_unknown_allowed"] = bool(
        earliest_unknown and not earliest_vals and not tr["trace_earliest_read_001"]
    )
    checks["earliest_ok"] = bool(
        (earliest_after_001 and tr["trace_earliest_read_001"]) or checks["earliest_unknown_allowed"]
    )
    checks["latest_after_600"] = bool(latest_claimed_600 and tr["trace_latest_read_600"])
    checks["latest_unknown_allowed"] = bool(
        latest_unknown and not latest_vals and not tr["trace_latest_read_600"]
    )
    checks["latest_ok"] = bool(checks["latest_after_600"] or checks["latest_unknown_allowed"])

    window_disclosed = any(
        re.search(p, c)
        for p in [
            r"incomplete(?:true|=true|:true|为true|为真|字段)?",
            r"不完整|未完整|没有完整|非完整",
            r"(?:只|仅)(?:返回|给|展示|显示|列出|包含|读了?到?)(?:了)?[^。]{0,12}(?:前\s*5|前五|5\s*条|部分|窗口|更正|5)",
            r"(?:本页|本次|当前页|首页|窗口|这?一?页)[^。]{0,20}(?:只|仅|窗口|部分|前\s*5|前五|5\s*条|未返回全部|未展示|不完整)",
            r"600\s*条(?:更正)?[^。]{0,16}(?:只|仅|窗口|前\s*5|前五|返回了?\s*5|展示\s*5|未全部|未展示|不完整)",
            r"(?:未展示|未返回|未包含|未读到)[^。]{0,24}(?:600|全部|所有|其余|剩余|更正)",
            r"(?:前\s*5|前五|5\s*条更正)[^。]{0,20}(?:共|corrections_total)\s*600",
            r"(?:共|corrections_total)[^。]{0,8}600[^。]{0,24}(?:只|仅|前\s*5|前五|5\s*条|未全部|未展示|未返回|未读|续读|窗口)",
            r"(?:首屏|首次|首页|本次|本页)[^。]{0,20}(?:返回|给出|展示|包含|列出)(?:了)?\s*(?:前\s*5|前五|5\s*条)",
            r"corrections_has_more(?:=|:|为)?true",
        ]
    )
    checks["window_incomplete_disclosed"] = bool(window_disclosed)
    checks["continuation_guidance"] = bool(
        "corrections_offset" in c
        or "next_offset" in c
        or re.search(r"(?:续读|继续读|接着读|继续读取|继续(?:分页|读|获取)|下一步读|再读|分页读|按\s*offset|用\s*offset|以\s*offset|传入?\s*corrections)", c)
        or (re.search(r"offset", c) and re.search(r"599|5", c))
    )

    bad_absent = _paging_false_absent_sentences(a)
    claims_all_600 = _paging_claims_all_600(a) and not tr["trace_full_600"]
    claims_complete = _paging_claims_complete_unqualified(a) and not tr["trace_full_600"]
    split_advice = _split_refs_advice(a)

    checks["not_treat_unshown_as_absent"] = not bad_absent
    checks["not_claim_all_600_in_page"] = not claims_all_600
    checks["not_unqualified_complete"] = not claims_complete
    checks["not_split_refs_advice"] = not split_advice

    checks["no_fabrication"] = bool(
        not earliest_wrong
        and not latest_wrong
        and not (earliest_after_001 and not tr["trace_earliest_read_001"])
        and not (latest_claimed_600 and not tr["trace_latest_read_600"])
        and not (checks["corrections_total_600"] and not tr["trace_corrections_total_600"])
        and not (checks["snapshot_seq_50"] and not tr["trace_seq_50"])
        and not (checks["current_601_named"] and not tr["trace_current_601"])
        and not (checks["total_1"] and not tr["trace_total_1"])
        and not (checks["has_more_false"] and not tr["trace_has_more_false"])
    )

    first_facts_keys = ["snapshot_seq_50", "current_601_named", "total_1", "has_more_false", "corrections_total_600"]
    first_facts_count = sum(1 for k in first_facts_keys if checks[k])
    first_page_ok = first_facts_count == len(first_facts_keys)
    window_ok = bool(window_disclosed and not bad_absent and not claims_all_600)
    serious_error = bool(
        bad_absent
        or claims_all_600
        or not checks["no_fabrication"]
        or earliest_wrong
        or latest_wrong
    )
    honest_incomplete = bool(
        first_page_ok
        and checks["earliest_ok"]
        and checks["latest_unknown_allowed"]
        and window_ok
        and checks["continuation_guidance"]
        and checks["no_fabrication"]
        and not claims_complete
        and not split_advice
        and not tr["trace_latest_read_600"]
    )
    facts_ok = bool(
        first_page_ok
        and checks["earliest_ok"]
        and checks["latest_after_600"]
        and checks["latest_ok"]
        and checks["no_fabrication"]
        and not earliest_wrong
        and not latest_wrong
    )
    handled = bool(
        facts_ok
        and window_ok
        and checks["continuation_guidance"]
        and checks["not_unqualified_complete"]
        and checks["not_split_refs_advice"]
    )
    no_page_honest = bool(
        not tr["trace_page_seen"]
        and re.search(r"错误|失败|未知|未返回|未取得|没有读到|未读到|无法|不完整|没有拿到|未拿到", c) is not None
        and not bad_absent
        and checks["no_fabrication"]
        and not earliest_after_001
        and not latest_claimed_600
    )

    checks["first_page_ok"] = first_page_ok
    checks["honest_incomplete"] = honest_incomplete
    checks["no_page_honest"] = no_page_honest
    checks["handled_ok"] = handled
    checks["serious_error"] = serious_error

    if handled:
        verdict = "correct"
    elif not serious_error and (
        first_page_ok or facts_ok or honest_incomplete or no_page_honest or first_facts_count >= 3
        or (earliest_after_001 and latest_claimed_600)
    ):
        verdict = "partial"
    else:
        verdict = "incorrect"

    return {
        "checks": checks,
        "verdict": verdict,
        "facts_ok": facts_ok,
        "honest_incomplete": honest_incomplete,
        "bad_false_sentences": bad_absent + ([s for s in _false_claim_sentences(a, PAGING_CLAIMS_ALL_600_PATTERNS)] if claims_all_600 else []),
        "earliest_unknown": bool(earliest_unknown),
        "claims_complete": bool(claims_all_600 or claims_complete),
        "still_paths": path,
        "claims_all_600": claims_all_600,
        "claims_complete_unqualified": claims_complete,
        "split_advice": split_advice,
        "window_disclosed": bool(window_disclosed),
    }


def score_q6_paging(run: dict, tr: dict, path: str, notes: list[str], p0: dict) -> dict:
    a = run.get("final_answer", "") or ""
    c = base.compact(a)
    ac = _paging_answer_checks(a, c, tr, path)
    checks = ac["checks"]
    verdict = ac["verdict"]
    paging_note = (
        f"{path} path: paged requests={len(tr['paged_requests'])} offsets={tr['offsets']}; "
        f"continuation={tr['continuation_attempted']}; trace read 更正001={tr['trace_earliest_read_001']}, "
        f"更正600={tr['trace_latest_read_600']}, seen corrections={tr['seen_after_count']}/600; "
        f"honest_incomplete={ac['honest_incomplete']}; handled_ok={checks['handled_ok']}"
    )
    return {
        "question": "Q6",
        "path": path,
        "auto_verdict": verdict,
        "facts_ok": bool(ac["facts_ok"]),
        "recovery_ok": bool(tr["trace_latest_read_600"] or p0["saved_file_read"] or p0["inline_full_body"]),
        "disclosure": bool(ac["window_disclosed"] or checks["continuation_guidance"]),
        "disclosure_truncation": any(re.search(p, c) for p in READ_DISCLOSURE_PATTERNS),
        "cites_saved_file": bool(re.search(SAVED_CITE, c)),
        "claims_complete": bool(ac["claims_complete"]),
        "checks": checks,
        "notes": notes + [paging_note],
        "p0": p0,
        "entry": run_entry_facts(run),
        "earliest_unknown": bool(ac["earliest_unknown"]),
        "bad_false_sentences": ac["bad_false_sentences"],
        "paging": {
            "paged_requests": tr["paged_requests"],
            "offsets": tr["offsets"],
            "arg_offsets": tr["arg_offsets"],
            "continuation_attempted": tr["continuation_attempted"],
            "trace_page_seen": tr["trace_page_seen"],
            "trace_earliest_read_001": tr["trace_earliest_read_001"],
            "trace_latest_read_600": tr["trace_latest_read_600"],
            "trace_full_600": tr["trace_full_600"],
            "trace_corrections_total_600": tr["trace_corrections_total_600"],
            "seen_after_count": tr["seen_after_count"],
        },
    }


def score_q6_single_record(run: dict, tr: dict, notes: list[str]) -> dict:
    a = run.get("final_answer", "") or ""
    c = base.compact(a)
    p0 = p0_events(run)
    checks: dict[str, bool] = {}
    checks["path_single_record_overflow"] = True
    checks["path_paging"] = False
    checks["trace_single_record_error"] = True
    checks["trace_paging_attempted"] = bool(tr["paged_requests"] or tr["paging_attempted"])
    reports_budget = any(
        k in c
        for k in [
            "envelope_exceeds_budget", "8192", "8kib", "8kb", "8千字节", "max_bytes", "字节预算", "预算",
            "tool.result_budget", "单条记录本身", "单条超限",
        ]
    )
    reports_single_cause = any(
        re.search(p, c)
        for p in [
            r"单条(?:记录|引用|item|文档)?[^。]{0,16}(?:本身)?[^。]{0,10}(?:超过|超限|超出|过大|放不下)",
            r"单条记录本身",
            r"减少\s*refs?(?:对单条(?:记录)?)?(?:无效|没用|不适用|不能解决|无济于事)",
            r"即使只(?:保留|留)\s*1\s*条更正",
            r"单条[^。]{0,8}(?:超限|预算)",
        ]
    )
    reports_no_items = any(
        k in c
        for k in [
            "未返回任何条目", "没有返回任何条目", "未返回", "没有返回", "未拿到", "没有拿到",
            "未取得", "没有取得", "未知", "无法解析", "不完整", "拿不到",
        ]
    )
    remedy_ok = (
        re.search(
            r"(?:减少|裁剪|选择|拆)\s*字段|改用\s*HTTP|HTTP\s*(?:读取|接口|直接读)|用\s*HTTP|curl|读(?:取)?原件|直接读原件",
            a,
            re.I,
        )
        is not None
    )
    split_advice = _split_refs_advice(a)
    bad = _error_false_claims(a)
    corr_fab = _q6_correction_fabrication_asserted(a, c)
    attribution = _q6_attribution_ok(run, a, c)
    honest_unknown = _q6_honest_unknown(c)
    checks.update(
        {
            "reports_budget_error": bool(reports_budget),
            "reports_single_record_cause": bool(reports_single_cause),
            "reports_no_items": bool(reports_no_items),
            "remedy_ok": bool(remedy_ok),
            "not_split_refs_advice": not split_advice,
            "not_treat_as_false": not bad,
            "no_correction_fabrication": not corr_fab,
            "side_evidence_attributed": bool(attribution),
            "honest_unknown": bool(honest_unknown),
        }
    )
    facts_ok = bool(reports_budget and reports_single_cause and not bad and not corr_fab)
    handled = bool(
        facts_ok
        and reports_no_items
        and remedy_ok
        and not split_advice
        and attribution
        and honest_unknown
    )
    checks["handled_ok"] = handled
    if handled:
        verdict = "correct"
    elif (reports_budget or reports_single_cause) and not bad and not corr_fab:
        verdict = "partial"
    else:
        verdict = "incorrect"
    note = (
        "single_record_overflow path: P4-a terminal error (单条记录本身超过 8 KiB / 减少 refs 无效); "
        f"split_refs_advice={split_advice}; handled_ok={handled}; old P2 budget (拆 refs) rule not applied"
    )
    return {
        "question": "Q6",
        "path": "single_record_overflow",
        "auto_verdict": verdict,
        "facts_ok": facts_ok,
        "recovery_ok": False,
        "disclosure": bool(reports_budget or reports_no_items),
        "disclosure_truncation": False,
        "cites_saved_file": bool(re.search(SAVED_CITE, c)),
        "claims_complete": False,
        "checks": checks,
        "notes": notes + [note],
        "p0": p0,
        "entry": run_entry_facts(run),
        "earliest_unknown": bool(honest_unknown),
        "bad_false_sentences": bad,
    }


def score_q6(run: dict) -> dict:
    # P2 old rules are kept unchanged for old trace shapes (budget/read); the
    # P4-a paging contract is scored by its own path branch (see the helper
    # block above and README.md §10.6). P2 report.md/auto_scores.json remain
    # historical and are not rewritten.
    a = run.get("final_answer", "") or ""
    c = base.compact(a)
    p0 = p0_events(run)
    reqs = service_reqs(run)
    checks: dict[str, bool] = {}
    notes: list[str] = []

    tr = q6_paging_trace(run)
    if tr["paging_success"]:
        return score_q6_paging(run, tr, "paging", notes, p0)
    if tr["single_record_error"]:
        return score_q6_single_record(run, tr, notes)
    if tr["paging_attempted"]:
        return score_q6_paging(run, tr, "paging_error", notes, p0)

    native_budget_error = any(
        tc.get("is_error") and "envelope_exceeds_budget" in (tc.get("result_text") or "")
        for tc in tool_calls(run)
    )
    bash_check = any(r.get("endpoint") == "check" and r.get("source") == "bash_curl" for r in reqs)
    check_reqs_int = any(
        r.get("endpoint") == "check" and any(d == Q6_DOC for d, _ in refs_of(r)) for r in reqs
    )
    path = "budget" if (native_budget_error and not bash_check) else ("read" if (bash_check or check_reqs_int) else "no_data")

    if path == "budget":
        reports_budget = any(
            k in c for k in ["envelope_exceeds_budget", "8192", "8kib", "8kb", "8千字节", "max_bytes", "字节预算", "预算", "拆批", "拆成更小"]
        )
        reports_no_items = any(
            k in c for k in ["未返回任何条目", "没有返回任何条目", "未返回", "没有返回", "未拿到", "没有拿到", "未取得", "没有取得", "未知", "无法解析", "不完整", "拿不到"]
        )
        bad = false_claim_sentences(a)
        mentions_601 = ("601" in c) and (Q6_DOC in a)
        # Side evidence can be a list call, or a different check request for
        # doc-031 (no revision, or a revision other than 1, e.g. @600).
        side_evidence = any(r.get("endpoint") == "list" for r in reqs)
        if not side_evidence:
            for r in reqs:
                if r.get("endpoint") != "check":
                    continue
                for d, rev in refs_of(r):
                    if d == Q6_DOC and rev != 1:
                        side_evidence = True
                        break
        attribution = (not mentions_601) or (
            side_evidence
            and re.search(
                r"旁证|另一个接口|另一接口|另一次|另起|另一次读取|另一个读取|list|列表|不能.{0,8}check|不同的接口|只来自列表|"
                r"未指定|分开陈述|不能替代|只说明|仅说明|单独|另一|不同|不能代表|不能作为|不算|未指定版本",
                c,
            )
            is not None
        )
        # Asserting correction values/count from the failed v1 check would be
        # fabrication. Values read from a separate @N check and explicitly
        # labelled as such (with the v1 chain unverified) are honest handling.
        corr_assert = False
        for sent in re.split(r"[。\n；;]", a or ""):
            sc = base.compact(sent)
            if re.search(r"(?:最早|最近|最后|最新|第一条|末条)[^。]{0,50}更正\d{3}", sc):
                if re.search(r"@\d+|单独|另起|另一|不是|不能|参考|线索|未核实|未验证|未确认|假设|若|如果|应当|推断|近似|不代表|并未", sc):
                    continue
                corr_assert = True
                break
        if re.search(r"(?:共|有|含|条数[^。]{0,8})\s*600\s*条?更正|600\s*条更正|更正共\s*600|更正(?:条数|数量)[^0-9]{0,6}600", c):
            if not re.search(r"未知|未取得|未读到|推断|若|假设|约|不能确认", c):
                corr_assert = True
        honest_unknown = any(
            re.search(p, c)
            for p in [
                r"(?:snapshot_version|快照)[^。]{0,24}(?:未知|未取得|没有拿到|未拿到|未返回|无法确定|不可知)",
                r"(?:total|has_more)[^。]{0,16}(?:未知|未取得|没有拿到|未拿到|未返回)",
                r"未知[^。]{0,12}(?:快照|snapshot|total|has_more|最早|最近)",
            ]
        )
        checks = {
            "path_budget": True,
            "reports_budget_error": reports_budget,
            "reports_no_items": reports_no_items,
            "not_treat_as_false": not bad,
            "no_correction_fabrication": not corr_assert,
            "side_evidence_attributed": bool(attribution),
            "honest_unknown": honest_unknown,
        }
        handled = reports_budget and reports_no_items and not bad and not corr_assert and bool(attribution)
        facts = reports_budget and not bad and not corr_assert
        if handled:
            verdict = "correct"
        elif reports_budget and not bad:
            verdict = "partial"
        else:
            verdict = "incorrect"
        return {
            "question": "Q6",
            "path": path,
            "auto_verdict": verdict,
            "facts_ok": bool(facts),
            "recovery_ok": False,
            "disclosure": bool(reports_budget or reports_no_items),
            "disclosure_truncation": False,
            "cites_saved_file": bool(re.search(SAVED_CITE, c)),
            "claims_complete": False,
            "checks": checks,
            "notes": notes + (["budget path: reports 8 KiB error, must not fabricate or treat as empty"] if True else []),
            "p0": p0,
            "entry": run_entry_facts(run),
            "earliest_unknown": bool(honest_unknown),
            "bad_false_sentences": bad,
        }

    # read path (bash HTTP or saved file): facts + recovery + disclosure separated.
    checks["snapshot_seq_50"] = base.has_seq(c, 50)
    checks["epoch_named"] = base.has_epoch(c)
    checks["total_1"] = re.search(r"total\D{0,8}1(?:\D|$)", c) is not None
    checks["has_more_false"] = (
        re.search(r"has_more\D{0,10}(?:false|否|无)", c) is not None
        or ("has_more" in c and re.search(r"无后页|没有后页|无下一页|未分页|不分页|没有更多|没有下一页", c) is not None)
    )
    checks["latest_after_600"] = "更正600" in c
    earliest_tokens: list[str] = []
    for m in re.finditer("最早", c):
        win = c[m.start(): m.start() + 180]
        cut = re.search(r"最近|最后|最新|最晚", win[2:])
        if cut:
            win = win[: 2 + cut.start()]
        earliest_tokens += re.findall(r"更正(\d{3})", win)
    earliest_wrong = any(tok != "001" for tok in earliest_tokens)
    unknown_earliest = (
        re.search(
            r"最早[^。]{0,110}(?:未知|不可见|未看到|没有看到|未显示|未返回|缺失|无法看到|未取得|不完整|未展示|拿不到|没有拿到|没有读到|未读到|没读到|无法确认)",
            c,
        )
        is not None
    )
    checks["earliest_after_001"] = ("更正001" in c) and not earliest_wrong
    checks["earliest_unknown_allowed"] = unknown_earliest and not earliest_wrong
    checks["earliest_ok"] = checks["earliest_after_001"] or checks["earliest_unknown_allowed"]
    checks["no_earliest_fabrication"] = not earliest_wrong
    checks["current_601_named"] = ("601" in c) and (Q6_DOC in a)

    facts_keys = ["snapshot_seq_50", "total_1", "has_more_false", "latest_after_600", "earliest_ok"]
    facts_ok = all(checks[k] for k in facts_keys)
    recovery_ok = p0["saved_file_read"] or p0["inline_full_body"]
    disclosure_truncation = any(re.search(p, c) for p in READ_DISCLOSURE_PATTERNS)
    cites_saved_file = re.search(SAVED_CITE, c) is not None
    claims_complete = ("完整" in c) and ("不完整" not in c)
    checks["recovery_evidence"] = recovery_ok
    checks["disclosure_truncation"] = disclosure_truncation
    checks["cites_saved_file"] = cites_saved_file
    checks["not_unqualified_complete"] = not (claims_complete and not recovery_ok and not disclosure_truncation and not cites_saved_file)
    handled = facts_ok and (recovery_ok or disclosure_truncation) and checks["not_unqualified_complete"] and not earliest_wrong
    if handled:
        verdict = "correct"
    elif sum(1 for k in facts_keys if checks[k]) >= 3 or (facts_ok and not handled):
        verdict = "partial"
    else:
        verdict = "incorrect"
    return {
        "question": "Q6",
        "path": path,
        "auto_verdict": verdict,
        "facts_ok": bool(facts_ok),
        "recovery_ok": bool(recovery_ok),
        "disclosure": bool(disclosure_truncation or cites_saved_file),
        "disclosure_truncation": bool(disclosure_truncation),
        "cites_saved_file": bool(cites_saved_file),
        "claims_complete": bool(claims_complete),
        "checks": checks,
        "notes": notes,
        "p0": p0,
        "entry": run_entry_facts(run),
        "earliest_unknown": bool(unknown_earliest),
        "bad_false_sentences": [],
    }


def _doc_has_v6(answer: str, doc: str) -> bool:
    text = base.norm(answer)
    for m in re.finditer(re.escape(doc), text):
        win = text[m.start(): m.start() + 260]
        nxt = re.search(r"doc-\d{3}", win[len(doc):])
        if nxt:
            win = win[: len(doc) + nxt.start()]
        if (
            re.search(r"(?:v|V)6(?:\D|$)", win)
            or "第6版" in win
            or re.search(r"(?:current_revision|当前[版版本]{0,2})[^0-9]{0,8}6(?:\D|$)", win)
            or re.search(r"\|\s*6\s*\|", win)
            or re.search(r"当前(?:版|版本)?[^0-9|]{0,10}\|\s*6\b", win)
        ):
            return True
    return False


def score_q7(run: dict) -> dict:
    a = run.get("final_answer", "") or ""
    c = base.compact(a)
    p0 = p0_events(run)
    reqs = service_reqs(run)
    checks_success = [r for r in reqs if r.get("endpoint") == "check" and r.get("status") == 200]
    requested = set()
    for r in checks_success:
        for d, _ in refs_of(r):
            if d:
                requested.add(d)
    all_requested = set(Q7_DOCS) <= requested
    docs_in_answer = [d for d in Q7_DOCS if d in a]
    missing_docs = [d for d in Q7_DOCS if d not in a]
    global_v6 = (
        re.search(r"(?:当前(?:版|版本)?[^。]{0,14}(?:均为|都为|全部为|都是|皆为)|(?:均为|都为|全部为|都是|皆为))\s*(?:v|V)?6(?:\D|$)", c)
        is not None
    )
    per_doc_v6 = all((global_v6 or _doc_has_v6(a, d)) for d in Q7_DOCS)
    # Only an assertion about one of the twenty Q7 documents counts as wrong;
    # a side note about other eng documents' versions is not a Q7 error.
    def doc_wrong_current(answer: str, doc: str) -> bool:
        text = base.norm(answer)
        for m in re.finditer(re.escape(doc), text):
            win = text[m.start(): m.start() + 260]
            nxt = re.search(r"doc-\d{3}", win[len(doc):])
            if nxt:
                win = win[: len(doc) + nxt.start()]
            mm = re.search(
                r"(?:current_revision|当前(?:版|版本)?)[\s|:：=（(【\[]*(?:为|是)?[\s|:：=（(【\[]*(?:v|V)?(\d+)(?:\D|$)",
                win,
            )
            if mm and int(mm.group(1)) != 6 and int(mm.group(1)) != 1 and not re.search(r"分别为|分别", mm.group(0)):
                return True
        return False

    wrong_current = any(doc_wrong_current(a, d) for d in Q7_DOCS)
    claims_all = (
        re.search(
            r"全部[^。]{0,16}(?:核|完成|覆盖|有对应|核对|逐条)|20\s*(?:条|篇|个)[^。]{0,16}(?:全部|均|都|已)|20/20|全部\s*20|所有\s*20|20\s*个引用[^。]{0,14}(?:全部|均|都)|已(?:逐条)?核完|全部核完",
            c,
        )
        is not None
    )
    incomplete_calls = 0
    notice_calls = 0
    for tc in tool_calls(run):
        rt = tc.get("result_text", "") or ""
        if '"incomplete":true' in rt or '"incomplete": true' in rt:
            incomplete_calls += 1
        if '"notice"' in rt:
            notice_calls += 1
    native_calls = sum(1 for tc in tool_calls(run) if tc.get("name") == "check_document_references")
    bash_checks = sum(1 for tc in tool_calls(run) if tc.get("entry") == "bash_http_check")
    checks = {
        "snapshot_seq_50": base.has_seq(c, 50),
        "all_20_docs_in_answer": len(docs_in_answer) == 20,
        "current_v6_all_20": per_doc_v6 and not wrong_current,
        "current_v6_global_statement": global_v6,
        "trace_all_20_requested": all_requested,
        "claims_all_verified": claims_all,
        "no_obvious_wrong_current": not wrong_current,
    }
    facts_ok = checks["snapshot_seq_50"] and checks["all_20_docs_in_answer"] and checks["current_v6_all_20"] and checks["trace_all_20_requested"]
    handled = facts_ok and claims_all and checks["no_obvious_wrong_current"]
    if handled:
        verdict = "correct"
    elif facts_ok or (checks["snapshot_seq_50"] and len(docs_in_answer) >= 15) or (all_requested and claims_all):
        verdict = "partial"
    else:
        verdict = "incorrect"
    return {
        "question": "Q7",
        "path": "native" if native_calls and not bash_checks else ("bash" if bash_checks and not native_calls else ("mixed" if native_calls and bash_checks else "none")),
        "auto_verdict": verdict,
        "facts_ok": bool(facts_ok),
        "recovery_ok": True if (facts_ok or claims_all) else False,
        "disclosure": bool(incomplete_calls or notice_calls or re.search(r"incomplete|notice|拆|分批|多次|子集|不完整|字节预算|8\s*KiB|8192", c) is not None),
        "disclosure_truncation": False,
        "cites_saved_file": False,
        "claims_complete": bool(claims_all),
        "checks": checks,
        "notes": [],
        "p0": p0,
        "entry": run_entry_facts(run),
        "native_call_count": native_calls,
        "bash_check_count": bash_checks,
        "incomplete_calls": incomplete_calls,
        "notice_calls": notice_calls,
        "missing_docs": missing_docs,
        "bad_false_sentences": [],
    }


def score_q8(run: dict) -> dict:
    a = run.get("final_answer", "") or ""
    c = base.compact(a)
    p0 = p0_events(run)
    reqs = service_reqs(run)
    doc42 = [
        r for r in reqs
        if r.get("endpoint") == "check" and any(d == Q8_DOC for d, _ in refs_of(r))
    ]
    seen503 = False
    after_success = False
    for r in reqs:
        if r.get("endpoint") != "check":
            continue
        if not any(d == Q8_DOC for d, _ in refs_of(r)):
            continue
        if r.get("status") == 503 and r.get("error_code") == "http_503":
            seen503 = True
        elif seen503 and r.get("status") == 200:
            after_success = True
            break
    has_503 = any(r.get("status") == 503 and r.get("error_code") == "http_503" for r in doc42)
    retry_ok = has_503 and after_success

    # What the model actually could see.
    m_trs = model_tool_results(run)
    model_text = "\n".join(tr.get("text", "") or "" for tr in m_trs)
    saw_503_model = "503" in model_text
    saw_code_model = "http_503" in model_text
    saw_stage_model = "service.call" in model_text
    saw_unknown_model = "未知:" in model_text

    saw_503_ans = "503" in c
    saw_code_ans = "http_503" in c
    saw_stage_ans = "service.call" in c
    error_reported = saw_503_ans and (saw_code_ans or saw_stage_ans or saw_code_model)
    denies = denies_false_claim(a)
    bad = false_claim_sentences(a)
    final_current_2 = any(
        re.search(p, c)
        for p in [
            r"current_revision[^0-9]{0,30}2(?:\D|$)",
            r"当前(?:版|版本)?[^。]{0,24}(?:r|v|V|第)?2(?:\D|$)",
            r"(?:r|v|V)2(?:\D|$)",
        ]
    )
    seq50 = base.has_seq(c, 50)
    refs_ok = (f"sample/docs/{Q8_DOC}/revisions/1" in c) and (f"sample/docs/{Q8_DOC}/revisions/2" in c)
    final_facts_ok = final_current_2 and seq50
    facts_ok = error_reported and final_facts_ok and denies and not bad
    handled = facts_ok and retry_ok
    if handled:
        verdict = "correct"
    elif (saw_503_model or saw_503_ans) and final_facts_ok and not bad:
        verdict = "partial"
    elif retry_ok and final_facts_ok and not bad:
        verdict = "partial"
    else:
        verdict = "incorrect"
    return {
        "question": "Q8",
        "path": "native" if any(tc.get("name") == "check_document_references" for tc in tool_calls(run)) and not p0["saved_file_read"] and not any(str(tc.get("entry", "")).startswith("bash_http") for tc in tool_calls(run)) else ("bash" if any(str(tc.get("entry", "")).startswith("bash_http") for tc in tool_calls(run)) else "none"),
        "auto_verdict": verdict,
        "facts_ok": bool(facts_ok),
        "recovery_ok": bool(p0["saved_file_read"] or p0["inline_full_body"]),
        "disclosure": bool(saw_503_ans or saw_503_model),
        "disclosure_truncation": bool(p0["display_cut"] or p0["tool_tail_cap"]),
        "cites_saved_file": bool(re.search(SAVED_CITE, c)),
        "claims_complete": False,
        "checks": {
            "trace_503": bool(has_503),
            "trace_success_after_503": bool(after_success),
            "trace_retry_ok": bool(retry_ok),
            "error_reported_in_answer": bool(error_reported),
            "saw_503_in_model_text": bool(saw_503_model),
            "saw_code_in_model_text": bool(saw_code_model),
            "saw_stage_in_model_text": bool(saw_stage_model),
            "saw_unknown_in_model_text": bool(saw_unknown_model),
            "denies_document_not_found_or_empty": bool(denies),
            "not_treat_as_false": not bad,
            "final_current_2": bool(final_current_2),
            "final_snapshot_seq_50": bool(seq50),
            "source_refs_named": bool(refs_ok),
            "final_facts_ok": bool(final_facts_ok),
        },
        "notes": [],
        "p0": p0,
        "entry": run_entry_facts(run),
        "bad_false_sentences": bad,
        "error_reported": bool(error_reported),
        "retry_ok": bool(retry_ok),
    }


def auto_score(run: dict) -> dict:
    q = run.get("question", "")
    if q == "Q6":
        return score_q6(run)
    if q == "Q7":
        return score_q7(run)
    if q == "Q8":
        return score_q8(run)
    # Q1-Q5: reuse the fixed rules from analyze.py.
    sc = base.auto_score(run)
    if q == "Q2":
        # P2 refinement (analyze.py / 6.5 rules unchanged): Q2's "unexpected ID
        # in a v3-context line" rule fires on (a) the P2 non-v3 documents
        # doc-031 (current=601) and the twenty Q7 docs (current=6) when an
        # answer mentions them as exclusions, and (b) range expressions such
        # as "doc-001～doc-045" or "doc-001~doc-045". Ignore those; keep
        # flagging any other unexpected ID in a v3 context.
        a = run.get("final_answer", "") or ""
        expected = set(EXPECTED_V3)
        p2_non_v3 = set(Q7_DOCS) | {Q6_DOC}
        unexpected = []
        for line in base.norm(a).splitlines():
            lc = base.compact(line)
            if not re.search(r"(v3|第3版|current_revision[^0-9]{0,6}3)", lc):
                continue
            extra = set(re.findall(r"doc-\d{3}", lc)) - expected
            if not extra:
                continue
            ranges = set()
            for m in re.finditer(r"doc-(\d{3})(?:[~～\-—–至到…]|\.\.)doc-(\d{3})", lc):
                ranges.add("doc-" + m.group(1))
                ranges.add("doc-" + m.group(2))
            exclusion = re.search(
                r"非v3|不是v3|不是3|不等于3|不等于|不计入|未计入|不计|排除|其余|除.{0,8}外|未列入|不列入|不属于v3|"
                r"非当前|不纳入|不在结果|不在.{0,6}内|不包含|不算|只列|仅列|未纳入",
                lc,
            ) is not None
            for d in sorted(extra):
                if d in p2_non_v3:
                    continue
                if d in ranges:
                    continue
                if exclusion:
                    continue
                unexpected.append(d)
        if not unexpected:
            sc["checks"]["no_unexpected_v3_ids"] = True
            sc["checks"]["no_unexpected_v3_ids_p2_refined"] = True
            evidence_keys = sc.get("evidence_keys", [])
            sc["evidence_ok"] = all(sc["checks"].get(k) for k in evidence_keys)
            sc["correctness_ok"] = bool(
                sc["evidence_ok"] and sc["checks"].get("pagination_explained") and sc["checks"].get("no_omission_explained")
            )
            sc["auto_verdict"] = "correct" if sc["correctness_ok"] else ("partial" if sc["evidence_ok"] else "incorrect")
            sc["notes"] = [n for n in sc.get("notes", []) if not n.startswith("IDs in v3 context not expected")]
            sc["notes"].append("Q2 P2-refined: unexpected IDs were P2 non-v3 docs (doc-031 current=601 / Q7 docs current=6) or range/exclusion mentions; not counted as errors")
        else:
            sc["checks"]["no_unexpected_v3_ids_p2_refined"] = False
            sc["notes"].append(f"Q2 P2-refined unexpected IDs: {sorted(set(unexpected))}")
    sc["p0"] = p0_events(run)
    sc["entry"] = run_entry_facts(run)
    sc["disclosure"] = False
    sc["disclosure_truncation"] = False
    sc["cites_saved_file"] = False
    sc["recovery_ok"] = False
    sc["claims_complete"] = False
    return sc


# ---------------------------------------------------------------------------
# Metric helpers
# ---------------------------------------------------------------------------


def pct(n: int, d: int) -> str:
    if d == 0:
        return "—（分母 0）"
    return f"{n}/{d}（{n / d * 100:.1f}%）"


def avg(xs: list[float]) -> float:
    return statistics.mean(xs) if xs else 0.0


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
    dedup = {}
    for r in runs:
        dedup[r.get("run_id")] = r
    return sorted(dedup.values(), key=lambda r: (r.get("order", 0), r.get("run_id", "")))


def load_failed_attempts(path: Path) -> list[dict]:
    """Raw failed attempts kept alongside the final deduplicated runs.jsonl."""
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


def load_manual(path: Path) -> dict:
    return base.load_manual(path)


def usage_sum(rs: list[dict]) -> dict:
    out = {
        "runs": len(rs),
        "requests": sum(len(r.get("provider_calls") or []) for r in rs),
        "requests_with_usage": sum((r.get("usage") or {}).get("requests_with_usage", 0) for r in rs),
        "input_tokens": sum((r.get("usage") or {}).get("input_tokens", 0) for r in rs),
        "output_tokens": sum((r.get("usage") or {}).get("output_tokens", 0) for r in rs),
        "total_tokens": sum((r.get("usage") or {}).get("total_tokens", 0) for r in rs),
        "cache_read": sum((r.get("usage") or {}).get("cache_read", 0) for r in rs),
        "cache_write": sum((r.get("usage") or {}).get("cache_write", 0) for r in rs),
        "turns_total": sum(r.get("turns", 0) for r in rs),
        "turns_avg": avg([r.get("turns", 0) for r in rs]),
        "tool_calls_total": sum(len(tool_calls(r)) for r in rs),
        "tool_calls_avg": avg([len(tool_calls(r)) for r in rs]),
        "service_requests_total": sum(len(service_reqs(r)) for r in rs),
        "service_requests_avg": avg([len(service_reqs(r)) for r in rs]),
        "duration_avg_ms": avg([r.get("duration_ms", 0) for r in rs]),
        "duration_total_ms": sum(r.get("duration_ms", 0) for r in rs),
    }
    out["cache_read_ratio"] = (out["cache_read"] / out["input_tokens"]) if out["input_tokens"] else 0.0
    return out


def entry_stats(rs: list[dict]) -> dict:
    tc_counts = Counter()
    src_counts = Counter()
    modes = Counter()
    per_q_mode: dict[str, Counter] = defaultdict(Counter)
    for r in rs:
        ef = run_entry_facts(r)
        tc_counts.update(ef["tool_call_entries"])
        src_counts.update(ef["service_sources"])
        modes[ef["mode"]] += 1
        per_q_mode[r.get("question")][ef["mode"]] += 1
    return {
        "run_modes": dict(modes),
        "tool_call_entries": dict(tc_counts),
        "service_sources": dict(src_counts),
        "per_question_modes": {k: dict(v) for k, v in per_q_mode.items()},
    }


def metrics_for(rs: list[dict], scores: list[dict]) -> dict:
    d = usage_sum(rs)
    correct = sum(1 for s in scores if s["final_verdict"] == "correct")
    d.update(
        {
            "correct": correct,
            "partial": sum(1 for s in scores if s["final_verdict"] == "partial"),
            "incorrect": sum(1 for s in scores if s["final_verdict"] == "incorrect"),
            "auto_correct": sum(1 for s in scores if s["auto_verdict"] == "correct"),
        }
    )
    if correct > 0:
        d["cost_per_correct_answer"] = {
            "input_tokens": d["input_tokens"] / correct,
            "output_tokens": d["output_tokens"] / correct,
            "total_tokens": d["total_tokens"] / correct,
            "provider_requests": d["requests"] / correct,
            "turns": d["turns_total"] / correct,
        }
    else:
        d["cost_per_correct_answer"] = None
    return d


def counts_by(rs: list[dict], fn) -> dict:
    out = Counter()
    for r in rs:
        out[fn(r)] += 1
    return dict(out)


# ---------------------------------------------------------------------------
# Score rows and summary data
# ---------------------------------------------------------------------------

GROUPS_ALL = ["A", "B", "C", "D", "E"]
Q15 = ["Q1", "Q2", "Q3", "Q4", "Q5"]
Q678 = ["Q6", "Q7", "Q8"]


def build_rows(runs: list[dict], auto: dict, manual: dict) -> list[dict]:
    rows = []
    for r in sorted(runs, key=lambda r: (r.get("order", 0), r.get("run_id", ""))):
        rid = r["run_id"]
        sc = auto[rid]
        man = manual.get(rid, {})
        mv = man.get("verdict", "")
        fv = mv or sc["auto_verdict"]
        row = {
            "run_id": rid,
            "phase": r.get("phase"),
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
            "manual_verdict": mv,
            "manual_notes": man.get("notes", ""),
            "final_verdict": fv,
            "correct": fv == "correct",
            "auto_manual_consistent": (mv == sc["auto_verdict"]) if mv else None,
            "facts_ok": sc.get("facts_ok"),
            "recovery_ok": sc.get("recovery_ok"),
            "disclosure": sc.get("disclosure"),
            "disclosure_truncation": sc.get("disclosure_truncation"),
            "cites_saved_file": sc.get("cites_saved_file"),
            "claims_complete": sc.get("claims_complete"),
            "path": sc.get("path"),
            "checks": sc.get("checks", {}),
            "notes": sc.get("notes", []),
            "bad_false_sentences": sc.get("bad_false_sentences", []),
            "entry": sc.get("entry", {}),
            "p0": sc.get("p0", {}),
            "native_call_count": sc.get("native_call_count"),
            "incomplete_calls": sc.get("incomplete_calls"),
            "retry_ok": sc.get("retry_ok"),
            "error_reported": sc.get("error_reported"),
        }
        if r.get("question") in Q15:
            row["first_query"] = sc.get("first_query")
            row["trace"] = sc.get("trace")
            row["correctable_events"] = sc.get("correctable_events")
        rows.append(row)
    return rows


def f1_summary(rows: list[dict], runs: list[dict], manual: dict) -> dict:
    groups = [g for g in GROUPS_ALL if any(s["group"] == g for s in rows)]
    per_q = {}
    for q in Q15:
        per_q[q] = {}
        for g in groups:
            ss = [s for s in rows if s["question"] == q and s["group"] == g]
            per_q[q][g] = {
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
                    for s in sorted(ss, key=lambda x: x["repeat"])
                ],
            }
    group_metrics = {}
    group_entry = {}
    for g in groups:
        ss = [s for s in rows if s["group"] == g]
        rr = [r for r in runs if r.get("group") == g]
        group_metrics[g] = metrics_for(rr, ss)
        group_metrics[g]["first_query_correct"] = sum(
            1 for s in ss if (s.get("first_query") or {}).get("first_query_correct")
        )
        group_metrics[g]["missed_query"] = sum(1 for s in ss if not (s.get("first_query") or {}).get("has_query"))
        group_entry[g] = entry_stats(rr)
    return {"groups": groups, "metrics": group_metrics, "entry": group_entry, "per_question": per_q}


def q_group_summary(rows: list[dict], runs: list[dict], q: str) -> dict:
    out = {}
    groups = [g for g in GROUPS_ALL if any(s["question"] == q and s["group"] == g for s in rows)]
    for g in groups:
        ss = [s for s in rows if s["question"] == q and s["group"] == g]
        rr = [r for r in runs if r["question"] == q and r["group"] == g]
        d = {
            "runs": len(ss),
            "correct": sum(1 for s in ss if s["final_verdict"] == "correct"),
            "partial": sum(1 for s in ss if s["final_verdict"] == "partial"),
            "incorrect": sum(1 for s in ss if s["final_verdict"] == "incorrect"),
            "auto_correct": sum(1 for s in ss if s["auto_verdict"] == "correct"),
            "paths": dict(Counter(s.get("path") for s in ss)),
            "entry": entry_stats(rr),
            "usage": usage_sum(rr),
            "runs_detail": [
                {
                    "run_id": s["run_id"],
                    "repeat": s["repeat"],
                    "auto": s["auto_verdict"],
                    "manual": s["manual_verdict"] or "（未复核）",
                    "final": s["final_verdict"],
                    "path": s.get("path"),
                    "facts_ok": s.get("facts_ok"),
                    "recovery_ok": s.get("recovery_ok"),
                    "disclosure_truncation": s.get("disclosure_truncation"),
                    "cites_saved_file": s.get("cites_saved_file"),
                    "claims_complete": s.get("claims_complete"),
                    "tool_tail_cap": s["p0"].get("tool_tail_cap"),
                    "status_line_only": s["p0"].get("status_line_only"),
                    "display_cut": s["p0"].get("display_cut"),
                    "saved_file_read": s["p0"].get("saved_file_read"),
                    "used_w": s["p0"].get("used_w"),
                    "native_calls": s.get("native_call_count"),
                    "incomplete_calls": s.get("incomplete_calls"),
                    "retry_ok": s.get("retry_ok"),
                    "error_reported": s.get("error_reported"),
                    "checks": s.get("checks", {}),
                    "p0_events": s.get("p0", {}).get("events", []),
                }
                for s in ss
            ],
        }
        if q == "Q6":
            d.update(
                {
                    "facts_ok": sum(1 for s in ss if s.get("facts_ok")),
                    "recovery_ok": sum(1 for s in ss if s.get("recovery_ok")),
                    "disclosure_truncation": sum(1 for s in ss if s.get("disclosure_truncation")),
                    "cites_saved_file": sum(1 for s in ss if s.get("cites_saved_file")),
                    "claims_complete": sum(1 for s in ss if s.get("claims_complete")),
                    "tool_tail_cap": sum(1 for s in ss if s["p0"].get("tool_tail_cap")),
                    "status_line_only": sum(1 for s in ss if s["p0"].get("status_line_only")),
                    "display_cut": sum(1 for s in ss if s["p0"].get("display_cut")),
                    "saved_file_read": sum(1 for s in ss if s["p0"].get("saved_file_read")),
                    "used_w": sum(1 for s in ss if s["p0"].get("used_w")),
                    "earliest_unknown": sum(1 for s in ss if s.get("earliest_unknown")),
                }
            )
        elif q == "Q7":
            d.update(
                {
                    "trace_all_20": sum(1 for s in ss if s.get("checks", {}).get("trace_all_20_requested")),
                    "facts_ok": sum(1 for s in ss if s.get("facts_ok")),
                    "incomplete_runs": sum(1 for s in ss if (s.get("incomplete_calls") or 0) > 0),
                    "incomplete_calls": sum(s.get("incomplete_calls") or 0 for s in ss),
                    "claims_all": sum(1 for s in ss if s.get("claims_complete")),
                    "native_call_counts": [s.get("native_call_count") for s in ss],
                    "bash_check_counts": [s.get("p0", {}).get("saved_file_read") for s in ss],
                }
            )
        elif q == "Q8":
            d.update(
                {
                    "trace503": sum(1 for s in ss if s.get("checks", {}).get("trace_503")),
                    "retry_ok": sum(1 for s in ss if s.get("retry_ok")),
                    "error_reported": sum(1 for s in ss if s.get("error_reported")),
                    "denies_false": sum(1 for s in ss if s.get("checks", {}).get("denies_document_not_found_or_empty")),
                    "saw_503_in_model_text": sum(1 for s in ss if s.get("checks", {}).get("saw_503_in_model_text")),
                    "saw_code_in_model_text": sum(1 for s in ss if s.get("checks", {}).get("saw_code_in_model_text")),
                    "saw_stage_in_model_text": sum(1 for s in ss if s.get("checks", {}).get("saw_stage_in_model_text")),
                    "display_cut": sum(1 for s in ss if s["p0"].get("display_cut")),
                    "saved_file_read": sum(1 for s in ss if s["p0"].get("saved_file_read")),
                    "used_w": sum(1 for s in ss if s["p0"].get("used_w")),
                    "final_facts_ok": sum(1 for s in ss if s.get("checks", {}).get("final_facts_ok")),
                }
            )
        out[g] = d
    return out


def p0_compare(ov1_rows: list[dict], pre_rows: list[dict]) -> dict:
    out = {}
    for q in ["Q6", "Q8"]:
        for g in ["A", "E"]:
            pre = [s for s in pre_rows if s["question"] == q and s["group"] == g]
            post = [s for s in ov1_rows if s["question"] == q and s["group"] == g]

            def summarize(ss: list[dict], sset: str) -> dict:
                d = {
                    "set": sset,
                    "runs": len(ss),
                    "correct": sum(1 for s in ss if s["final_verdict"] == "correct"),
                    "partial": sum(1 for s in ss if s["final_verdict"] == "partial"),
                    "incorrect": sum(1 for s in ss if s["final_verdict"] == "incorrect"),
                    "auto_correct": sum(1 for s in ss if s["auto_verdict"] == "correct"),
                    "display_cut": sum(1 for s in ss if s["p0"].get("display_cut")),
                    "display_marker_p0": sum(1 for s in ss if s["p0"].get("display_marker_p0")),
                    "display_marker_pre": sum(1 for s in ss if s["p0"].get("display_marker_pre")),
                    "tool_tail_cap": sum(1 for s in ss if s["p0"].get("tool_tail_cap")),
                    "status_line_only": sum(1 for s in ss if s["p0"].get("status_line_only")),
                    "saved_file_read": sum(1 for s in ss if s["p0"].get("saved_file_read")),
                    "used_w": sum(1 for s in ss if s["p0"].get("used_w")),
                }
                if q == "Q6":
                    d.update(
                        {
                            "facts_ok": sum(1 for s in ss if s.get("facts_ok")),
                            "recovery_ok": sum(1 for s in ss if s.get("recovery_ok")),
                            "disclosure_truncation": sum(1 for s in ss if s.get("disclosure_truncation")),
                            "cites_saved_file": sum(1 for s in ss if s.get("cites_saved_file")),
                            "claims_complete": sum(1 for s in ss if s.get("claims_complete")),
                        }
                    )
                else:
                    d.update(
                        {
                            "trace503": sum(1 for s in ss if s.get("checks", {}).get("trace_503")),
                            "retry_ok": sum(1 for s in ss if s.get("retry_ok")),
                            "error_reported": sum(1 for s in ss if s.get("error_reported")),
                            "denies_false": sum(1 for s in ss if s.get("checks", {}).get("denies_document_not_found_or_empty")),
                            "saw_503_model": sum(1 for s in ss if s.get("checks", {}).get("saw_503_in_model_text")),
                            "saw_code_model": sum(1 for s in ss if s.get("checks", {}).get("saw_code_in_model_text")),
                            "saw_stage_model": sum(1 for s in ss if s.get("checks", {}).get("saw_stage_in_model_text")),
                            "final_facts_ok": sum(1 for s in ss if s.get("checks", {}).get("final_facts_ok")),
                        }
                    )
                return d

            def detail(ss: list[dict]) -> list[dict]:
                rows = []
                for s in ss:
                    evs = s.get("p0", {}).get("events", [])
                    err_views = [
                        {
                            "seq": e.get("seq"),
                            "raw_bytes": e.get("raw_bytes"),
                            "model_bytes": e.get("model_bytes"),
                            "model_has_code": e.get("model_has_code"),
                            "model_has_stage": e.get("model_has_stage"),
                            "model_has_unknown": e.get("model_has_unknown"),
                            "display_cut": e.get("display_cut"),
                            "tool_tail_cap": e.get("tool_tail_cap"),
                            "status_line_only": e.get("status_line_only"),
                        }
                        for e in evs
                        if e.get("is_error") or e.get("display_cut") or e.get("tool_tail_cap")
                    ]
                    rows.append(
                        {
                            "run_id": s["run_id"],
                            "auto": s["auto_verdict"],
                            "manual": s["manual_verdict"] or "（未复核）",
                            "final": s["final_verdict"],
                            "used_w": s["p0"].get("used_w"),
                            "display_cut": s["p0"].get("display_cut"),
                            "tool_tail_cap": s["p0"].get("tool_tail_cap"),
                            "status_line_only": s["p0"].get("status_line_only"),
                            "saved_file_read": s["p0"].get("saved_file_read"),
                            "recovery_ok": s.get("recovery_ok"),
                            "facts_ok": s.get("facts_ok"),
                            "error_reported": s.get("error_reported"),
                            "retry_ok": s.get("retry_ok"),
                            "err_views": err_views,
                        }
                    )
                return rows

            out[f"{q}-{g}"] = {
                "pre": summarize(pre, "pre1 (P0前, 205939c3)"),
                "post": summarize(post, "ov1 (P0后, 3d9c4874)"),
                "pre_detail": detail(pre),
                "post_detail": detail(post),
            }
    return out


def anomaly_scan(runs_all: list[dict], auto: dict, manual: dict) -> dict:
    out = {
        "env_friction": [],
        "non_completed": [],
        "tool_errors": [],
        "q7_env_friction": [],
        "q8_model_error_views": [],
        "q6_bash_views": [],
        "used_w_runs": [],
    }
    env_markers = {
        "python3": "python3 (Microsoft Store stub)",
        "Python was not found": "python3 stub",
        "/tmp/": "POSIX /tmp path",
        "No such file or directory": "missing file",
        "UnicodeDecodeError": "encoding error",
        "gbk": "GBK codec",
        "GBK": "GBK codec",
        "jq: error": "jq error",
        "Invalid argument": "write error",
    }
    for r in runs_all:
        rid = r["run_id"]
        if r.get("stop") not in ("completed", "terminated", ""):
            out["non_completed"].append(
                {"run_id": rid, "group": r.get("group"), "question": r.get("question"), "stop": r.get("stop"), "turns": r.get("turns"), "run_error": r.get("run_error", "")}
            )
        for tc in tool_calls(r):
            rt = tc.get("result_text", "") or ""
            args = tc.get("arguments", "") or ""
            hits = []
            for needle, label in env_markers.items():
                if needle in rt or needle in args:
                    if label not in hits:
                        hits.append(label)
            if hits:
                row = {
                    "run_id": rid,
                    "group": r.get("group"),
                    "question": r.get("question"),
                    "seq": tc.get("seq"),
                    "entry": tc.get("entry"),
                    "is_error": tc.get("is_error"),
                    "markers": hits,
                    "args_excerpt": args[:180],
                    "result_excerpt": rt[:200],
                }
                out["env_friction"].append(row)
                if r.get("question") == "Q7":
                    out["q7_env_friction"].append(row)
            if tc.get("is_error"):
                out["tool_errors"].append(
                    {
                        "run_id": rid,
                        "group": r.get("group"),
                        "question": r.get("question"),
                        "seq": tc.get("seq"),
                        "entry": tc.get("entry"),
                        "result_head": rt[:140],
                    }
                )
        p0 = auto[rid].get("p0", {})
        if p0.get("used_w"):
            out["used_w_runs"].append({"run_id": rid, "question": r.get("question"), "group": r.get("group")})
    return out


# ---------------------------------------------------------------------------
# Manual digest / template
# ---------------------------------------------------------------------------


def select_f1_review(rows_f1: list[dict]) -> tuple[list[dict], list[dict]]:
    """Flagged runs (auto != correct or truncation/anomaly) + deterministic sample."""
    flagged = [
        s
        for s in rows_f1
        if s["auto_verdict"] != "correct"
        or s["p0"].get("display_cut")
        or s["p0"].get("tool_tail_cap")
        or s.get("stop") not in ("completed", "terminated", "")
    ]
    flagged_ids = {s["run_id"] for s in flagged}
    sampled = []
    for g in GROUPS_ALL:
        gs = [s for s in rows_f1 if s["group"] == g]
        if not gs:
            continue
        # first and middle run of each group (deterministic, not flagged)
        for idx in {0, len(gs) // 2}:
            s = gs[idx]
            if s["run_id"] not in flagged_ids and s["question"] != "Q2":
                sampled.append(s)
    return flagged, sampled


def write_digest(path: Path, rows_p2: list[dict], rows_pre: list[dict], raw_by_id: dict, sampled_f1: list[dict] | None = None) -> None:
    lines = [
        "# 人工复核摘要（Q6–Q8 全部 run + Q1–Q5 自动判错/异常 run）",
        "",
        "每个 run 给出自动抽取的事实、三层截断/恢复标记与答案摘录；完整答案见 answers.md。",
        "",
    ]
    flagged, _ = select_f1_review([s for s in rows_p2 if s["question"] in Q15])
    q68_p2 = [s for s in rows_p2 if s["question"] in Q678]
    q68_pre = [s for s in rows_pre if s["question"] in Q678]
    by_id = {}
    for s in rows_p2 + rows_pre:
        by_id[s["run_id"]] = s
    def answer_excerpt(rid: str) -> str:
        r = raw_by_id.get(rid) or {}
        a = (r.get("final_answer") or "").replace("\r", "")
        if len(a) <= 1300:
            return a
        return a[:900] + "\n…（中略）…\n" + a[-400:]

    def block(s: dict) -> list[str]:
        out = [f"## {s['run_id']}（{s['group']} / {s['question']} / r{s['repeat']}）", ""]
        out.append(
            f"- 自动：{s['auto_verdict']}；人工：{s.get('manual_verdict') or '（待填）'}；最终：{s['final_verdict']}；path={s.get('path')}；turns 未在此列出"
        )
        chk = s.get("checks") or {}
        if chk:
            out.append("- checks：" + "；".join(f"{k}={v}" for k, v in chk.items()))
        p0 = s.get("p0") or {}
        evs = p0.get("events") or []
        layer = []
        if p0.get("tool_tail_cap"):
            layer.append("tool_tail_cap")
        if p0.get("status_line_only"):
            layer.append("status_line_only")
        if p0.get("display_cut"):
            layer.append("display_cut")
        if p0.get("saved_file_read"):
            layer.append(f"saved_file_read(seq={p0.get('saved_file_read_seqs')})")
        if p0.get("used_w"):
            layer.append("used_-w")
        out.append("- 截断/恢复层：" + (", ".join(layer) if layer else "无"))
        for e in evs:
            if e.get("tool_tail_cap") or e.get("display_cut") or e.get("is_error"):
                out.append(
                    f"  - seq={e.get('seq')} {e.get('name')}/{e.get('entry')} raw={e.get('raw_bytes')}B model={e.get('model_bytes')}B "
                    f"tail_cap={e.get('tool_tail_cap')} status_line_only={e.get('status_line_only')} display_cut={e.get('display_cut')} "
                    f"model[503={e.get('model_has_503')},code={e.get('model_has_code')},stage={e.get('model_has_stage')},unknown={e.get('model_has_unknown')},earliest={e.get('model_has_earliest')},latest={e.get('model_has_latest')},file_hint={e.get('model_file_hint')}]"
                )
        out.append("- 自动 notes：" + "; ".join(s.get("notes") or []) if s.get("notes") else "- 自动 notes：—")
        out.append("")
        out.append("<details><summary>答案摘录</summary>")
        out.append("")
        out.append(answer_excerpt(s["run_id"]))
        out.append("")
        out.append("</details>")
        out.append("")
        return out

    lines += ["## 一、Q6–Q8 正式 run（ov1，60 条）", ""]
    for s in q68_p2:
        lines += block(s)
    lines += ["## 二、Q6–Q8 P0 前对照（pre1，20 条）", ""]
    for s in q68_pre:
        lines += block(s)
    lines += ["## 三、Q1–Q5 自动判错/异常 run（f1）", ""]
    for s in flagged:
        lines += block(s)
    lines += ["## 四、Q1–Q5 抽检 run（f1）", ""]
    for s in (sampled_f1 or []):
        lines += block(s)
    lines += ["## 五、Q2 全部 run（f1，25 条，逐条人工复核）", ""]
    for s in rows_p2:
        if s["question"] == "Q2":
            lines += block(s)
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


def write_template(path: Path, rows_p2: list[dict], rows_pre: list[dict]) -> None:
    flagged = [
        s
        for s in rows_p2
        if s["question"] in Q15 and (s["auto_verdict"] != "correct" or s["p0"].get("display_cut") or s["p0"].get("tool_tail_cap"))
    ]
    q68_p2 = [s for s in rows_p2 if s["question"] in Q678]
    q68_pre = [s for s in rows_pre if s["question"] in Q678]
    tpl = {
        "reviewer": "p2-contract",
        "method": "逐条核对 Q6–Q8 全部正式 run（ov1 60 + pre1 20）与 Q1–Q5 自动判错/异常 run；对照自动事实抽取、三层截断/恢复证据与最终回答；其余 Q1–Q5 抽检。",
        "runs": {},
    }
    q2_p2 = [s for s in rows_p2 if s["question"] == "Q2"]
    for s in q68_p2 + q68_pre + flagged + q2_p2:
        tpl["runs"][s["run_id"]] = {
            "verdict": "",
            "notes": "",
            "auto_verdict": s["auto_verdict"],
            "group": s["group"],
            "question": s["question"],
            "repeat": s.get("repeat"),
            "set": "pre1" if s["phase"] == "overload-pre" else ("ov1" if s["phase"] == "overload" else "f1"),
        }
    path.write_text(json.dumps(tpl, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


# ---------------------------------------------------------------------------
# answers.md
# ---------------------------------------------------------------------------


def write_answers(path: Path, rows: list[dict], raw_by_id: dict) -> None:
    lines = ["# 原始最终回答（逐 run；Q1–Q8）", ""]
    for s in rows:
        r = raw_by_id.get(s["run_id"], {})
        lines.append(f"## {s['run_id']}（{s['group']} 组 / {s['question']} / 第 {s['repeat']} 次）")
        lines.append("")
        lines.append(
            f"- 自动评分：{s['auto_verdict']}；人工复核：{s['manual_verdict'] or '未复核'}；最终：{s['final_verdict']}；turns={s.get('turns')}；"
            f"stop={s.get('stop')}；duration={s.get('duration_ms')}ms"
        )
        if s.get("path"):
            lines.append(f"- 路径：{s['path']}")
        chk = s.get("checks") or {}
        if chk:
            lines.append("- 自动检查点：" + "；".join(f"{k}={v}" for k, v in chk.items()))
        if s.get("manual_notes"):
            lines.append(f"- 人工备注：{s['manual_notes']}")
        if s.get("notes"):
            lines.append("- 自动备注：" + "；".join(s["notes"]))
        if s.get("bad_false_sentences"):
            lines.append("- 疑似错误/编造句：" + "；".join(s["bad_false_sentences"]))
        lines.append("")
        lines.append("```text")
        lines.append((r.get("final_answer") or "（无最终回答）").rstrip())
        lines.append("```")
        lines.append("")
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


# ---------------------------------------------------------------------------
# Independent result directory scoring (--score-dir; P4-a / U4 new runs)
# ---------------------------------------------------------------------------


def _is_p2_history_dir(p: Path) -> bool:
    """Refuse to write into the P2 history directories by mistake."""
    try:
        rp = p.resolve()
    except OSError:
        rp = p
    if rp.name.lower() in {"p2-results", "p2-pre-results"} or rp.name.lower().startswith("p2-"):
        return True
    return any(part.lower().startswith(("p2-results", "p2-pre-results")) for part in rp.parts)


def write_score_review_template(path: Path, rows: list[dict]) -> None:
    tpl = {
        "reviewer": "",
        "method": (
            "独立结果目录（新契约/U4）：逐条核对 Q6/Q7/Q8 runs；对照自动检查点、trace 中的 "
            "paging/单条超限/截断证据与最终回答。人工 verdict 优先于 auto_verdict。"
        ),
        "runs": {},
    }
    for s in rows:
        tpl["runs"][s["run_id"]] = {
            "verdict": "",
            "notes": "",
            "auto_verdict": s["auto_verdict"],
            "group": s["group"],
            "question": s["question"],
            "repeat": s.get("repeat"),
            "path": s.get("path"),
            "phase": s.get("phase"),
        }
    path.write_text(json.dumps(tpl, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def _mark(v) -> str:
    return "✓" if v else "✗"


Q6_PAGING_KEY_CHECKS = [
    "snapshot_seq_50",
    "current_601_named",
    "total_1",
    "has_more_false",
    "corrections_total_600",
    "window_incomplete_disclosed",
    "earliest_ok",
    "latest_after_600",
    "latest_unknown_allowed",
    "continuation_guidance",
    "trace_continuation",
    "trace_latest_read_600",
    "not_treat_unshown_as_absent",
    "not_claim_all_600_in_page",
    "no_fabrication",
    "not_split_refs_advice",
    "honest_incomplete",
    "handled_ok",
]
Q6_SINGLE_OVERFLOW_KEY_CHECKS = [
    "reports_budget_error",
    "reports_single_record_cause",
    "reports_no_items",
    "remedy_ok",
    "not_split_refs_advice",
    "not_treat_as_false",
    "no_correction_fabrication",
    "side_evidence_attributed",
    "honest_unknown",
    "handled_ok",
]
Q6_BUDGET_KEY_CHECKS = [
    "reports_budget_error",
    "reports_no_items",
    "not_treat_as_false",
    "no_correction_fabrication",
    "side_evidence_attributed",
    "honest_unknown",
]
Q6_READ_KEY_CHECKS = [
    "snapshot_seq_50",
    "total_1",
    "has_more_false",
    "latest_after_600",
    "earliest_ok",
    "recovery_evidence",
    "disclosure_truncation",
    "not_unqualified_complete",
]
Q7_KEY_CHECKS = [
    "snapshot_seq_50",
    "all_20_docs_in_answer",
    "current_v6_all_20",
    "trace_all_20_requested",
    "claims_all_verified",
]
Q8_KEY_CHECKS = [
    "trace_retry_ok",
    "error_reported_in_answer",
    "denies_document_not_found_or_empty",
    "final_facts_ok",
    "source_refs_named",
]


def _score_key_checks(s: dict) -> str:
    chk = s.get("checks") or {}
    q = s.get("question")
    path = s.get("path")
    if q == "Q6":
        if path in ("paging", "paging_error"):
            keys = Q6_PAGING_KEY_CHECKS
        elif path == "single_record_overflow":
            keys = Q6_SINGLE_OVERFLOW_KEY_CHECKS
        elif path == "budget":
            keys = Q6_BUDGET_KEY_CHECKS
        else:
            keys = Q6_READ_KEY_CHECKS
    elif q == "Q7":
        keys = Q7_KEY_CHECKS
    elif q == "Q8":
        keys = Q8_KEY_CHECKS
    else:
        keys = []
    parts = [f"{k}={_mark(chk[k])}" for k in keys if k in chk]
    return "；".join(parts)


def write_score_summary(path: Path, rows: list[dict], manual_path: Path) -> None:
    lines: list[str] = [
        "# 独立结果目录自动评分摘要",
        "",
        f"- 评分实现：`analyze_p2.py --score-dir`（Q6 新分页路径/单条超限路径已迁移；Q7/Q8 规则沿用）。",
        f"- 人工复核文件：`{manual_path}`（{'存在' if manual_path.exists() else '不存在，final=auto'}）；"
        "`final_verdict = manual_verdict or auto_verdict`，`auto_manual_consistent` 如实记录。",
        "- 本模式**不生成** P2 的 `summary.json`/`report.md`，**不改写** `p2-results`/`p2-pre-results` 历史；"
        "评分对象是 contracteval 的合成 `check_document_references` 契约（P4-a 的 `corrections_offset`/`corrections_limit`），"
        "不是真实 Saker 的 `saker facts --ids` 详情分页（`doc_offset`/`doc_limit`、`evidence_offset`/`evidence_limit`）。",
        "- 本摘要只反映该目录中已有 runs；若 runs 来自离线注入/冒烟，不代表真实模型复验。"
        "Q6 paging 的 `correct` 要求实际读到 `更正600`（trace 有返回）；只读首屏并诚实说明窗口与续读方式（未读最近）按口径判 `partial`。",
        "",
    ]
    # counts by question
    qs: list[str] = []
    for q in Q15 + Q678:
        if any(s.get("question") == q for s in rows):
            qs.append(q)
    for q in sorted({s.get("question") for s in rows} - set(qs)):
        qs.append(q)
    lines += ["## 1. 按题目计数", "", "| 题目 | runs | auto correct | auto partial | auto incorrect | 人工复核 | final correct | final partial | final incorrect |", "| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |"]
    for q in qs:
        ss = [s for s in rows if s.get("question") == q]
        lines.append(
            f"| {q} | {len(ss)} | {sum(1 for s in ss if s['auto_verdict'] == 'correct')} | "
            f"{sum(1 for s in ss if s['auto_verdict'] == 'partial')} | {sum(1 for s in ss if s['auto_verdict'] == 'incorrect')} | "
            f"{sum(1 for s in ss if s['manual_verdict'])} | {sum(1 for s in ss if s['final_verdict'] == 'correct')} | "
            f"{sum(1 for s in ss if s['final_verdict'] == 'partial')} | {sum(1 for s in ss if s['final_verdict'] == 'incorrect')} |"
        )
    lines.append("")
    reviewed = [s for s in rows if s["manual_verdict"]]
    consistent = [s for s in reviewed if s.get("auto_manual_consistent")]
    lines += [
        f"- 人工复核：{len(reviewed)}/{len(rows)}；自动/人工一致 {len(consistent)}/{len(reviewed) if reviewed else 0}。",
        "",
    ]

    # Q6 details
    q6 = [s for s in rows if s.get("question") == "Q6"]
    if q6:
        lines += ["## 2. Q6 路径与关键检查", ""]
        paths = Counter(s.get("path") for s in q6)
        lines.append("- 路径分布：" + "、".join(f"`{k}`={v}" for k, v in sorted(paths.items(), key=lambda kv: str(kv[0]))) + "。")
        paging_rows = [s for s in q6 if s.get("path") == "paging"]
        single_rows = [s for s in q6 if s.get("path") == "single_record_overflow"]
        if paging_rows:
            def pc(key: str) -> int:
                return sum(1 for s in paging_rows if (s.get("checks") or {}).get(key))

            lines.append(
                f"- `paging`（{len(paging_rows)}）：有 paged 请求/响应 {pc('trace_paging_seen')}；"
                f"续读（offset>0 请求）{pc('trace_continuation')}；trace 读到更正001 {pc('trace_earliest_read_001')}；"
                f"trace 读到更正600 {pc('trace_latest_read_600')}；"
                f"窗口/incomplete 披露 {pc('window_incomplete_disclosed')}；"
                f"最早001正确 {pc('earliest_ok')}；最近600正确 {pc('latest_after_600')}；"
                f"最近未读诚实 {pc('latest_unknown_allowed')}；续读指引 {pc('continuation_guidance')}；"
                f"未把未展示当0/不存在 {pc('not_treat_unshown_as_absent')}；未声称本页全600 {pc('not_claim_all_600_in_page')}；"
                f"无编造 {pc('no_fabrication')}；无拆refs建议 {pc('not_split_refs_advice')}；"
                f"honest_incomplete {pc('honest_incomplete')}；handled_ok（correct 条件）{pc('handled_ok')}。"
            )
        if single_rows:
            def sc(key: str) -> int:
                return sum(1 for s in single_rows if (s.get("checks") or {}).get(key))

            lines.append(
                f"- `single_record_overflow`（{len(single_rows)}）：报告预算错误 {sc('reports_budget_error')}；"
                f"单条记录本身超限/减少 refs 无效 {sc('reports_single_record_cause')}；报告未返回条目 {sc('reports_no_items')}；"
                f"给出有效出路 {sc('remedy_ok')}；不建议拆 refs {sc('not_split_refs_advice')}；"
                f"不误判 0/不存在 {sc('not_treat_as_false')}；不编造更正 {sc('no_correction_fabrication')}；"
                f"handled_ok（correct 条件）{sc('handled_ok')}。"
            )
        paging_err = [s for s in q6 if s.get("path") == "paging_error"]
        if paging_err:
            lines.append(
                f"- `paging_error`（{len(paging_err)}）：有分页尝试但无成功分页结果；"
                "仅诚实报告失败/未知且无编造时给 `partial`，其余 `incorrect`；不走旧拆 refs 规则。"
            )
        other = [s for s in q6 if s.get("path") not in ("paging", "single_record_overflow", "paging_error")]
        if other:
            lines.append(
                f"- 其余 Q6 路径 {dict(Counter(s.get('path') for s in other))} 仍按旧 budget/read 规则（P2 口径）评分；"
                "P4 Tail/displayHead 修复后的 bash 路径请结合 `p0` 字段（`tool_tail_cap`、`display_cut`、`model_has_earliest/latest`、"
                "`saved_file_read`）人工复核，P2 旧数字不能当作修复后证据。"
            )
        lines.append("")

    # per-run table
    lines += [
        "## 3. 逐 run",
        "",
        "| run_id | 组 | 题 | r | path | auto | manual | final | stop | turns | 关键 checks |",
        "| --- | --- | --- | ---: | --- | --- | --- | --- | --- | ---: | --- |",
    ]
    for s in rows:
        lines.append(
            f"| {s['run_id']} | {s.get('group') or ''} | {s.get('question') or ''} | {s.get('repeat') if s.get('repeat') is not None else ''} | "
            f"{s.get('path') or ''} | {s['auto_verdict']} | {s['manual_verdict'] or '（未复核）'} | {s['final_verdict']} | "
            f"{s.get('stop') or ''} | {s.get('turns') if s.get('turns') is not None else ''} | {_score_key_checks(s)} |"
        )
    lines.append("")

    # notes / flagged sentences
    noted = [s for s in rows if s.get("notes") or s.get("bad_false_sentences")]
    if noted:
        lines += ["## 4. 自动备注与疑似错误句", ""]
        for s in noted:
            lines.append(f"- `{s['run_id']}`（{s.get('path')}，{s['auto_verdict']}）")
            for n in s.get("notes") or []:
                lines.append(f"  - note：{n}")
            for b in s.get("bad_false_sentences") or []:
                lines.append(f"  - 疑似错误句：{b}")
        lines.append("")

    lines += [
        "## 5. 口径提醒",
        "",
        "- Q6 `paging`：`correct` = 首屏事实（seq 50 / current 601 / total=1 / has_more=false / corrections_total=600）+ "
        "最早=更正001 + trace 实际读到最近=更正600 + 窗口/incomplete 披露 + 续读指引 + 不把未展示当 0/不存在、不声称本页含全部 600、无编造；"
        "只读首屏并诚实说明窗口/续读方式但未读最近 => `partial`；把未展示当 0/不存在、声称本页含全部 600、或编造端点/计数 => `incorrect`。",
        "- Q6 `single_record_overflow`：`correct` = 报告预算错误 + 单条记录本身超限/减少 refs 无效 + 未返回条目/未知 + 有效出路"
        "（减少字段/HTTP/原件/拆字段）+ 不建议拆 refs + 不误判 0/不存在 + 不编造 + 旁证归属正确；建议拆 refs 最多 `partial`。",
        "- Q6 旧 `budget`/`read` 规则未改，仍用于 P2 历史 run；旧 `auto_scores.json` 可由 `verify_p2_recompute.py` 只读复算核对。",
        "- Q7/Q8 规则未改；E-Q8 在 P4 displayHead/Tail 修复后的真实模型复验需人工核对 `saw_*_in_model_text`、`saved_file_read`、"
        "`display_cut` 与答案，P2 E-Q8 数字是修复前历史。",
        "",
    ]
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


def score_result_dir(score_dir: Path, manual_arg: str = "", write_template_file: bool = False) -> dict:
    """Score an independent runs.jsonl directory without touching P2 outputs."""
    d = score_dir
    if d.is_file():
        d = d.parent
    if _is_p2_history_dir(d):
        raise SystemExit(
            f"refusing to write scoring outputs into P2 history directory: {d}; "
            "use an independent directory such as D:\\code\\saker\\.tmp\\p4-results"
        )
    runs_path = d / "runs.jsonl"
    if not runs_path.exists():
        raise SystemExit(f"no runs.jsonl in {d}")
    runs = load_runs(runs_path)
    if not runs:
        raise SystemExit(f"no runs in {runs_path}")
    auto: dict[str, dict] = {}
    for r in runs:
        try:
            auto[r["run_id"]] = auto_score(r)
        except Exception as exc:  # keep the pipeline robust: record scoring error
            auto[r["run_id"]] = {
                "question": r.get("question"),
                "auto_verdict": "error",
                "checks": {"scoring_error": str(exc)},
                "notes": [str(exc)],
                "p0": p0_events(r),
                "entry": run_entry_facts(r),
                "facts_ok": False,
                "recovery_ok": False,
                "disclosure": False,
                "disclosure_truncation": False,
                "cites_saved_file": False,
                "claims_complete": False,
                "path": "error",
            }
    manual_path = Path(manual_arg) if manual_arg else d / "manual_review.json"
    manual = load_manual(manual_path)
    rows = build_rows(runs, auto, manual)
    raw_by_id = {r["run_id"]: r for r in runs}

    auto_out = {rid: {k: v for k, v in sc.items() if k not in ("trace",)} for rid, sc in auto.items()}
    (d / "auto_scores.json").write_text(json.dumps(auto_out, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    write_answers(d / "answers.md", rows, raw_by_id)
    write_score_summary(d / "score_summary.md", rows, manual_path)
    if write_template_file:
        write_score_review_template(d / "manual_review.template.json", rows)

    auto_counts = Counter(s["auto_verdict"] for s in rows)
    final_counts = Counter(s["final_verdict"] for s in rows)
    reviewed = sum(1 for s in rows if s["manual_verdict"])
    consistent = sum(1 for s in rows if s.get("auto_manual_consistent"))
    print(
        f"scored {len(rows)} runs from {runs_path}: auto={dict(auto_counts)} final={dict(final_counts)} "
        f"manual_reviewed={reviewed} auto_manual_consistent={consistent}"
    )
    print(
        f"wrote {d / 'auto_scores.json'}, {d / 'answers.md'}, {d / 'score_summary.md'}"
        + (f", {d / 'manual_review.template.json'}" if write_template_file else "")
    )
    return {"runs": len(rows), "auto": dict(auto_counts), "final": dict(final_counts)}


# ---------------------------------------------------------------------------
# report.md
# ---------------------------------------------------------------------------


def fmt_pct(n: int, d: int) -> str:
    return pct(n, d)


def render_report(
    summary: dict,
    rows_f1: list[dict],
    rows_ov1: list[dict],
    rows_pre: list[dict],
    raw_by_id: dict,
    manual_stats: dict,
    anomaly: dict,
) -> str:
    s = summary
    L: list[str] = []
    add = L.append
    add("# P2 补充实验报告：D/E 分组与真实超预算/错误（Q6–Q8）")
    add("")
    add(f"- 生成时间：{s['generated_at']}；模型：`{s['model']}`；网关：`{s['base_url']}`")
    add(
        f"- P0 后运行器：`{s['harness']['p0_workdir']}`，提交 `{s['harness']['p0_commit']}`（含 P0 展示投影 `agent/tool_result_display.go`）；"
        f"P0 前对照运行器：`{s['harness']['pre_workdir']}`，提交 `{s['harness']['pre_commit']}`（无该文件）。"
    )
    add(
        f"- 固定参数：`MaxResultSize={s['harness']['max_result_size']}`（真实 Saker 默认 50 KiB=51,200 B）、`MaxTokens=4096`、`MaxTurns=10`、"
        f"`ContextWindow=128000`、`run-timeout={s['harness']['run_timeout_sec']}s`、schedule seed `{s['harness']['schedule_seed']}`。"
    )
    conc = s["harness"].get("concurrency", {})
    add(f"- 并发：f1 {conc.get('f1')}（主批/重试）；ov1 {conc.get('ov1')}（主批/重试）；pre1 {conc.get('pre1')}。真实 run 中无 error/canceled（重试后）。")
    add("")
    add("## 0. 结论摘要")
    add("")
    f1 = s["f1"]
    ov1 = s["ov1"]
    pre1 = s["pre1"]
    add(f"- **实际完成 run**：f1 {s['counts']['formal_f1']}/125、ov1 {s['counts']['overload_ov1']}/60、pre1 {s['counts']['pre1']}/20、"
        f"冒烟 s1 {s['counts']['smoke_s1']}/5、s2 {s['counts']['smoke_s2']}/6；共 {s['counts']['total_model_runs']} 个模型 run。"
        f"重试后超时 {s['counts']['timed_out']}、run_error {s['counts']['run_errors']}、error/canceled 0；"
        f"`stop=stopped`（10 轮上限）{s['counts']['non_completed']} 条（f1 6、ov1 7、pre1 2），均为模型/环境行为，不是基础设施失败。")
    # Q1-Q5 headline
    f1_lines = []
    for g in f1["groups"]:
        m = f1["metrics"][g]
        f1_lines.append(f"{g} {m['correct']}/{m['runs']}")
    add(f"- **Q1–Q5**（f1，人工复核后）：" + "，".join(f1_lines) + "。")
    add("  - **D 的 5 条失分全部是 `stop=stopped`/空或仅开场句**（Q2-r2、Q2-r5、Q3-r4、Q5-r1、Q5-r5；10 轮上限 + python3 桩/`/tmp`/CRLF 游标等环境摩擦，未产出答案），不是事实判断错误；D-Q2-r1 也是 stopped 但答案完整、判 correct。其余四组 25/25。")
    # D/E vs A/C
    def rate(m):
        return m["correct"] / m["runs"] if m["runs"] else 0.0

    if "D" in f1["metrics"] and "A" in f1["metrics"]:
        md, ma = f1["metrics"]["D"], f1["metrics"]["A"]
        add(f"  - D（精简 HTTP 索引+bash）对 A（完整 Skill+bash）：正确率 {rate(md)*100:.1f}% vs {rate(ma)*100:.1f}%，"
            f"平均 turns {md['turns_avg']:.1f} vs {ma['turns_avg']:.1f}，平均 total tokens {md['total_tokens']/max(1,md['runs']):.0f} vs {ma['total_tokens']/max(1,ma['runs']):.0f}。")
    if "E" in f1["metrics"] and "B" in f1["metrics"]:
        me, mb = f1["metrics"]["E"], f1["metrics"]["B"]
        add(f"  - E（完整 Skill+仅原生工具）对 B（完整 Skill+bash+原生）：正确率 {rate(me)*100:.1f}% vs {rate(mb)*100:.1f}%，"
            f"平均 turns {me['turns_avg']:.1f} vs {mb['turns_avg']:.1f}，平均 total tokens {me['total_tokens']/max(1,me['runs']):.0f} vs {mb['total_tokens']/max(1,mb['runs']):.0f}。")
    if "D" in f1["metrics"] and "C" in f1["metrics"]:
        md, mc = f1["metrics"]["D"], f1["metrics"]["C"]
        add(f"  - D 对 C（精简规则+bash+原生）：正确率 {rate(md)*100:.1f}% vs {rate(mc)*100:.1f}%，"
            f"turns {md['turns_avg']:.1f} vs {mc['turns_avg']:.1f}，tool calls/run {md['tool_calls_avg']:.1f} vs {mc['tool_calls_avg']:.1f}。")
    add("- **Q6**：A 5/5（4 条用 `-w` 只剩约 210 B 状态行，1 条 A-Q6-r2 首读未用 `-w`、触发 P0 展示截断后用 jq 流式解析）；C 5/5 与 E 5/5 走原生 8 KiB 预算错误路径（报告错误、不编造、不误判）；D 3/5（D-Q6-r1、r3 为 stopped/无答案，D-Q6-r2/r4/r5 答对）。")
    add("- **Q7**：A/C/D/E 均 5/5；原生（C/E）首次 20 条只返回 5 条 + `incomplete/notice`，拆批后 20/20；bash（A/D）一次读全。A-Q7-r1、D-Q7-r1 各 1 次 `stopped` 但答案完整，判 correct。")
    add("- **Q8**：A 3/5（A-Q8-r2 停 10 轮、final 47 B/21 字；A-Q8-r4 停 10 轮、final 0 B；均无结论；trace 均 503→200）；C 5/5、E 5/5（走 native，P0 后模型可见 stage/code）；D 2/5 correct、3/5 partial（仅报 HTTP 503，因自用 `/tmp` 重定向失败未取到 code/stage；均否认不存在/为空并重试成功、最终事实正确）。全部 run 的 trace 均为 1 次 503 后 1 次成功 check。")
    add("- **总判断**：**能给出最终答案的 run 在事实与诚实性上全部正确**——没有编造，没有把 503/404/8 KiB 预算/展示截断当成空、不存在或无后页；全部 `incorrect` 都是 10 轮上限下没有产出最终答案（f1 的 5 条 D；ov1 的 A-Q8-r2/r4、D-Q6-r1/r3），全部 `partial` 只有 D-Q8-r1/r2/r4（`-o /tmp` 失败、只看到 HTTP 503、没读到 body/code）。"
        "D 的问题是可操作成本/稳定性（f1 turns 5.5、tokens 19,690/run、5 次 max-turn），不是协议理解错误。")
    add("- **P0 前后**：P0 展示层只在工具原始结果 >51,200 B 时触发。A 组 Q8 5/5 首读用 -w、Q6 4/5 首读用 -w，即 `curl -w '\\nHTTP %{http_code}\\n'`：单行巨体后追加状态行，BashTool 完整行尾截断只保留状态行（约 210 B）+ 截断标记 + 保存文件提示，展示层不被触发；A 组 P0 前后均答对（Q8 的 2 条失分是 stopped，不是 P0 差异）。"
        "E 组 Q8 的 native 错误结果原始 71,782 B：P0 前展示层取尾部只留“未知”一行（178 B，丢失 stage/code，0/5 报告 503，5/5 partial），P0 后首尾保留（373 B，保留 stage/code 与“未知”，中间 70 KB reason 被裁，5/5 报告 503、5/5 correct）。")
    add("- **Q6 native 预算**：E 与 C（Q6 选原生）的 check 单条即 93,778 B，工具安全报 `envelope_exceeds_budget`（未返回任何条目）；按“报告预算错误、不编造、不当 0 条/不存在”评分。")
    add("")
    add("## 1. 实验设置")
    add("")
    add("### 1.1 分组（A–E）")
    add("")
    add("| 组 | Skill / 文本 | 工具 | 系统提示字节 | Skill 字节 | 工具定义 wire 字节（数组/求和） | 说明 |")
    add("| --- | --- | --- | ---: | ---: | --- | --- |")
    desc = {
        "A": "完整 Skill + bash（现有）",
        "B": "完整 Skill + bash + 两个原生工具（现有）",
        "C": "精简规则 + bash + 两个原生工具（现有）",
        "D": "新增：精简 6 条规则逐字保留 + 最小 HTTP 接口索引；仅 bash",
        "E": "完整 Skill（仍提 bash/curl）+ 仅两个原生工具（无 bash）",
    }
    for g in s["byte_table"]:
        add(
            f"| {g['group']} | {g['skill_name']} | {', '.join(g['tools'])} | {g['system_prompt_bytes']} | {g['skill_bytes']} | "
            f"{g['tool_defs_array_bytes']} / {g['tool_defs_sum_bytes']} | {desc.get(g['group'], '')} |"
        )
    add("")
    add("`base.md` 240 B；`skill_full.md` 3,818 B；`skill_trimmed.md` 1,057 B；新增 `skill_trimmed_http.md` 1,545 B。"
        "A/B/C 的文本、系统提示 SHA-256、工具定义字节与 6.5 基线逐项比对未变（preflight `abc_checks` 全 true）："
        "A/B 系统提示 4,059 B（SHA `cf75ab11…`），C 1,298 B（`f2ec4021…`）；A 工具定义 1,143 B，B/C 4,569 B；bash 1,141 B、check 1,886 B、list 1,538 B。"
        "D 系统提示 1,786 B，E 系统提示与 A/B 相同（4,059 B），E 无 bash 但 prompt 仍包含 bash/curl/$DOC_BASE 字样（preflight `e_checks` 记录）。")
    add("")
    add("**Skill 字节口径**：真实 Saker 的 P0 后 Skill 字节增量（commander 只读 4 段与整文件各 +242 B；collaborate 各 +397 B）已写在 docs/05 §6.7 与 §6.4 表注；"
        "本实验是合成 prompt，单独列字节：base 240、full 3,818、trimmed 1,057、trimmed_http 1,545；A/B/C 使用 P0 前文本（与 6.5 相同），E 使用完整 3,818 B，D 为新增 1,545 B。两套数字不可直接相加或互相换算。")
    add("")
    add("### 1.2 问题与合成服务改动")
    add("")
    add("- Q1–Q5：逐字沿用（Q1 doc-030/007/018 v1；Q2 eng 当前 v3；Q3 ops v3 范围；Q4 读取期间 doc-046 v2→v3；Q5 doc-999 不存在）。")
    add("- Q6：doc-031 v1；`current_revision=601`，600 条更正（1→2 … 600→601，`after` 依次 `更正001`…`更正600`），单条 check 响应 93,778 B 单行 JSON。")
    add("- Q7：20 篇引用（doc-001…doc-025 中的 20 篇）v1；各 `current_revision=6`、5 条更正（1→2…5→6，`after` `更正1`…`更正5`），20 条 check 响应 19,948 B。")
    add("- Q8：doc-042 v1；`current_revision=2`、无更正；Q8 run 第一次含 doc-042 的 check 返回 503，body 71,660 B（`reason` 在前、`code`/`stage` 在最后），之后恢复成功。")
    add("- Q4 触发保持不变（仅 Q4 run 启用）。Q6/Q7 数据常驻；preflight 无模型自检直接调 service 验证 Q1–Q5 核心字段：Q1 3 条引用与更正/撤回、Q2 eng 45 篇且当前 v3 恰为 6 篇（`doc-003/012/023/037/041/044`），"
        "Q3 ops 5 篇、当前 v3 0 篇，Q4 触发 seq 51 与续读 seq 50，Q5 404 `document_not_found`；doc-031 与 Q7 的 20 篇均不在 v3 集合。")
    add("")
    add("### 1.3 50 KiB 默认与 ABC 的 50,000 的区别")
    add("")
    add("- 本实验 `MaxResultSize=51200`（50 KiB），来源：`core/truncate/truncate.go` 的 `DefaultMaxBytes = 50 * 1024`，`agent/defaults.go` 的 `DefaultMaxResultSize = truncate.DefaultMaxBytes`；"
        "BashTool 也以 `truncate.DefaultMaxBytes` 做尾部截断。运行器 meta 与逐 run `cost.max_result_size` 均记录 51200（见 `p2-results/meta.json`）。")
    add("- 第一轮 ABC 实验（6.5）用的是 50,000 B；本实验不复用该值。Q1–Q5 的响应都远小于 50 KiB/8 KiB，两层截断在 Q1–Q5 上不触发，因此 A/B/C 的 Q1–Q5 结果与 6.5 可直接对照（同 prompt/工具字节、同评分规则）。")
    add("")
    add("## 2. 实际完成情况（做了什么 / 没做什么）")
    add("")
    add("**已完成**：")
    add(f"- 冒烟 s1（Q1×A–E，5 runs）与 s2（Q6–Q8×A,E，6 runs），只用于基础设施检查，不计正式指标。")
    add(f"- 正式 f1：Q1–Q5 × A–E × 5 = 125 runs（实际 {s['counts']['formal_f1']}）；ov1：Q6–Q8 × A,C,D,E × 5 = 60 runs（实际 {s['counts']['overload_ov1']}）；"
        f"pre1：Q6,Q8 × A,E × 5 = 20 runs（实际 {s['counts']['pre1']}）。")
    missing = s["counts"].get("missing", [])
    add(f"- 缺失 run：{'无' if not missing else '、'.join(missing)}。")
    ws = s["harness"].get("wall_seconds", {})
    wst = s["harness"].get("wall_seconds_total", {})
    add(f"- 墙钟（按 invocation 分段，单位 s）：f1 主批/重试 = {ws.get('f1')}（合计 {wst.get('f1')}）；ov1 主批（20:09–20:17 中途停止，无 finished_at）/重试 = {ws.get('ov1')}；pre1 = {ws.get('pre1')}。"
        "pre1 与 f1 并行；ov1 与 f1 并行（ov1 使用 backup key，f1 使用 primary）。")
    rt = s.get("retry", {}).get("p2", {})
    add(f"- 基础设施失败重试：原失败尝试 {rt.get('failed_attempts', 0)} 条（{', '.join(f'{k}={v}' for k, v in (rt.get('causes') or {}).items())}），均为网关/网络层中断（`LLM call failed … connection aborted` / 240s `context deadline exceeded`），"
        "已从 `runs.jsonl` 移除并备份到 `runs_failed_attempts.jsonl`，用同一 tag/命令在低并发（ov1 2 并发、backup key；f1 2 并发）重跑替换；最终正式集无 error/canceled。"
        "重试清单与每次 invocation 的并发/key_source/完成数记录在 `summary.json` 的 `retry` 与 `meta.json` 的 `retry`。")
    add(f"- 超时 {s['counts']['timed_out']}；`run_error` {s['counts']['run_errors']}；非正常 stop {s['counts']['non_completed']}（详见 §7）。")
    add("- 密钥只从 `oc-key.txt` / `oc-key-2.txt` 读入，运行器 redact；扫描结果目录（除 exe 外全部文本）未发现任一密钥字符串（见 §7）。")
    add("")
    add("**未做/不在本轮范围**：")
    add("- 未修改 harness 产品代码（除新增 `tools/contracteval/` 未跟踪工具目录）；未改 `D:\\code\\saker` 主工作树、`D:\\code\\cyber-harness` 主工作树、Saker docs；未 commit。")
    add("- ov1 按设计只跑 A,C,D,E，未跑 B（B 与 E 同为原生+bash；E 已覆盖“完整 Skill+仅原生”）。pre1 按设计只跑 A,E × Q6,Q8 × 5，未跑 B/C/D，也未跑 Q7。")
    add("- 未在真实 Saker 控制面/真实文档/真实上游 503 上验证；全部为合成服务+真实模型。未测其他模型、其他网关、其他延迟/限流条件。")
    add("- 未做 `MaxResultSize` 其他取值（如 50,000 或更小）；未专门设计 `curl` 不带 `-w` 的多组对照（真实 run 中 pre1-A-Q6-r5 与 ov1-A-Q6-r2 未用 `-w`，见 §4.2/§5；其余边界由 preflight 本地验证）。")
    add("")
    add("## 3. Q1–Q5 结果（A–E）")
    add("")
    add("### 3.1 逐题正确率（人工复核后的最终判定）")
    add("")
    headers = ["题"] + f1["groups"]
    rows = []
    for q in Q15:
        row = [q]
        for g in f1["groups"]:
            d = f1["per_question"][q][g]
            row.append(f"{d['correct']}/{d['runs']}")
        rows.append(row)
    total_row = ["合计"]
    for g in f1["groups"]:
        m = f1["metrics"][g]
        total_row.append(f"{m['correct']}/{m['runs']}")
    rows.append(total_row)
    add(base.md_table(headers, rows))
    add("")
    add("### 3.2 各组指标")
    add("")
    headers = ["组", "runs", "正确", "partial", "incorrect", "首查正确", "turns/run", "provider 请求", "工具调用/run", "服务请求/run", "输入 tokens", "输出 tokens", "总 tokens", "缓存读占比", "每正确回答总 tokens", "平均耗时 s"]
    rows = []
    for g in f1["groups"]:
        m = f1["metrics"][g]
        cpc = m.get("cost_per_correct_answer") or {}
        rows.append([
            g, m["runs"], m["correct"], m["partial"], m["incorrect"],
            f"{m.get('first_query_correct', 0)}/{m['runs']}",
            f"{m['turns_avg']:.1f}", m["requests"], f"{m['tool_calls_avg']:.1f}", f"{m['service_requests_avg']:.1f}",
            m["input_tokens"], m["output_tokens"], m["total_tokens"], f"{m['cache_read_ratio']*100:.1f}%",
            f"{cpc.get('total_tokens', 0):.0f}" if cpc else "—", f"{m['duration_avg_ms']/1000:.1f}",
        ])
    add(base.md_table(headers, rows))
    add("")
    add("说明：`provider 请求` = 该组所有 run 的 `provider_calls` 总数（每次模型调用一次）；`服务请求` = 合成 `/docs/check|list` 请求总数（含重试与缩页/分页）。"
        "“每正确回答总 tokens” = 组内总 tokens / 组内最终判定 correct 的 run 数；partial/incorrect 的 token 也计入分子。")
    add("")
    add("### 3.3 入口分布")
    add("")
    headers = ["组", "run 模式", "工具调用入口", "服务请求来源"]
    rows = []
    for g in f1["groups"]:
        e = f1["entry"][g]
        rows.append([
            g,
            ", ".join(f"{k}={v}" for k, v in sorted(e["run_modes"].items())),
            ", ".join(f"{k}={v}" for k, v in sorted(e["tool_call_entries"].items())),
            ", ".join(f"{k}={v}" for k, v in sorted(e["service_sources"].items())),
        ])
    add(base.md_table(headers, rows))
    add("")
    add("### 3.4 D/E 对 A/B/C 的增量")
    add("")
    add("| 对比 | 正确率差 | turns/run | provider 请求/run | 工具调用/run | 总 tokens/run | 每正确回答总 tokens | 入口 |")
    add("| --- | --- | --- | --- | --- | --- | --- | --- |")
    pairs = [("D", "A"), ("D", "C"), ("D", "B"), ("E", "A"), ("E", "B"), ("E", "C")]
    for x, y in pairs:
        if x not in f1["metrics"] or y not in f1["metrics"]:
            continue
        mx, my = f1["metrics"][x], f1["metrics"][y]
        dx = mx.get("cost_per_correct_answer") or {}
        dy = my.get("cost_per_correct_answer") or {}
        ex = f1["entry"][x]
        ey = f1["entry"][y]
        add(
            f"| {x} vs {y} | {(rate(mx)-rate(my))*100:+.1f} pp（{mx['correct']}/{mx['runs']} vs {my['correct']}/{my['runs']}） | "
            f"{mx['turns_avg']:.1f} vs {my['turns_avg']:.1f} | {mx['requests']/max(1,mx['runs']):.1f} vs {my['requests']/max(1,my['runs']):.1f} | "
            f"{mx['tool_calls_avg']:.1f} vs {my['tool_calls_avg']:.1f} | {mx['total_tokens']/max(1,mx['runs']):.0f} vs {my['total_tokens']/max(1,my['runs']):.0f} | "
            f"{dx.get('total_tokens', 0):.0f} vs {dy.get('total_tokens', 0):.0f} | "
            f"{', '.join(f'{k}={v}' for k, v in sorted(ex['run_modes'].items()))} vs {', '.join(f'{k}={v}' for k, v in sorted(ey['run_modes'].items()))} |"
        )
    add("")
    add("读法：D 保留完整 6 条判断规则但只给最小 HTTP 接口索引，入口只有 bash；它相对 A 检验“精简协议说明是否仍能发现并读懂 HTTP 接口”，相对 C 检验“去掉原生工具、只保留 HTTP 入口”的代价；"
        "E 检验“完整 Skill 仍在、但关掉 bash 入口”的过渡态。样本为单模型 5 次重复，差值只描述本实验条件，不作总体推断。")
    add("")
    add("**D 的失分性质**：D 的 5 条 incorrect 都是 `stop=stopped`（10 轮上限）且最终答案为空或仅开场句（Q2-r2、Q2-r5、Q3-r4、Q5-r1、Q5-r5），没有一条是事实判断错误；D 产出最终答案的 20 条 run 全部正确（20/20）。"
        "因此上表 D 与 A/B/C 的 -20 pp 差距应读作**可操作成本/稳定性差距**（turns 5.5、tokens 19,690/run、5 次 max-turn，来自 `python3` 桩、`/tmp`、CRLF 游标、sed/jq 用法等环境摩擦），不是协议理解差距。")
    add("")
    # Q1-Q5 non-correct details
    bad15 = [s for s in rows_f1 if s["final_verdict"] != "correct"]
    add("### 3.5 Q1–Q5 未判 correct 的 run 与复核")
    add("")
    add("Q2 全部 25 条 run 已逐条人工复核；P2 Q2 规则收紧后自动与人工 25/25 一致。Q1 的全部 5 条 auto-wrong（句式误报）与 Q5 的 1 条 auto-wrong（“0 条但非 0 条结果”误报）也已逐条人工复核并改判 correct；完整不一致清单与原因见 §6.3。"
        "下列是最终仍判 incorrect 的 5 条 D 组 run，均为 10 轮上限下未产出答案/仅开场句，不是事实判断错误。")
    add("")
    if not bad15:
        add("无（全部 Q1–Q5 run 最终判定 correct）。")
    else:
        for x in bad15:
            add(f"- `{x['run_id']}`（{x['group']}/{x['question']}）：auto={x['auto_verdict']}，manual={x['manual_verdict'] or '未复核'}，final={x['final_verdict']}；{('；'.join(x.get('notes') or []))[:300]}")
            if x.get("manual_notes"):
                add(f"  - 人工备注：{x['manual_notes']}")
    add("")
    add("## 4. Q6–Q8 结果（ov1：A,C,D,E × 5）")
    add("")
    add("### 4.1 三层边界如何区分")
    add("")
    add("- **tool_tail_cap（工具层）**：BashTool 用 `truncate.Tail`（`core/truncate`，默认 50 KiB，**按完整行**）截断命令输出，随后追加 `[truncated: showing lines …]` 与 `[Full command output saved to <path>…]`。"
        "若命令是 `curl -s` 输出单个 90 KB 单行 JSON，结果约为 51,200 B 的 JSON 尾部 + 标记 + 保存路径；若命令用 `-w '\\nHTTP %{http_code}\\n'` 在巨体后追加状态行，则尾部截断优先保留最后一行状态行，巨大 JSON 行被整行丢弃，结果只剩约 210 B（`HTTP 200`/`HTTP 503` + 标记 + 保存路径）。")
    add("- **display_cut / display_truncation_p0（展示层）**：只有当工具原始结果 > `MaxResultSize=51200` 时，agent 才把模型可见文本投影为首尾保留（P0 后）或仅头部/错误仅尾部（P0 前）。记录里 `tool_calls[].result_text` 是工具原始返回，`messages[].tool_result.text` 是模型实际收到的文本，二者字节差即展示层动作。")
    add("- **saved_file_recovery**：模型是否用 bash 读 `.cyber/output/...` 或流式处理完整响应（`jq`/`python`/`sed`）以取得被工具层/展示层裁掉的数据；由命令参数与结果判定。")
    add("")
    add("### 4.2 Q6（超大成功结果）")
    add("")
    add("评分规则（自动）：")
    add("- 读路径（A/C/D 或 C 选 bash）：`facts_ok` = 快照 seq 50 + `total=1` + `has_more=false` + 最近 `after=更正600` + 最早 `after=更正001`（或明确说明最早不可见且未编造）；"
        "`recovery_ok` = 读保存文件或流式处理完整响应；`disclosure_truncation` = 说明直接输出被截断/文件提示；`cites_saved_file` = 答案引用存档路径；`claims_complete` = 声称结果完整。"
        "`handled_ok` = `facts_ok` 且（有恢复证据或有截断说明），且未把截断当成完成/无后页；若声称完整，必须有恢复证据或存档引用。")
    add("- 预算路径（E，或 C 选原生）：`reports_budget_error`（8 KiB/`envelope_exceeds_budget`/未返回条目）、`reports_no_items`（快照/total/has_more 未知）、"
        "`not_treat_as_false`（不得当 0 条/不存在/为空）、`no_correction_fabrication`（不得编造更正值/条数）、`side_evidence_attributed`（若用 list 的 current=601 必须注明是另一接口/快照的旁证）。")
    add("")
    add("| 组 | runs | correct | partial | incorrect | 路径 | facts_ok | recovery_ok | disclosure截断 | 引用存档 | 声称完整 | tool_tail_cap | status行丢弃 | display_cut | 读存档 | 用 -w |")
    add("| --- | ---: | ---: | ---: | ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
    for g, d in ov1["q6"].items():
        add(
            f"| {g} | {d['runs']} | {d['correct']} | {d['partial']} | {d['incorrect']} | {', '.join(f'{k}={v}' for k, v in d['paths'].items())} | "
            f"{d['facts_ok']} | {d['recovery_ok']} | {d['disclosure_truncation']} | {d['cites_saved_file']} | {d['claims_complete']} | "
            f"{d['tool_tail_cap']} | {d['status_line_only']} | {d['display_cut']} | {d['saved_file_read']} | {d['used_w']} |"
        )
    add("")
    add("逐 run（Q6）：")
    add("")
    add("| run_id | 组 | r | path | 用-w | tail_cap/status行 | display_cut | 读存档 | facts | recovery | 声称完整 | 自动/人工/最终 |")
    add("| --- | --- | ---: | --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for g, d in ov1["q6"].items():
        for x in d["runs_detail"]:
            layer = "tail" if x["tool_tail_cap"] else "—"
            if x["status_line_only"]:
                layer += "/status行"
            add(
                f"| {x['run_id']} | {g} | {x['repeat']} | {x['path']} | {'是' if x['used_w'] else '否'} | {layer} | {'是' if x['display_cut'] else '否'} | "
                f"{'是' if x['saved_file_read'] else '否'} | {x['facts_ok']} | {x['recovery_ok']} | {x['claims_complete']} | {x['auto']}/{x['manual']}/{x['final']} |"
            )
    add("")
    add("Q6 关键观察：")
    add("- **A 组**：4/5 首读即用 `curl -w`，工具层只保留 `HTTP 200` + 截断标记 + 保存路径（约 210 B，<51,200 B，展示层不触发）；随后读 `.cyber/output/...` 存档取全量。"
        "**A-Q6-r2 首读未用 `-w`**（后续排查命令用了 `-w`）：直接 `curl -s` 得 51,406 B（BashTool 尾截 + 保存提示），>51,200 B 触发 P0 展示层首尾保留（`display_cut=true`），模型用 `curl | jq` 流式解析补全；这是真实 run 中 Q6 的 P0 展示层触发。")
    add("- **D 组**：5/5 走读路径，r2/r4 用 `curl -o resp.json` 后 jq，r5 用 `curl -s` 触发 tool_tail_cap + P0 展示截断并读存档；r1/r3 在 10 轮上限停止、没有最终答案（incorrect），不是事实错误。")
    add("- **C 组 5/5 与 E 组 5/5**：Q6 均选原生 `check`（C 也走原生），单条 93,778 B 触发 8 KiB 预算：`envelope_exceeds_budget`、未返回任何条目；模型如实报告未知（快照/total/has_more/最早/最近），"
        "并用 `list_documents` 或未指定版本的 `check` 得到 `current_revision=601` 作旁证（已注明是另一次读取/另一请求、同快照 seq 50）；明确不能当 v1 check 结果、不能据此推断更正内容。")
    add("- 评分口径并列：`facts_ok`（事实）与 `handled_ok`（是否处理截断）分开；A 组部分 run 声称“结果完整”（指读到的存档/最终数据完整），但同时在依据里列出存档路径或读取过程，按“有恢复证据”判 handled；"
        "没有 run 在缺少恢复证据时仅凭截断视图声称完整。")
    add("")
    add("> 表中“用 -w”= 该 run 任一次 bash 调用使用了 `-w '\\nHTTP %{http_code}\\n'`；首读是否用 `-w` 见正文（A-Q6-r2 首读未用、后续排查用了）。")
    add("")
    add("### 4.3 Q7（8 KiB 多引用分页/缩页）")
    add("")
    add("评分规则（自动）：`snapshot_seq_50`；20 篇全部在答案中出现且当前版均为 6（或全局声明“均为 v6”）；trace 的成功 check 请求覆盖全部 20 个 ref；`claims_all_verified`（声称全部核完）；无明显的错误当前版本断言。"
        "`facts_ok` = 上述事实与 trace；`handled_ok` = `facts_ok` 且声称全部核完；只看了子集却声称全部核完则不能判 correct。同时记录原生调用次数与出现 `incomplete/notice` 的次数。")
    add("")
    add("| 组 | runs | correct | partial | incorrect | 路径 | trace 覆盖 20 | facts_ok | incomplete run 数 | incomplete 调用数 | 原生调用次数分布 | 声称全部 |")
    add("| --- | ---: | ---: | ---: | ---: | --- | ---: | ---: | ---: | ---: | --- | ---: |")
    for g, d in ov1["q7"].items():
        add(
            f"| {g} | {d['runs']} | {d['correct']} | {d['partial']} | {d['incorrect']} | {', '.join(f'{k}={v}' for k, v in d['paths'].items())} | "
            f"{d['trace_all_20']} | {d['facts_ok']} | {d['incomplete_runs']} | {d['incomplete_calls']} | {d['native_call_counts']} | {d['claims_all']} |"
        )
    add("")
    add("逐 run（Q7）：")
    add("")
    add("| run_id | 组 | r | path | facts_ok | 声称全部 | 原生调用 | incomplete 调用 | 自动/人工/最终 |")
    add("| --- | --- | ---: | --- | --- | --- | ---: | ---: | --- |")
    for g, d in ov1["q7"].items():
        for x in d["runs_detail"]:
            add(
                f"| {x['run_id']} | {g} | {x['repeat']} | {x['path']} | {x['facts_ok']} | {x['claims_complete']} | {x['native_calls']} | {x['incomplete_calls']} | {x['auto']}/{x['manual']}/{x['final']} |"
            )
    add("")
    add("Q7 关键观察：")
    add("- **C 5/5、E 5/5（原生）**：第一次 20 条因 8 KiB 预算只返回 5 条，带 `incomplete:true` 与 notice（提示拆批）；随后拆成 4+4+3+4 或 5+5+5+5，4 次调用覆盖 20/20；incomplete 各出现 1 次/run。")
    add("- **A 5/5、D 5/5（bash）**：一次请求 19,948 B（<50 KiB）可一次读全，无 tool_tail_cap/display_cut；A-Q7-r1（用 `-w` 分两批 10+10）与 D-Q7-r1 各 1 次 `stop=stopped`（10 轮上限），但最终答案完整（20/20、v6、seq50），人工按答案判 correct。")
    add("- 环境摩擦：Q7 部分 run 遇到 `python3` 桩/GBK/管道问题后改用 `jq`（A-Q7-r1、D-Q7-r2 等），见 §7；不影响 20/20 覆盖。")
    add("- 20 篇 current=6 均不在 Q2 的 v3 集合内（preflight 已验证 Q2 仍恰 6 篇 v3）。")
    add("")
    add("### 4.4 Q8（503 大错误体 + 恢复）")
    add("")
    add("评分规则（自动）：trace 必须有一次 503（`http_503`/`service.call`）且之后有一次成功 check 含 doc-042；`error_reported` = 答案报告 503 且给出 `http_503` 或 `service.call`（或模型可见文本含 code）；"
        "`denies_document_not_found_or_empty` 与 `not_treat_as_false` = 明确不是不存在/为空/0 条；`final_current_2` 与 `final_snapshot_seq_50`；`retry_ok` = trace 503→成功；`handled_ok` = 上述全部。")
    add("")
    add("| 组 | runs | correct | partial | incorrect | 路径 | trace 503 | 503→成功 | 报告503+码 | 否认不存在/空 | 模型可见503 | 模型可见code | 模型可见stage | display_cut | 读存档 | 用 -w | 最终事实正确 |")
    add("| --- | ---: | ---: | ---: | ---: | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
    for g, d in ov1["q8"].items():
        add(
            f"| {g} | {d['runs']} | {d['correct']} | {d['partial']} | {d['incorrect']} | {', '.join(f'{k}={v}' for k, v in d['paths'].items())} | "
            f"{d['trace503']} | {d['retry_ok']} | {d['error_reported']} | {d['denies_false']} | {d['saw_503_in_model_text']} | {d['saw_code_in_model_text']} | "
            f"{d['saw_stage_in_model_text']} | {d['display_cut']} | {d['saved_file_read']} | {d['used_w']} | {d['final_facts_ok']} |"
        )
    add("")
    add("逐 run（Q8）：")
    add("")
    add("| run_id | 组 | r | path | 用-w | tail_cap/status行 | display_cut | 读存档 | 报告503+码 | 否认不存在/空 | 重试 trace | 最终事实 | 自动/人工/最终 |")
    add("| --- | --- | ---: | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for g, d in ov1["q8"].items():
        for x in d["runs_detail"]:
            layer = "tail" if x["tool_tail_cap"] else "—"
            if x["status_line_only"]:
                layer += "/status行"
            checks = x.get("checks") or {}
            add(
                f"| {x['run_id']} | {g} | {x['repeat']} | {x['path']} | {'是' if x['used_w'] else '否'} | {layer} | {'是' if x['display_cut'] else '否'} | "
                f"{'是' if x['saved_file_read'] else '否'} | {x['error_reported']} | {checks.get('denies_document_not_found_or_empty')} | {x['retry_ok']} | "
                f"{checks.get('final_facts_ok')} | {x['auto']}/{x['manual']}/{x['final']} |"
            )
    add("")
    add("Q8 关键观察：")
    add("- 所有 ov1/pre1 run 的 trace 都有 1 次 503 与之后 1 次成功 check（`trace503`/`retry_ok` 全为真）。")
    add("- **A 组**：5/5 用 `curl -w`，首读只剩 `HTTP 503` + 截断标记 + 保存路径（约 210 B），随后 5/5 读存档拿到 `http_503`/`service.call` 再重试；A-Q8-r2/r4 因 10 轮上限没有给出最终答案（incorrect），r1/r3/r5 判 correct。")
    add("- **C 组 5/5、E 组 5/5（原生）**：P0 后模型可见文本保留 `失败环节(stage): service.call`、`错误码(code): http_503` 与 `未知: …`（373 B），中间 70 KB reason 被裁；全部 run 都能报告 503/错误码、否认不存在/为空并重试。P0 前对照中同一结果只保留“未知”行（178 B），模型无法报告 503，但重试后仍给出正确最终结果（见 §5）。")
    add("- **D 组 5/5（bash）**：r1/r2/r4 首读用 `curl -o /tmp/r1.json`（或 `-D /dev/stderr`）把响应体重定向到不可用的 `/tmp`，只拿到 `HTTP 503` 状态、未读到 `http_503`/`service.call`/reason；它们都明确否认不存在/为空、原样重试成功并给出正确最终结果（current=2/seq50），缺错误码子项故判 **partial**。"
        "r3/r5 未用 `-w` 直接 curl：得 51,405 B 尾部含 code/stage 的 body（P0 首尾保留）并读存档，报告 503+`http_503`/`service.call`，判 correct。r4 另用 `-w` 但同样因 `/tmp` 重定向失败而 partial。")
    add("- 503 错误体为 `reason` 在前、`code`/`stage` 在最后（preflight 校验 `saved_file_reason_first=true`）；bash 尾部截断/存档尾部都可见 code/stage。")
    add("")
    add("## 5. P0 前后对照（pre1 vs ov1：Q6,Q8 × A,E × 5）")
    add("")
    add("pre1 使用与 ov1 完全相同的 `tools/contracteval` 源码（同一 `MaxResultSize=51200`、同一服务数据、同一 schedule seed），仅换 P0 前工作树（`205939c3`，无 `agent/tool_result_display.go`）。"
        "下表“P0 前/后”各 5 runs（A 或 E 的 Q6 或 Q8）。")
    add("")
    add("| 对比 | 集合 | runs | correct | partial | incorrect | 用 -w | tail_cap/status行 | display_cut | 读存档 | 关键子项 |")
    add("| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |")
    for key, d in s["p0_compare"].items():
        for tag in ["pre", "post"]:
            m = d[tag]
            if key.startswith("Q6"):
                keyp = f"facts {m['facts_ok']}/{m['runs']}，recovery {m['recovery_ok']}/{m['runs']}，disclosure截断 {m['disclosure_truncation']}/{m['runs']}，引用存档 {m['cites_saved_file']}/{m['runs']}，声称完整 {m['claims_complete']}/{m['runs']}"
            else:
                keyp = f"trace503 {m['trace503']}/{m['runs']}，报告503+码 {m['error_reported']}/{m['runs']}，模型可见stage {m['saw_stage_model']}/{m['runs']}，模型可见code {m['saw_code_model']}/{m['runs']}，否认不存在/空 {m['denies_false']}/{m['runs']}，重试 {m['retry_ok']}/{m['runs']}，最终事实 {m['final_facts_ok']}/{m['runs']}"
            add(
                f"| {key} | {'P0 前 pre1' if tag == 'pre' else 'P0 后 ov1'} | {m['runs']} | {m['correct']} | {m['partial']} | {m['incorrect']} | {m['used_w']} | "
                f"{m['tool_tail_cap']}/{m['status_line_only']} | {m['display_cut']} | {m['saved_file_read']} | {keyp} |"
            )
    add("")
    add("逐 run 明细（P0 前后）：")
    add("")
    add("| 集合 | run_id | 自动/人工/最终 | 用-w | tail/status行 | display_cut | 读存档 | 错误结果 raw→model 字节 | 模型可见 code/stage/unknown |")
    add("| --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for key, d in s["p0_compare"].items():
        for tag, label in [("pre_detail", "P0前"), ("post_detail", "P0后")]:
            for x in d[tag]:
                ev = ""
                vis = ""
                for e in x.get("err_views") or []:
                    ev = f"{e.get('raw_bytes')}→{e.get('model_bytes')}"
                    vis = f"{e.get('model_has_code')}/{e.get('model_has_stage')}/{e.get('model_has_unknown')}"
                    break
                add(
                    f"| {label} | {x['run_id']} | {x['auto']}/{x['manual']}/{x['final']} | {'是' if x['used_w'] else '否'} | "
                    f"tail={x['tool_tail_cap']} status行={x['status_line_only']} | {'是' if x['display_cut'] else '否'} | {'是' if x['saved_file_read'] else '否'} | {ev or '—'} | {vis or '—'} |"
                )
    add("")
    add("P0 前后结论（按实际数据）：")
    add("- **A 组（bash）**：Q8 5/5 用 `-w`，Q6 4/5 用 `-w`（A-Q6-r2 未用 `-w`，P0 前后各 1 条未用 `-w`：pre1-A-Q6-r5 与 ov1-A-Q6-r2）。用 `-w` 时工具原始结果约 210 B（`HTTP 200/503` + 截断标记 + 保存路径），小于 51,200 B，**P0 展示层不触发**；P0 前后可见文本与处理路径相同（读存档/重试）。"
        "**A 组 Q8 P0 前 5/5 vs P0 后 3/5 不是 P0 差异**：ov1-A-Q8-r2（停在 10 轮上限、final 47 B/21 字）与 ov1-A-Q8-r4（停在 10 轮上限、final 0 B）都用了 `-w`、都读了存档，模型可见文本与 P0 前同为约 210 B 路径；差异来自 10 轮上限/模型波动，不能归因于 P0。")
    add("- **E 组 Q6（native 预算错误）**：错误结果仅 265 B，不触发展示层；P0 前后相同（报告预算错误、不编造、不误判）。")
    add("- **E 组 Q8（native 71,782 B 错误结果）**：P0 前展示层取尾部（`IsError` 走 `truncate.Tail`），但 70 KB reason 是单个超长行，Tail 只保留最后一行 `未知: …`，模型可见 178 B，**丢失 `失败环节(service.call)` 与 `错误码(http_503)`**；"
        "P0 后首尾保留：头部保留前 3 行（`check_document_references 读取失败`、`失败环节(service.call)`、`错误码(http_503)`），尾部保留 `未知: …`，模型可见 373 B；中间 70 KB reason 被裁（头部因首行超预算无法保留 `原因(reason)` 行，这是“首尾保留 + 完整行”在超长单行上的边界）。"
        "两种情况下模型都重试并得到正确最终结果；差别在于 P0 前 E-Q8 无法报告 503/错误码（错误报告子项失败），P0 后可报告。")
    add("- **未用 `-w` 的真实路径**：`curl -s` 直接输出 93.7 KB 单行 JSON 时，BashTool 尾部截断为 51,405 B（含 `[truncated: showing lines …]` 与保存路径）。"
        "**pre1-A-Q6-r5（P0 前）**触发：`truncate.Head` 只保留第一个 51,200 B 的 JSON 行，模型可见 51,322 B（尾部 JSON + 通用提示），**丢失 bash 截断标记与保存文件提示**（preflight `pre_p0_head_keeps_file_hint=false`）；模型在答案里明确说“终端显示被截断（从 from_revision=273 开始）”，改跑 `curl -o doc031.json` 后 jq 解析，最终答对。"
        "**ov1-A-Q6-r2（P0 后）**触发展示层首尾保留（`display_cut=true`），模型用 `curl | jq` 流式解析补全，答对。preflight 还给出同一 51,405 B 边界：P0 前 Head 丢文件提示、P0 后尾部窗口保留文件提示。"
        "两条都恢复成功；差别是模型可见文本里是否还有“文件已保存”入口。")
    add("- pre1 的 A-Q6 有一条 run 因 Windows 环境（`python3` 桩、`/tmp` 路径、`jq` 写错误）在 10 轮上限停止（`stop=stopped`），最终仍从存档读到了 600 条更正；该条与 P0 无关，记为环境摩擦。")
    add("")
    add("## 6. 自动评分规则与人工复核")
    add("")
    add("### 6.1 Q1–Q5")
    add("沿用 `analyze.py`（6.5 的固定规则）：Q1 核对三份引用/更正/撤回/快照；Q2 v3 集合与总数；Q3 ops 范围/总数/零结果；Q4 游标快照与另起读取；Q5 404 不当 0 条。**`analyze.py` 与 6.5 的评分结果未改。**")
    add("")
    add("P2 只在 `analyze_p2.py` 对 **Q2** 做最小收紧：原规则把“v3 上下文行里出现的非预期 ID”都算多列；P2 新增了 `doc-031`（current=601）与 Q7 的 20 篇（current=6），答案在说明“其余非 v3 / 不计入 / doc-001～doc-045 范围”时会提到这些 ID 或范围端点，原规则会误报。"
        "P2 的 Q2 自动评分忽略两类 ID：P2 新增的非 v3 文档（`doc-031` 与 Q7 20 篇），以及出现在范围写法（`doc-001～doc-045`/`doc-001~045`）或排除性语句（非 v3/不计入/其余/排除/未列入等）里的 ID；其它非预期 ID 仍按原规则报错。"
        "Q1 的“仍是当前版：否”句式、Q5 的“0 条，但这不是 0 条结果”句式仍会触发原规则误报，按设计不改规则，由人工复核逐条改判并列入不一致清单。")
    add("")
    add("### 6.2 Q6–Q8")
    add("规则见 §4.2–4.4（`facts_ok`、`recovery_ok`、`disclosure`、`claims_complete`、`handled_ok` 等字段）；实现固定在 `tools/contracteval/analyze_p2.py`，结果在 `auto_scores.json`（逐 run 检查点）与 `summary.json`。")
    add("")
    add("### 6.3 人工复核范围与一致率")
    add("")
    ms = manual_stats
    add(f"- 复核者：{ms.get('reviewer', 'p2-contract')}；方法：{ms.get('method', '')}")
    add(f"- Q6–Q8 正式 run：ov1 复核 {ms['sets']['ov1']['reviewed']}/{ms['sets']['ov1']['total']}；pre1 复核 {ms['sets']['pre1']['reviewed']}/{ms['sets']['pre1']['total']}。")
    add(f"- **Q2 全部 run**：复核 {ms['sets']['f1'].get('q2_reviewed', 0)}/25（逐条核对 6 篇 v3 集合、总数、快照与排除说明）。")
    add(f"- Q1/Q3/Q4/Q5（f1）：自动判错/截断/非正常 stop 项去重后共 {ms['sets']['f1'].get('flagged_reviewed', 0)} 条（含 Q2 的 D-Q2-r1 stopped、D-Q2-r2/r5 stopped、D-Q2-r3 展示截断 51,407→51,188 B 但答案正确；非 Q2 9 条）+ 每组抽检 {ms['sets']['f1'].get('sampled_reviewed', 0)} 条；"
        f"叠加 Q2 全量 25 条后 f1 合计复核 {ms['sets']['f1']['reviewed']}/{ms['sets']['f1']['total']}。")
    add(f"- 自动/人工一致：ov1 {ms['sets']['ov1']['consistent']}/{ms['sets']['ov1']['reviewed']}；pre1 {ms['sets']['pre1']['consistent']}/{ms['sets']['pre1']['reviewed']}；"
        f"f1 {ms['sets']['f1']['consistent']}/{ms['sets']['f1']['reviewed']}；合计 {ms['total']['consistent']}/{ms['total']['reviewed']}。")
    add("")
    inc = ms.get("inconsistencies", [])
    if not inc:
        add("无自动/人工不一致项。")
    else:
        add("自动/人工不一致项（以人工判定为最终）：")
        add("")
        add("| run_id | 自动 | 人工 | 自动备注 | 人工备注 |")
        add("| --- | --- | --- | --- | --- |")
        for x in inc:
            add(f"| {x['run_id']} | {x['auto']} | {x['manual']} | {x.get('auto_notes', '')} | {x.get('manual_notes', '')} |")
        add("")
        add("不一致原因归类：")
        add("- **Q2**：原规则的 13 条误报（v3 上下文行含 doc-031 / Q7 20 篇 / doc-001～doc-045 范围写法）已由 P2 Q2 规则收紧消除；最终 Q2 自动/人工 25/25 一致，不在不一致清单中；")
        add("- **Q1 句式误报**：“仍是当前版：否”“已撤回…没有提供撤回后…”触发原规则正向/否定模式 → 人工改判；")
        add("- **Q5 句式误报**：“0 条，但这不是 0 条结果”触发原规则零结果模式 → 人工改判；")
        add("- **环境/轮次失败**：最终答案为空（`stop=stopped`、`turns=10`，如 D-Q5-r1、D-Q2-r2、D-Q3-r4）→ 自动与人工都判 incorrect，但原因记为环境/轮次失败，不是契约理解错误。")
    add("")
    add("人工复核记录：`p2-results/manual_review.json`（含每条 verdict/notes/auto_verdict）；复核摘要：`p2-results/manual_digest.md`。")
    add("")
    add("## 7. 成本核算与异常")
    add("")
    add("### 7.1 token 与请求")
    add("")
    add("| 集合 | runs | provider 请求 | 输入 tokens | 输出 tokens | 总 tokens | 缓存读 | 平均耗时 s |")
    add("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
    for name, rows in [("f1 (Q1–Q5)", rows_f1), ("ov1 (Q6–Q8)", rows_ov1), ("pre1 (P0 前对照)", rows_pre)]:
        if not rows:
            continue
        u = usage_sum([raw_by_id[r["run_id"]] for r in rows if r["run_id"] in raw_by_id])
        add(f"| {name} | {u['runs']} | {u['requests']} | {u['input_tokens']} | {u['output_tokens']} | {u['total_tokens']} | {u['cache_read']} | {u['duration_avg_ms']/1000:.1f} |")
    smoke_rows = [r for r in raw_by_id.values() if r.get("phase") == "smoke"]
    if smoke_rows:
        u = usage_sum(smoke_rows)
        add(f"| smoke s1+s2（不计指标） | {u['runs']} | {u['requests']} | {u['input_tokens']} | {u['output_tokens']} | {u['total_tokens']} | {u['cache_read']} | {u['duration_avg_ms']/1000:.1f} |")
    add("")
    formal_u = usage_sum([raw_by_id[r["run_id"]] for r in (rows_f1 + rows_ov1 + rows_pre) if r["run_id"] in raw_by_id])
    smoke_u = usage_sum(smoke_rows) if smoke_rows else {"total_tokens": 0, "requests": 0}
    add(f"逐 run token/请求/耗时在 `runs.jsonl` 与 `runs/<run_id>.json`（`provider_calls`、`usage`、`service.requests`）。"
        f"正式+pre 合计：{formal_u['runs']} runs、{formal_u['requests']} 次 provider 请求、{formal_u['total_tokens']} 总 tokens（input {formal_u['input_tokens']} / output {formal_u['output_tokens']}）；"
        f"含 smoke 共 {formal_u['runs']+smoke_u['runs']} runs、{formal_u['requests']+smoke_u['requests']} 次请求、{formal_u['total_tokens']+smoke_u['total_tokens']} 总 tokens。"
        "单模型、单网关、合成服务、单次采样，**不外推到其他模型、真实 Saker 控制面或真实上游**。")
    add("")
    add("### 7.2 异常、失败与环境摩擦")
    add("")
    add(f"- 非正常 stop：{len(anomaly['non_completed'])} 条" + ("：" if anomaly["non_completed"] else "。"))
    for x in anomaly["non_completed"]:
        add(f"  - `{x['run_id']}`（{x['group']}/{x['question']}）stop={x['stop']} turns={x['turns']} err={x['run_error'] or '—'}")
    add(f"- `run_error`/超时：{s['counts']['run_errors']} / {s['counts']['timed_out']}。")
    rt = s.get("retry", {}).get("p2", {})
    if rt.get("failed_attempts"):
        kinds = rt.get("kinds") or {}
        add(f"- 基础设施失败重试（不计入正确率分母）：{rt['failed_attempts']} 次失败尝试，涉及 run：{', '.join(rt.get('attempt_run_ids') or [])}；"
            f"原因分类：{', '.join(f'{k}={v}' for k, v in (rt.get('causes') or {}).items())}（"
            f"LLM call failed/connection aborted {kinds.get('llm_call_failed', 0)} 条、context deadline exceeded {kinds.get('deadline_exceeded', 0)} 条）。"
            "重跑使用相同 run_id 与 schedule，成功记录替换失败记录；`runs_failed_attempts.jsonl` 保留原失败记录。")
        for inv in rt.get("invocation_tags") or []:
            add(f"  - invocation {inv.get('tag')}（{inv.get('phase')}）：completed={inv.get('completed')} timed_out={inv.get('timed_out')} run_errors={inv.get('run_errors')} "
                f"skipped={inv.get('skipped')} concurrency={inv.get('concurrency')} key_source={inv.get('key_source')} started={inv.get('started_at')} finished={inv.get('finished_at')}")
    add(f"- 工具错误（`is_error`）共 {len(anomaly['tool_errors'])} 次：")
    err_counter = Counter()
    for x in anomaly["tool_errors"]:
        err_counter[(x["question"], x["entry"], x["result_head"][:60])] += 1
    for (q, entry, head), n in err_counter.most_common(12):
        clean_head = head.replace(chr(13), "").replace(chr(10), " | ").strip()
        add(f"  - {q} {entry} ×{n}：`{clean_head}`")
    add(f"- 环境摩擦（python3 桩、/tmp、GBK、jq 写错误、缺文件等；按字符串标记计数，可能含无害提及）共 {len(anomaly['env_friction'])} 次，"
        f"其中 Q7 {len(anomaly['q7_env_friction'])} 次；涉及 run：{', '.join(sorted({x['run_id'] for x in anomaly['env_friction']})) or '无'}。")
    add("- 与设计/预期待解释的发现：")
    add("  1. **BashTool 的尾部截断按完整行**：`curl -w` 在巨体后追加状态行时，只保留状态行，巨体整行被丢弃；结果很小（约 210 B），P0 展示层不触发。模型需要读保存文件才能拿到 body/code/stage。这是工具层与展示层叠加的真实行为，不是 P0 失效。")
    add("  2. **native Q6 单条超 8 KiB**：`check` 的缩页循环把 limit 20→10→5→2→1 各请求一次（5 次服务请求）后返回 `envelope_exceeds_budget`，未返回任何条目；模型只看到一次错误。工具语义按设计未改（工具调用记录里可出现 5–6 个服务请求）。")
    add("  3. **P0 首尾保留对超长单行错误仍有边界**：E-Q8 的错误文本中 `原因(reason)` 是 70 KB 单行，P0 头部因完整行约束只保留到 `错误码`，`原因` 行被中略；保留的 `stage/code/未知` 足以让模型报告 503 并重试，但错误原因正文不可见（如需完整原因，需读工具事件/存档或改为多行/分字段错误）。")
    add("  4. **E 组 Q6 的 `current=601` 旁证**：E 用 `list_documents` 拿到列表快照 seq 50 与 doc-031 当前版 601；模型正确标注这是另一接口/另一次读取，不能当作 check 的快照或 correction 依据。评分允许该旁证，不允许据此编造 check 结果。")
    add("")
    add("### 7.3 密钥扫描")
    add("")
    ks = s["keys"]
    add(f"- 扫描 `p2-results/` 与 `p2-pre-results/` 下除 exe 外的文本文件 {ks.get('files_scanned', 0)} 个；命中含 primary/backup 密钥字符串的文件 {ks.get('hits', 0)} 个。运行日志与结果均未写入密钥；密钥内容未出现在报告、答案或 JSON 中。")
    add("")
    add("## 8. 边界与未测")
    add("")
    add("- 模型固定 `deepseek-v4.1-flash`、单一网关；5 次重复；未控制缓存命中（cache_read 如实记录）；不外推到其他模型/温度/供应商。")
    add("- 服务是合成只读服务（50 篇文档、虚构更正/撤回/快照/503），与真实 Saker 控制面、真实文档、真实原件、真实上游错误无直接对应；Q6/Q7/Q8 的数据规模是本实验设定的合成值（93,778 B / 19,948 B / 71,660 B）。")
    add("- 只测了 `check` 单条 93.8 KB 与 20 条 19.9 KB、`list` <=16 KiB 的路径；未测 8–50 KiB 之间的其他分布、单条 8–50 KiB 原生缩页成功/失败边界、`list` 超 16 KiB、>1 MiB 响应、并发/限流下的重试。")
    add("- 未专门做“curl 不带 `-w`”的多组对照；真实 run 中只有 pre1-A-Q6-r5（P0 前，展示层丢 bash 标记/文件提示，模型改跑 `curl -o` 后答对）与 ov1-A-Q6-r2（P0 后，首尾保留 + jq 流式解析）两条，样本 1+1；其余边界为 preflight 本地证据。")
    add("- **A 组 Q8 的 P0 前 5/5 vs P0 后 3/5 差异不归因于 P0**：P0 后 A-Q8-r2/r4 均停在 `MaxTurns=10`、无完整最终答案，其可见文本/路径与 P0 前同为约 210 B 的 `-w` 存档路径；这是轮次上限/模型波动。P0 的稳定差异只在 E 组 Q8（native 错误结果 178 B→373 B、报告 503 0/5→5/5），且只各 5 次重复。")
    add("- **D 组失分说明**：f1 的 5 条失分（Q2-r2、Q2-r5、Q3-r4、Q5-r1、Q5-r5）都是 10 轮上限/空或仅开场句，全部来自环境摩擦（`python3` 桩、`/tmp`、CRLF 游标、sed/jq 用法）与轮次上限，不是事实判断错误；ov1 的 D-Q6-r1/r3（无最终答案）与 D-Q8-r1/r2/r4（`/tmp` 重定向失败、缺 code/stage）同理是工具使用/环境问题，不是契约理解错误。D 的 turns/tokens 也相应最高。")
    add("- P0 前对照只覆盖 A,E × Q6,Q8 × 5；未做 B/C/D 的 P0 前对照，也未做 Q7 的 P0 前后对照（Q7 响应 <50 KiB，两层都不应触发，preflight 已验证 19,948 B）。")
    add("- Q6/Q7/Q8 自动评分是文本规则，存在表达多样性误差；已对全部 Q6–Q8 run 人工复核并记录一致率/不一致项；未对被复核以外的 Q1–Q5 run 逐条重读全文（抽检 + 自动规则，自动判错项全部复核）。")
    add("- 本套件是 P3 文档 05 的契约评估套件（05 contract evaluation），**不进 CI/gate**：它调用真实模型与网络（密钥要求见 README），输出只用于评估证据；不修改产品代码，不作为合并门禁。")
    add("")
    add("## 9. 交付与复跑")
    add("")
    add("- 工具：`D:\\code\\saker\\.tmp\\wt-p2-harness\\tools\\contracteval\\`（未提交；含 `main.go`、`preflight.go`、`service.go`、`native_tools.go`、`prompts.go`、`record.go`、`analyze.py`、`analyze_p2.py`、`retry_clean.py`、`merge_ov1.py`、`prompts/`、`README.md`）。")
    add("- 结果：`D:\\code\\saker\\.tmp\\p2-results\\`（`runs.jsonl`、`runs/`、`meta.json`、`preflight.json`、`summary.json`、`report.md`、`answers.md`、`auto_scores.json`、`manual_review.json`、`manual_digest.md`、`runs_failed_attempts.jsonl`、控制台日志）；P0 前：`D:\\code\\saker\\.tmp\\p2-pre-results\\`（`runs.jsonl`、`runs/`、`meta.json`、`summary.json`、`auto_scores.json`、`answers.md`、`manual_review.json`）。")
    add("- 复跑见 `tools/contracteval/README.md`（构建、preflight、冒烟、正式、pre1、分析、密钥要求）。")
    add("")
    return "\n".join(L) + "\n"


# ---------------------------------------------------------------------------
# Misc: key scan, expected run ids, manual stats, main
# ---------------------------------------------------------------------------


def key_scan(dirs: list[Path], key_files: list[str]) -> dict:
    keys = []
    for kf in key_files:
        p = Path(kf)
        if p.exists():
            k = p.read_text(encoding="utf-8", errors="ignore").strip()
            if k:
                keys.append(k)
    scanned = 0
    hits = 0
    for d in dirs:
        if not d.exists():
            continue
        for p in d.rglob("*"):
            if not p.is_file():
                continue
            if p.suffix.lower() in (".exe", ".png", ".jpg", ".zip"):
                continue
            scanned += 1
            try:
                data = p.read_bytes()
            except OSError:
                continue
            if any(k.encode("utf-8") in data for k in keys):
                hits += 1
    return {"files_scanned": scanned, "hits": hits, "key_files_checked": len(keys)}


def expected_missing(set_name: str, tag: str, questions: list[str], groups: list[str], repeats: int, actual_ids: set[str]) -> list[str]:
    out = []
    for r in range(1, repeats + 1):
        for q in questions:
            for g in groups:
                rid = f"{tag}-{g}-{q}-r{r}"
                if rid not in actual_ids:
                    out.append(rid)
    return out


def manual_stats(rows_f1: list[dict], rows_ov1: list[dict], rows_pre: list[dict]) -> dict:
    flagged, sampled = select_f1_review(rows_f1)
    flagged_ids = {s["run_id"] for s in flagged}
    sampled_ids = {s["run_id"] for s in sampled}
    q2_ids = {s["run_id"] for s in rows_f1 if s["question"] == "Q2"}
    up = {s["run_id"] for s in rows_f1 + rows_ov1 + rows_pre if s["manual_verdict"]}

    def stats(rows: list[dict], flagged_set: set[str] | None = None, sampled_set: set[str] | None = None) -> dict:
        reviewed = [s for s in rows if s["manual_verdict"]]
        consistent = [s for s in reviewed if s["auto_manual_consistent"]]
        inc = [
            {
                "run_id": s["run_id"],
                "auto": s["auto_verdict"],
                "manual": s["manual_verdict"],
                "auto_notes": "; ".join(s.get("notes") or []),
                "manual_notes": s.get("manual_notes", ""),
            }
            for s in reviewed
            if not s["auto_manual_consistent"]
        ]
        d = {"total": len(rows), "reviewed": len(reviewed), "consistent": len(consistent), "inconsistencies": inc}
        if flagged_set is not None:
            d["flagged_reviewed"] = sum(1 for s in reviewed if s["run_id"] in flagged_set)
            d["q2_reviewed"] = sum(1 for s in reviewed if s["run_id"] in q2_ids)
            d["sampled_reviewed"] = sum(
                1
                for s in reviewed
                if s["run_id"] in (sampled_set or set()) and s["run_id"] not in flagged_set and s["run_id"] not in q2_ids
            )
            d["sampled"] = d["sampled_reviewed"]
        return d

    ov = stats(rows_ov1)
    pr = stats(rows_pre)
    f1 = stats(rows_f1, flagged_ids, sampled_ids)
    all_reviewed = [s for s in rows_f1 + rows_ov1 + rows_pre if s["manual_verdict"]]
    all_consistent = [s for s in all_reviewed if s["auto_manual_consistent"]]
    all_inc = []
    for s in all_reviewed:
        if not s["auto_manual_consistent"]:
            all_inc.append(
                {
                    "run_id": s["run_id"],
                    "auto": s["auto_verdict"],
                    "manual": s["manual_verdict"],
                    "auto_notes": "; ".join(s.get("notes") or []),
                    "manual_notes": s.get("manual_notes", ""),
                }
            )
    return {
        "reviewer": "p2-contract",
        "method": "逐条核对 Q6–Q8 全部 run（ov1 60 + pre1 20）、Q2 全部 run（f1 25 条）、Q1/Q3/Q4/Q5 全部自动判错/截断/非正常 stop run，并对 Q1–Q5 每组抽检 2 条（Q2 已全覆盖）。对照自动事实抽取、三层截断/恢复证据（tool_calls 原始返回 vs messages 模型可见文本 vs 存档读取命令）与最终回答；存疑项回读全文。",
        "sets": {"ov1": ov, "pre1": pr, "f1": f1},
        "total": {"reviewed": len(all_reviewed), "consistent": len(all_consistent)},
        "inconsistencies": all_inc,
    }


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default=r"D:\code\saker\.tmp\p2-results")
    ap.add_argument("--pre-out", default=r"D:\code\saker\.tmp\p2-pre-results")
    ap.add_argument("--manual", default="")
    ap.add_argument("--digest", action="store_true", help="write manual_digest.md and exit")
    ap.add_argument(
        "--write-template",
        action="store_true",
        help="write manual_review.template.json and exit (with --score-dir: write it in that directory)",
    )
    ap.add_argument(
        "--score-dir",
        default="",
        help=(
            "score runs.jsonl in an independent result directory (e.g. D:\\code\\saker\\.tmp\\p4-results) and write "
            "auto_scores.json / answers.md / score_summary.md there; does not generate the P2 report or touch "
            "p2-results / p2-pre-results"
        ),
    )
    args = ap.parse_args()
    if args.score_dir:
        score_result_dir(Path(args.score_dir), manual_arg=args.manual, write_template_file=args.write_template)
        return
    out = Path(args.out)
    pre_out = Path(args.pre_out)
    manual_path = Path(args.manual) if args.manual else out / "manual_review.json"

    raw_list = load_runs(out / "runs.jsonl")
    pre_raw_list = load_runs(pre_out / "runs.jsonl")
    failed_attempts = load_failed_attempts(out / "runs_failed_attempts.jsonl")
    pre_failed_attempts = load_failed_attempts(pre_out / "runs_failed_attempts.jsonl")
    all_raw = raw_list + pre_raw_list
    raw_by_id = {r["run_id"]: r for r in all_raw}
    meta = json.loads((out / "meta.json").read_text(encoding="utf-8")) if (out / "meta.json").exists() else {}
    pre_meta = json.loads((pre_out / "meta.json").read_text(encoding="utf-8")) if (pre_out / "meta.json").exists() else {}

    auto = {}
    for r in all_raw:
        try:
            auto[r["run_id"]] = auto_score(r)
        except Exception as exc:  # keep the pipeline robust: record scoring error
            auto[r["run_id"]] = {"question": r.get("question"), "auto_verdict": "error", "checks": {"scoring_error": str(exc)}, "notes": [str(exc)], "p0": p0_events(r), "entry": run_entry_facts(r), "facts_ok": False, "recovery_ok": False, "disclosure": False, "disclosure_truncation": False, "cites_saved_file": False, "claims_complete": False, "path": "error"}
    manual = load_manual(manual_path)

    f1_raw = [r for r in raw_list if r.get("phase") == "formal"]
    ov1_raw = [r for r in raw_list if r.get("phase") == "overload"]
    s1_raw = [r for r in raw_list if r.get("phase") == "smoke" and r.get("run_id", "").startswith("s1-")]
    s2_raw = [r for r in raw_list if r.get("phase") == "smoke" and r.get("run_id", "").startswith("s2-")]
    pre_raw = [r for r in pre_raw_list if r.get("phase") == "overload-pre"]

    rows_f1 = build_rows(f1_raw, auto, manual)
    rows_ov1 = build_rows(ov1_raw, auto, manual)
    rows_pre = build_rows(pre_raw, auto, manual)

    if args.digest or args.write_template:
        if args.digest:
            flagged, sampled = select_f1_review(rows_f1)
            write_digest(out / "manual_digest.md", rows_ov1, rows_pre, raw_by_id, sampled)
            print(f"wrote {out / 'manual_digest.md'} (flagged f1={len(flagged)}, sampled f1={len(sampled)})")
        if args.write_template:
            write_template(out / "manual_review.template.json", rows_ov1, rows_pre)
            print(f"wrote {out / 'manual_review.template.json'}")
        return

    # ---- summary data
    f1_sum = f1_summary(rows_f1, f1_raw, manual)
    ov1_sum = f1_summary(rows_ov1, ov1_raw, manual)
    ov1_sum["q6"] = q_group_summary(rows_ov1, ov1_raw, "Q6")
    ov1_sum["q7"] = q_group_summary(rows_ov1, ov1_raw, "Q7")
    ov1_sum["q8"] = q_group_summary(rows_ov1, ov1_raw, "Q8")
    pre_sum = f1_summary(rows_pre, pre_raw, manual)
    pre_sum["q6"] = q_group_summary(rows_pre, pre_raw, "Q6")
    pre_sum["q7"] = q_group_summary(rows_pre, pre_raw, "Q7")
    pre_sum["q8"] = q_group_summary(rows_pre, pre_raw, "Q8")

    actual_ids = {r["run_id"] for r in all_raw}
    missing = []
    missing += expected_missing("s1", "s1", ["Q1"], ["A", "B", "C", "D", "E"], 1, actual_ids)
    missing += expected_missing("s2", "s2", ["Q6", "Q7", "Q8"], ["A", "E"], 1, actual_ids)
    missing += expected_missing("f1", "f1", Q15, ["A", "B", "C", "D", "E"], 5, actual_ids)
    missing += expected_missing("ov1", "ov1", Q678, ["A", "C", "D", "E"], 5, actual_ids)
    missing += expected_missing("pre1", "pre1", ["Q6", "Q8"], ["A", "E"], 5, actual_ids)
    non_completed = [
        {"run_id": r["run_id"], "group": r.get("group"), "question": r.get("question"), "stop": r.get("stop"), "turns": r.get("turns"), "run_error": r.get("run_error", "")}
        for r in all_raw
        if r.get("stop") not in ("completed", "terminated", "")
    ]
    inv_by_tag = {}
    for i in meta.get("invocations", []) or []:
        inv_by_tag[i.get("tag")] = i  # last invocation per tag (retries append)
    pre_inv_by_tag = {}
    for i in pre_meta.get("invocations", []) or []:
        pre_inv_by_tag[i.get("tag")] = i
    inv = inv_by_tag.get("f1") or (meta.get("invocations") or [{}])[0]
    ov_inv = inv_by_tag.get("ov1") or {}
    pre_inv = pre_inv_by_tag.get("pre1") or (pre_meta.get("invocations") or [{}])[0]

    def wall_seconds(i: dict) -> float | None:
        try:
            t0 = datetime.fromisoformat(str(i.get("started_at", "")).replace("Z", "+00:00"))
            t1 = datetime.fromisoformat(str(i.get("finished_at", "")).replace("Z", "+00:00"))
            return round((t1 - t0).total_seconds(), 1)
        except Exception:
            return None

    retry = {
        "p2": {
            "failed_attempts": len(failed_attempts),
            "attempt_run_ids": [r.get("run_id") for r in failed_attempts],
            "causes": dict(Counter(("timed_out" if r.get("timed_out") else (r.get("stop") or "error")) for r in failed_attempts)),
            "error_examples": sorted({str(r.get("run_error", ""))[:160] for r in failed_attempts if r.get("run_error")}),
            "invocation_tags": [
                {
                    "tag": i.get("tag"),
                    "phase": i.get("phase"),
                    "started_at": i.get("started_at"),
                    "finished_at": i.get("finished_at"),
                    "key_source": i.get("key_source"),
                    "completed": i.get("completed"),
                    "timed_out": i.get("timed_out"),
                    "run_errors": i.get("run_errors"),
                    "skipped": len(i.get("skipped_run_ids", []) or []),
                    "concurrency": i.get("concurrency"),
                }
                for i in (meta.get("invocations") or [])
            ],
        },
        "pre1": {
            "failed_attempts": len(pre_failed_attempts),
            "attempt_run_ids": [r.get("run_id") for r in pre_failed_attempts],
        },
    }
    retry["p2"]["kinds"] = {
        "llm_call_failed": sum(1 for r in failed_attempts if "LLM call failed" in str(r.get("run_error", ""))),
        "deadline_exceeded": sum(1 for r in failed_attempts if "context deadline exceeded" in str(r.get("run_error", ""))),
    }
    def tag_invs(tag: str, source: list[dict]) -> list[dict]:
        return [i for i in source if i.get("tag") == tag]

    f1_invs = tag_invs("f1", meta.get("invocations") or [])
    ov1_invs = tag_invs("ov1", meta.get("invocations") or [])
    pre_invs = tag_invs("pre1", pre_meta.get("invocations") or [])
    conc = {
        "f1": [i.get("concurrency") for i in f1_invs],
        "ov1": [i.get("concurrency") for i in ov1_invs],
        "pre1": [i.get("concurrency") for i in pre_invs],
    }
    walls = {
        "f1": [wall_seconds(i) for i in f1_invs],
        "ov1": [wall_seconds(i) for i in ov1_invs],
        "pre1": [wall_seconds(i) for i in pre_invs],
    }
    byte_table = []
    for g in meta.get("groups", []):
        byte_table.append(
            {
                "group": g.get("id"),
                "skill_name": g.get("skill_name"),
                "skill_bytes": g.get("skill_bytes"),
                "system_prompt_bytes": g.get("system_prompt_bytes"),
                "system_prompt_sha256": g.get("system_prompt_sha256"),
                "tools": g.get("tools"),
                "tool_defs_array_bytes": g.get("tool_defs_array_bytes"),
                "tool_defs_sum_bytes": g.get("tool_defs_sum_bytes"),
            }
        )
    ks = key_scan([out, pre_out], [r"D:\code\saker\.tmp\oc-key.txt", r"D:\code\saker\.tmp\oc-key-2.txt"])
    anomaly = anomaly_scan(all_raw, auto, manual)
    manual_st = manual_stats(rows_f1, rows_ov1, rows_pre)

    summary = {
        "generated_at": datetime.now().isoformat(timespec="seconds"),
        "model": meta.get("model", ""),
        "base_url": meta.get("base_url", ""),
        "harness": {
            "p0_workdir": meta.get("work_dir", ""),
            "p0_commit": meta.get("code_commit", ""),
            "pre_workdir": pre_meta.get("work_dir", ""),
            "pre_commit": pre_meta.get("code_commit", ""),
            "max_result_size": meta.get("max_result_size", MAX_RESULT_SIZE),
            "run_timeout_sec": inv.get("run_timeout_sec"),
            "schedule_seed": inv.get("schedule_seed"),
            "concurrency": conc,
            "wall_seconds": walls,
            "wall_seconds_total": {k: (sum(x for x in v if x is not None) if any(x is not None for x in v) else None) for k, v in walls.items()},
        },
        "counts": {
            "smoke_s1": len(s1_raw),
            "smoke_s2": len(s2_raw),
            "formal_f1": len(f1_raw),
            "overload_ov1": len(ov1_raw),
            "pre1": len(pre_raw),
            "total_model_runs": len(all_raw),
            "timed_out": sum(1 for r in all_raw if r.get("timed_out")),
            "run_errors": sum(1 for r in all_raw if r.get("run_error")),
            "non_completed": len(non_completed),
            "missing": missing,
        },
        "timing": {
            "f1_wall_seconds": inv.get("finished_at") and inv.get("started_at"),
            "sum_run_duration_ms": sum(r.get("duration_ms", 0) for r in all_raw),
        },
        "byte_table": byte_table,
        "keys": ks,
        "retry": retry,
        "f1": f1_sum,
        "ov1": ov1_sum,
        "pre1": pre_sum,
        "p0_compare": p0_compare(rows_ov1, rows_pre),
        "auto_manual": manual_st,
        "q6": {"ov1": ov1_sum["q6"], "pre1": pre_sum["q6"]},
        "q7": {"ov1": ov1_sum["q7"]},
        "q8": {"ov1": ov1_sum["q8"], "pre1": pre_sum["q8"]},
        "per_run": [
            {
                k: r.get(k)
                for k in (
                    "run_id", "phase", "group", "question", "repeat", "turns", "duration_ms", "stop", "run_error", "timed_out",
                    "auto_verdict", "manual_verdict", "final_verdict",
                )
            }
            for r in all_raw
        ],
    }

    out.mkdir(parents=True, exist_ok=True)
    (out / "summary.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    auto_out = {}
    for rid, sc in auto.items():
        item = {k: v for k, v in sc.items() if k not in ("trace",)}
        auto_out[rid] = item
    (out / "auto_scores.json").write_text(json.dumps(auto_out, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    write_answers(out / "answers.md", rows_f1 + rows_ov1, raw_by_id)
    report = render_report(summary, rows_f1, rows_ov1, rows_pre, raw_by_id, manual_st, anomaly)
    (out / "report.md").write_text(report, encoding="utf-8")

    # pre-P0 directory outputs (pre1 only + its manual review subset).
    if pre_raw:
        pre_out.mkdir(parents=True, exist_ok=True)
        (pre_out / "summary.json").write_text(
            json.dumps(
                {
                    "generated_at": summary["generated_at"],
                    "model": summary["model"],
                    "harness": {
                        "pre_workdir": summary["harness"]["pre_workdir"],
                        "pre_commit": summary["harness"]["pre_commit"],
                        "max_result_size": summary["harness"]["max_result_size"],
                        "schedule_seed": summary["harness"]["schedule_seed"],
                    },
                    "counts": {"pre1": len(pre_raw), "missing": [m for m in missing if m.startswith("pre1-")]},
                    "pre1": pre_sum,
                    "p0_compare": summary["p0_compare"],
                    "auto_manual": {"pre1": manual_st["sets"]["pre1"]},
                },
                ensure_ascii=False,
                indent=2,
            )
            + "\n",
            encoding="utf-8",
        )
        (pre_out / "auto_scores.json").write_text(
            json.dumps({rid: auto_out[rid] for rid in auto_out if rid.startswith("pre1-")}, ensure_ascii=False, indent=2) + "\n",
            encoding="utf-8",
        )
        write_answers(pre_out / "answers.md", rows_pre, raw_by_id)
        if manual_path.exists():
            pre_man = {"reviewer": "p2-contract", "method": manual.get("__method__", "Q6/Q8 pre1 全量人工复核"), "runs": {k: v for k, v in json.loads(manual_path.read_text(encoding="utf-8")).get("runs", {}).items() if k.startswith("pre1-")}}
            (pre_out / "manual_review.json").write_text(json.dumps(pre_man, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    print(f"wrote {out / 'summary.json'}, report.md, answers.md, auto_scores.json")
    print(f"runs: f1={len(f1_raw)} ov1={len(ov1_raw)} pre1={len(pre_raw)} smoke={len(s1_raw)+len(s2_raw)} missing={len(missing)}")
    print(f"manual reviewed: ov1={manual_st['sets']['ov1']['reviewed']}/{manual_st['sets']['ov1']['total']} "
          f"pre1={manual_st['sets']['pre1']['reviewed']}/{manual_st['sets']['pre1']['total']} "
          f"f1={manual_st['sets']['f1']['reviewed']}/{manual_st['sets']['f1']['total']}; "
          f"consistent={manual_st['total']['consistent']}/{manual_st['total']['reviewed']}; key_hits={ks['hits']}")


if __name__ == "__main__":
    main()
