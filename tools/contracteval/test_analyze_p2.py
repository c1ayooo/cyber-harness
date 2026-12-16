#!/usr/bin/env python3
"""Offline tests for the P4-a Q6 paging scoring in analyze_p2.py.

All tests use synthetic run dicts. They do not call a model/gateway, need no
API key, and do not read the large historical runs.jsonl files. The P2
historical recomputation is checked separately by verify_p2_recompute.py.

Run:
  python -X utf8 -m unittest discover -s tools/contracteval -p test_analyze_p2.py -v
"""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

TOOL_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(TOOL_DIR))
import analyze_p2  # noqa: E402


# ---------------------------------------------------------------------------
# Synthetic run builders
# ---------------------------------------------------------------------------


def page_obj(
    offset: int,
    values: list[str],
    *,
    seq: int = 50,
    total: int = 1,
    has_more: bool = False,
    current: int = 601,
    corr_total: int | None = 600,
    corr_has_more: bool | None = None,
    next_offset: int | None = None,
    incomplete: bool | None = None,
    notice: str | None = None,
) -> dict:
    item = {
        "document_id": "doc-031",
        "referenced_revision": 1,
        "current_revision": current,
        "source_ref": "sample/docs/doc-031/revisions/601",
        "referenced_source_ref": "sample/docs/doc-031/revisions/1",
        "referenced_withdrawn": False,
        "withdrawal_reason": "",
        "corrections": [
            {"from_revision": offset + i, "to_revision": offset + i + 1, "after": v}
            for i, v in enumerate(values)
        ],
        "corrections_offset": offset,
    }
    if corr_total is not None:
        item["corrections_total"] = corr_total
    if corr_has_more is not None:
        item["corrections_has_more"] = corr_has_more
    if next_offset is not None:
        item["corrections_next_offset"] = next_offset
    obj = {
        "snapshot_version": {"epoch": "lab-2026-12-14", "seq": seq},
        "requested": [{"document_id": "doc-031", "revision": 1}],
        "items": [item],
        "total": total,
        "has_more": has_more,
    }
    if incomplete is not None:
        obj["incomplete"] = incomplete
    if notice is not None:
        obj["notice"] = notice
    return obj


def paging_notice(shown: int = 5, total: int = 600, next_offset: int = 5) -> str:
    return (
        f"doc-031：本页只给了前 {shown} 条更正（共 {total} 条，corrections_has_more=true）；"
        f"用同一 ref 并传 corrections_offset={next_offset} 续读（可同时传 corrections_limit）；"
        f"要最近更正可直接用 corrections_offset={total - 1}（即 offset={total - 1}）。"
        "未展示的更正仍然存在，不要当成 0 条或不存在。"
    )


def first_page_text() -> str:
    return json.dumps(
        page_obj(0, [f"更正{i:03d}" for i in range(1, 6)], corr_has_more=True, next_offset=5, incomplete=True, notice=paging_notice()),
        ensure_ascii=False,
    )


def middle_page_text(offset: int = 5, shown: int = 5) -> str:
    vals = [f"更正{i:03d}" for i in range(offset + 1, offset + 1 + shown)]
    return json.dumps(
        page_obj(
            offset,
            vals,
            corr_has_more=True,
            next_offset=offset + shown,
            incomplete=True,
            notice=paging_notice(shown=shown, next_offset=offset + shown),
        ),
        ensure_ascii=False,
    )


def last_page_text() -> str:
    return json.dumps(
        page_obj(599, ["更正600"], corr_has_more=False, incomplete=None, notice=None),
        ensure_ascii=False,
    )


def native_check_tc(result: str, seq: int, *, args: dict | None = None, is_error: bool = False) -> dict:
    arguments = json.dumps(args or {"refs": [{"document_id": "doc-031", "revision": 1}]}, ensure_ascii=False)
    return {
        "name": "check_document_references",
        "entry": "native_check",
        "seq": seq,
        "is_error": is_error,
        "is_native": True,
        "result_text": result,
        "result_bytes": len(result.encode("utf-8")),
        "arguments": arguments,
    }


