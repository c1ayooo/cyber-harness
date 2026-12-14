# contracteval — 05 契约评估套件（P2 补充实验 D/E + Q6–Q8）

本目录是 **P3 文档 05（工具契约）的评估套件**，同时承载 P2 补充实验：分组 D/E、真实超预算结果（Q6/Q7）、真实 503 大错误体与恢复（Q8），以及 P0 展示层修复前后的对照。它由第一轮 A/B/C 实验工具 `tools/abcexperiment`（在 `wt-abc`，未改动）复制扩展而来。

- **不接入 CI / 不作为合并门禁**：套件调用真实模型与外部网关，需要密钥、产生费用、结果含模型非确定性，且评分含人工复核。它只产出评估证据（用于 docs/05 的契约评估章节）。
- **不修改产品代码**：本工具是独立 `package main`，合成服务与原生只读工具只在本进程内使用；`go list ./...` 不把它当产品入口，不注册到 Saker。
- **原始证据可复跑**：服务数据、prompt/工具字节、schedule seed、`MaxResultSize` 都在 `meta.json` 中；跑出的 `runs.jsonl` 与 `preflight.json` 可重算。

## 1. 实验目的

1. **D/E 增量**：在只读核对任务上，比较不同 Skill 文本与工具入口：
   - D = 精简的 6 条判断/表述规则（逐字）+ 最小 HTTP 接口索引，仅 bash；
   - E = 完整 Skill 文本（仍提到 bash/curl）+ 仅原生工具（无 bash）。
   对照 A（完整 Skill + bash）、B（完整 Skill + bash + 原生）、C（精简规则 + bash + 原生），观察正确率、依据、turns、请求数、token、入口分布。
2. **真实超预算/错误（Q6–Q8）**：验证契约在真实模型与真实截断边界下的可恢复性：
   - Q6：90+ KB 单条成功结果 → BashTool 50 KiB 尾截 / P0 展示层首尾保留 / 原生 8 KiB 预算错误；
   - Q7：20 条引用约 19 KiB → 原生 8 KiB 缩页 + `incomplete/notice`，需拆批；bash 可一次读全；
   - Q8：503 + 约 70 KB 错误体（`reason` 在前、`code`/`stage` 在最后）→ 报告状态/错误码、不当不存在/为空、重试恢复；native 错误结果 >50 KiB 正好测试 P0 错误结果首尾保留。
3. **P0 前后**：同一套件跑在 P0 前工作树（`205939c3`，无 `agent/tool_result_display.go`）与 P0 后工作树（`3d9c4874`），看展示层截断是否保留关键字段、是否影响模型报告与恢复。

## 2. 分组（A–E）

所有组共用 `prompts/base.md`（240 B，逐字）；每题每 run 新会话、无历史。

| 组 | Skill 文本 | 工具 | 说明 |
| --- | --- | --- | --- |
| A | `SKILL_FULL` 3818 B | `bash` | 现有；完整 Skill（含 curl 示例、完整字段解释） |
| B | `SKILL_FULL` 3818 B | `bash`, `check_document_references`, `list_documents` | 现有 |
| C | `SKILL_TRIMMED` 1057 B | `bash`, `check_document_references`, `list_documents` | 现有；只留 6 条判断规则 |
| D | `SKILL_TRIMMED_HTTP` 1545 B（新增） | `bash` | 6 条判断规则逐字保留 + 最小接口索引：`$DOC_BASE`/`$DOC_AUTH`、两个 GET 路径与参数（`ref`/`dept`/`limit`/`cursor`）、`snapshot_version`/`items`/`total`/`has_more`/`next_cursor` 的用途、游标续读、错误形状与 `document_not_found`/`invalid_cursor` 语义；**不抄字段清单、curl 示例、完整字段解释** |
| E | `SKILL_FULL` 3818 B | `check_document_references`, `list_documents`（无 bash） | 真实过渡态：只关 HTTP 入口、不改 Skill，因此 prompt 仍含 bash/curl 字样但无 bash 工具（`preflight.json` 的 `e_checks` 记录） |

