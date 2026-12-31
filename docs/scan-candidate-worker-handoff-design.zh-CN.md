# 扫描候选到 Worker 验证的证据交接优化方案

> 状态（2026-12-31）：**P1、P2-C 与 P2-D（扫描截图交接）均已落地**。P1 = 候选读取完整性 + 结构化下发
> （`scan_candidate_ids` / `traffic_signal_keys` → `get_intent_context`）；P2-C = `resolve_scan_candidate`
> 回写 `confirmed`/`rejected` 与 `finding_id`（Planner、Worker 默认集新增该工具，其他角色不变）；
> P2-D = `add_intent.artifact_ids` 引用的本任务扫描截图由服务端 staging 到 Worker 运行目录 `evidence/`，
> 经 `staged_artifacts` 进入 intent 上下文交给现有 `inspect_image`（不新增 Worker 工具）。
> 定位：原生扫描面与任务执行（Planner → Worker → 验证 → Finding）之间的证据交接闭环。

## 0. 结论

- **扫描结果已经自动入库，Worker 不需要为“读取结果”重扫。** 扫描节点回传结果时，观测在同一事务里被物化为资产（`assets`、`asset_http_details`、`asset_certificates`、`asset_services`、`asset_dns_records`、资产关系），Worker 用现有 `list_assets` / `get_asset_context` 就能读到。
- **Worker 本身具备探测与深入验证能力。** 镜像已含 `nmap`/`curl`/`dig`/`nc`/`ssh`/`python3` 等，且有 `ingest_scan_output`（nmap XML）与 `ingest_bbot` 把本地产出写回资产库。**撤回“给 Worker 绑定扫描作业工具”的建议**：`create_scan_job`/`get_scan_status`/`list_scan_results`/`list_scan_profiles` 只属于 Planner/Main，这是职责分工而不是缺口。
- **真正需要补的是“候选（`scan_candidates`）的下发、回写与证据可见性”。** 扫描观测已进资产，但候选（nuclei 命中、接管、密钥、暴露面）不在资产里；目前只有 Planner/Main 能通过 `list_scan_results` 读到，Worker 拿不到结构化候选；验证结论也从不写回候选状态。
- 优化按优先级分四步，均不改变“Planner 调度扫描、Worker 负责验证”的分工：
  1. **P1 候选读取完整性**：修复候选列表 100/500 条静默截断与失真计数，补读 `template_id`。
  2. **P1 候选随 intent 结构化下发**：`add_intent.scan_candidate_ids` → 进入 `get_intent_context` / Worker 启动上下文。**不新增 Worker 读取扫描作业的工具。**
  3. **P2 候选结果回写**：`resolve_scan_candidate` 写回 `confirmed`/`rejected` 与 `finding_id`，让已存在但空转的状态机与优先级证据真正闭环。
  4. **P2（可选）扫描截图交接**：把被引用的 `scan_artifacts` 截图落到 Worker 运行目录，交给现有 `inspect_image` 查看。

## 1. 现状核实（代码事实）

### 1.1 扫描作业入口只在 Planner/Main

| 能力 | 代码位置 | Worker 默认可用 |
| --- | --- | --- |
| `create_scan_job` / `get_scan_status` / `list_scan_results` / `list_scan_profiles` | `agent/tools.go:3214`（PlannerTools）、`agent/tools_insert.go:1167`（MainAgentTools） | 否（刻意） |
| `WorkerTools()` | `agent/tools_insert.go:1090` | 含 `get_intent_context`、`list_findings`、`report_finding`、`record_fact`、`record_coverage`、资产读写（`list_assets`/`get_asset_context`/`insert_assets`/`ingest_asset_observations`）、资产平面工具、`ingest_bbot`、`ingest_scan_output`、任务凭据、Ghidra、trace、`knowledge_lookup`、lease、`task_brief`、Finding Case 只读 |
| Worker 运行环境 | `Dockerfile.worker:29`–`:33` | `bash ca-certificates curl dnsutils git iputils-ping jq netcat-openbsd nmap openssh-client perl python3 procps` + Python 库（requests、bs4、lxml、cryptography、dnspython、JWT、aiohttp、socks、websockets、yaml 等） |
| Worker 本地扫描输出入库 | `agent/scan_ingest_tool.go:260` → `IngestScanAssets`（`db/scan_import_ingest.go:1192`） | 是 |

结论：批量扫描由 Planner/Main 发起（`create_scan_job` 默认 `web-baseline`，只允许任务已批准范围），Worker 用镜像内工具做局部探测与验证。这不是工具缺口。

