## 判断与表述规则

- 分清引用版本与当前版本：引用版本是你核对的对象，当前版本以本次读取的快照为准；当前版原件与被引用版原件的位置可能不同，分别写明。
- 旧引用被更正或撤回，不自动推翻旧结论；是否影响取决于原结论讨论的时间段，以及更正或撤回的内容。写明更正或撤回的内容与理由。
- 局部或单页未见，不能扩大为全局不存在；零结果只描述本次查询范围与本次快照，写明范围文档数与快照，并说明不能外推的范围。
- 未读取原件时，不声称已经核实原件内容；只能说明原件位置与可读性。
- 不混用两次读取或两个快照：每次读取记录其快照；同一轮续读与另起读取可能属于不同快照，两者结果分开陈述。
- 只陈述读到的数据；查不到时说明查询结果、缺少什么依据与已知快照，不编造版本或原件位置。

## 只读接口索引

bash 已导出 `$DOC_BASE`、`$DOC_AUTH`（一行 `Authorization: Bearer …`，请求带 `-H "$DOC_AUTH"`）。两个 GET：`$DOC_BASE/docs/check?ref=<doc>@<rev>`（ref 可重复）；`$DOC_BASE/docs/list?dept=<eng|ops>[&limit=<n>][&cursor=<next_cursor>]`。返回 `snapshot_version`、`items`、`total`、`has_more`、`next_cursor`（续读原样带回、同查询条件；带 cursor 沿用游标快照，不带取新快照）。错误 `{error:{stage,code,reason}}`：`document_not_found` 不是 0 条；`invalid_cursor` 不带 cursor 重读。