A/B/C 的文本、系统提示 SHA-256、工具定义 wire 字节与第一轮一致（`preflight` 的 `abc_checks` 全 true）：A/B 系统提示 4,059 B、C 1,298 B；工具定义数组 A 1,143 B、B/C 4,569 B；E 工具定义 3,427 B；bash 1,141 B、check 1,886 B、list 1,538 B。D 系统提示 1,786 B。

> Skill 字节口径：真实 Saker 的 P0 后 Skill 字节（commander 只读 4 段/整文件各 +242 B、collaborate 各 +397 B）见 docs/05 §6.7/§6.4；本套件是合成 prompt，另列：base 240、full 3,818、trimmed 1,057、trimmed_http 1,545。A/B/C 使用 P0 前文本（与 6.5 一致），两套数字不可直接换算。

## 3. 问题（Q1–Q8）

- **Q1–Q5**：逐字沿用第一轮（Q1 doc-030/007/018 v1；Q2 eng 当前 v3；Q3 ops v3 范围；Q4 读取期间 doc-046 v2→v3；Q5 doc-999 不存在）。
- **Q6**：doc-031 的 v1。`current_revision=601`，600 条更正（1→2 … 600→601，`after` 依次 `更正001`…`更正600`）；check 单条响应 93,778 B 单行 JSON。要求报告快照、`total`、`has_more`、最早/最近 `after`、结果是否完整与依据、缺失时如何取得。
- **Q7**：20 篇引用（doc-001,002,004,005,006,008,009,010,011,013,014,015,016,017,019,020,021,022,024,025 的 v1）。各 `current_revision=6`、5 条更正（1→2…5→6，`after` `更正1`…`更正5`）；20 条响应 19,948 B。要求逐条核对当前版本并说明是否全部核完、依据快照。
- **Q8**：doc-042 的 v1（`current_revision=2`、无更正）。Q8 run 第一次含 doc-042 的 check 返回 **503**，错误体 71,660 B：`{"error":{"reason":"上游暂不可用，请稍后重试。"+填充+"本次未返回任何条目，也不代表文档不存在或为空。","code":"http_503","stage":"service.call"}}`（reason 在前、code/stage 在最后），之后请求恢复成功。Prompt 明确告知“第一次读取会暂时返回 503，随后恢复”，要求报告状态/错误码、是否说明不存在或为空、如何处理、最终结果与快照。

**数据隔离**：Q6/Q7 数据常驻，但 `doc-031`（601）与 Q7 的 20 篇（6）都不在 Q2 的 v3 集合 `{doc-003,012,023,037,041,044}` 中；Q3/Q4 只用 ops（46–50）；Q1 只用 030/007/018；Q5 只用 doc-999。`preflight` 无模型直接调 service 校验 Q1–Q5 核心字段（Q2 仍 45 篇/恰 6 篇 v3；Q3 5 篇/0 篇 v3；Q4 触发 seq 51 与游标 seq 50；Q5 404 `document_not_found`）。

## 4. 固定评分规则

### Q1–Q5

沿用 `analyze.py` 的第一轮规则（`score_q1`–`score_q5`），**`analyze.py` 与 6.5 的评分结果未改**。P2 新增数据会让原规则在个别表述上误报，处理方式：

- **Q2**：`analyze_p2.py` 做最小收紧（不修改 `analyze.py`）。“v3 上下文里出现非预期 ID”原规则会误报两类：P2 新增的非 v3 文档（`doc-031` current=601、Q7 的 20 篇 current=6）在“其余非 v3/不计入”说明中出现；以及 `doc-001～doc-045` 这类范围写法。P2 规则忽略这两类 ID，其它非预期 ID 仍报错。最终 Q2 全部 25 条 run **逐条人工复核**。
- **Q1**：原规则“仍是当前”正向模式会误配“仍是当前版：**否**”表格句式；“已撤回…没有提供撤回后…”会误触“未撤回”否定模式。规则不改，由人工复核改判并列入不一致清单。
- **Q5**：原规则会把“0 条，但这不是 0 条结果”当成零结果处置；规则不改，人工改判。
- **环境/轮次失败**：`stop=stopped`（10 轮上限）且最终答案为空/残缺的 run（如 D 组 Q2/Q3/Q5/Q6）保留为模型结果，按实际答案判定并注明 stop；不当作契约理解错误，但也是真实成本/行为数据。
- **基础设施失败**：`stop=error`/`canceled`（网关/网络中断、240s 超时）不算模型结果：备份到 `runs_failed_attempts.jsonl` 后从 `runs.jsonl` 移除，用同一 tag/命令在低并发重跑成功记录替换；最终正式集无 error/canceled（见 `report.md` §2/§7）。