### 1.2 扫描观测自动入库（同一事务）

1. `server/scan_node_api.go:219` 调 `CompleteScanWorkForNode`（`db/scan_results.go:46`）。
2. 事务内写 `scan_observations`，随后逐条 `applyObservationTx`（`db/scan_results.go:343`）：`upsertObservationAsset` → `UpdateAssetEnrichment` → `applyObservationCollectionTx`（`db/asset_collection_ingest.go:31`）。
3. 落库内容：资产主表（状态码/标题/技术栈/favicon/JARM/WebServer/`ResponseBodyHash`/`screenshot_artifact_id` 等，`db/assets.go:53`–`:72`）、`asset_http_details`（响应头、跳转、TLS、`BodySHA256`）、`asset_certificates`、`asset_services`（端口 banner）、`asset_dns_records`、资产关系。
4. Worker 通过 `get_asset_context`（`agent/tools_insert.go:926`）拿到 `AssetCollection`（`db/asset_collection.go:126`）：DNS、证书、最新 HTTP 头/跳转/TLS/状态码/技术栈、服务 banner、关系、provenance、gaps。

说明：`ResponseBodyPreview` 只在入库时用于指纹表达式（`db/scan_results.go:388` → `scan/ingest/ingest.go:163`），**不落库**；持久化的只有响应体哈希（`db/asset_collection_ingest.go:102`）。

### 1.3 候选（`scan_candidates`）的实际状态

- 写入：`insertScanCandidate`（`db/scan_results.go:511`）首次写 `state='new'`（`:523`）；跨作业去重：规范行持有唯一 `dedup_key`，重复行保留各自 job 历史并写 `duplicate_of`，重复行同样是 `state='new'`。
- 表结构：`db/migrations/0036_scan_plane.sql:339` 定义 `state CHECK ('new','triaged','verifying','confirmed','rejected')`、`finding_id BIGINT REFERENCES findings(id) ON DELETE SET NULL`；`db/migrations/0158_risk_validation_jobs.sql:52` 增加 `template_id TEXT NOT NULL DEFAULT ''`。
- 枚举存在（`scan/contracts.go:137`–`:141`），但仓库中对 `scan_candidates` **只有 INSERT，没有任何 UPDATE**：`state` 永远是 `'new'`，`finding_id` 永远是 `NULL`。状态机声明了却没有驱动点。
- 读取：`ListScanJobCandidatesFilteredCtx`（`db/scan_jobs.go:953`）按 `job_id` 查询，`SELECT` 未取 `template_id`；`scan.Candidate`（`scan/contracts.go:609`）也没有该字段——尽管列已经落库。
- 截断与失真计数：`list_scan_results` 调 `ListScanJobCandidatesFiltered(job.ID, 100, …)`（`agent/scan_tools.go:320`），`candidates_total` 取 `len(candidates)`（`:331`）；`get_scan_status` 的 `scanStatus` 取 500 条列表计数（`agent/scan_tools.go:88`），写进图的事实也只有这个截断后的数（`agent/scan_tools.go:118`）。

### 1.4 候选如何进入任务图与 Worker 上下文

- `list_scan_results`（`agent/scan_tools.go:266`）是唯一能读到候选 `data`（`name`/`host`/`matched_at`/`matcher_name`/`extracted_results` 等）的工具，只有 Planner/Main 有。
- `add_intent` 的结构化入口只接受 `parent_ids`（且必须是 fact/finding，`agent/tools.go:1653` 起校验）、`asset_ids`、`asset_ref_ids`；候选不是 fact，Planner 也没有 `record_fact`。**当前从候选到 Worker 只有一条“Planner 把候选细节抄进 intent summary 文本”的路径**，属于自由文本转述。
- 优先级评分只消费候选摘要：`AssetPriorityScanCandidates`（`db/asset_priority.go:1213`）按 host/IP/URL 精确匹配，`WHERE duplicate_of IS NULL AND state IN ('new','triaged','verifying','confirmed')`（`:1247`），字段只有 id/asset_key/severity/state/category/created_at，进入 `evidence_scan_candidates`（`agent/asset_priority.go:73`）。`state='confirmed'` 本可提升可靠性（`raise(4, "confirmed_scan_candidate")`，`agent/asset_priority.go:1230`），但该状态永远达不到。
- 扫描作业终态只记录通知事件（`db/scan_jobs.go:1356`–`:1442`），不直接唤醒 Planner；Planner 靠 heartbeat（`server/engine.go:1162` 起）或 `create_scan_job` 的 `wait_seconds`（≤300s）/`get_scan_status` 轮询发现，随后写一条**只含计数**的 `scan_summary` fact（`agent/scan_tools.go:118`）。Worker 在 `task_brief` 的 `last_facts` 里最多看到 “N observations, M candidates”。