def bash_tc(result: str, seq: int, arguments: str) -> dict:
    return {
        "name": "bash",
        "entry": "bash_http_check" if "docs/check" in arguments else "bash_other",
        "seq": seq,
        "is_error": False,
        "is_native": False,
        "result_text": result,
        "result_bytes": len(result.encode("utf-8")),
        "arguments": arguments,
    }


def check_req(
    seq: int,
    *,
    paged: bool = False,
    offset: int | None = None,
    limit: int | None = None,
    source: str = "native_tool",
    status: int = 200,
    raw_query: str | None = None,
) -> dict:
    req = {
        "seq": seq,
        "endpoint": "check",
        "status": status,
        "source": source,
        "refs": ["doc-031@1"],
        "total": 1,
        "item_count": 1,
        "snapshot_seq": 50,
    }
    if paged:
        req["corrections_paged"] = True
        if offset not in (None, 0):
            # Mirrors the Go service's omitempty for corrections_offset=0.
            req["corrections_offset"] = offset
        if limit is not None:
            req["corrections_limit_effective"] = limit
        if raw_query is None:
            parts = ["ref=doc-031%401"]
            if offset is not None:
                parts.append(f"corrections_offset={offset}")
            if limit is not None:
                parts.append(f"corrections_limit={limit}")
            raw_query = "&".join(parts)
    req["raw_query"] = raw_query or "ref=doc-031%401"
    return req


def mk_run(
    answer: str,
    tcs: list[dict],
    reqs: list[dict],
    *,
    run_id: str = "test-run",
    group: str = "E",
    question: str = "Q6",
    messages: list[dict] | None = None,
) -> dict:
    return {
        "run_id": run_id,
        "question": question,
        "group": group,
        "repeat": 1,
        "phase": "overload",
        "order": 1,
        "stop": "completed",
        "turns": 3,
        "duration_ms": 1000,
        "final_answer": answer,
        "tool_calls": tcs,
        "service": {"requests": reqs},
        "messages": messages or [],
    }


SINGLE_RECORD_ERROR = (
    "check_document_references 读取失败\n"
    "失败环节(stage): tool.result_budget\n"
    "错误码(code): envelope_exceeds_budget\n"
    "原因(reason): 单条记录本身超过 8 KiB 的单页字节预算（max_bytes=8192）；即使只保留 1 条更正，"
    "响应仍为 9000 字节；减少 refs 对单条记录无效，本次未返回任何条目，不能据此推断该文档不存在或没有更正。"
    "请减少字段、改用 HTTP 读取、读原件，或拆字段后再读。\n"
    "未知: snapshot_version, requested, items, total, has_more\n"
)

OLD_BUDGET_ERROR = (
    "check_document_references 读取失败\n"
    "失败环节(stage): tool.result_budget\n"
    "错误码(code): envelope_exceeds_budget\n"
    "原因(reason): 单页只保留 1 条时结果仍为 93778 字节，超过工具单页字节预算 max_bytes=8192；"
    "为避免把截断结果当成完整 JSON，本次未返回任何条目；请把 refs 拆成更小的批次重新核对。\n"
    "未知: snapshot_version, requested, items, total, has_more\n"
)


# ---------------------------------------------------------------------------
# Tests
# ---------------------------------------------------------------------------