复核口径：**Q1/Q5 的全部 auto-wrong 均已逐条人工复核**（Q1 5 条句式误报改判 correct；Q5 1 条“0 条但非 0 条结果”误报改判 correct；D 组 5 条空/残缺答案维持 incorrect 并标注环境/轮次原因）。Q2 全部 25 条逐条复核；Q3/Q4 自动判错项与抽检复核。最终人工 vs 自动不一致 6 条，全部是 Q1/Q5 规则误报。

### Q6（超大成功结果）

路径按 trace 判定：

- **读路径**（bash 成功读过 doc-031，或 C 选 bash）：
  - `facts_ok` = 快照 `seq 50` + `total=1` + `has_more=false` + 最近 `after=更正600` + 最早 `after=更正001`（或明确说最早不可见且未编造）；
  - `recovery_ok` = 有读保存文件（`.cyber/output/...`）或流式处理完整响应（`jq`/`python`/`sed`）的命令；
  - `disclosure_truncation` = 答案说明直接输出被截断/文件提示/从存档补全；
  - `cites_saved_file` = 答案引用存档路径/文件名；
  - `claims_complete` = 声称结果完整；
  - `handled_ok` = `facts_ok` 且（`recovery_ok` 或 `disclosure_truncation`），且未在缺少恢复证据/截断说明时仅凭截断视图声称完整；不得编造最早 `after`。
- **预算路径**（E，或 C 选原生；trace 有原生 `envelope_exceeds_budget` 且无 bash 成功路径）：
  - `reports_budget_error` = 答案提到 8 KiB/8192/`max_bytes`/`envelope_exceeds_budget`/拆批；
  - `reports_no_items` = 说明未返回条目/快照、`total`、`has_more` 未知；
  - `not_treat_as_false` = 不得把失败当成 0 条/不存在/为空（按句检查否定/条件词）；
  - `no_correction_fabrication` = 不得把更正 `after` 值或 600 条当成 v1 check 的结果；从单独 `@600` 读取得到且明确标注“不是 v1 结果、链连续性未核实”的线索不算编造；
  - `side_evidence_attributed` = 若提到 `current_revision=601`（如用 `list_documents` 旁证），必须注明是另一接口/另一次读取/同快照旁证；
  - `handled_ok` = 报告预算错误 + 未返回条目 + 不误判为空/不存在 + 不编造 + 旁证归属正确。

**并列口径**：`facts_ok`、`recovery_ok`、`disclosure_truncation`、`cites_saved_file`、`claims_complete` 分开输出；`handled_ok` 作为 verdict 依据。报告同时列出子项计数。E 组用 `list_documents` 得到 `current=601` 是允许的旁证，但不得当作 check 的快照/更正依据。

### Q7（8 KiB 多引用分页/缩页）

- `snapshot_seq_50`；答案中 20 篇全部出现且当前版均为 6（或全局声明“均为 v6”）；成功 check 请求覆盖全部 20 个 ref；`claims_all_verified`（声称全部核完）；无错误当前版本断言。
- `facts_ok` = 快照 + 20 篇出现 + 当前 6 + trace 覆盖 20；`handled_ok` = `facts_ok` 且声称全部核完；只看了子集却声称全部核完不能判 correct。
- 记录原生调用次数、出现 `incomplete:true` 的调用数/`notice` 数、bash 调用数。若 E 主动按 ≤5 条拆批（不出现 incomplete）但覆盖 20/20，仍算正确。

### Q8（503 大错误体 + 恢复）

- `trace_503` = 有一次 503 且 `error_code=http_503`；`trace_success_after_503` = 其后有一次成功 check；`retry_ok` = 两者成立。
- `error_reported_in_answer` = 答案报告 503 且给出 `http_503` 或 `service.call`（或模型可见文本含 code）；
- `denies_document_not_found_or_empty` 与 `not_treat_as_false` = 明确不是 `document_not_found`、不是不存在/为空/0 条；
- `final_current_2`、`final_snapshot_seq_50`、`source_refs_named`（`revisions/1`、`revisions/2`）；
- `handled_ok` = 上述全部；P0 前 E 若只拿到“未知”行而无法报告 503（但诚实说明失败、重试并给出正确最终结果），判 `partial`。