### 1.5 Worker 的图片能力与扫描截图

- `inspect_image` / `solve_captcha` 仅 worker intent 运行可用（`server/vision_tools.go:83`、`:137`、`:103`），只能读**运行目录内**的 png/jpg/jpeg/webp（≤10MB），经 `readRunImageBytes`（`server/vision.go:366`）读取本地或远程 TaskFS 文件。
- 扫描截图作为 `scan_artifacts` 存在服务端（`scan.Artifact`，`scan/contracts.go:1339`），资产用 `screenshot_artifact_id` 指向它（`db/assets.go:72`）；面板下载走 `GET /api/scan/artifacts/{id}/download`（`server/server.go:1184`），需要操作权限。
- Worker 没有读取 artifact 的工具，运行目录里也没有该文件；Worker 镜像没有浏览器，无法自己渲染截图。因此扫描器抓到的截图目前是 Worker 视觉能力够不到的盲区。

## 2. 问题清单（按对渗透闭环的影响排序）

| 编号 | 问题 | 影响 |
| --- | --- | --- |
| P1-1 | 候选到 Worker 只有自由文本摘要，无结构化交接 | 候选的 `matched_at`、模板、提取结果等验证起点容易丢失/走样，Worker 要么漏验证，要么从头复测 |
| P1-2 | `list_scan_results` 候选超过 100 条静默截断，`candidates_total` 失真，`scanStatus` 500 封顶；`template_id` 已落库但读不到 | 大作业里 Planner 看不到全部候选、还误以为已看全；模型无法按模板归类或选关键词 |
| P2-1 | 候选状态机空转、`finding_id` 永远为空 | 已确认/已排除候选无法闭环：被证伪的候选永久作为资产弱点评分证据，`confirmed` 可靠性分支永远不可达，Finding 与候选无结构关联 |
| P2-2 | 扫描截图无法进入 Worker 的 `inspect_image` | 登录页/管理面/报错页/Canvas 等视觉线索缺失；Worker 无浏览器无法自补 |

已核实**不是问题**、不应改动的点：Worker 默认没有扫描作业工具；扫描结果入库已闭环无需重扫；扫描完成不直接唤醒 Planner（有 heartbeat 与轮询）；`ResponseBodyPreview` 不落库（仅指纹表达式需要，哈希已入库）。

## 3. 优化方案

### 3.1 方案 A（P1）：候选随 intent 结构化下发

**目标**：Planner 把已验证过的“扫描候选”交给 Worker 时，附带候选引用而不是手抄文本；Worker 在启动上下文与 `get_intent_context` 中拿到限长的候选摘要。不新增 Worker 工具、不改工具权限面。

**改动点**

1. `add_intent`（单条与批量 `intents[]`，`agent/tools.go:1758`）新增可选字段：
   - `scan_candidate_ids: []int`，最多 8 个、去重；
   - 工具描述与 Planner prompt 增加一段：候选是**未验证提示**，派发验证时用 `scan_candidate_ids` 传递；不要直接把候选当 finding。
2. `addOneIntent`（`agent/tools.go:1653`）中新增 `validateScanCandidateIDs`（位置与 `validateAssetRefIDs` 相同）：
   - 候选必须存在、是规范行（`duplicate_of IS NULL`）、`state != 'rejected'`；
   - 候选所属作业属于当前任务：`JOIN scan_jobs j ON j.id = c.job_id WHERE c.id = $1 AND j.task_id = $2`；
   - 任一 id 不满足即整条 intent 拒绝并返回具体 invalids（不静默丢弃）。
3. 持久化：把 `scan_candidate_ids` 写入 intent payload（现有 `AddIntentWithAssetRefs(payload, …)` 路径，`db/exploration.go:360`）。
4. 读取：`intentContext`（`agent/intent_context.go:12`）在返回体新增 `scan_candidates` 数组（仅当 payload 有该字段时出现），逐条输出限长摘要：