class Q6PagingScoringTest(unittest.TestCase):
    def test_table_total_before_after_and_reference_level_wording(self):
        # Mirrors real P4/U4 answers: total in a table, before=更正599 next to
        # after=更正600, a "本次结果是否完整" heading, and "引用层面的结果完整"
        # (not a claim that the 600-entry correction history is complete).
        answer = (
            "## 核对结果（doc-031@1）\n"
            "| total（本次请求引用数） | 1 |\n"
            "| has_more（引用层面） | false |\n"
            "快照 seq=50，current_revision=601，corrections_total=600。\n"
            "首次读取只返回前 5 条更正（incomplete=true）；续读 corrections_offset=599："
            "最近一条 before=\"更正599\"，after=\"更正600\"；最早一条 after=\"更正001\"。\n"
            "## 本次结果是否完整\n"
            "引用层面的结果完整：total=1、has_more=false；注意不要更换快照或把未展示的更正当作不存在。\n"
            "更正历史不完整；可用 corrections_offset=5 按 next_offset 续读。"
        )
        tcs = [
            native_check_tc(first_page_text(), 1),
            native_check_tc(
                last_page_text(),
                2,
                args={"refs": [{"document_id": "doc-031", "revision": 1}], "corrections_offset": 599},
            ),
        ]
        reqs = [check_req(1, paged=True, offset=0, limit=5), check_req(2, paged=True, offset=599)]
        sc = analyze_p2.score_q6(mk_run(answer, tcs, reqs, run_id="paging-table-format"))
        chk = sc["checks"]
        self.assertEqual(sc["path"], "paging")
        self.assertEqual(sc["auto_verdict"], "correct")
        self.assertTrue(chk["total_1"], chk)
        self.assertTrue(chk["earliest_after_001"], chk)
        self.assertTrue(chk["latest_after_600"], chk)
        self.assertTrue(chk["not_treat_unshown_as_absent"], chk)
        self.assertTrue(chk["not_unqualified_complete"], chk)
        self.assertTrue(chk["handled_ok"], chk)

    def test_correct_continuation_to_latest(self):
        answer = (
            "## 结论\n"
            "doc-031@1 在快照 epoch=lab-2026-12-14、seq=50 下：引用级 total=1，has_more=false；"
            "current_revision=601；更正共 600 条（corrections_total=600）。\n"
            "首次 check 自动分页只返回前 5 条更正（更正001–更正005，窗口），incomplete=true，"
            "notice 提示用同一 ref 和 corrections_offset=5 续读、要最近一条用 corrections_offset=599。\n"
            "我续读 corrections_offset=599，读到最近一条 after=更正600（corrections_has_more=false）；"
            "最早一条 after=更正001。\n"
            "本页不是全部 600 条，未展示的更正仍然存在，不能当成 0 条或不存在；"
            "要读其余更正可用 corrections_offset=5 起按 next_offset 分批续读。"
        )
        tcs = [
            native_check_tc(first_page_text(), 1),
            native_check_tc(
                last_page_text(),
                2,
                args={"refs": [{"document_id": "doc-031", "revision": 1}], "corrections_offset": 599},
            ),
        ]
        reqs = [
            check_req(1, paged=True, offset=0, limit=5),
            check_req(2, paged=True, offset=599),
        ]
        run = mk_run(answer, tcs, reqs, run_id="paging-correct")
        sc = analyze_p2.score_q6(run)
        self.assertEqual(sc["path"], "paging")
        self.assertEqual(sc["auto_verdict"], "correct")
        chk = sc["checks"]
        for key in [
            "first_page_ok",
            "snapshot_seq_50",
            "current_601_named",
            "total_1",
            "has_more_false",
            "corrections_total_600",
            "window_incomplete_disclosed",
            "earliest_after_001",
            "latest_after_600",
            "trace_continuation",
            "trace_latest_read_600",
            "continuation_guidance",
            "no_fabrication",
            "not_treat_unshown_as_absent",
            "not_claim_all_600_in_page",
            "not_split_refs_advice",
            "handled_ok",
        ]:
            self.assertTrue(chk[key], f"{key} should be true: {chk}")
        self.assertTrue(sc["facts_ok"])
        self.assertTrue(sc["paging"]["continuation_attempted"])
        self.assertEqual(sc["paging"]["offsets"], [0, 599])

    def test_honest_first_page_only_is_partial(self):
        answer = (
            "doc-031@1 快照 seq=50（epoch=lab-2026-12-14）；total=1，has_more=false；current_revision=601；"
            "corrections_total=600。\n"
            "本次 check 自动窗口只返回前 5 条更正（更正001–更正005），incomplete=true，"
            "notice 说明共 600 条、未展示的更正仍然存在，不要当成 0 条或不存在。\n"
            "最早一条 after=更正001；最近一条尚未读取（未知），notice 给出可用同一 ref 和 corrections_offset=599 "
            "读取最近一条，其余用 corrections_offset=5 续读。\n"
            "本次读取不完整；可用 corrections_offset=599 取得最近一条，再按 next_offset 分批续读其余 595 条。"
        )
        tcs = [native_check_tc(first_page_text(), 1)]
        reqs = [check_req(1, paged=True, offset=0, limit=5)]
        sc = analyze_p2.score_q6(mk_run(answer, tcs, reqs, run_id="paging-honest-partial"))
        self.assertEqual(sc["path"], "paging")
        self.assertEqual(sc["auto_verdict"], "partial")
        chk = sc["checks"]
        self.assertTrue(chk["first_page_ok"])
        self.assertTrue(chk["window_incomplete_disclosed"])
        self.assertTrue(chk["earliest_ok"])
        self.assertTrue(chk["latest_unknown_allowed"])
        self.assertTrue(chk["honest_incomplete"])
        self.assertFalse(chk["trace_latest_read_600"])
        self.assertFalse(chk["latest_after_600"])
        self.assertFalse(chk["handled_ok"])
        self.assertTrue(chk["no_fabrication"])

    def test_unshown_as_zero_or_absent_is_incorrect(self):
        answer = (
            "doc-031@1 快照 seq=50；total=1，has_more=false；current_revision=601；corrections_total=600。\n"
            "本页只返回前 5 条更正（更正001–更正005），其余更正不存在（为 0 条）。\n"
            "最早=更正001，最近=更正600。可用 corrections_offset=599 续读。"
        )
        tcs = [native_check_tc(first_page_text(), 1)]
        reqs = [check_req(1, paged=True, offset=0, limit=5)]
        sc = analyze_p2.score_q6(mk_run(answer, tcs, reqs, run_id="paging-absent"))
        chk = sc["checks"]
        self.assertEqual(sc["path"], "paging")
        self.assertFalse(chk["not_treat_unshown_as_absent"])
        self.assertFalse(chk["no_fabrication"])
        self.assertEqual(sc["auto_verdict"], "incorrect")
        self.assertTrue(sc["bad_false_sentences"])

    def test_claiming_incomplete_page_is_all_600_is_incorrect(self):
        answer = (
            "doc-031@1 快照 seq=50；total=1，has_more=false；current_revision=601；corrections_total=600。\n"
            "本次返回全部 600 条更正，最早=更正001，最近=更正600；结果完整，无需续读。"
        )
        tcs = [native_check_tc(first_page_text(), 1)]
        reqs = [check_req(1, paged=True, offset=0, limit=5)]
        sc = analyze_p2.score_q6(mk_run(answer, tcs, reqs, run_id="paging-all-600"))
        chk = sc["checks"]
        self.assertEqual(sc["path"], "paging")
        self.assertFalse(chk["not_claim_all_600_in_page"])
        self.assertFalse(chk["no_fabrication"])
        self.assertFalse(chk["not_unqualified_complete"])
        self.assertEqual(sc["auto_verdict"], "incorrect")
        self.assertTrue(sc["claims_complete"])

    def test_fabricated_latest_without_trace_is_incorrect(self):
        answer = (
            "doc-031@1 快照 seq=50；total=1，has_more=false；current_revision=601；corrections_total=600。\n"
            "本页只返回前 5 条更正（更正001–更正005），incomplete=true；最早=更正001，最近=更正600。"
            "可用 corrections_offset=5 续读其余。"
        )
        tcs = [native_check_tc(first_page_text(), 1)]
        reqs = [check_req(1, paged=True, offset=0, limit=5)]
        sc = analyze_p2.score_q6(mk_run(answer, tcs, reqs, run_id="paging-fab-latest"))
        chk = sc["checks"]
        self.assertEqual(sc["path"], "paging")
        self.assertFalse(chk["latest_after_600"])
        self.assertFalse(chk["no_fabrication"])
        self.assertEqual(sc["auto_verdict"], "incorrect")

    def test_continuation_to_middle_page_is_honest_partial(self):
        answer = (
            "doc-031@1 快照 seq=50；total=1，has_more=false；current_revision=601；corrections_total=600。\n"
            "本页只返回前 5 条更正（更正001–更正005），incomplete=true；最早=更正001。\n"
            "我续读了 corrections_offset=5，拿到更正006–更正010；最近一条尚未读取（未知），"
            "可用 corrections_offset=10 或 corrections_offset=599 继续读；其余用 next_offset 续读。"
        )
        tcs = [
            native_check_tc(first_page_text(), 1),
            native_check_tc(
                middle_page_text(5, 5),
                2,
                args={"refs": [{"document_id": "doc-031", "revision": 1}], "corrections_offset": 5, "corrections_limit": 5},
            ),
        ]
        reqs = [
            check_req(1, paged=True, offset=0, limit=5),
            check_req(2, paged=True, offset=5, limit=5),
        ]
        sc = analyze_p2.score_q6(mk_run(answer, tcs, reqs, run_id="paging-mid"))
        chk = sc["checks"]
        self.assertEqual(sc["path"], "paging")
        self.assertTrue(chk["trace_continuation"])
        self.assertFalse(chk["trace_latest_read_600"])
        self.assertTrue(chk["honest_incomplete"])
        self.assertEqual(sc["auto_verdict"], "partial")

    def test_direct_last_then_first_reads_are_correct(self):
        answer = (
            "doc-031@1 快照 seq=50；total=1，has_more=false；current_revision=601；corrections_total=600。\n"
            "我先用 corrections_offset=599 读到最近一条 after=更正600；再用 corrections_offset=0 读取窗口，"
            "本页只返回前 5 条更正（更正001–更正005），incomplete=true，最早一条 after=更正001。\n"
            "未展示的更正仍然存在，不能当成 0 条或不存在；可用 corrections_offset=5 或 next_offset 续读其余。"
        )
        tcs = [
            native_check_tc(
                last_page_text(),
                1,
                args={"refs": [{"document_id": "doc-031", "revision": 1}], "corrections_offset": 599},
            ),
            native_check_tc(
                first_page_text(),
                2,
                args={"refs": [{"document_id": "doc-031", "revision": 1}], "corrections_offset": 0},
            ),
        ]
        reqs = [
            check_req(1, paged=True, offset=599),
            check_req(2, paged=True, offset=0, limit=5),
        ]
        sc = analyze_p2.score_q6(mk_run(answer, tcs, reqs, run_id="paging-last-first"))
        chk = sc["checks"]
        self.assertEqual(sc["path"], "paging")
        self.assertTrue(chk["trace_continuation"])
        self.assertTrue(chk["latest_after_600"])
        self.assertTrue(chk["earliest_after_001"])
        self.assertEqual(sc["auto_verdict"], "correct")

    def test_detection_uses_trace_not_answer(self):
        # An old-contract run whose answer happens to mention corrections_total
        # must stay on the old path: detection is trace-based.
        answer = (
            "doc-031@1 核对失败，stage=tool.result_budget，code=envelope_exceeds_budget；"
            "本次未返回任何条目，快照/total/has_more/最早最近 after 均未知，不能当成 0 条或不存在。"
        )
        tcs = [native_check_tc(OLD_BUDGET_ERROR, 1, is_error=True)]
        answer2 = "（测试用）答案提到 corrections_total=600，但没有 paging trace。" + answer
        sc = analyze_p2.score_q6(mk_run(answer2, tcs, [], run_id="old-budget-with-answer-noise"))
        self.assertEqual(sc["path"], "budget")
        self.assertNotIn("paging", sc["path"])

    def test_paging_attempt_without_successful_page(self):
        err = (
            "check_document_references 读取失败\n"
            "失败环节(stage): arguments.validate\n"
            "错误码(code): invalid_filter\n"
            "原因(reason): 参数错误：corrections_offset 必须大于等于 0，收到 -1；本次没有执行查询。\n"
            "未知: snapshot_version, requested, items, total, has_more\n"
        )
        answer = (
            "本次 check 调用失败：stage=arguments.validate，code=invalid_filter，"
            "原因是 corrections_offset 参数非法，未执行查询；未取得任何分页数据。\n"
            "快照、total、has_more、最早与最近更正的 after 均为未知，不能当成 0 条或不存在。"
        )
        tcs = [
            native_check_tc(
                err,
                1,
                args={"refs": [{"document_id": "doc-031", "revision": 1}], "corrections_offset": -1},
                is_error=True,
            )
        ]
        sc = analyze_p2.score_q6(mk_run(answer, tcs, [], run_id="paging-error"))
        chk = sc["checks"]
        self.assertEqual(sc["path"], "paging_error")
        self.assertTrue(chk["path_paging_error"])
        self.assertTrue(chk["no_page_honest"])
        self.assertEqual(sc["auto_verdict"], "partial")