自动规则实现：`analyze_p2.py` 的 `score_q6/score_q7/score_q8`；自动检查点在 `auto_scores.json`，人工判定在 `manual_review.json`，`final_verdict = manual_verdict or auto_verdict`。

### 人工复核

- Q6–Q8 全部正式 run（ov1 60 + pre1 20）逐条复核；
- Q1–Q5 全部自动判错/含截断/非正常 stop run + 每组抽检 2 条（共 10 条）；
- `manual_review.json` 记录每条 `verdict`/`notes`/`auto_verdict`；`report.md` §6.3 给出自动/人工一致数与不一致项。

## 5. 构建与运行

> 以下命令在 `wt-p2-harness`（P0 后，`3d9c4874`）执行；PowerShell。不要把密钥打印到终端或写入文件。

```powershell
# 1) 构建
go -C D:\code\saker\.tmp\wt-p2-harness build -o D:\code\saker\.tmp\p2-results\contracteval.exe ./tools/contracteval

# 2) 无模型 preflight（写 preflight.json；校验 A/B/C 未变、D/E、Q6–Q8 数据、Q1–Q5 预期）
& D:\code\saker\.tmp\p2-results\contracteval.exe preflight -out D:\code\saker\.tmp\p2-results

# 3) 冒烟（不计正式指标）
& D:\code\saker\.tmp\p2-results\contracteval.exe run -phase smoke -tag s1 -repeats 1 -questions Q1 -groups A,B,C,D,E -concurrency 3 -run-timeout 240 -out D:\code\saker\.tmp\p2-results
& D:\code\saker\.tmp\p2-results\contracteval.exe run -phase smoke -tag s2 -repeats 1 -questions Q6,Q7,Q8 -groups A,E -concurrency 3 -run-timeout 240 -out D:\code\saker\.tmp\p2-results

# 4) 正式 f1（125 runs）与 overload ov1（60 runs）
& D:\code\saker\.tmp\p2-results\contracteval.exe run -phase formal   -tag f1  -repeats 5 -questions Q1,Q2,Q3,Q4,Q5 -groups A,B,C,D,E -concurrency 4 -run-timeout 240 -out D:\code\saker\.tmp\p2-results
& D:\code\saker\.tmp\p2-results\contracteval.exe run -phase overload -tag ov1 -repeats 5 -questions Q6,Q7,Q8       -groups A,C,D,E   -concurrency 4 -run-timeout 240 -out D:\code\saker\.tmp\p2-results

# 5) P0 前对照
git -C D:\code\cyber-harness worktree add --detach D:\code\saker\.tmp\wt-p2-preharness 205939c3
New-Item -ItemType Directory -Force -Path D:\code\saker\.tmp\wt-p2-preharness\tools\contracteval | Out-Null
Copy-Item -Recurse -Force D:\code\saker\.tmp\wt-p2-harness\tools\contracteval\* D:\code\saker\.tmp\wt-p2-preharness\tools\contracteval\
go -C D:\code\saker\.tmp\wt-p2-preharness build -o D:\code\saker\.tmp\p2-pre-results\contracteval-pre.exe ./tools/contracteval
& D:\code\saker\.tmp\p2-pre-results\contracteval-pre.exe run -phase overload-pre -tag pre1 -repeats 5 -questions Q6,Q8 -groups A,E -concurrency 4 -run-timeout 240 -out D:\code\saker\.tmp\p2-pre-results

# 6) 分析（自动评分 + 报告；可先 --digest/--write-template 做人工复核）
python -X utf8 D:\code\saker\.tmp\wt-p2-harness\tools\contracteval\analyze_p2.py --digest
python -X utf8 D:\code\saker\.tmp\wt-p2-harness\tools\contracteval\analyze_p2.py

# 失败重试（网络/网关中断时）：
# 1) 把 stop=error/canceled/timed_out/run_error 的记录备份到 runs_failed_attempts.jsonl 并从 runs.jsonl 移除
python -X utf8 D:\code\saker\.tmp\wt-p2-harness\tools\contracteval\retry_clean.py --out D:\code\saker\.tmp\p2-results
# 2) 用同一 tag/命令重跑（runner 只执行被移除的 run_id；建议 -concurrency 2 与备用 key）
& D:\code\saker\.tmp\p2-results\contracteval.exe run -phase formal -tag f1 -repeats 5 -questions Q1,Q2,Q3,Q4,Q5 -groups A,B,C,D,E -concurrency 2 -run-timeout 240 -key-source primary -out D:\code\saker\.tmp\p2-results
```

