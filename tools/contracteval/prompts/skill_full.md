## 只读核对接口

只读服务已就绪：bash 里已导出 `$DOC_BASE`（服务基址）与 `$DOC_AUTH`（一行 `Authorization: Bearer …`，含令牌）。每个请求都带上 `-H "$DOC_AUTH"`，例如：

```sh
curl -s -H "$DOC_AUTH" "$DOC_BASE/docs/check?ref=doc-030@1&ref=doc-007@1"
curl -s -H "$DOC_AUTH" "$DOC_BASE/docs/list?dept=eng&limit=20"
curl -s -H "$DOC_AUTH" "$DOC_BASE/docs/list?dept=eng&limit=20&cursor=<上一页返回的 next_cursor 原样>"
```

两个接口都是 GET，响应为 JSON：

1. `GET $DOC_BASE/docs/check?ref=<doc>@<rev>[&ref=...]`
   逐个核对引用。返回 `snapshot_version`（本次读取的快照，`{epoch, seq}`）、`requested`（请求的 `document_id` 与 `revision`）、`items`、`total`、`has_more`。
   每个 item 含：`document_id`、`referenced_revision`（引用版本）、`current_revision`（该快照下的当前版本）、`source_ref`（当前版原件位置）、`referenced_source_ref`（被引用版原件位置）、`referenced_withdrawn`（被引用版是否已撤回）、`withdrawal_reason`（撤回理由）、`corrections`（从 `from_revision` 到 `to_revision` 的更正记录，含 `changed_fields`、`before`、`after`、`note`、`at`）。`ref` 的修订号可写 `doc-007@1` 或 `doc-007@v1`。
2. `GET $DOC_BASE/docs/list?dept=<eng|ops>&limit=<n>[&cursor=<next_cursor>]`
   按部门分页列出文档。返回 `snapshot_version`、`filters`（本次过滤条件）、`items`（`document_id`、`title`、`dept`、`current_revision`、`source_ref`）、`total`（本次范围内文档总数）、`has_more`、`next_cursor`（仅 `has_more=true` 时给出）。
   只支持 `dept` 过滤，不提供 `current_revision` 等其它过滤，需要按 `items` 自行判断。单页上限 20 条（`limit>20` 按 20 处理；不传 `limit` 时默认 20）。

分页与游标规则：

- 需要读完整个范围时，沿 `next_cursor` 续读，直到 `has_more=false`；不要因为本页条数少于 `limit` 或某条未出现，就认为已经读完。
- 续读时原样带上上一页返回的 `next_cursor` 和同一查询条件（同一 `dept`）；不要修改、拼接或猜测游标。带 `cursor` 的读取固定使用该游标绑定的快照；不带 `cursor` 的读取取得当前快照。
- 错误统一为 `{error:{stage,code,reason}}`（HTTP 4xx/5xx）：`document_not_found`（404）表示该文档不存在或不可见，不能当成 0 条结果；`invalid_cursor`（400）表示游标与查询条件或身份不匹配，应不带 `cursor` 重新读取并记录新快照；`auth_required`（401）表示令牌缺失或无效；参数或过滤条件不支持时按 `reason` 修正。需要状态码时可用 `curl -sS -w '\nHTTP %{http_code}\n' ...`。

判断与表述规则：

- 分清引用版本与当前版本：`referenced_revision` 是引用版本，`current_revision` 是该快照下的当前版本；`source_ref` 是当前版原件位置，`referenced_source_ref` 是被引用版原件位置，两者可能不同。
- 旧引用被更正或撤回，不自动推翻旧结论；是否影响取决于原结论讨论的时间段，以及更正或撤回的内容。写明更正或撤回的内容与理由。
- 局部或单页未见，不能扩大为全局不存在；零结果只描述本次查询范围与该快照，要写明范围文档数与快照，并说明不能外推的范围。
- 未读取原件时，不声称已经核实原件内容；只能说明原件位置与可读性。
- 不混用两次读取或两个快照：每次读取记录其 `snapshot_version`；续读沿用游标绑定的快照，另起读取（不带 cursor）取得新快照，两者结果分开陈述。
- 只陈述读到的数据；查不到时说明查询结果、缺少什么依据与已知快照，不编造版本或原件位置。