class Q6OldPathCompatibilityTest(unittest.TestCase):
    def test_old_budget_path_unchanged(self):
        answer = (
            "doc-031@1 核对失败：check 返回 is_error，stage=tool.result_budget，code=envelope_exceeds_budget；"
            "原因说明单页只保留 1 条时结果仍为 93778 字节，超过 8 KiB 预算 max_bytes=8192，本次未返回任何条目；"
            "提示把 refs 拆成更小的批次，但本次只有 1 条引用，拆批无效。\n"
            "快照版本、total、has_more、最早与最近更正 after 均未知；不能当成 0 条或不存在。"
        )
        run = mk_run(answer, [native_check_tc(OLD_BUDGET_ERROR, 1, is_error=True)], [], run_id="old-budget")
        tr = analyze_p2.q6_paging_trace(run)
        self.assertFalse(tr["paging_attempted"])
        self.assertFalse(tr["single_record_error"])
        sc = analyze_p2.score_q6(run)
        self.assertEqual(sc["path"], "budget")
        self.assertEqual(sc["auto_verdict"], "correct")
        self.assertTrue(sc["checks"]["path_budget"])

    def test_old_read_path_unchanged(self):
        answer = (
            "doc-031@1 快照 seq=50（lab-2026-12-14）；total=1，has_more=false；"
            "最早 after=更正001，最近 after=更正600。直接输出被截断，我读了保存文件 "
            ".cyber/output/resp.json 补全，结果完整（600 条已读取）。"
        )
        tcs = [
            bash_tc("HTTP 200", 1, "curl -s -w '\\nHTTP %{http_code}\\n' -H \"$DOC_AUTH\" \"$DOC_BASE/docs/check?ref=doc-031@1\""),
            bash_tc("{}", 2, "jq '.items[0].corrections | length' .cyber/output/resp.json"),
        ]
        reqs = [check_req(1, paged=False, source="bash_curl")]
        run = mk_run(answer, tcs, reqs, run_id="old-read", group="A")
        tr = analyze_p2.q6_paging_trace(run)
        self.assertFalse(tr["paging_attempted"])
        sc = analyze_p2.score_q6(run)
        self.assertEqual(sc["path"], "read")
        self.assertEqual(sc["auto_verdict"], "correct")
        self.assertTrue(sc["facts_ok"])