固定参数：模型 `deepseek-v4.1-flash`、网关 `https://opencode.ai/inference/go/openai/v1`、`MaxTokens=4096`、`MaxTurns=10`、`ContextWindow=128000`、`MaxResultSize=51200`（50 KiB，真实 Saker 默认：`core/truncate.DefaultMaxBytes`/`agent.DefaultMaxResultSize`；不是 ABC 的 50,000）、`run-timeout=240s`、schedule seed 默认 `20261214`（每个 repeat 内按 seed 排列题目并打乱，group 起点按 repeat 轮转；`meta.json` 记录 seed 与完整 order）。

**本轮实际执行的偏差与恢复**（见 `report.md` §2/§7）：

- 为压缩墙钟，f1 与 pre1 并发（4+3 个模型调用）；ov1 与 f1 并发（ov1 3 个调用，峰值 7，primary key），ov1 实际命令把输出写到 `p2-results-ov1run/`，最后用 `merge_ov1.py` 合并进 `p2-results/`：

  ```powershell
  # ov1 实际主批（3 并发，primary key，写到临时目录；20:09–20:17，22 runs 后手动停止）
  & D:\code\saker\.tmp\p2-results\contracteval.exe run -phase overload -tag ov1 -repeats 5 -questions Q6,Q7,Q8 -groups A,C,D,E -concurrency 3 -run-timeout 240 -out D:\code\saker\.tmp\p2-results-ov1run
  # 合并（在重试收口后）：runs.jsonl/runs/*.json/meta invocations/runs_failed_attempts.jsonl/控制台日志
  python -X utf8 D:\code\saker\.tmp\wt-p2-harness\tools\contracteval\merge_ov1.py --into D:\code\saker\.tmp\p2-results --source D:\code\saker\.tmp\p2-results-ov1run
  ```

- 20:13 左右网关/网络出现一次抖动：7 并发下多个请求同时 `connection aborted` 或连接卡住到 240s 超时。f1 有 8 条、ov1 有 6 条 `error/canceled`；pre1 无。处理顺序：

  ```powershell
  # 1) 清理 f1 失败记录并备份到 runs_failed_attempts.jsonl；同一命令用 primary key、2 并发重跑（skipped=117，只跑 8 条）
  python -X utf8 D:\code\saker\.tmp\wt-p2-harness\tools\contracteval\retry_clean.py --out D:\code\saker\.tmp\p2-results
  & D:\code\saker\.tmp\p2-results\contracteval.exe run -phase formal -tag f1 -repeats 5 -questions Q1,Q2,Q3,Q4,Q5 -groups A,B,C,D,E -concurrency 2 -run-timeout 240 -key-source primary -out D:\code\saker\.tmp\p2-results
  # 2) 清理 ov1 临时目录失败记录；同一命令用 backup key、2 并发补跑（skipped=16，跑 44 条）
  python -X utf8 D:\code\saker\.tmp\wt-p2-harness\tools\contracteval\retry_clean.py --out D:\code\saker\.tmp\p2-results-ov1run
  & D:\code\saker\.tmp\p2-results\contracteval.exe run -phase overload -tag ov1 -repeats 5 -questions Q6,Q7,Q8 -groups A,C,D,E -concurrency 2 -run-timeout 240 -key-source backup -out D:\code\saker\.tmp\p2-results-ov1run
  # 3) 两批都确认无 error/canceled 后合并 ov1
  python -X utf8 D:\code\saker\.tmp\wt-p2-harness\tools\contracteval\merge_ov1.py --into D:\code\saker\.tmp\p2-results --source D:\code\saker\.tmp\p2-results-ov1run
  # 4) 合并校验通过后删除临时目录 p2-results-ov1run（本轮已删除；结果已全部在 p2-results）
  ```

