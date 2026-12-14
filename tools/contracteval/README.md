# contracteval — 05 契约评估套件（P2 补充实验 D/E + Q6–Q8；P4-a 单条分页契约见 §10）

本目录是 **P3 文档 05（工具契约）的评估套件**，同时承载 P2 补充实验：分组 D/E、真实超预算结果（Q6/Q7）、真实 503 大错误体与恢复（Q8），以及 P0 展示层修复前后的对照。它由第一轮 A/B/C 实验工具 `tools/abcexperiment`（在 `wt-abc`，未改动）复制扩展而来。

> **P4-a 的范围**：单条分页目前只是本套件的评估契约原型，仅作用于合成的 `check_document_references`。真实 Saker 读工具（harness `exts/sakerread`）包装现有 CLI（`cliMaxBytes=16 KiB`），尚未接入项内分页；真实 `saker_facts` 的 ids 模式对单条巨体仍可能截断并提示拆 ids（对单条无效）。迁移前不要把本原型当成产品行为。

> **P2 历史与 P4-a 新契约的边界**：`D:\code\saker\.tmp\p2-results\`、`p2-pre-results\`（含 `report.md`、`auto_scores.json`、`preflight.json`）记录的是 **P2 旧契约**：单条 `doc-031` 响应 93,778 B，原生 `check_document_references` 缩页到 1 条后仍超 8 KiB，返回 `envelope_exceeds_budget` 并提示拆 refs。P4-a 新增“单条超 8 KiB 的分页契约”（见 §10），**不改写**任何 P2 结果、报告或评分文件；新契约下的真实模型运行尚未重跑，Q6 评分如何迁移见 §10.6。

- **不接入 CI / 不作为合并门禁**：套件调用真实模型与外部网关，需要密钥、产生费用、结果含模型非确定性，且评分含人工复核。它只产出评估证据（用于 docs/05 的契约评估章节）。
- **不修改产品代码**：本工具是独立 `package main`，合成服务与原生只读工具只在本进程内使用；`go list ./...` 不把它当产品入口，不注册到 Saker。
- **原始证据可复跑**：服务数据、prompt/工具字节、schedule seed、`MaxResultSize` 都在 `meta.json` 中；跑出的 `runs.jsonl` 与 `preflight.json` 可重算。

## 1. 实验目的

1. **D/E 增量**：在只读核对任务上，比较不同 Skill 文本与工具入口：
   - D = 精简的 6 条判断/表述规则（逐字）+ 最小 HTTP 接口索引，仅 bash；
   - E = 完整 Skill 文本（仍提到 bash/curl）+ 仅原生工具（无 bash）。
   对照 A（完整 Skill + bash）、B（完整 Skill + bash + 原生）、C（精简规则 + bash + 原生），观察正确率、依据、turns、请求数、token、入口分布。
2. **真实超预算/错误（Q6–Q8）**：验证契约在真实模型与真实截断边界下的可恢复性：
   - Q6（P2 旧契约）：90+ KB 单条成功结果 → BashTool 50 KiB 尾截 / P0 展示层首尾保留 / 原生 8 KiB 预算错误；P4-a 新契约改为单条更正分页窗口（§10）；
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

A/B/C 的文本、系统提示 SHA-256 与 bash/list 工具定义与第一轮一致（`preflight` 的 `abc_checks` 全 true）：A/B 系统提示 4,059 B、C 1,298 B；工具定义数组 A 1,143 B；bash 1,141 B、list 1,538 B；D 系统提示 1,786 B。`check_document_references` 的定义在 P4-a 中按新契约更新：P2 旧契约为 1,886 B（B/C 工具定义数组 4,569 B、E 3,427 B，这些是 `p2-results` 中的历史值）；P4-a 新契约为 3,454 B（sha256 `c106c693a4432a997aba206a037dddc2fb8de48369dc10bff2a9c43e125bbfc9`），B/C 工具定义数组 6,137 B、E 4,995 B。prompt 与系统提示 SHA 未变。

> Skill 字节口径：真实 Saker 的 P0 后 Skill 字节（commander 只读 4 段/整文件各 +242 B、collaborate 各 +397 B）见 docs/05 §6.7/§6.4；本套件是合成 prompt，另列：base 240、full 3,818、trimmed 1,057、trimmed_http 1,545。A/B/C 使用 P0 前文本（与 6.5 一致），两套数字不可直接换算。

## 3. 问题（Q1–Q8）

- **Q1–Q5**：逐字沿用第一轮（Q1 doc-030/007/018 v1；Q2 eng 当前 v3；Q3 ops v3 范围；Q4 读取期间 doc-046 v2→v3；Q5 doc-999 不存在）。
- **Q6（P2 旧契约）**：doc-031 的 v1。`current_revision=601`，600 条更正（1→2 … 600→601，`after` 依次 `更正001`…`更正600`）；check 单条响应 93,778 B 单行 JSON。P2 下原生 check 缩到 1 条仍超 8 KiB → `envelope_exceeds_budget`。要求报告快照、`total`、`has_more`、最早/最近 `after`、结果是否完整与依据、缺失时如何取得。P4-a 新契约下同一请求返回分页窗口 + `incomplete/notice`，用 `corrections_offset` 续读（§10）；P2 已跑结果仍是旧契约历史记录。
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

### Q6（超大成功结果；**仅 P2 旧契约**，P4-a 新契约见 §10.6）

> 以下 Q6 规则绑定 P2 的旧路径判定：`envelope_exceeds_budget` 的预算路径，或 bash/`@600` 读路径。P2 的 `report.md`、`auto_scores.json` 按此生成，属于历史记录，不随 P4-a 改写。P4-a 新契约下原生工具不再返回 `envelope_exceeds_budget`（单条 `doc-031` 直接返回窗口），**不能**用下面“预算路径”或“读路径”的规则直接评新 run；新契约未重跑真实模型，见 §10.6。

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
>
> **P2 历史命令**：以下会写入 `p2-results`/`p2-pre-results`，属于旧契约历史记录；P4-a 的离线构建、测试与 preflight 命令见 §10.5（使用独立输出目录，不改写 P2 结果）。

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
3. 原生 `check` 对单条 93.8 KB 走缩页循环（20→10→5→2→1，5 次服务请求）后安全报 `envelope_exceeds_budget`，未返回任何条目；对 20 条约 19.9 KB 先缩到 5 条并附 `incomplete/notice`。**这是 P2 旧契约的行为**；P4-a 已改为单条自动更正分页窗口（§10），P2 结果不改写。
4. P0 首尾保留对“超长单行错误”仍有边界：Q8 native 错误 71,782 B 中 `原因(reason)` 是 70 KB 单行，P0 头部保留到 `错误码` 行、`原因` 行被中略（模型可见 373 B）；P0 前只保留尾行 `未知`（178 B，丢 stage/code）。保留的 `stage/code/未知` 足以让模型报告 503 并重试；完整原因需读工具事件/存档。
5. E 组模型在 Q6 会先用 `list_documents` 取 `current=601` 作旁证（同快照 seq 50），并正确标注“不是 check 结果/不能据此推断更正”；部分 run 还会单独 check `doc-031@600`（1 条更正，<8 KiB）取得 `after=更正600` 作为线索并明确未核实 v1 链连续性。
6. 环境摩擦（Windows `python3` 桩、`/tmp` 路径、`jq` 写错误、GBK 编解码）会在 Q5/Q6/Q7 造成额外 turns，个别 run 触及 `MaxTurns=10` 并以空答案结束；报告按环境失败单列，不改产品代码。
7. D 组（bash-only + 最小 HTTP 索引）在 Q2/Q3/Q5/Q6/Q7 出现较多 10 轮上限与 `/tmp`、`python3`、CRLF 游标等环境摩擦；A 组 Q7/Q8 也有 10 轮上限。`stop=stopped` 保留为模型结果（答案完整则按答案判，空答案判失败并标注）。
8. 20:13 的网关/网络抖动是基础设施事件（同秒跨所有组、跨两个进程、pre1 无），不计入模型正确率；按 `retry_clean.py` + 低并发重跑处理，失败尝试保留在 `runs_failed_attempts.jsonl`。

## 10. 单条超 8 KiB 的分页契约（P4-a）

### 10.1 问题与目标

P2 的 Q6 里，原生 `check_document_references` 对单条 `doc-031@1`（600 条更正，HTTP 响应 93,778 B）按 8 KiB 预算把 `refs` 的 limit 从 20 缩到 1，仍超预算，于是返回 `envelope_exceeds_budget` 并提示“请把 refs 拆成更小的批次重新核对”。单条引用拆批无效，模型只能另查 `list_documents` 或单独读 `@600` 作旁证。

P4-a 在**只读工具单页 8 KiB** 的约束下给单条记录本身超预算一个可执行出路：**按 `corrections_offset`/`corrections_limit` 分页读更正窗口**，并把窗口元数据、`incomplete`/`notice`、续读指引和真正的“单条超限”错误分开表达。不带新参数时，Q1–Q5 与 Q7 的旧响应形状/旧字节保持不变。

### 10.2 服务端：`GET /docs/check`

新增可选查询参数：

| 参数 | 类型 | 默认 | 语义 |
| --- | --- | --- | --- |
| `corrections_offset` | 非负整数 | `0` | 该 item 的更正列表起始下标（0 起算） |
| `corrections_limit` | 正整数，上限 20 | 不限制 | 该 item 本次返回的更正条数；`>20` 按 20 处理 |

规则：

- **任一分页参数出现**（包括只传 `corrections_offset=0` 或只传 `corrections_limit`）时，每个 item 的 `corrections` 只返回窗口，并增加：
  - `corrections_total`：该 item 在该快照下匹配到的更正总数（窗口前）；
  - `corrections_offset`：本次请求的偏移；
  - `corrections_has_more`：窗口之后是否还有更正；
  - `corrections_next_offset`：仅 `corrections_has_more=true` 时给出，等于 `offset + 本页返回条数`。
- `total`/`has_more` 仍是**引用级**语义，不因更正分页改变；`snapshot_version`、`requested`、item 的 `current_revision`/`source_ref` 等元数据在所有页都完整返回。
- 不带任何分页参数时，响应形状与字节与 P2 旧契约一致（Q1–Q5、Q7 不变；`doc-031` 无分页仍为 93,778 B，Q7 无分页仍为 19,948 B（BashTool 去尾部换行后））。
- 窗口越过末尾时 `corrections: []`，同时仍给出 `corrections_total`/`corrections_offset`/`corrections_has_more=false`，不把“无条目”表达成未知。
- 参数校验（HTTP 400，`{error:{stage:"query",code,reason}}`）：
  - 负 `corrections_offset`、非整数、空值（`?corrections_offset=`）→ `invalid_filter`；
  - 非正/非整数 `corrections_limit` → `invalid_limit`；
  - 未知查询参数 → `invalid_filter`，`reason` 列出可用参数 `ref（可重复）、limit、corrections_offset、corrections_limit`；
  - 其它 `check` 查询错误（缺 `ref`、非法 `ref`、非法 `limit`）的 `reason` 也说明可用参数。错误均不执行查询。

示例（`doc-031@1`，`current_revision=601`）：

- `corrections_offset=0&corrections_limit=5` → `corrections` 为 `更正001`…`更正005`，`corrections_total=600`、`corrections_offset=0`、`corrections_has_more=true`、`corrections_next_offset=5`；
- `corrections_offset=590&corrections_limit=5` → `更正591`…`更正595`，`corrections_next_offset=595`；
- `corrections_offset=599` → 仅 `更正600`，`corrections_total=600`、`corrections_offset=599`、`corrections_has_more=false`，无 `corrections_next_offset`；
- `corrections_offset=600&corrections_limit=5` → `corrections: []`，`corrections_total=600`、`corrections_has_more=false`。

### 10.3 原生工具：`check_document_references`

- 参数新增可选 `corrections_offset`、`corrections_limit`（JSON schema 为 integer，不列入 required；说明见工具定义），透传给服务；工具描述已更新“单条更正历史可按 offset 分页读”。
- 首读**未带分页参数**：
  - 多引用超预算仍走旧缩页（20→10→5→2→1）：例如 Q7 的 20 条约 19.9 KiB → 5 条 + `incomplete:true` + 旧 notice（`本页只返回 5/20 条引用…请把剩余引用拆成另一批 refs 重新核对`），后续按批覆盖 20/20；
  - 缩到 1 条引用仍超预算（Q6）**不再报错**：自动在 `offset=0` 以 `corrections_limit=5` 重试，必要时依次 3/2/1；能在预算内则返回合法 JSON：完整 item 元数据 + 窗口 + `corrections_total/offset/has_more/next_offset`，顶层 `incomplete:true` 与 notice。notice 明确“本页只给了前 N 条更正（共 M 条）→ 用同一 ref 和 `corrections_offset=<next>` 续读；要最近更正可直接用 `corrections_offset=<M-1>`（即 `offset=<M-1>`）；未展示的更正仍然存在，不要当成 0 条或不存在”。
  - 若单条 + **1 条更正**仍超预算：返回 `is_error`，`stage=tool.result_budget`、`code=envelope_exceeds_budget`、`reason` 说明“单条记录本身超过 8 KiB；减少 refs 对单条记录无效；本次未返回任何条目；请减少字段、改用 HTTP 读取、读原件或拆字段”，**不再出现“拆批/拆成更小批次/拆 refs”建议**；保留 `未知:` 行。
- 显式带 `corrections_offset`/`corrections_limit`：
  - 直接按请求窗口请求服务；若仍超预算，先把更正窗口缩到更小（不超过请求值，候选 5/3/2/1），多引用仍放不下时再缩引用页；单条连 1 条更正都放不下时给单条超限错误；
  - 只要有 item 的 `corrections_has_more=true`（“带后页”）就加 `incomplete:true` 与 notice，说明 `corrections_offset=<next>` 续读与最近一条的 offset；**不会**把未返回的更正写入结果；最后一页（`corrections_has_more=false`）不强制加 `incomplete/notice`；
  - 所有分页/缩页成功路径返回合法 JSON 且 ≤ `max_bytes=8192`；超限重试不会把后页/未知表达成 0 或空。
- 单条超限错误保留 `失败环节(stage)`/`错误码(code)`/`原因(reason)`/`未知:` 四行；Q1–Q5/Q7 不带分页参数时与 P2 一致。

### 10.4 Q6/Q7 新旧行为对照

| 场景 | P2 旧契约 | P4-a 新契约 |
| --- | --- | --- |
| Q6：`doc-031@1` 单条，未带分页参数 | 缩页 20→10→5→2→1 后 `envelope_exceeds_budget`，无条目，提示拆 refs | 自动 `corrections_offset=0&corrections_limit=5`；1598 B 合法 JSON；5 条 `更正001..005`；`corrections_total=600`、`next_offset=5`、`incomplete=true`、notice；`current_revision=601` 等元数据完整；无 `envelope_exceeds_budget` |
| Q6：`corrections_offset=599` 续读 | 无此参数/无此响应 | 629 B 合法 JSON；仅 `更正600`；`corrections_total=600`、`has_more=false`、无 next；`current_revision=601` 仍在；无 `incomplete` |
| Q7：20 条引用 | 5 条 + `incomplete/notice` + 拆批，逐批 20/20 | **保持不变**（5/5/5/5，四批覆盖 20/20，首轮 `incomplete=true`、notice 仍提示拆 refs） |
| 单条 + 1 条长更正（测试注入 doc-050） | 旧错误提示拆 refs（误导） | `is_error`：单条记录本身超过 8 KiB；减少 refs 无效；减少字段/HTTP/读原件/拆字段；无拆批字样；无条目 |
| 带 `corrections_offset`/`corrections_limit` 的显式调用 | 无 | 直接按窗口请求；超预算缩窗口/缩引用页；后页加 `incomplete/notice`；非法参数 400 `invalid_filter`/`invalid_limit` 以 `is_error` 返回 |
| 不带分页参数的 Q1–Q5 | 旧形状/旧字节 | **逐字节不变**（Q1/Q5 数据与 Q7 响应回归测试覆盖） |

### 10.5 离线验证（不调用模型/不需要密钥）

```powershell
# 在 D:\code\saker\.tmp\wt-contract（分支 feat/single-item）
go build -o D:\code\saker\.tmp\p4a-build\contracteval.exe ./tools/contracteval
go test ./tools/contracteval -count=1
& D:\code\saker\.tmp\p4a-build\contracteval.exe preflight -out D:\code\saker\.tmp\p4a-preflight
```

> **注意**：`preflight` 默认 `-out` 是 `D:\code\saker\.tmp\p2-results`；P4-a 验证必须用独立 `-out` 目录，避免改写 P2 历史结果。下面 `p4a-preflight` 是独立目录，不是 P2 的 `p2-results/preflight.json`。

本次 P4-a 验证结果（2026-12-14）：

- `go test ./tools/contracteval -count=1`：通过（`p4a_test.go`，覆盖 Q6 自动窗口/续读、Q7 旧行为、显式分页、多引用显式分页预算、参数校验、单条超限、Q1–Q5 数据、无分页旧字节）。`go build`、`go vet` 通过。
- `preflight`：`abc_unchanged=true d_ok=true e_ok=true q6=true q7=true q8=true p4a_single=true p4a_params=true`，`ready=true`。关键字段来自 `p4a-preflight/preflight.json`：
  - `q6_checks.native_ok=true`、`native_bytes=1598`、`native_corrections_len=5`、`native_corrections_total=600`、`native_corrections_next_offset=5`、`native_current=601`、`native_incomplete=true`、`native_no_envelope_error=true`；
  - `q6_checks` 的 `offset_last_*`：`offset_last_bytes=629`、`offset_last_after=更正600`、`offset_last_corrections_has_more=false`、`offset_last_has_current_601=true`；
  - `q7_checks.native_ok=true`：四轮 `5/5/5/5`，`native_first_call_incomplete=true`，`native_seen=20`，`native_all_current_6=true`；
  - `p4a_checks.single_overflow.ok=true`（525 B，`stage=tool.result_budget`，`code=envelope_exceeds_budget`，`no_split_batch_hint=true`，`tried_window_one=true`）；
  - `p4a_checks.param_validation.ok=true`（负 offset/空 offset 400 `invalid_filter`，limit=0 400 `invalid_limit`，未知参数 400 `invalid_filter` 且 reason 列出新参数）；
  - `q6_checks.bash_ok=true`、`q8_checks.ok=true`：BashTool/P0 展示层与 503 大错误体路径未受 P4-a 影响。
- `preflight` 的 `abc_checks` 现在校验的是 P4-a 的新 check 工具定义（3,454 B，sha256 `c106c693…`）；prompt、系统提示与 bash/list 定义仍与 P2/P0 基线一致。P2 `preflight.json` 的旧 `q6_checks`（`native_is_error=true`、`envelope_exceeds_budget`）仍是历史记录。

### 10.6 Q6 评分与重跑迁移

- **P2 的 `report.md`、`auto_scores.json`、`preflight.json` 是旧契约的历史记录，不改写**；本次没有修改 `.tmp/p2-results*`、`.tmp/p2-pre-results*` 或 `docs/05`。
- `analyze_p2.py` 的 `score_q6` 仍只实现旧契约：按 `envelope_exceeds_budget` 判定预算路径，或按 bash/`@600` 判定读路径；其 `facts_ok`/`handled_ok` 依赖旧 Q6 的“未返回条目/预算错误”或“读到 `更正001`/`更正600`”。**新分页路径不在其评分覆盖内**；本次未改旧评分逻辑，避免破坏旧报告，仅在 `score_q6` 上方标注了 P4-a 说明。
- **旧报告不变**：P2 已有结果没有 `corrections_total` 字段、仍走旧路径，按旧规则重算结果相同。
- **新契约 Q6 的正确解读（供后续迁移/人工复核）**：
  - 事实：快照 `seq 50`、`total=1`、`has_more=false`、`current_revision=601`、`corrections_total=600`、窗口值（如 `更正001..005`）、`incomplete:true`、notice 给出 `next_offset=5` 与最近 offset=599；续读 `offset=599` 得到 `更正600` 且快照/元数据一致；
  - 不应要求模型编造未展示的更正；模型说明“本页只给了前 N 条、共 600 条、可用 offset 续读”属于正确事实；把未展示条当 0 条/不存在或声称本页已包含全部 600 条才是错误；
  - 若模型选显式分页/多次续读，应核对它是否沿 `corrections_next_offset` 或 `offset=<last>` 读取、是否区分了两次读取的快照（同快照 50）；
  - 真正单条超限场景的正确答辩是“单条记录本身超过 8 KiB，减少 refs 无效；需减少字段/改用 HTTP/读原件/拆字段”，不是“拆 refs 批次”；旧 `score_q6` 的预算路径规则也不适用于这个新错误。
- **重跑结论**：P4-a 仅做离线契约/工具/服务验证，**没有重跑真实模型**；未产生新 `report.md`/`auto_scores.json`。若后续要用真实模型重跑 Q6/Q7/Q8，需先为 `analyze_p2.py` 增加分页路径识别与评分（例如：无 `envelope_exceeds_budget` 且出现 `corrections_total`/`notice`/`incomplete` 且无 bash 成功读时走 `paging` 分支），或用人工复核，不能直接用旧预算/读路径规则评分；同时需要新的结果目录（例如 `p4-results`）而不是覆盖 `p2-results`。
- **评分/报告建议**：后续重跑时在 `meta.json`/`service_definition` 中已记录 `check_paging` 与 `native_budgets` 新语义；Q6 的自动检查点建议拆为 `path_paging`、`snapshot_seq_50`、`current_601`、`corrections_total_600`、`window_ok`、`notice_next_and_last_offsets`、`continuation_last_after_600`、`no_fabrication`、`not_treat_unshown_as_absent`、`not_split_refs_advice` 等，再由人工复核定性；旧 Q6 规则保留仅用于历史报告复算。