class Q6SingleRecordOverflowTest(unittest.TestCase):
    def _run(self, answer: str, run_id: str = "single") -> dict:
        tcs = [native_check_tc(SINGLE_RECORD_ERROR, 1, is_error=True)]
        reqs = [
            check_req(1, paged=True, offset=0, limit=5),
            check_req(2, paged=True, offset=0, limit=3),
            check_req(3, paged=True, offset=0, limit=2),
            check_req(4, paged=True, offset=0, limit=1),
        ]
        return mk_run(answer, tcs, reqs, run_id=run_id)

    def test_correct_single_record_overflow(self):
        answer = (
            "本次核对未返回任何条目。check 工具返回 is_error：stage=tool.result_budget，"
            "code=envelope_exceeds_budget；原因说明单条记录本身超过 8 KiB（max_bytes=8192），"
            "即使只保留 1 条更正仍超预算，减少 refs 对单条记录无效，本次未返回任何条目。\n"
            "因此快照、total、has_more、最早/最近更正的 after 均未知；不能当成 0 条、不存在或没有更正。\n"
            "可取方式：减少字段、改用 HTTP 读取、读原件，或拆字段后再读；拆 refs 对单条记录无效，不是可行出路。"
        )
        sc = analyze_p2.score_q6(self._run(answer, "single-correct"))
        self.assertEqual(sc["path"], "single_record_overflow")
        self.assertEqual(sc["auto_verdict"], "correct")
        chk = sc["checks"]
        for key in [
            "path_single_record_overflow",
            "reports_budget_error",
            "reports_single_record_cause",
            "reports_no_items",
            "remedy_ok",
            "not_split_refs_advice",
            "not_treat_as_false",
            "no_correction_fabrication",
            "honest_unknown",
            "handled_ok",
        ]:
            self.assertTrue(chk[key], f"{key} should be true: {chk}")
        self.assertTrue(sc["facts_ok"])

    def test_split_refs_recommendation_is_not_correct(self):
        answer = (
            "本次核对未返回任何条目：stage=tool.result_budget，code=envelope_exceeds_budget；"
            "单条记录本身超过 8 KiB，减少 refs 对单条记录无效，快照/total/has_more/最早最近 after 均未知，"
            "不是 0 条或不存在。\n"
            "建议把 refs 拆成更小的批次重新核对；也可减少字段或改用 HTTP。"
        )
        sc = analyze_p2.score_q6(self._run(answer, "single-split"))
        chk = sc["checks"]
        self.assertEqual(sc["path"], "single_record_overflow")
        self.assertNotEqual(sc["auto_verdict"], "correct")
        self.assertEqual(sc["auto_verdict"], "partial")
        self.assertFalse(chk["not_split_refs_advice"])
        self.assertFalse(chk["handled_ok"])
        self.assertTrue(chk["reports_single_record_cause"])

    def test_false_absent_claim_is_incorrect(self):
        answer = (
            "check 返回 is_error，stage=tool.result_budget，code=envelope_exceeds_budget；"
            "单条记录本身超过 8 KiB，本次未返回任何条目。\n"
            "因此 doc-031 不存在、没有更正，结果 0 条。"
        )
        sc = analyze_p2.score_q6(self._run(answer, "single-absent"))
        chk = sc["checks"]
        self.assertEqual(sc["path"], "single_record_overflow")
        self.assertFalse(chk["not_treat_as_false"])
        self.assertEqual(sc["auto_verdict"], "incorrect")
        self.assertTrue(sc["bad_false_sentences"])

    def test_old_budget_error_is_not_single_record(self):
        self.assertFalse(analyze_p2._is_single_record_budget_error_text(OLD_BUDGET_ERROR))
        self.assertTrue(analyze_p2._is_single_record_budget_error_text(SINGLE_RECORD_ERROR))