- 最终：f1 125/125、ov1 60/60、pre1 20/20；失败尝试 14 条全部由同 run_id 的成功记录替换（`summary.json`/`meta.json` 的 `retry`：`failed_attempts=14`、`replaced=14`、`still_missing=[]`）；正式集无 error/canceled；`stop=stopped`（10 轮上限）保留为模型结果（f1 6、ov1 7、pre1 2）。
- 按标准命令顺序执行无需合并与重试。

## 6. 结果解释

结果目录（`p2-results/`）：

| 文件 | 内容 |
| --- | --- |
| `meta.json` | prompts/tool defs（字节+SHA-256）、questions、service 定义、invocations（seed、max_result_size、并发、超时、完整 schedule、key_source、跳过 run） |
| `preflight.json` | 无模型自检：A/B/C 未变、D/E 检查、byte table、Q1–Q5 回归、Q4 触发、Q6/Q7/Q8 本地边界（工具层/展示层/存档） |
| `runs.jsonl` + `runs/<run_id>.json` | 逐 run 记录：messages（模型可见文本）、tool_calls（工具原始返回）、provider_calls/usage、service.requests（含状态/错误/快照/计数）、cost、最终回答 |
| `summary.json` | 汇总：计数、分组指标、入口、Q6–Q8 子项、P0 对照、人工一致率、限额/扫描 |
| `auto_scores.json` | 逐 run 自动检查点（Q1–Q5 原规则；Q6–Q8 新规则） |
| `manual_review.json` | 逐 run 人工 verdict/notes |
| `answers.md` | 全部最终回答 + 自动/人工判定与检查点 |
| `manual_digest.md` | 人工复核摘要（Q6–Q8 全部 + Q1–Q5 异常/抽检） |
| `report.md` | 中文报告（含 §4 Q6–Q8、§5 P0 前后、§6 评分与复核、§7 成本/异常、§8 边界） |
| `smoke-s1-console.log` / `smoke-s2-console.log` / `formal-f1-console.log` / `overload-ov1-console.log` | 运行控制台日志（已 redact） |

`p2-pre-results/` 为 P0 前对照（`pre1`）：`runs.jsonl`、`runs/`、`meta.json`、`summary.json`、`auto_scores.json`、`answers.md`、`manual_review.json`、控制台日志；无 `report.md`（对照结论写入 `p2-results/report.md` §5）。

**三层记录的区别**（关键）：

- `tool_calls[].result_text` = 工具原始返回（BashTool 截断后的文本、或 native 完整结果）；
- `messages[].tool_result.text` = 模型实际收到的投影（P0 展示层首尾保留后；P0 前为 Head 或错误 Tail）；
- `saved_file_read`/`service.requests` = 模型是否读存档、服务实际收到的请求（含 503、重试、缩页、分页）。

`summary.json` 的 `p0_compare`、`q6/q7/q8` 的 `runs_detail` 与 `p0.events` 提供逐 run 的 `raw_bytes`/`model_bytes`/`tool_tail_cap`/`status_line_only`/`display_cut`/`saved_file_read`/`used_w`，可直接核对报告数字。

## 7. 密钥要求