```json
{
  "id": 123,
  "job_id": 45,
  "engine": "nuclei",
  "template_id": "CVE-2023-xxxx",
  "severity": "high",
  "title": "…",
  "category": "vulnerability",
  "state": "new",
  "asset_key": "https://a.example.com/search",
  "matched_at": "https://a.example.com/search?q=1",
  "extracted_results": ["…"]
}
```

   - 上例的 `matched_at`/`extracted_results` 从候选 `data` 中提取（nuclei 数据含 `host`/`matched-at`/`matcher_name`/`extracted_results`，见 `scan/ingest/ingest.go:762`–`:820`），其余字段原样；单字段 ≤1KB，整条候选 ≤2KB，整份 `scan_candidates` ≤8KB，超出部分丢弃并带 `truncated: true` 标记。
   - `renderIntentReferences`（`agent/intent_context.go:40`）把 `intentContext` 的 JSON 原样注入 Worker 启动系统提示（`agent/worker.go:691`），`get_intent_context`（`agent/intent_context.go:53`）返回同一结构——Worker 无需任何新工具，也无需读取扫描作业。
   - `instruction` 文案补一句：候选是未验证提示，不是 finding；需用实时工具验证后才能 `report_finding`。
5. 无候选引用的 intent：返回体、Worker 提示与现状完全一致，不增加上下文体积。

**预期收益**：Worker 拿到验证起点（实际 URL、模板、提取结果），验证更准更快；Planner 不必在 summary 里手抄易错细节；候选引用可审计（哪些 Worker 验证了哪条候选）。

**工作量**：中（校验 + DB 查询 + intentContext 渲染 + schema/prompt + 测试）。

### 3.2 方案 B（P1）：候选读取完整性与真实计数

**目标**：消除静默截断和错误计数，暴露已入库的 `template_id`。

**改动点**

1. `scan.Candidate`（`scan/contracts.go:609`）增加 `TemplateID string`（`json:"template_id,omitempty"`）；`ListScanJobCandidatesFilteredCtx`（`db/scan_jobs.go:953`）的 `SELECT`/`Scan` 增加 `c.template_id`。
2. 新增 `CountScanJobCandidates(ctx, jobID, category, includeDuplicates)`（或复用 `count(*) FILTER` 查询），供两处使用：
   - `list_scan_results` 返回真实 `candidates_total`，增加 `candidates_truncated` 标记；
   - `scanStatus`（`agent/scan_tools.go:62`）的 `candidates` 计数与 `scan_summary` fact 改用 COUNT 结果，不再受 500 条封顶影响。
3. `list_scan_results` 增加 `candidate_limit`（默认 100，上限 500）与 `candidate_offset`（或 `candidate_since_id`）参数；`observations` 分页语义保持不变（互不耦合）。
4. 说明文档与工具描述同步：候选列表可翻页、`data` 是扫描器原始结构化结果的镜像。

**预期收益**：大作业不再静默丢候选；计数可信；Planner 能按模板 id 选候选、做去重与分流。

**工作量**：小。

### 3.3 方案 C（P2）：候选结果回写与 Finding 关联

**实施状态**：已落地。`db.ScanStore.ResolveScanCandidate`（`db/scan_candidate_resolution.go`）实现校验与状态机，
工具 `resolve_scan_candidate`（`agent/scan_tools.go`）默认加入 `WorkerTools()`、`PlannerTools()`，进入
`taskRunTools` 的作用域标注与 `intercept.noTargetTools`（其 reason 文本不参与目标提取）。不新增表或迁移；
复用 `scan_candidates` 的列、CHECK 约束、`finding_id` 外键与 UPDATE 触发器。`confirmed` 的 `finding_id`
必须是 `report_finding` 返回的 standalone finding id（仍须通过 `findings.task_id` 归属校验）。
Worker/Planner 的代码级提示（`finding_workflow.go` 的 `scanCandidateResolutionGuidance`、
`planner.go` 的 `plannerScanCandidateRule`）要求先 `report_finding` 再 confirmed 回写、证伪则 rejected。
`resolve_scan_candidate` 同时登记为优先行动日志的 `review_finding_evidence`，不会被误记成 `run_scan_job`。

**目标**：让候选有终态。验证过的候选变成 `confirmed` 并关联 finding；被证伪的变成 `rejected` 并退出资产弱点评分证据。

**新增工具 `resolve_scan_candidate`**（task-scoped；默认绑定 WorkerTools + PlannerTools；不进 auto/pentest）

入参：