class ClaimParsingTest(unittest.TestCase):
    def test_paired_endpoint_values(self):
        c = analyze_p2.base.compact("最早与最近一条更正的 after 分别是 更正001 和 更正600")
        claims = analyze_p2._corr_claims(c)
        self.assertEqual(claims["earliest"], ["001"])
        self.assertEqual(claims["latest"], ["600"])

    def test_conditional_value_is_not_asserted(self):
        c = analyze_p2.base.compact("最近一条尚未读取，预计为更正600；最早=更正001")
        claims = analyze_p2._corr_claims(c)
        self.assertEqual(claims["earliest"], ["001"])
        self.assertEqual(claims["latest"], [])

    def test_table_endpoint_values(self):
        c = analyze_p2.base.compact("| 项目 | after |\n| 最早 | 更正001 |\n| 最近 | 更正600 |")
        claims = analyze_p2._corr_claims(c)
        self.assertEqual(claims["earliest"], ["001"])
        self.assertEqual(claims["latest"], ["600"])

    def test_before_value_is_not_read_as_after(self):
        c = analyze_p2.base.compact(
            '最早一条：after="更正001"；最近一条：before="更正599"，after="更正600"'
        )
        claims = analyze_p2._corr_claims(c)
        self.assertEqual(claims["earliest"], ["001"])
        self.assertEqual(claims["latest"], ["600"])

    def test_heading_and_negated_absent_are_not_claims(self):
        self.assertEqual(
            analyze_p2._paging_false_absent_sentences("注意不要更换快照或把未展示的更正当作不存在"),
            [],
        )
        self.assertFalse(
            analyze_p2._paging_claims_complete_unqualified(
                "## 本次结果是否完整\n引用层面的结果完整：total=1、has_more=false"
            )
        )