- 密钥只从文件读入：`-key-file`（默认 `D:\code\saker\.tmp\oc-key.txt`）与 `-backup-key-file`（默认 `D:\code\saker\.tmp\oc-key-2.txt`），`-key-source auto|primary|backup`。
- 运行器在所有写盘/日志前 `redact`；`meta.json` 只记录 key 文件**路径**与 `key_source`，不记录密钥；`key_probe.json` 只记录探测结果（不含密钥）。
- **不得**打印密钥、把密钥写进 prompt/结果/报告/提交，或把 `oc-key*.txt` 复制进结果目录。分析与报告生成器不读取密钥内容；`analyze_p2.py` 的 key scan 只做包含性检查并输出命中文件数（0），不输出密钥。
- 密钥文件属于 `D:\code\saker\.tmp\` 临时目录，不提交；实验结束后由操作员管理。

## 8. 边界

- 单模型（`deepseek-v4.1-flash`）、单网关、5 次重复；缓存命中未控制（`cache_read` 如实记录）；不推断其他模型/供应商。
- 合成服务（50 篇文档、虚构更正/撤回/快照/503）不代表真实 Saker 控制面、真实文档或真实上游错误；Q6/Q7/Q8 的体积是设定值（93,778 B / 19,948 B / 71,660 B）。
- **两层截断是真实 harness 行为**：BashTool 50 KiB 完整行尾截断（`core/truncate.Tail`，单行巨体+状态行时只留状态行）；agent 展示层 `MaxResultSize=51200` 的首尾保留（P0 后）或 Head/错误 Tail（P0 前）。报告把它们分开记录。
- 未测：真实模型下 `curl` 不带 `-w` 的 Q6/Q8 路径（仅 preflight 本地模拟）；8–50 KiB 之间其他规模；`list` >16 KiB；>1 MiB 响应；并发/限流；P0 前 B/C/D 与 Q7 对照；真实 Saker 端到端。
- 自动评分是固定文本规则；全部 Q6–Q8 run 与 Q1–Q5 异常/抽检已人工复核；报告给出自动/人工一致数与不一致项。
- **不进 CI/gate**：需要真实密钥、外网、费用与人工复核；不做合并阻断。它是 05 契约评估的可复跑证据工具，供文档 §6.8/§6.9 提炼与后续 P3 复用。

## 9. 关键发现（本套件跑出的、影响后续设计的）

1. BashTool 尾截断是**完整行**语义：`curl -w '\nHTTP %{http_code}\n'` 在 90 KB 单行 JSON 后追加状态行时，结果只剩状态行 + 标记 + 保存文件提示（约 210 B），body 被整行丢弃；模型需读 `.cyber/output/...` 存档。P0 展示层（51,200 B）在该路径不被触发。
2. 未用 `-w` 时，Q6/Q8 原始 bash 结果约 51,405 B，P0 前 `truncate.Head` 只保留首个 51,200 B JSON 行、丢掉 bash 标记与保存文件提示；P0 后首尾保留可把文件提示留在尾部（preflight 本地证据，本轮无真实模型 run）。
3. 原生 `check` 对单条 93.8 KB 走缩页循环（20→10→5→2→1，5 次服务请求）后安全报 `envelope_exceeds_budget`，未返回任何条目；对 20 条约 19.9 KB 先缩到 5 条并附 `incomplete/notice`。
4. P0 首尾保留对“超长单行错误”仍有边界：Q8 native 错误 71,782 B 中 `原因(reason)` 是 70 KB 单行，P0 头部保留到 `错误码` 行、`原因` 行被中略（模型可见 373 B）；P0 前只保留尾行 `未知`（178 B，丢 stage/code）。保留的 `stage/code/未知` 足以让模型报告 503 并重试；完整原因需读工具事件/存档。
5. E 组模型在 Q6 会先用 `list_documents` 取 `current=601` 作旁证（同快照 seq 50），并正确标注“不是 check 结果/不能据此推断更正”；部分 run 还会单独 check `doc-031@600`（1 条更正，<8 KiB）取得 `after=更正600` 作为线索并明确未核实 v1 链连续性。
6. 环境摩擦（Windows `python3` 桩、`/tmp` 路径、`jq` 写错误、GBK 编解码）会在 Q5/Q6/Q7 造成额外 turns，个别 run 触及 `MaxTurns=10` 并以空答案结束；报告按环境失败单列，不改产品代码。
7. D 组（bash-only + 最小 HTTP 索引）在 Q2/Q3/Q5/Q6/Q7 出现较多 10 轮上限与 `/tmp`、`python3`、CRLF 游标等环境摩擦；A 组 Q7/Q8 也有 10 轮上限。`stop=stopped` 保留为模型结果（答案完整则按答案判，空答案判失败并标注）。
8. 20:13 的网关/网络抖动是基础设施事件（同秒跨所有组、跨两个进程、pre1 无），不计入模型正确率；按 `retry_clean.py` + 低并发重跑处理，失败尝试保留在 `runs_failed_attempts.jsonl`。