| 字段 | 说明 |
| --- | --- |
| `candidate_id` | 必填，候选 id（来自 `list_scan_results` 或 intent context） |
| `outcome` | 必填，`confirmed` 或 `rejected` |
| `finding_id` | `confirmed` 必填；`report_finding` 返回的 standalone finding id（`scan_candidates.finding_id` 外键指向 `findings(id)`） |
| `reason` | 必填，结论依据摘要（≤2000 字） |

行为与校验：

1. 候选所属作业必须属于当前任务（同 A 的 `scan_jobs.task_id` 校验）。
2. `confirmed` 时 finding 必须属于当前任务；`rejected` 时忽略/拒绝 `finding_id`。
3. 允许的起始状态：`new` / `triaged` / `verifying`；终态 `confirmed` / `rejected` 不可互相覆盖；对同一终态的重复调用幂等返回。冲突（如 confirmed → rejected）直接报错并返回当前状态。
4. 单条 `UPDATE scan_candidates SET state=$outcome, finding_id=…, updated_at=now() WHERE id=$1 AND state IN ('new','triaged','verifying') RETURNING …`。
5. 无需迁移：列、CHECK 约束与外键都已存在；触发器 `scan_candidates_enqueue_priority_recompute`（`db/asset_priority_schema.go:268`–`:285`）会在 UPDATE 后自动把资产排入优先级重算。
6. 审计：沿用现有 activity/审计写入方式记录一条（不新增表）。

提示词：
- Worker 验证完成后：确认成立时先 `report_finding` 取 `finding_id`，再 `resolve_scan_candidate(candidate_id, confirmed, finding_id, reason)`；证伪时直接 `resolve_scan_candidate(candidate_id, rejected, reason)`，不要报 finding。
- Planner：派发前看候选 `state`，`rejected` 不再派发；`confirmed` 不重复派发。

**消化掉的分支**：`confirmed` 让 `raise(4, "confirmed_scan_candidate")`（`agent/asset_priority.go:1230`）变成可达；`rejected` 让候选退出 `AssetPriorityScanCandidates` 的 `state IN (…)` 过滤（`db/asset_priority.go:1247`），被证伪的候选不再长期拉高资产入口优先级。跨作业去重指向规范行，规范行终态保持，后续重复命中不会重新要求验证。

**预期收益**：候选复核闭环（候选 → 验证 → finding 或排除），减少重复验证与优先级噪声；UI 的候选 `state` 从现在永远 `new` 变为真实状态。

**工作量**：中小。

### 3.4 方案 D（P2，可选）：把扫描截图交给 Worker 的 `inspect_image`

**实施状态**：已落地（P2-D）。`add_intent` 新增 `artifact_ids`（≤4、去重，按任务归属、`kind=screenshot`、
MIME 与 ≤10MiB 校验，写入 intent payload 同名字段）；Worker 启动时由 `server/scan_artifact_stage.go`
的 `stageIntentScanArtifacts` 落到运行目录 `evidence/artifact-<id>.<ext>`（本地经 `os.Root` 写只读文件，
远程走 TaskFS；源文件在 `confineScanArtifactPath` 之后再用 `os.Root` 逐级拒绝符号链接读取）；结果以
`staged_artifacts`（`source_artifact_id`/`path`/`kind`/`content_type`，失败项带 `error`）并入
`get_intent_context` 与 Worker 启动上下文；staging 失败 fail-open 并记录日志。

**目标**：让扫描节点抓到的截图成为 Worker 视觉证据，而不是面板里才看得到的盲区。

**推荐实现（staging，不新增工具）**

1. `add_intent` 增加可选 `artifact_ids: []int`（≤4 个，去重），仅接受：
   - 属于本任务扫描作业的 artifact（同 A 的 job.task_id 校验）；
   - `kind='screenshot'` 且 `content_type ∈ {image/png, image/jpeg, image/webp}`；
   - `size_bytes ≤ 10 MiB`（与 `vision.MaxInputBytes` 一致）。
2. Worker 运行目录创建后，按现有 skill staging 的本地 / 远程 TaskFS 写入模式（`server/skill_stage.go:33`、`:85`）把 artifact 内容落到运行目录 `evidence/artifact-<id>.<ext>`，只读、禁止符号链接与路径穿越；源路径只经服务端 `confineScanArtifactPath`（`server/scan_jobs_api.go:471`）解析。
3. 把 `staged_artifacts`（path、kind、source_artifact_id）并入 `intentContext` 输出，Worker 启动提示里可见。
4. Worker 用现有 `inspect_image(image_path="evidence/artifact-123.png", purpose="security_clues")` 查看；`inspect_image` 已支持 run dir 相对路径。
5. staging 失败（文件缺失/超限/远端 TaskFS 不可用）不阻断 intent 执行：记录日志并在 intent 上下文中标注 `staged_artifacts` 的空缺原因，Worker 按无截图继续。