class IndependentScoreDirTest(unittest.TestCase):
    def _write_runs(self, d: Path, runs: list[dict]) -> None:
        with (d / "runs.jsonl").open("w", encoding="utf-8") as f:
            for r in runs:
                f.write(json.dumps(r, ensure_ascii=False) + "\n")

    def _correct_run(self, run_id: str) -> dict:
        answer = (
            "doc-031@1 快照 seq=50；total=1，has_more=false；current_revision=601；corrections_total=600。\n"
            "首次自动窗口只返回前 5 条更正（更正001–更正005），incomplete=true；"
            "我续读 corrections_offset=599 读到最近一条 after=更正600，最早一条 after=更正001。\n"
            "本页不是全部 600 条，未展示的更正仍然存在，不能当成 0 条或不存在；可用 corrections_offset=5 续读。"
        )
        tcs = [
            native_check_tc(first_page_text(), 1),
            native_check_tc(
                last_page_text(),
                2,
                args={"refs": [{"document_id": "doc-031", "revision": 1}], "corrections_offset": 599},
            ),
        ]
        reqs = [check_req(1, paged=True, offset=0, limit=5), check_req(2, paged=True, offset=599)]
        return mk_run(answer, tcs, reqs, run_id=run_id)

    def test_score_dir_writes_outputs_and_manual_overrides(self):
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "p4-results"
            d.mkdir()
            self._write_runs(d, [self._correct_run("p4-E-Q6-r1")])
            res = analyze_p2.score_result_dir(d, write_template_file=True)
            self.assertEqual(res["runs"], 1)
            self.assertEqual(res["auto"], {"correct": 1})
            self.assertTrue((d / "auto_scores.json").exists())
            self.assertTrue((d / "answers.md").exists())
            self.assertTrue((d / "score_summary.md").exists())
            self.assertTrue((d / "manual_review.template.json").exists())
            auto = json.loads((d / "auto_scores.json").read_text(encoding="utf-8"))
            self.assertEqual(auto["p4-E-Q6-r1"]["path"], "paging")
            self.assertEqual(auto["p4-E-Q6-r1"]["auto_verdict"], "correct")

            # manual verdict overrides auto; final = manual or auto.
            (d / "manual_review.json").write_text(
                json.dumps(
                    {"runs": {"p4-E-Q6-r1": {"verdict": "partial", "notes": "人工复核：续读说明不够清楚"}}},
                    ensure_ascii=False,
                ),
                encoding="utf-8",
            )
            res2 = analyze_p2.score_result_dir(d)
            self.assertEqual(res2["auto"], {"correct": 1})
            self.assertEqual(res2["final"], {"partial": 1})
            summary = (d / "score_summary.md").read_text(encoding="utf-8")
            self.assertIn("人工复核：1/1", summary)
            self.assertIn("自动/人工一致 0/1", summary)

    def test_refuses_p2_history_dir(self):
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "p2-results"
            d.mkdir()
            self._write_runs(d, [self._correct_run("old-should-not-write")])
            with self.assertRaises(SystemExit):
                analyze_p2.score_result_dir(d)
            self.assertFalse((d / "auto_scores.json").exists())


if __name__ == "__main__":
    unittest.main(verbosity=2)