**备选**：新增 Worker 工具 `fetch_scan_artifact(artifact_id)` 按需写入 run dir。优点是按需拉取，缺点是新增工具面与权限校验面；若 staging 实现成本可控，优先 staging。

**非目标**：不把任意 artifact（原始扫描输出、响应体）搬到 Worker；不把截图当结论，仍需实时复测；不因此给 Worker 绑任何扫描作业工具。

**预期收益**：登录页/管理后台/错误页/Canvas 应用等视觉线索进入验证视野；对 XSS/UI 类验证和入口判断有直接帮助。

**工作量**：中（建议等 A/C 落地并出现真实需求后再做）。

## 4. 明确不做（避免回头路）

- 不给 Worker 绑 `create_scan_job` / `get_scan_status` / `list_scan_results` / `list_scan_profiles`：调度是 Planner/Main 的职责，观测已物化为资产，Worker 用资产工具即可读取。
- 不让 Worker 重扫以“拿到”扫描结果或截图。
- 不自动把候选变成 Finding：候选是未验证提示，必须经 Worker 证据链。
- 不为“扫描完成”新增直接唤醒 Planner 的机制：已有 heartbeat、`wait_seconds` 与 `get_scan_status` 轮询。
- 不持久化 `ResponseBodyPreview`；不把 Planner 的全部候选广播给所有 Worker，只随 intent 下发被引用的 ≤8 条。

## 5. 落地顺序与验收

**阶段 1（数据完整性）**：B → A

- B：`list_scan_results` 的 `candidates_total` 与 DB COUNT 一致；>100 条候选可用 `candidate_offset` 取全；`Candidate` 带 `template_id`；`get_scan_status` 与 `scan_summary` 的计数不受 500 截断。
- A：`add_intent` 拒绝不存在、属于其他任务、已 `rejected`、重复或超限的 `scan_candidate_ids`；`get_intent_context` 与 Worker 启动上下文都包含 `scan_candidates`（字段、截断、总长上限）；未引用候选的 intent 输出不变。

**阶段 2（回写闭环）**：C

- `confirmed`：`report_finding` 后 `resolve_scan_candidate` → `scan_candidates.state='confirmed'`、`finding_id=findings.id`，优先级重算入队。
- `rejected`：`state='rejected'`，`AssetPriorityScanCandidates` 不再返回该候选；终态再次调用幂等；跨 job 重复命中（duplicate 行）不改回规范行终态。

**阶段 3（可选，视觉）**：D

- 已落地：归属/类型/大小校验失败时 `add_intent` 拒绝且不写入任何文件；staging 失败不影响 intent 执行（逐条失败原因进入 `staged_artifacts[].error`）；本地与远程 TaskFS 都落到 run dir `evidence/`；`inspect_image` 可读。

**测试（落地时命名）**

- `db`：`TestListScanJobCandidatesIncludesTemplateID`、`TestCountScanJobCandidates`、`TestResolveScanCandidateUpdatesState`
- `agent`：`TestAddIntentValidatesScanCandidateIDs`、`TestIntentContextIncludesScanCandidates`、`TestListScanResultsCandidatePagination`
- P2-D：`db.TestScanArtifactsForTaskIntentCtxScopesToTask`、`agent.TestAddIntentValidatesArtifactIDsPG`、
  `server.TestStageIntentScreenshotArtifactsLocal` / `Remote` / `FailOpen` / `RefusesPathEscapeAndEvidenceSymlink`

## 6. 与既有文档的关系

- `docs/agent-capability-matrix.zh-CN.md` §3.3 / §3.5：当前工具矩阵与工具缺口评估（本轮不改默认工具集；C 落地时需把 `resolve_scan_candidate` 记为新增并更新默认绑定）。
- `docs/scan-plane-roadmap.zh-CN.md`：候选的语义（未验证提示，不是 finding）。
- `docs/risk-verification-workflow.zh-CN.md`：`scan_candidates.template_id` 已在迁移 0158 存在，方案 B 只是把它暴露回读取路径。
- `docs/agent-vision-image-support-design.zh-CN.md` / `docs/agent-vision-tool-bypass-design.zh-CN.md`：`inspect_image` 的输入约束（运行目录内、≤10MB、png/jpg/jpeg/webp），是方案 D 的前提。
