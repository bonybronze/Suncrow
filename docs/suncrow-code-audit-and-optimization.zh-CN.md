# Suncrow 性能审计与数据库查询优化方案

> 状态：已落地第一批 / 第二批核心项（任务分页与摘要、`/api/stats` 作用域与分组计数、认证单 JOIN 与 SSE 节流、设置批量读取、资产谓词修复与短 TTL 缓存、Worker 错误退避与终态协程回收、侧边问答元数据列、评分历史状态写入去重、慢请求与连接池观测）；索引与数据治理类条目按固定窗口证据继续观察
>
> 基线：`main` / `5004a171`（文档基线）；审计数据来自 2026-12-29 线上 `c2ea4ae` 的只读实测
>
> 范围：控制面 API、任务 / 发现 / 资产查询、Engine Worker、前端轮询、PostgreSQL 与部署资源
> 原则：先用数据定位，再做服务端裁剪和 SQL 改写；不引入新中间件、队列或独立服务。

## 1. 结论摘要

线上空闲时没有算力瓶颈：Kali 4 核 / 7.7 GiB，load 0.18；面板约 0.4% CPU / 378 MiB，PostgreSQL 约 0.6% CPU / 804 MiB。当前卡顿主要来自**数据量 × 轮询频率 × 前端主线程序列化**，以及少数被高频调用的数据库查询和 Worker 循环，而不是机器配置。

确定要做的优化：

1. **任务列表全量返回**：`/api/tasks` 一次返回全部 4,784 条未删除任务（基础行约 7.2 MB），首页 5 秒、任务页 10 秒轮询一次，浏览器还要 `JSON.stringify` 整份数组；随历史任务增长线性恶化，是当前最大的卡顿源。
2. **任务详情与 `/api/stats` 仍有关键放大**：除重复轮询外，`GET /api/tasks/{id}` 每次返回全量 `asset_refs`（平均 181 条、最大 1,517 条）；`/api/stats` 还会先查 SQLite traffic 的全表 `COUNT(*)` 和全局资产类型计数，但现有三个前端调用方都不使用这两个全局字段。
3. **认证与 SSE 鉴权按请求 / 事件查库**：普通 API 每请求查 `user_sessions + users` 两次；`streamActivity` 回放每批最多 500 条、每条都重新鉴权（最多 1,000 次额外查询），日志流最多 1,000 条同样逐条鉴权；多个长连接还有逐事件 / 高频心跳鉴权。
4. **数据库查询按调用频率被放大**：`TaskListMetricsAll` 对所有任务做 5 个 LATERAL 聚合；`settingsPayload()` 每次约 27–28 次单键 `GetSetting` 查询；资产聚合因多余 `COALESCE(quality,'ok')` 导致统计失真、走低效 Nested Loop Anti Join。
5. **Worker 错误处理与终态生命周期**：`claimNext` 吞掉数据库错误后 800 ms 热循环；已完成任务的 planner/worker/sweep 协程不退出，直到删任务或重启。
6. **前端请求缺超时、整组耦合，且轮询预算不完整**：`http()` 无默认超时，首页多个接口用 `Promise.all`；除首页 / 任务详情外，全站导出 Provider、侧栏角标、侧边问答和多个详情页还有高频轮询。打开历史侧边问答时（内存没有 latest，例如刷新或重启后），每 2 秒的 history 请求会从数据库读出并反序列化整份 TOAST 快照，却只为返回元数据。
7. **评分历史在“去重之后”仍持续产生重复快照**：111,159 行 / 约 189 MB 中 78,703 行（70.8%）与前一条同分历史完全相同。部署镜像已包含 `IS DISTINCT FROM` 去重提交，根因是队列 / 人工反馈 / 合并路径绕过评分快照，直接把 `score_status` 改成 `recompute_pending` / `stale`，重算时再改回 `current`，于是把与上一条相同的业务快照再次追加。只做保留 / 分区不能消除持续写入。
8. **任务-资产关联三处存储**：`assets.task_ids` 数组、`task_asset_links`、`task_asset_refs` 各保存一套关联（后两表各 254,633 行），由触发器同步；仅 `idx_av2_task_ids` 就占 13 MB。需要明确唯一权威模型，不能只当“数据量大”观察。
9. **数据库取消与连接池缺少保护**：连接池上限 32，但大量请求热路径 SQL 使用无 context 的 `Query / QueryRow`；浏览器超时或断开后服务端查询仍继续，32 个连接可能被慢请求占满并让全部接口排队。
10. **数据治理**：评分历史 189 MB 且仍有重复写入；`side_question_sessions` 106 行因 JSONB 快照占用 17 MB（TOAST，合法数据，不是空表膨胀）；Docker 约 69 GB 可回收，根分区已用 82%。`assets` 自身有 35 个索引 / 16 MB，索引目录也需要固定窗口审查。

数据库专项已实测确认的收益：

| 查询 | 改造前 | 改造后（同数据） | 结论 |
| --- | ---: | ---: | --- |
| 任务聚合（4,782 条全量 → 分页 20 条） | 79.9 ms / 117,184 buffers | 0.65 ms / 586 buffers | 耗时约 1/123，buffer 约 1/200 |
| 资产类型计数（`COALESCE(quality,'ok')` → `quality='ok'`） | 2.376 ms / 5,626 buffers | 0.637 ms / 349 buffers | 耗时约 1/3.7，buffer 约 1/16 |
| `/api/stats` 节点计数（全量读 → `GROUP BY kind,state`） | 读取最多 100,000 + 10,000 个完整节点 | 0.32 ms / 119 buffers（404 个节点） | 从按节点数增长变为按分组数 |
| 设置读取（约 27–28 次单键查询 → 1 次批量查询） | 96 行表 5.5 小时被顺序扫描 282,682 次（约 14 次/秒） | 批量查询 0.025 ms / 2 buffers（6 key 样本） | 往返次数 27–28 → 1 |

以上数字来自 2026-12-29 审计时点测试库的只读、单次 `EXPLAIN (ANALYZE, BUFFERS)` 实测（不是 p95 压测基准），绝对值会随数据变化：例如 `tasks` 在审计时为 4,784 条，复核时已增长到约 4,800 条；数据库 553 MB → 556 MB。相对差异来自查询计划和读取放大，可在生产复现。

### 1.1 缺陷 / 不足索引

| 编号 | 类型 | 缺陷 | 主要位置 | 方案章节 |
| --- | --- | --- | --- | --- |
| D1 | 性能 | 任务列表无分页，全量返回 4,784 条、约 7 MB+，每 5–10 秒轮询 | `server/server.go:1953`、`db/exploration.go:1973` | 3.1、5.3 |
| D2 | 性能 / 正确性 | `/api/stats` 读取最多 11 万完整节点只为计数，错误被忽略 | `server/server.go:1904` | 3.2、5.4 |
| D3 | 可靠性 | Worker 吞掉数据库错误后 800 ms 热循环 | `server/engine.go:1862` | 3.3 |
| D4 | 可靠性 / 性能 | 终态任务协程与周期 UPDATE 不退出，直到删除或重启 | `server/engine.go:1341`、`:1395`、`:428` | 3.3 |
| D5 | 性能 | 首页轮询过多、包含死请求；任务详情双轮询；终态不停轮询 | `overview/page.tsx`、`tasks/detail/page.tsx`、`overview-tab.tsx` | 3.2、4.1 |
| D6 | 可靠性 | 前端请求无默认超时；`Promise.all` 一损俱损；失败保留与 503 语义缺失 | `web/src/lib/api.ts:337`、`api-fetch.ts:133` | 4.2 |
| D7 | 正确性 | Token 图把 cache read 重复叠加进 input | `overview/page.tsx:715` | 4.4 |
| D8 | 性能 | `settingsPayload` 每次约 27–28 条单键查询；`settings` 小时级被扫描 28 万次（多条读取路径叠加） | `server/server.go:5065` | 5.5 |
| D9 | 性能 | `COALESCE(quality,'ok')` 让统计失真，资产聚合走 Nested Loop Anti Join | 非测试 Go 代码 41 处（热点谓词约 37 处） | 5.6 |
| D10 | 性能 | 首页拉最多 500 条发现完整列表只用于计数和最近 8 条 | `overview/page.tsx:306`、`server/server.go:3311` | 5.7 |
| D11 | 运维 | 评分历史约 189 MB 无保留策略；`side_question_sessions` 快照 17 MB；43 个临时文件来源不明 | PostgreSQL | 5.10、5.11 |
| D12 | 运维 | Docker 约 69 GB 可回收，根分区 82% | Kali 主机 | 6.2 |
| D13 | 可观测性 | 无按路由慢请求日志，未启用 `pg_stat_statements` | `server`、PostgreSQL | 5.10、6.1 |
| D14 | 性能 | `GET /api/tasks/{id}` 每次返回全量 `asset_refs`：平均 181 条、最大 1,517 条；5 秒轮询持续序列化大数组 | `server/server.go:3019`、`db/asset_ref_links.go:233` | 3.4 |
| D15 | 性能 / 安全边界 | 普通 API 每请求 2 次认证查询；SSE 按回放记录 / 事件 / 高频 tick 逐次鉴权，单次回放可达上千次查询 | `server/principal.go`、`server/server.go:4585`、`:4685` | 3.5 |
| D16 | 性能 | `/api/stats` 在任务计数之外还执行 SQLite traffic `COUNT(*)` 与全局 `CountsByType()`；前端调用方均不需要这两个字段 | `server/server.go:1872`、`:1877` | 3.2、5.4 |
| D17 | 正确性 / 数据治理 | 评分历史 70.8% 为相邻重复快照；不是去重 SQL 缺失，而是状态写入绕过历史，`recompute_pending/stale → current` 导致重复追加 | `db/asset_priority_queue.go:203`、`db/asset_priority.go:538`、`:649`、`db/asset_merge.go:1399` | 5.11 |
| D18 | 架构 / 写放大 | 任务-资产关联同时存在于 `assets.task_ids`、`task_asset_links`、`task_asset_refs`，触发器双写；`idx_av2_task_ids` GIN 13 MB | PostgreSQL 触发器、`db/tasks.go:486` | 5.9、5.11 |
| D19 | 索引 / 维护 | `assets` 35 个索引共 16 MB，存在多列 / GIN 冗余候选；当前统计在容器重启后已清零，不能用 0 scan 直接删索引 | PostgreSQL | 5.9 |
| D20 | 可靠性 | 热路径大量无 context 的数据库查询；前端超时不能取消服务端查询，连接池 32 个连接可被占满 | `db/db.go:44`、`db/*.go` 调用方 | 4.2、5.10 |
| D21 | 性能 | 全站轮询预算不完整：导出 Provider、侧栏角标、侧边问答、发现 / 任务 / 资产详情均有高频请求；历史侧边问答（内存无 latest）的元数据轮询会从库加载完整 TOAST snapshot | `web/src/providers`、`web/src/hooks/use-side-questions.ts`、`server/side_questions.go:315` | 4.3 |
| D22 | 方法学 / 可观测性 | `pg_stat_statements` 未安装，容器重启后表统计清零；`findings` 仅 36 行仍出现约 2.38 万次顺序扫描，不能按当前行数判断安全 | PostgreSQL | 2.3、5.1、5.7、5.10 |

## 2. 线上基线与实测数据

### 2.1 主机与容器

- 4 vCPU / 7.7 GiB 内存，PostgreSQL 容器 `shared_buffers=128MB`、`work_mem=4MB`、`effective_cache_size=4GB`、`max_connections=100`。
- 空闲时 `load average = 0.18 / 0.18 / 0.17`；面板容器 14 个 PID、约 0.4% CPU；PostgreSQL 19 个连接、约 0.6% CPU。
- 根分区 197 GB，已用 153 GB（82%），可用 36 GB。Docker：镜像 35.5 GB（33.8 GB 可回收）、构建缓存 27.7 GB（全部可回收）、卷 15.33 GB（7.7 GB 可回收），合计约 69 GB 可回收。

### 2.2 数据库规模

数据库总大小 553 MB（审计时点；复核时 556 MB）。关键表：

| 对象 | 实际行数 / 大小 | 备注 |
| --- | ---: | --- |
| `tasks` | 约 4,800 行（审计时 4,784），平均行 1,516 B，基础行合计约 7.25 MB | 几乎全部为 `done`，仍未归档 |
| `exploration_nodes` | 5,185 行 / 5.5 MB | 单任务最大约 404 个节点（294 fact + 69 intent + 36 finding） |
| `activity` | 27,494 行 / 29 MB | 指标查询已有 `idx_act_result_usage`、`idx_act_latest` |
| `findings` | 36 行 | 当前很小，但真实使用会增长 |
| `assets` | 1,786 行 / 22 MB，35 个索引 / 16 MB | `quality` 已是 `NOT NULL DEFAULT 'ok'`；`idx_av2_task_ids` GIN 13 MB |
| `asset_refs` | 1,786 行，外部指向 1,786 条，归档 0 条 | 每条资产一条 ref |
| `risk_review_suggestions` | 29,957 行 / 18 MB | 含 5,398 个 dead tuple |
| `risk_verification_requests` | 17,803 行 / 6.6 MB | 有 retention 模块 |
| `risk_intel_cves` | 18,421 行 / 21 MB | 5.5 小时 835 次顺序扫描（约 1,538 万行读取） |
| `asset_entry_score_history` | 111,159 行 / 约 189 MB，平均 2,427 B/行 | append-only 触发器，无保留策略；78,703 行（70.8%）与前一条同分历史 `snapshot_json` 完全相同 |
| `task_asset_links` | 254,633 行 / 62 MB（heap 35 MB + index 27 MB） | 真实业务数据：覆盖 1,407 个任务、1,698 个资产；PK `(task_id, asset_id)` 无重复 |
| `task_asset_refs` | 254,633 行 / 35 MB（heap 19 MB + index 16 MB） | 真实业务数据：覆盖 1,407 个任务，平均 181 条/任务、p95 180、最大 1,517 条；PK `(task_id, asset_ref_id, role)` 无重复 |
| `side_question_sessions` | 106 行 / 17 MB（heap 16 KB + index 80 KB + TOAST ≈17 MB） | 真实数据：`snapshot` JSONB 平均约 134 KB、最大约 271 KB，占用来自 TOAST 内容，不是空表膨胀 |

### 2.3 PostgreSQL 统计（约 5.5 小时窗口）

- 事务提交 1,279,166，回滚 14,782；缓存命中率 99.90%；死锁 0。
- `temp_files = 43`、`temp_bytes ≈ 202 MB`：存在排序 / 聚合落盘，但尚无 `pg_stat_statements` 无法定位到具体 SQL（见 5.10）。
- 顺序扫描热点：`assets` 17,966 次 / 3,177 万行读取；`settings` 282,682 次 / 2,714 万行读取；`risk_intel_cves` 835 次 / 1,538 万行读取。
- `pg_stat_user_tables.n_live_tup` 有明显滞后（如 `asset_entry_score_history` 显示 2,434，复核时实际 `COUNT(*)` 为 111,159；`task_asset_links` / `task_asset_refs` 曾显示 0，实际各 254,633 行），容量判断一律以 `COUNT(*)` 为准，不能把 `n_live_tup = 0` 当作空表。
- `findings` 当前只有 36 行，但复核窗口内已有约 23,808 次 Seq Scan / 246,758 行读取、1,727 次索引扫描；`n_live_tup` 仍显示 0。行数小只说明单次扫描便宜，不代表调用次数和未来增长可以忽略。
- 复核时 `shared_preload_libraries` 为空、`pg_stat_statements` 扩展未安装；容器重启会清零 `pg_stat_user_tables` / `pg_stat_user_indexes`，当前不少索引显示 0 scan 是采样窗口从零开始，不能据此删除索引。后续统一用“显式 reset 后的固定窗口 delta”采集。

### 2.4 前端与 Engine 侧事实

- 首页有任务列表 5s、live 组 7 个接口 5s、slow 组 8 个接口 15s、ops 组 4 个接口 15s、风险日历 60s 等轮询。
- 任务详情：父组件 5s 拉 `api.task + api.stats`；Overview Tab 3s 拉 `task/stats/intents/findings/coverage/tokens/goals/constraints`；Findings Tab 3s；Sessions Tab 有 2s/5s/10s 三组；Budget 卡片 5s。
- 任务详情父组件 5s 还拉 `interceptTaskPendingSummary`；`GET /api/tasks/{id}` 每次附带全量 `asset_refs`。任务详情相关三个调用方对 `/api/stats` 只消费 `engine_mode / active_task / llm_configured`，不使用 `traffic / assets / asset_counts`。
- 认证热路径：`requireAuth → authenticate → principalFromClaims` 每请求执行 `GetSession` 与 `GetUserByID` 两次查询；`GetSession` 已 JOIN `users` 并返回 `user_disabled`，却仍有第二次读取。SSE 的 `streamPrincipal / streamAllowed` 会重复这条路径。
- 流式放大：`streamActivity` 每批 500 条回放逐条 `streamAllowed`（最多 1,000 次认证查询/批），`logStream` 最多回放 1,000 行也逐条鉴权；`access_actions_api.go`、`sharedbrowser_api.go`、`side_questions.go` 的事件循环 / 心跳也有重复鉴权。
- 全站轮询：`ExportJobsProvider` 在所有页面空闲 20s、有活跃导出 2s 轮询；侧栏拦截审批角标 5s、代理角标 15s、访问计数 30s；打开侧边问答面板时 `use-side-questions` 每 2s 调 history。该 history 响应只返回元数据；当内存没有该会话的 latest（刷新 / 重启后的历史会话）时，服务端 `sideSnapshot` 会从 `side_question_sessions` 读出并反序列化整份 `snapshot`（平均约 134 KB）。
- `claimNext`（`server/engine.go:1862`）忽略存储错误；`workerLoop`（`:1395`）在终态任务上每秒空转；`claimSweepLoop`（`:1341`）每 15 秒对终态任务执行 `ResetRunningIntents()` UPDATE；`StopTask`（`:428`）只在删除任务时取消协程。

## 3. P0 主链路优化

### 3.1 任务列表分页 + 轻量摘要

**问题**

- `server/server.go:1953` 的 `listTasks` 只支持 `company` 过滤，不读取分页参数；每次全量构造 `TaskDTO` 并返回。
- `db/exploration.go:1973` 的 `TaskListMetricsAll` 对每个未删除任务执行 5 个 LATERAL 子查询（token 汇总、最近活动、goal 计数、running intent 计数、finding 分级计数）。
- 首页每 5 秒调用 `api.tasks()`（`web/src/app/(main)/overview/page.tsx:276`），并对整份 `tr.tasks` 做 `JSON.stringify` 比较；任务页每 10 秒调用 `api.tasks(companyId)` 并 `JSON.stringify(next)`（`web/src/app/(main)/function/tasks/page.tsx:466`）。WebShell/C2 选择器也调用同一接口。
- 4,784 条任务、平均行 1,516 B，基础行合计约 7.25 MB；加上 DTO 字段，单次响应达到 MB 级，且随任务历史线性增长。前端每次轮询要解析整包、映射、再序列化整包。

**方案**

1. 新增服务端分页参数，**同时保留旧响应形状**：

```text
GET /api/tasks?page=1&limit=20&status=&company=&category=&q=&sort=id_desc
（带 page / limit）→ { items: TaskDTO[], total, page, page_size, active }
（不带 page / limit）→ 保持旧形状 { tasks: TaskDTO[], active }
```

   前端不要直接改变 `api.tasks()` 的返回类型（现为 `{ tasks: Task[]; active: string }`），应新增分页方法（如 `api.tasksPage(params)`），逐个调用方迁移。当前调用方共 4 处：
   - `overview/page.tsx` → 改用首页摘要接口（见第 3 点）；
   - `function/tasks/page.tsx` → 改分页接口。该页现在是**前端全量过滤/排序/分页**：过滤含 `status / category / 关键词（name、category_name、description、goal、id）`，排序含 `id / created / duration / status` 四种，并且是跨页多选（`selectedIds` 在翻页后保留）。服务端分页必须把这 4 个过滤条件和排序下推，否则总数与页面内容会错。其中 `id`、`created` 可直接下推；`status` 排序需把前端 `STATUS_OPTIONS` 顺序映射成 SQL `CASE`；`duration` 依赖 resolved status（running 时用 now，否则 `completed_unix` 或 `last_activity_unix`）与 activity 最大时间，全量按 duration 排序需要先算出所有任务的 last activity，成本可能高于分页本身，需单独测量（必要时限制排序深度或在 UI 说明）。选中态只保存 id 集合，删除/暂停/恢复按 id 调用现有批量接口，不依赖当前页是否仍包含这些任务。
   - `access/webshell/webshell-workspace.tsx`、`access/c2/c2-session-detail.tsx` → 下拉选择器只渲染 `id / name / description`（`task.name || task.description || #id`），改用轻量 `GET /api/tasks?view=selector&company=&q=&limit=200`（或 `/api/tasks/options`），支持按名称/描述搜索；不要给下拉框拉完整 DTO。

2. `TaskListMetrics` 只对当前页任务计算：先分页拿到任务的 `id / exploration_id`，再把这些 id 作为参数传入 metrics 查询（`WHERE task.id = ANY($1)`）。不再对所有任务做全量 LATERAL。
3. 首页不要消费完整任务列表：新增轻量摘要接口：

```text
GET /api/tasks/summary?company=
{
  total,
  by_status: { running, paused, queued, done, failed, timeout, created, ... },
  recent: TaskDTO[5]
}
```

   - `total` 对应首页当前 `tasks.length`；`by_status` 对应 `tasksByStatus`；`recent` 对应首页 `sortedTasks`：按 `last_activity_unix ?? created_unix` 降序取前 **5**（不是按 id）。另注意：现首页 `api.tasks()` 未传 `company`（展示全局任务），摘要接口若带 `company` 必须明确产品口径；保持现状则首页不传，按企业过滤属于行为变更需单独确认。
   - 首页最近任务表还用到这些字段，`recent` 不能只返回 id：`id`、`description`、`status`、`engine_mode`、`goals_total`、`goals_met`、`in_flight`、`last_activity_unix`、`created_unix`。
   - **`by_status` 不能简单用 `SELECT status, count(*) FROM tasks GROUP BY status`**：`resolvedTaskStatus()`（`server/server.go:2004`）会把 `paused`、`queued` 标志和引擎内存态（`ReadyFor && Started`）折算成 `paused / queued / running / created`，与 `tasks.status` 列并不总是一致。建议终态（done / failed / timeout）计数下推 SQL；非终态任务数量少，由 Manager 句柄经 `resolvedTaskStatus` 在 Go 侧计数，保证和现网 UI 完全一致。
   - `recent` 依赖每个任务的 last activity（metrics 的 activity max + `engine.LastActivity` 内存心跳）。SQL 取 top-5 时需保留此语义（例如先按 activity 最大时间与 created 的较大值排序取 5 条，再只对这 5 条算 metrics），并用 `EXPLAIN (ANALYZE, BUFFERS)` 在 4.8k 任务规模验证；不要为省事改成按 `created_at` 排序。
4. **兼容策略**：无分页参数的 `/api/tasks` 暂时保留旧语义（返回完整列表），避免一次性破坏未迁移调用方；迁移完所有前端调用后，再评估把旧语义收敛到默认分页。任务页现有页码交互保留 `LIMIT/OFFSET` 即可（当前约 4.8k 行，最大页深有上限），同时给 `limit` 设硬上限（如 100）；只有实测深页 `OFFSET` 变慢时才改游标。
5. 置顶排序：现有列表及任务页 `compareTasks()` 始终把 pinned 任务排最前：`(pinned_at IS NOT NULL) DESC, pinned_at DESC`，其后才应用用户选择的主排序（默认 `id DESC`），相同时以 `id DESC` 兜底。服务端分页的 `ORDER BY` 必须同样实现；`company` 过滤目前在 Go 层对全量列表过滤（`server/server.go:1966`），分页后必须下推到 SQL（按任务关联的企业范围），否则 `total` 与分页结果都会错。
6. 增加历史任务归档策略：`done` 任务长期停留在“当前”列表是根因之一；可在 N 天无活动后自动归档（复用现有 archive 机制），并提供配置项，不要默认删除数据。

**SQL 示例（分页后只算当前页）**

```sql
WITH page AS (
  SELECT *
  FROM tasks
  WHERE deleted_at IS NULL
  ORDER BY (pinned_at IS NOT NULL) DESC, pinned_at DESC, id DESC
  LIMIT $1 OFFSET $2
)
SELECT
  task.exploration_id,
  COALESCE(tm.input_tokens, 0), COALESCE(tm.output_tokens, 0),
  COALESCE(tm.cache_read_tokens, 0), COALESCE(tm.cache_write_tokens, 0),
  COALESCE(la.created_at, 0),
  COALESCE(gm.total, 0), COALESCE(gm.met, 0),
  COALESCE(im.running, 0),
  COALESCE(fm.critical, 0), COALESCE(fm.high, 0), COALESCE(fm.medium, 0), COALESCE(fm.low, 0)
FROM page task
LEFT JOIN LATERAL (
  SELECT SUM(input_tokens) AS input_tokens, SUM(output_tokens) AS output_tokens,
         SUM(cache_read_tokens) AS cache_read_tokens, SUM(cache_write_tokens) AS cache_write_tokens
  FROM activity WHERE exploration_id = task.exploration_id AND kind = 'result'
) tm ON true
LEFT JOIN LATERAL (
  SELECT EXTRACT(EPOCH FROM created_at)::bigint AS created_at
  FROM activity WHERE exploration_id = task.exploration_id
  ORDER BY created_at DESC LIMIT 1
) la ON true
LEFT JOIN LATERAL (
  SELECT COUNT(*) AS total, COUNT(*) FILTER (WHERE state = 'met') AS met
  FROM exploration_nodes WHERE exploration_id = task.exploration_id AND kind = 'goal'
) gm ON true
LEFT JOIN LATERAL (
  SELECT COUNT(*) AS running
  FROM exploration_nodes WHERE exploration_id = task.exploration_id AND kind = 'intent' AND state = 'running'
) im ON true
LEFT JOIN LATERAL (
  SELECT COUNT(*) FILTER (WHERE severity = 'critical') AS critical,
         COUNT(*) FILTER (WHERE severity = 'high') AS high,
         COUNT(*) FILTER (WHERE severity = 'medium') AS medium,
         COUNT(*) FILTER (WHERE severity = 'low') AS low
  FROM findings WHERE task_id = task.id
) fm ON true;
```

**实测**

- 全量 4,782 条当前查询：Execution Time 79.893 ms，shared hit 117,184 + read 117，`findings` 对每个任务做一次 Seq Scan（4,782 次）。
- 分页 20 条：Execution Time 0.648 ms，buffers 586（hit）+ 1（read）；用 `idx_tasks_alive` 做 Index Scan + Incremental Sort，只回表 20 行。
- 状态计数可单独走 `idx_tasks_status`：`GROUP BY status` 为 0.759 ms / 112 buffers。

**验收**

- 任务页首屏响应体 < 200 KB，`/api/tasks?page=1&limit=20` p95 < 100 ms，且不随历史任务数线性增长。
- 首页不再请求全量任务；WebShell/C2 选择器不下载描述以外的大字段。
- 分页、筛选、置顶排序与当前 UI 行为一致；无参数旧接口仍可用（迁移期内）。

### 3.2 `/api/stats` 聚合化 + 任务详情去重轮询

**问题**

- `server/server.go:1904` 用 `ListByKind(db.KindIntent, 100000)`、`:1911` 用 `ListByKind(db.KindGoal, 10000)` 读取完整 `exploration_nodes`（`db/exploration.go:1011` 的 `nodeCols` 包含 `payload`），只为数出 `running` intent 与 `met` goal；错误被忽略并显示为 0。
- `db/exploration.go:1746` 的 `Stats()` 已有 `SELECT kind, count(*) ... GROUP BY kind`，扩展为按 `kind, state` 计数即可同时返回所有计数，不需要读取 payload。
- 在进入任务分支之前，handler 还会执行 `Traffic().Count()`（SQLite `SELECT COUNT(*) FROM exchanges`）和 `Assets().CountsByType()`（当前含待修的 `COALESCE(quality,'ok')` 聚合）；即使请求带 `?task=`、调用方只读任务运行态，这两条全局查询也照做。
- 当前三个前端调用点都不使用 `traffic`、`assets`、`asset_counts`：首页只用 `llm_configured`；任务详情父组件与 Overview Tab 只用 `active_task` / `engine_mode`。因此这是为兼容字段持续支付的无效负载，不是页面真正需要的数据。
- 任务详情页父组件每 5 秒调用 `api.task + api.stats`（`web/src/app/(main)/function/tasks/detail/page.tsx:298`）；Overview Tab 每 3 秒再调用一次 `task + stats` 以及 `intents + findings + coverage + tokens + goals + constraints`（`.../_tabs/overview-tab.tsx:649`）。
- 上述轮询不区分任务状态，已完成任务也会一直发请求。

**方案**

1. 在 `db/exploration.go` 增加 `NodeStats()` 或扩展 `Stats()`：

```sql
SELECT kind, state, count(*)
FROM exploration_nodes
WHERE exploration_id = $1
GROUP BY kind, state
```

   `/api/stats` 从结果计算 `in_flight = intent.running`、`goals_total = sum(goal.*)`、`goals_met = goal.met`；存储错误返回 503，而不是零值。
2. 任务详情页只保留一个轮询所有者：父组件拉取 `task + stats`，通过 props / context 传给 Overview Tab；Tab 内删除对 `api.task`、`api.stats` 的重复调用。
3. 轮询按状态分级：任务处于 `done / failed / timeout / archived` 时停止 3–5 秒轮询，改为手动刷新或 30–60 秒低频；用户发起恢复 / 重跑时重新启动轮询。
4. 只轮询当前激活的 Tab；切换 Tab 时取消上一组定时器。`coverage` 这类可能 503 的独立数据源继续独立提交，不阻塞其它数据。
5. 给 intents/findings 的 Tab 查询加上限与分页（intents 当前默认 300，findings 200）；旧任务不必为了首屏一次性返回全部历史记录。
6. `/api/stats` 增加作用域，避免把全局计数绑在任务轮询上：
   - `?task=<id>&scope=task`：只返回任务运行态、`active_task`、`llm_configured`，跳过 traffic / assets / `CountsByType*`；
   - `?scope=status`：无任务用途，只返回 `engine_mode` / `llm_configured`，也不做全局资产和流量计数；
   - 不带 scope 的旧响应暂保留字段形状，但建议内部把 traffic count 与 asset counts 放到独立缓存端点或按客户端需要懒取；待调用方迁移后再评估弃用。
7. 全局资产 / traffic 计数若确有其它消费者，使用 15–30 秒 TTL 缓存（写入一致性边界同 5.6），而不是在每个 `/api/stats` 请求里重新扫一次 SQLite / assets。

**实测**

- 404 个节点的 exploration：`GROUP BY kind, state` 为 0.323 ms / 119 buffers（Bitmap Index Scan on `idx_expnodes_part`）。
- 当前 69 个 intent 的全量读取只要 0.114 ms / 50 buffers，但读取 143 KB payload，并且成本随 intent 数线性增长；一旦任务有数千个 intent，每次 3 秒轮询都会变成 MB 级读取。

**验收**

- `/api/stats` 执行 SQL 数从多条降为固定数量，不读取 `payload`；耗时与 intent/fact 总数无关。
- `scope=task` / `scope=status` 的 `/api/stats` 不执行 SQLite traffic `COUNT(*)`、不执行 `Assets().CountsByType()`；相同任务下 `pg_stat_statements` 中这些查询的调用次数不随任务详情轮询增长。
- 打开已完成任务 1 分钟后无 3–5 秒级请求；打开运行中任务时 `task`、`stats` 每个周期各只请求一次。
- 模拟数据库错误时接口返回 503，前端显示不可用 / 上次数据已过期，不显示真实的 0。

### 3.3 Engine / Worker 错误处理与终态生命周期

**问题 A：吞掉存储错误导致热循环**

`server/engine.go:1862`：

```go
fr, _ := t.Store.ReadyFrontier(20)
for _, in := range fr {
    if token, _ := t.Store.ClaimIntentToken(in.ID, name); token != "" {
        return in, token
    }
}
```

两个错误都被丢弃。数据库不可用时 `claimNext` 返回 nil，`workerLoop` 认为“没有任务”，800 ms 后再查（`server/engine.go:1444` 附近）；每个任务默认 3 个 worker，故障期间持续放大数据库压力。

**方案 A**

- 区分三种结果：无 ready intent、被其它 worker 抢先、存储错误。
- 存储错误结束本轮认领，记录限频日志并做有上限的指数退避 + 抖动；下一次成功立即复位；不改变认领 SQL、lease token 和状态机。

**问题 B：终态任务协程不退出**

`Engine.Run` 为每个任务注册 `2 + workers` 个常驻协程（planner、claim sweep、N 个 worker）。任务进入 `done / failed / timeout` 后：

- `workerLoop` 进入终态分支后每 1 秒唤醒并 `continue`（默认 3 个 worker → 3 次/秒/任务）；
- `claimSweepLoop` 每 15 秒执行一次 `ResetRunningIntents()`（UPDATE，含 `NOT EXISTS` 子查询）；
- `plannerLoop` 的 10 分钟心跳仍会唤醒并检查；
- 只有 `StopTask`（删除任务）或进程关闭才 `rt.cancel` 并清理 `e.runtimes`、`e.started`（`server/engine.go:428`）。

长时间运行面板并创建多个任务后，这些空转协程和周期 UPDATE 会持续累积。

**方案 B**

- 任务进入终态时主动结束该任务的 worker/sweep 协程并注销 runtime；`plannerLoop` 终态时退出或等待恢复信号；`Run` 在任务被恢复 / 重跑时重新注册。
- 添加回归测试：暂停 → 恢复、超时结算、删除、重启恢复的现有测试全部保留；新增“任务完成后 1 个心跳周期内协程数回到基线、不再产生周期 UPDATE”的测试。

### 3.4 任务详情不返回全量资产引用

**问题**

- `getTask`（`server/server.go:2995`）每个 5 秒轮询都执行任务指标、归档阻断检查、规划进度，并调用 `ListTaskAssetRefs(taskID)` 读取该任务的全部资产引用；`TaskDetailDTO` 把整个 `asset_refs` 数组返回给浏览器。
- 实测 1,407 个有引用的任务平均 181 条、p95 180 条，最大任务 1,517 条；按 DTO 估算最大响应可达约 270 KB。任务详情父组件每 5 秒调用一次，且无论当前打开哪个 Tab 都执行。
- `AssetsTab` 对这份全量数组只有两个用途：判断 `assetRefs.some(ref => ref.plane !== "external")`，以及用 `<AssetRefBadges max={8}>` 显示前 8 个徽标（`assets-tab.tsx:427`）。真正的资产分页列表由 Tab 自己的接口加载，并不依赖完整 `asset_refs`。
- 全量读取还让每次轮询的数据库连接、JSON 序列化和浏览器解析成本随任务关联资产数增长；这是“任务详情卡”的独立来源，不是 `/api/stats` 能解决的。

**方案**

1. 任务详情改为返回**引用摘要**：`asset_ref_total`、`non_external_asset_ref_count`、`non_external_ref_preview`（最多 8 条，只需 id、plane、kind、ref_key、display_name、role），提示条需要的是非外网引用，预览也应只从非外网集合取。`AssetsTab` 基于计数和前 8 条渲染，不再持有全量数组。
2. 全量引用迁移到独立懒加载接口，例如 `GET /api/tasks/{id}/asset-refs?plane=&limit=50&cursor=`；只在用户打开“全部关联资产”或执行需要完整集合的操作时读取，并分页。
3. 兼容迁移：外部调用方需要旧字段时可显式传 `?include_asset_refs=1`（临时保留旧形状）；前端全部迁移后再将默认收口为摘要。任务详情轮询本身不应再携带 `include_asset_refs`。
4. 同一任务的引用摘要可随资产关联变更事件 / 用户操作刷新，不必每 5 秒从数据库重读 1,517 行；任务运行态只轮询真正变化的 `task` 字段。

**验收**

- 1,517 条引用的任务，`GET /api/tasks/{id}` 的响应体与普通任务处于同一量级（目标 < 50 KB），不随关联数线性增长；任务详情 5 秒轮询不再出现完整 `asset_refs`。
- 任务详情首屏仍显示“关联 N 个资产”和非外部资产徽标；展开式接口按页返回、翻页稳定，权限与原来一致。
- 用 1,517 条引用任务做前后对比：SQL 读取行数与响应体均下降 ≥ 95%，`EXPLAIN (ANALYZE, BUFFERS)` 记录在案。

### 3.5 认证与 SSE 鉴权去放大

**问题**

1. **普通 API 每请求两次库查询**：`requireAuth → authenticate → principalFromClaims` 先 `GetSession(claims.ID)`，再 `GetUserByID(userID)`。`GetSession` 已 JOIN users 并扫描 `user_disabled`，但当前 principal 还需要角色、禁用、强制改密等字段，所以又查一次。首页约 146 请求/分钟，单标签页仅认证就可能产生约 292 次查询/分钟；所有页面轮询都受影响。
2. **SSE 按事件重复鉴权**：`streamActivity` 每个 500 条回放批次逐条调用 `streamAllowed`，一批最多 500 × 2 次查询，即 1,000 次认证查询；`logStream` 回放最多 1,000 行也逐条鉴权；实时事件和 20 秒心跳再次调用。`streamAllowed` 内部每次都重新解析 JWT 并执行两次数据库查询。
3. **其它长连接同样放大**：`access_actions_api.go` 的 2 秒拉取循环每次都鉴权；`side_questions.go` 的 250ms 事件循环每轮都鉴权；`sharedbrowser_api.go` 对每个浏览器事件和心跳都鉴权。它们把“连接仍有效”检查变成了按事件 / 按 tick 的数据库负载。
4. 这不是单纯 CPU 问题：多条任务详情流同时回放时会与普通 API 争用连接池，增加首屏延迟，且令牌撤销状态的变化并不能避免正常用户被重复查询。

**方案**

1. **合并认证查询**：新增 `GetSessionPrincipal(sessionID)`，一条 SQL JOIN `user_sessions` 与 `users`，一次返回 session 状态、过期 / 撤销时间、用户角色、禁用、强制改密和密码版本等 `Principal` 所需字段；删除热路径的第二次 `GetUserByID`。保留对不存在 / 已撤销 / 已过期 / 已禁用用户的拒绝语义。
2. **只在连接生命周期边界鉴权**：SSE 握手时鉴权一次并把 `Principal` / session 过期时间保存在连接闭包；回放记录、逐事件循环、2s tick、250ms tick 不再查询数据库。每 20–30 秒心跳（或独立定时器）做一次 session 重新校验，令牌 / 用户失效时关闭流；客户端自动重连后会收到 401/403。
3. **可选短 TTL 读缓存**：仅对只读 GET 与 SSE 周期校验启用，TTL 5–10 秒，键包含 session id / token 版本；本地登出、密码修改、角色 / 禁用变更立即失效。单副本项目不需要 Redis；若要求跨界撤销即时生效，则 TTL 取 1–5 秒并在验收中注明最大延迟。写接口、敏感操作前不走缓存，仍做实时单条查询。
4. 回放检查改为“每批一次或按时间每 5 秒一次”，禁止在 `for _, event := range events` 内重新鉴权；`sideEvents` 的 250ms tick 只读内存状态，权限重验跟随 20–30 秒心跳，不查数据库。

**验收**

- 普通 API 每次请求认证 SQL 从 2 条降为 1 条（缓存命中时 0 条）；首页 146 请求/分钟对应的认证查询至少减半。
- 回放 500 条 activity 的认证查询从最多 1,000 条降为 ≤ 1 条 + 周期心跳；回放 1,000 行日志同理。空闲 activity / log 流保持约 2–3 次/分钟；原本按 2s / 250ms tick 鉴权的 access / side-question 流从约 30 次 / 240 次每分钟降为约 2–3 次。
- 撤销 session / 禁用用户 / 移除权限后，最迟在一个校验周期内流被关闭，普通请求立即被拒绝；对应 Go 测试覆盖。
- SSE 握手失败仍是 401/403，连接建立后的心跳不再因临时数据库抖动而泄露事件；鉴权查询错误按关闭连接处理并记录限频日志。

## 4. P1 前端与接口轮询治理

### 4.1 首页轮询裁剪

**现状**（`web/src/app/(main)/overview/page.tsx`）：

| 轮询组 | 周期 | 请求 | 问题 |
| --- | ---: | --- | --- |
| 任务列表 | 5 s | `api.tasks()` | 全量 MB 级；改摘要 |
| live 组 | 5 s | `findings`、`findingStats`、`stats`、`settings`、`interceptPending`、`activity`、`tokenStats` | `tokenStats` 写入后未使用；`findings` 无分页最多 500 条；`settings` 高频全量组装 |
| slow 组 | 15 s | `traffic`、`assetCounts`、`agents`、`mcpServers`、`skills`、`tools`、`llmProfiles`、`usageStats(365)` | 前四个系统静态数据写入 `state.system` 后整页无读取处；全年用量每 15 秒拉一次 |
| ops 组 | 15 s | `assetOverview`、`scanNodes`、`scanJobs(limit=200)`、`proxyCoverage` | 已用 `allSettled`，可保留；`scanJobs` 200 条可按需降低 |
| 风险日历 | 60 s | 2 个接口 | 合理 |

**方案**

- 删除死请求与对应 state 字段：`agents`、`mcpServers`、`skills`、`tools`、`tokenStats`。
- `findings` 首页不再无分页拉 500 条；改用 `findingStats` 摘要 + `recent findings limit=8`（新增轻量参数或专用摘要字段）。
- `settings` 降为 60 秒或页面聚焦时刷新，并配合 5.5 的批量读取 / 缓存。
- `usageStats(365)` 仅在用量视图可见时加载，或 60 秒缓存；`llmProfiles` 5 分钟 + 聚焦刷新。
- live / slow 组从 `Promise.all` 改为 `Promise.allSettled` 或按数据源独立提交；失败保留上次成功数据并显示“刷新失败 / 数据已过期”，不要用空数组覆盖。
- reducer 现在对 `live / system / ops` 全量做 `JSON.stringify` 深比较（`overview/_state/dashboard-page.reducer.ts:119`）。改为服务端版本号 / ETag，或按子字段浅比较（例如只比较 id、count、updated_at），避免每 5 秒序列化整个 state。

**预期**

- 首页从约 146 请求/分钟降到约 60–80 请求/分钟（取决于是否保留用量 / 配置），且单次请求体积显著下降（任务摘要从 MB 级降到 KB 级）。
- 隐藏标签页继续不轮询（已有 `setVisibleInterval`）；后台任务轮询失败不会清空已显示数据。

### 4.2 请求超时与错误语义

**问题**

- `web/src/lib/api.ts:337` 的 `http()` 与 `web/src/lib/api-fetch.ts:133` 的 `apiFetch()` 没有默认超时；`withDeadline` 目前只在 risk 读取中使用（`api.ts:533`）。请求悬挂时 `setVisibleInterval` 的 `loading` 永远为 true，该组轮询永久停止。
- 首页 live/slow 组使用 `Promise.all`，任一接口失败会丢弃同组所有成功响应。
- 后端 `/api/stats` 与 `/api/tasks` 丢弃存储错误并返回 0 / 空列表（`server/server.go:1904`、`:1958`）。

**方案**

- 给短 JSON GET 统一加默认 deadline（建议 15 秒；SSE、下载、导出、长任务接口显式豁免）。
- `allSettled` + 保留上次成功数据 + `stale` 标记；核心读取失败返回 503，可选字段明确返回 `unavailable`，不要伪装成 0。
- 统一 `ApiError.retryable` 与前端提示，超时后由现有轮询自然重试，不新建重试队列。
- 前端取消只是第一层：服务端热路径必须把 `r.Context()` 或显式 query timeout 传给 PostgreSQL（`QueryContext / QueryRowContext / ExecContext`），否则客户端 15 秒超时后 SQL 仍在连接池中执行。SSE 只对短查询使用请求 context，长连接本身不得设置 15 秒总超时。
- 连接池增加排队观测：定期记录 `sql.DB.Stats()` 的 `WaitCount / WaitDuration / OpenConnections / InUse` 与长于阈值的 `pg_stat_activity` 查询；若出现等待，先修无 context 查询和热点轮询，不盲目放大 `maxOpenConns`。

### 4.3 其它高频轮询

**全站常驻轮询（不随当前页面消失）**

| 来源 | 周期 | 当前问题 | 处理 |
| --- | ---: | --- | --- |
| `ExportJobsProvider` | 空闲 20s / 活跃导出 2s | 挂在主布局所有页面；用 `setTimeout` 自行调度，不感知 `document.hidden`，每次返回最多 30 条导出记录 | 用 `setVisibleInterval` / visibilitychange 暂停；隐藏时只保留 focus 刷新，空闲降为 60s，活跃导出仅在可见时 2s |
| 侧栏 `InterceptPendingBadge` | 5s | 为角标调用完整待审批列表；所有页面常驻 | 增加 `?count_only=1` / `/count` 轻量响应；只在角标数量变化时重渲染 |
| 侧栏 `ProxyPendingBadge` | 15s | 同样只显示数量却返回列表；所有页面常驻 | 同上 |
| 侧栏 `AccessNavCounts` | 30s | 三个访问分组计数在任意页面轮询 | 可保留，但合并为一个导航摘要接口，或随 SSE 最终状态更新 |
| `use-side-questions` history | 面板打开时 2s | 响应只是 `{captured_at, model, available, reason}` 元数据；历史会话内存无 latest 时，服务端 `sideSnapshot` 会 `SELECT snapshot` 并反序列化整份约 134 KB JSONB | history 路由不读完整快照：直接从轻量内存索引或新增 `snapshot_at/model` 列返回；面板已有 snapshot SSE，2s history 仅做断线兜底并降为 10–15s；没有活跃请求时不轮询 |

**页面 / Tab 内轮询**

- 任务详情：父组件 `task + stats` 5s、待审批摘要 5s；Overview Tab 3s；Findings Tab 3s；Sessions Tab 2s / 5s / 10s；Assets Tab 10s；Budget 卡片 5s；Sandbox 8s。按 3.2 合并 `task/stats` 所有者，只轮询当前激活且可见的 Tab，终态任务停高频轮询。
- 任务归档面板每 2 秒轮询（`web/src/app/(main)/function/tasks/page.tsx:1855`）；仅在确有 pending 归档任务时保持 2 秒，其余时间 15–30 秒，完成后停止。
- 问题详情 2.5 秒（`web/src/app/(main)/function/findings/issue/page.tsx:194`）；内容不变时降频或由事件驱动。
- 发现页：列表与统计各 30s、retest 15s、导出处理中 activity 1s。列表 / 统计可共享一次请求结果；导出 activity 只在有活跃导出时轮询，完成 / 失败即停。
- 资产详情：截图状态 5s（最多 24 次）、自动补全活跃时 3s；只对 `pending / running` 状态轮询，达到终态或用户离开页面即停；不要用固定上限掩盖未停止的定时器。
- 扫描作业详情 4 秒、作业列表 5 秒、节点页 5 秒：当前数据量小，可保留；作业完成后停止状态轮询，节点离线状态可降频。

**统一规则**

- 每个 `setInterval` / `setTimeout` 必须有唯一所有者、可见性条件、终态停止条件、响应大小上限和“每分钟请求预算”；同一数据源在父组件和 Tab 内不得各轮询一份。
- 高频轮询只拉当前视图需要的字段；列表页优先分页，详情页只返回摘要，大数组走按需接口。
- 跨页修改变更后先触发一次立即刷新，再恢复低频轮询；不要为了一点实时性让所有页面每 2–5 秒重拉。
- 验收时用 Network 面板分别记录“停留在普通页面 / 首页 / 运行中任务详情 / 已完成任务详情 / 发现页 / 资产详情”的稳定 1 分钟请求数与响应字节数，作为回归基线。

### 4.4 首页 Token 图重复计数

- `web/src/app/(main)/overview/page.tsx:715`：`bucket.input += d.input_tokens`，同时 `bucket.cacheRead += d.cache_read_tokens`，图表再以 `stackId="1"` 堆叠 `input + output + cacheRead`。
- 输入卡片与缓存命中率都按 `input − cacheRead` 计算，导致柱状图高于总量卡片。
- 修复：每条记录先算 `uncached = max(0, input_tokens − cache_read_tokens)` 再累加；图例改为 `Input (uncached)`；抽成纯函数补表驱动单测（无缓存、部分缓存、全缓存、cacheRead > input）。

## 5. 数据库查询优化专项

### 5.1 工作方法

1. **先量化再改 SQL**：每个热点查询用 `EXPLAIN (ANALYZE, BUFFERS, TIMING)` 记录 `Execution Time`、`Buffers`、`rows`、扫描方式；不能只看估算成本。
2. **开启数据库级可观测性**（一次性运维改动，见 5.10）：
   - `pg_stat_statements` 看总调用次数、总耗时、共享块命中、临时文件；
   - `log_min_duration_statement` 或应用慢请求日志定位 >300–500 ms 的接口；
   - `log_temp_files = 0` 定位落盘排序的具体 SQL。
3. **优先裁剪数据量，再改执行计划**：分页 / 限制字段 / 批量读取通常比新增索引收益更大且无写放大。
4. **索引按实测添加**：新增索引必须给出前后对比（含写放大评估）；禁止无脑加 index。

### 5.2 热点查询清单

| 优先级 | 查询 / 入口 | 现状证据 | 方案 |
| --- | --- | --- | --- |
| P0 | `TaskListMetricsAll`（`db/exploration.go:1973`） | 4,782 行全量 79.9 ms / 117,184 buffers；分页 20 行 0.65 ms / 586 buffers | 分页后只算当前页；见 3.1、5.3 |
| P0 | `/api/stats`（`server/server.go:1904`） | 读取最多 10 万 intent + 1 万 goal 的完整节点只为计数 | `GROUP BY kind,state`；见 3.2、5.4 |
| P0 | 认证 / SSE 流鉴权（`server/principal.go`、`server/server.go:4585`、`:4685`） | 普通 API 每请求 2 次查询；activity 回放 500 条最多产生 1,000 次认证查询，日志 1,000 行、侧边问答 250ms tick 同样放大 | 合并单条查询；流连接握手鉴权 + 周期重验；见 3.5 |
| P1 | `GET /api/tasks/{id}` 的 `asset_refs`（`server/server.go:3019`） | 平均 181 条、p95 180、最大 1,517 条；5 秒轮询全量返回，UI 只判断是否存在非外网引用并显示 8 个徽标 | 返回计数 + 最多 8 条预览；完整列表按需分页；见 3.4 |
| P1 | `settingsPayload()`（`server/server.go:5065`） | 约 27–28 次单键 `GetSetting`；`settings` 表 5.5 小时被顺序扫描 282,682 次 / 2,714 万行（多条读取路径叠加） | 单次 `key = ANY($1)` 批量查询 / 短 TTL 缓存；见 5.5 |
| P1 | `AssetStore.CountsByType*` / `Overview` / `Facets` / `Health` | `assets` 5.5 小时顺序扫描 17,966 次 / 3,177 万行读取；计数一次 2.376 ms / 5,626 buffers | 去掉 `COALESCE(quality,'ok')`；短期缓存；见 5.6 |
| P1 | `overview` 的 `api.findings()` | 无分页时最多 500 条完整 DTO，每 5 秒拉一次，页面只做计数 / 最近 8 条 | 改 `findingStats` + `limit=8`；见 5.7 |
| P1 | 评分重算状态写入（`db/asset_priority_queue.go:203`、`db/asset_priority.go:538`、`db/asset_merge.go:1399`） | 状态 `recompute_pending/stale/error` 绕过历史直接改 `asset_entry_scores`；下次重算把相同业务快照再追加，70.8% 历史行与前一条重复 | 状态与业务快照分离 / 显式转换审计；先修根因再谈保留；见 5.11 |
| P1 | 数据库连接与取消（`db/db.go:44`） | 连接池上限 32；热路径大量无 context 的 `Query / QueryRow`，客户端超时后查询仍运行 | 热路径 `QueryContext` + 查询超时 + `sql.DB.Stats()` 观测；见 4.2、5.10 |
| P2 | `activity` 指标 / `latest_activity` | 现有 `idx_act_result_usage`、`idx_act_latest` 已走 Index Only Scan，单任务成本低 | 保持索引；分页后自然减负；见 5.8 |
| P2 | `risk_review_suggestions` / `risk_verification_requests` / `risk_intel_cves` | `risk_intel_cves` 835 次顺序扫描 / 1,538 万行；风险表 3 万 / 1.8 万行 | 先用 `pg_stat_statements` 定位调用方；风险页 60s 缓存；见 5.8 |
| P2 | `asset_entry_score_history` | 111,159 行 / 约 189 MB，append-only，无保留策略；70.8% 相邻快照相同 | 先修复 D17 状态写入根因，再做保留 / 分区 / 压缩；历史查询已有 `(score_id, created_at DESC)` 索引；见 5.11 |
| P2 | 任务-资产三处关联与索引 | `assets.task_ids`、`task_asset_links`、`task_asset_refs` 双写；`assets` 35 个索引 / 16 MB，仅 `idx_av2_task_ids` GIN 就 13 MB | 固定窗口统计后审查；见 5.9、5.11 |

### 5.3 Q1：`TaskListMetricsAll` 改为“先分页、后聚合”

**根因**

- `tasks` 全表（4,782 条）参与，每行 5 个 LATERAL；
- `findings` 表虽只有 36 行，但被每个任务各 Seq Scan 一次（4,782 次 × 36 行 = 172k 行，71,730 buffers）；
- `activity` 的 token / latest 已走部分索引，成本可控，但 ×4,782 仍占主要 buffer。

**改写**

- handler 先确定当前页（例如 20 个任务 id），调用新函数 `TaskListMetricsByTasks(ids)`；SQL 的 `WHERE` 用 `task.id = ANY($1)` 或 CTE `LIMIT/OFFSET` 先裁剪任务集合（见 3.1 示例）。
- 首页摘要的终态状态计数可下推 SQL，不做 5 个 LATERAL：

```sql
SELECT status, count(*) FROM tasks
WHERE deleted_at IS NULL
GROUP BY status;
```

  实测 0.759 ms / 112 buffers（Index Only Scan `idx_tasks_status`）。注意这条 SQL 只统计 `tasks.status` 列；`paused / queued / running / created` 等非终态由 `resolvedTaskStatus()` 结合 `paused`、`queued` 标志与引擎内存态得出，需在 Go 侧用 Manager 句柄计数（非终态数量少），不能直接把 `GROUP BY status` 的结果当作首页 `by_status`。
- 若后续 `findings` 增长导致分页后的 finding 计数仍有明显堆读取，再评估候选覆盖索引 `findings(task_id, severity)`（见 5.9）。
- `exploration_nodes` 的 goal/running 计数继续使用 `idx_expnodes_part(exploration_id, kind)`；分页后每次只探测 ≤20 个任务，无需改索引。

**预期**

- 从 79.9 ms / 117,184 buffers 降到 0.65 ms / 586 buffers（测试库实测）；
- 响应体从约 7 MB+ 降到约 30–60 KB（20 条 DTO）；
- 浏览器不再对 4,784 条数组做两次大 JSON 序列化。

### 5.4 Q2：`/api/stats` 从全量节点改为分组计数

**现状**

- handler 为统计 in-flight intent / met goal 读取最多 10 万 intent 节点、1 万 goal 节点（含 payload）；
- `Stats()` 已存在 `GROUP BY kind`，只是没有 state 维度。
- handler 在任务分支之前无条件执行 SQLite `SELECT COUNT(*) FROM exchanges` 与 `assets` 全量类型计数；首页与任务详情的三个调用点均未使用这两个字段（见 3.2）。

**改写**

```sql
SELECT kind, state, count(*)
FROM exploration_nodes
WHERE exploration_id = $1
GROUP BY kind, state;
```

- Go 侧返回值可以是 `map[string]int`（key 为 `kind + "\x00" + state`）或新结构 `NodeStats{ByKindState map[KindState]int}`；保持 `/api/stats` JSON 字段不变。
- 为 `/api/stats` 增加 `scope=task|status`：任务视图跳过 traffic / assets 计数，仅组装运行态；旧的不带 scope 调用暂保留兼容字段，但将全局计数放到独立缓存或懒加载路径。这样即使全局统计仍有外部消费者，也不再每次 5 秒任务轮询都做两遍聚合。
- 若单个任务 intent 数非常大且 `Filter: state='running'` 的堆过滤耗时明显（用 `EXPLAIN (ANALYZE, BUFFERS)` 验证），再考虑部分索引：

```sql
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_expnodes_running_intent
  ON exploration_nodes (exploration_id)
  WHERE kind = 'intent' AND state = 'running';
```

  当前 404 节点的查询走 `idx_expnodes_part` 已足够（0.32 ms / 119 buffers），不预先添加。

**验收**

- SQL 不读取 `payload` 列；`EXPLAIN` 不再出现 `exploration_nodes` 的大行宽 Bitmap Heap Scan + payload；
- 单任务 404 节点 0.32 ms，1,000+ 节点时不随 payload 线性增长；
- `scope=task` / `scope=status` 不触发 SQLite traffic 全表计数与 `Assets().CountsByType()`；全局调用方若有需要走缓存响应；
- 任务详情页每个周期只调用一次 `/api/stats`（见 3.2）。

### 5.5 Q3：`settings` 批量读取 / 缓存

**现状**

- `server/server.go:5065` 的 `settingsPayload()` 每次调用最终执行约 **27–28 条**单键查询 `SELECT value FROM settings WHERE key=$1`（`task_concurrency_enabled` 关闭时 27 条，开启时 28 条）：`python_interpreter` 1、`ConcurrencyLimit` 1–2、`notifyLimits` 2、`GlobalTaskBudget` 2、`loadRiskReviewConfig` 7、`agent_traffic_binding` 1、`triageProfileID` + `triageMinConfidence` 2、`Workers` 1、`LLMPoolEnabled` + `LLMPoolBindFallback` 2、`llm_price_currency` 1、`llm_quota_alerts_enabled` 1、constraints 注入开关 2、`noa_compaction` 1、notify 3（enabled / public base url / digest）。`WebSearch()`、`TrafficEnabled()`、`LLMRecordEnabled()`、`GlobalProxy()` 读的是内存字段，不查库。
- `settings` 只有 96 行、1 个主键索引，但 5.5 小时内发生 282,682 次 Seq Scan、读取 2,714 万行（约 14 次/秒）；复核时点已增长到 293,781 次 / 2,820 万行。首页每 5 秒请求一次 `/api/settings`，仅这一项约贡献 27 × 0.2 ≈ 5.4 次/秒，其余来自其他轮询接口与请求内散落的 `GetBool / GetSetting` 标志读取、以及直接 `SELECT ... FROM settings` 的路径（如 `server/finding_retests.go`、`db/guardrail_audit.go` 等）。**不能把这 28 万次扫描全部归因于 `settingsPayload()`**；精确占比需开启 `pg_stat_statements` 后确认，但 `settingsPayload()` 的单次 27–28 条往返是确定可优化的。
- 小表 + 大量往返的典型放大：不是单条 SQL 慢，而是调用次数多；多标签页还会成倍放大。

**方案（按顺序）**

1. **一次批量读取**（低风险，先做）：

```sql
SELECT key, value FROM settings WHERE key = ANY($1::text[]);
```

   `settingsPayload()` 收集本次需要的所有 key，一次查询后在内存中组装；批量读取应封装在 `db` 包内并复用 `secretSetting` / `openSecret` 解密逻辑，避免绕过 secret setting 的解密。实测 6 个 key 的批量查询为 0.025 ms / 2 buffers；27–28 个 key 的批量需实施时复测（仍为 1 次往返）。
2. **请求级缓存**：同一请求内多个 helper 读取同一个 key 时只查一次（request-scoped map）。
3. **进程级短 TTL 缓存（可选）**：注意 settings 的写入并未全部走 `SetSetting` / `InsertSettingIfAbsent`，还有多处事务内直接 `INSERT INTO settings ... ON CONFLICT` / `DELETE FROM settings`（如 `db/guardrail_audit.go`、`db/pending_limits.go`、`db/target_pins.go`、`db/access_plane.go`、`server/finding_retests.go`、`db/finding_case_global_ops.go`）。因此不能只在这些 helper 里挂失效钩子就宣称一致：
   - 最简做法：纯 TTL 5–15 秒、不做主动失效（设置类数据短暂陈旧可接受）；
   - 若要求写入即生效：先把写入收敛到统一 helper，或在数据库层加 `settings_revision`（写入触发器递增）并让缓存按 revision 校验。单副本部署下可用进程内缓存，不要引入 Redis。
4. 首页 `/api/settings` 降为 60 秒或聚焦刷新（见 4.1），进一步降低调用频率。

**注意**

- secret setting 解密逻辑不能绕过；
- 实施前后用 `pg_stat_statements` 对比 `settings` 的 `calls`，确认下降幅度与剩余来源（若剩余仍高，优先定位其它每请求读取的标志，而不是继续给 96 行表加索引）；
- 先做“一次批量读取 + 首页降频”（低风险、可独立回滚），进程级缓存作为可选项。

### 5.6 Q4：资产聚合查询去掉多余 `COALESCE`，恢复正确执行计划

**根因**

- schema 中 `assets.quality` 已经是 `TEXT NOT NULL DEFAULT 'ok'`（`db/schema.sql:80`、迁移 `:112-115`），但非测试 Go 代码里仍有 **41 处** `COALESCE(...quality,'ok')` 写法（检索口径含 `a.quality` 别名，不含测试与迁移脚本）。逐处分类：
  - 37 处是字面量谓词（`COALESCE(quality,'ok') = 'ok'` 或 `= 'suspicious'`），分布在 `db/assets.go`（13，另有 1 处是输出列）、`db/asset_families.go`（5）、`db/asset_dsl.go`（4）、`db/asset_facets.go`（3）、`db/asset_quality_store.go`（1，另有 2 处参数化谓词）、`db/asset_archive.go`、`db/asset_probes.go`、`db/asset_health.go`、`db/asset_priority_bands.go`、`db/asset_priority_top.go`、`db/asset_collection_gaps.go`、`db/assets_geoip.go`、`db/companies.go`、`db/company_logos.go`、`db/company_asset_analytics.go`、`server/icp.go`（各 1）；
  - 2 处是 `db/asset_quality_store.go:32`、`:62` 的参数化谓词 `COALESCE(quality,'ok') = $1`（调用方已校验 `$1` 只取 `ok` / `suspicious`）；
  - 1 处是 `db/assets.go:1980` 的 `SELECT` 输出列（不是谓词）；
  - 1 处是 `db/company_snapshot_diff.go:119` 的 `CASE WHEN COALESCE(a.quality,'ok') <> 'ok'`。
- `COALESCE(...) = 'ok'` 对优化器不可用于统计估算，导致本来 1,786 行的表被估算为 9 行，进而选择 **Nested Loop Anti Join**：对 `assets` 每一行做一次 `asset_refs` 索引探测（1,786 次，命中后全部被 `archived_at IS NOT NULL` 过滤掉，实际归档 0 条）。

**实测对比（`CountsByType` 等价 SQL，1,786 条资产 / 1,786 条 asset_refs）**

| 写法 | 执行计划 | Execution Time | Buffers |
| --- | --- | ---: | ---: |
| `COALESCE(quality,'ok')='ok'` + `NOT EXISTS` | Seq Scan assets + Nested Loop Anti Join（1,786 次索引探测） | 2.376 ms | 5,626 |
| `quality='ok'` + `NOT EXISTS` | Seq Scan assets + **Hash Anti Join** | **0.637 ms** | **349** |

（另有等价的 `WITH archived AS MATERIALIZED ...` 写法为 1.098 ms / 352 buffers；`quality='ok'` 的 Hash Anti Join 更简单。）

**改写**

- **只改热路径谓词**：把 `CountsByType*`、`Overview`、`FacetCountsScoped`、`PriorityBandCounts`、`Health`、`asset_families`、`asset_dsl` 等热点查询里的字面量谓词 `COALESCE(quality,'ok') = 'ok'` 改为 `quality = 'ok'`（列已 `NOT NULL`，语义等价，且能恢复行数估算）。不要在 41 处上做无条件全局替换：`db/assets.go:1980` 的 `SELECT` 输出列保留（输出展示防御），`db/company_snapshot_diff.go:119` 的 CASE 属低频快照对比可保留；`db/asset_quality_store.go` 的 2 处参数化谓词在 `$1` 仅限 `ok/suspicious` 的前提下可等价改 `quality = $1`，属审核抽屉低频路径，可一并改或暂留。
- `assetArchivedPredicateSQL` 继续使用 `NOT EXISTS`；当语句中质量谓词改为 sargable 后，优化器已自动选择 Hash Anti Join。
- 资产 `Overview` 目前执行 4 条 SQL（总览聚合、type 分布、source 分布、top companies），其中总览聚合还包含多个 `EXISTS`（截图 artifact、asset_completion）。优化顺序：
  1. 先应用 `quality='ok'` 修复并用 `EXPLAIN (ANALYZE, BUFFERS)` 复测；
  2. 再按企业 / unassigned 维度加 15–30 秒纯 TTL 缓存（第一版不做逐写路径失效，避免漏掉某个写入口）；
  3. 若仍慢，再合并 type/source/top companies 为一个 CTE（一次扫描 assets），或引入物化汇总表（数据量到 10 万级再考虑）。
- 同样处理 `FacetCountsScoped`、`PriorityBandCounts`、`Health` 中的 `COALESCE(quality,'ok')`；`Health` 里逐行 `EXISTS` 对 `asset_http_details` / `asset_completion` 等也可在缓存后观察是否需要汇总字段。

**迁移与缓存边界**

- 谓词修复**不需要数据迁移**：生产/测试 schema 中 `assets.quality` 已是 `NOT NULL DEFAULT 'ok'`，且测试库 1,786 行中 0 行为 NULL；仅改 SQL 即可（若存在非常老的库，先用迁移里的 `UPDATE ... SET quality='ok' WHERE quality IS NULL` 核对）。
- 资产写入路径很多（导入、归一、补全、归档、归属、删除、合并等）。缓存第一版建议做成**纯 TTL 15–30 秒**（最坏陈旧 30 秒可接受，且不会因为漏掉某个写路径导致长期脏数据）；若业务要求更实时，再在 DB 层维护一个全局 `assets_revision`（触发器递增）或集中失效函数，而不是在每个写路径逐个手写失效。

**索引候选（按需）**

如果未来归档的 `asset_refs` 数量很大，可评估部分索引让反连接更小：

```sql
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_asset_refs_external_archived
  ON asset_refs (local_id)
  WHERE plane = 'external' AND archived_at IS NOT NULL AND local_id IS NOT NULL;
```

当前归档 0 条、`asset_refs` 仅 1,786 行，改谓词后的 Hash Anti Join 已只需 349 buffers，**先不加索引**，应先上谓词修复 + 缓存。

**验收**

- `CountsByType*` 单次 < 1 ms、buffers < 500（1,786 条资产规模）；
- 缓存命中时 < 0.5 ms；TTL 内允许旧值，超过 TTL 必须反映最新数据；若后续改为主动失效，则写入后必须立即可见；
- `EXPLAIN` 中不再出现 `COALESCE` 读取导致的行数估算 9；不再出现 1,786 次逐行 anti join 探测。

### 5.7 Q5：Findings 查询与概览

**现状**

- `findings` 表当前仅 36 行，`idx_findings_task(task_id, created_at DESC)`、`idx_findings_status(status, created_at DESC)`、`idx_findings_report_state(report_state, created_at DESC)`、`idx_findings_time(created_at DESC)` 已存在；单次扫描很便宜，但复核窗口内仍出现约 23,808 次 Seq Scan / 246,758 行读取，说明调用次数不低，不能只因“只有 36 行”就认为永远无需治理。
- `FindingStatsForFilter`（`db/findings.go:1401`）执行 3 条常规查询：总览聚合、vulnclass DISTINCT、任务下拉 GROUP BY；仅在无任何筛选（`bareWhere == ""`）时再合并 `archivedTaskAggregates()` 的归档任务汇总。`findingStats` 已有 15 秒 `cachedJSONRead` 缓存（`server/server.go:3459`）。
- 首页每 5 秒调用 `api.findings(undefined, company)`，无分页参数时最多返回 500 条完整摘要 DTO（`server/server.go:3311`）；服务端还会 `resolveFindingListAssets` 批量解析资产、`attachFindingCaseIDs`。但首页实际只用到三样东西：
  - "Confirmed findings" 卡片：`findings.length`（总数）与 `findingsBySev`（critical / high / medium / low 计数）；
  - 24 小时新增数：`findings.filter(ts 在 24h 内).length`；
  - 最近发现列表：按 `ts` 降序前 8 条，仅渲染 `id`、`severity`、`vulnclass`、`task_description`、`summary`、`ts`（不使用资产与 finding case 信息）。

**方案**

1. 首页不再拉 500 条，拆成“真实统计 + 轻量最近 8 条”：
   - 总数与严重度分布直接取 `findingStats` 的 `total / critical / high / medium / low`（与当前列表同为无筛选口径）。注意：现状在总数 > 500 时会截断少算，改后用真实总数属于**行为修正**，需在验收中说明；`findingStats.total` 是全部 finding（含 pending 等），不是只算 confirmed 状态，如果要改口径必须单独确认，不要顺手改。
   - 24 小时新增数：在 `FindingStatsForFilter` 总览聚合中增加 `last_24h`（`COUNT(*) FILTER (WHERE f.created_at >= now() - interval '24 hours')`）。归档任务汇总只有计数没有逐条时间，只能统计活跃 findings 表；实施时需核对现状列表是否包含归档任务 finding，确保口径一致。
   - 最近 8 条：新增轻量读取（如 `GET /api/findings?view=compact&limit=8&company=`，或在 findingStats/首页摘要里附 `recent_findings` 避免额外请求），只查 `findings` 表渲染所需列（id、severity、vulnclass、task_description、summary、created_at），按 `created_at DESC, id DESC` 取 8 条。**不要复用完整分页 DTO 流程**：`ListFindingSummariesPage` 会做资产解析与 `attachFindingCaseIDs`，首页用不到。重复项默认排除规则（`duplicate_of IS NULL`）与原列表保持一致。
2. 保留 `FindingStatsForFilter` 的 15 秒缓存；如果发现数增长到 10 万级并出现慢查询，再评估：
   - 为筛选列（`vulnclass`、`severity`、`task_id`、`status`）建立组合索引（按真实查询组合，而非每列一个）；
   - 任务下拉（`GROUP BY task_id`）可改为单独的 `task_finding_counts` 汇总表或至少加 `(task_id)` 覆盖索引。
3. 分组 / 分页查询使用 `OFFSET`（`db/findings.go:1164` 等）；当前数据量小，不急着改 keyset；当最末页 p95 > 300 ms 时改为 `(created_at, id)` 游标分页。
4. 任务详情 Findings Tab 每 3 秒拉 200 条的问题：随 3.2 改为只对运行中任务轮询、终态停轮询；若任务 findings 很多，优先用分页 + 计数，而不是每次全量。
5. 开启 `pg_stat_statements` 后专门定位这 2 万多次顺序扫描的调用方；如果只是小表上不可避免的聚合，保留现状并限制频次；若随发现数增长变成主要成本，再按实际查询列建组合索引，不要因为 Seq Scan 字样本身加索引。

### 5.8 Q6：风险、活动与历史表的观察

- `risk_review_suggestions`（29,957 行，5,398 dead tuples）与 `risk_verification_requests`（17,803 行）：`riskReviewMetrics` 每次执行 3 条全表 `COUNT(*) FILTER (...)` 聚合（`db/risk_review_metrics.go`），当前规模单次约毫秒级；风险页轮询 30 秒，保留。建议定期 `ANALYZE`，让 dead tuple 回收；不要为每种 filter 组合盲加索引。
- `risk_intel_cves`（18,421 行）5.5 小时出现 835 次 Seq Scan（约 1,538 万行读取），主要来自风险日历 / 风险匹配聚合（`db/risk_calendar*.go`、`db/risk_review.go`、`db/risk_triage.go` 等）。调用频率约 0.04 次/秒，目前成本可控；开启 `pg_stat_statements` 后确认 top SQL，再决定是加 60 秒缓存还是预聚合每日统计，不在没有数据前新增索引。
- `activity`（27,494 行 / 29 MB）：任务指标用的 `SUM(...) WHERE kind='result'` 走 `idx_act_result_usage`，最近活动走 `idx_act_latest`，都是 Index Only Scan（见 3.1 执行计划），**索引设计正确，不需要改**；真正的问题是调用次数（全量任务聚合）。
- `asset_entry_score_history`（111,159 行 / 约 189 MB）：查询按 `score_id` 使用 `idx_asset_entry_score_history_lookup`，单资产历史查询成本可控；但 78,703 行（70.8%）与前一条同分记录快照完全相同，且部署已包含去重提交后仍新增了 1,083 条重复快照。根因不是 Upsert 缺少 `IS DISTINCT FROM`，而是队列 / 人工反馈 / 合并路径直接改 `score_status` 而不写历史，下一次重算再改回 `current` 时把同一个业务快照追加一次（见 5.11）。保留 / 分区只能控制存量，必须先修状态写入。

**为什么优先分页裁剪而不是先加计数表**

- 当前任务的 5 个 LATERAL 本身并不慢（单任务指标在 µs 级），真正的放大是“4,782 个任务 × 每 5 秒 × 完整 DTO 序列化 + MB 级传输”。先分页 + 只算当前页可同时消除数据库循环、Go 序列化和浏览器解析三处成本。
- 预计算计数表 / 触发器维护计数会引入一致性、回填、写放大和迁移成本；只有在分页后实测仍出现 p95 超标时才值得做。
- 同理，不先加入 `pg_stat_statements` + 慢请求日志就直接批量加索引，会把调优变成试错。

### 5.9 索引评审

| 表 | 现有有效索引 | 结论 |
| --- | --- | --- |
| `tasks` | `idx_tasks_alive(created_at DESC) WHERE deleted_at IS NULL`、`idx_tasks_status`、`idx_tasks_pinned`、`idx_tasks_category` | 分页查询已能走 `idx_tasks_alive` / `idx_tasks_status`；不要为每个过滤字段单独加索引，先按实际 query 组合评估 |
| `exploration_nodes` | `idx_expnodes_part(exploration_id, kind)`、`idx_expnodes_frontier` | `GROUP BY kind,state` 已走 Bitmap Index Scan；候选 `idx_expnodes_running_intent` 仅在 EXPLAIN 显示堆过滤成为瓶颈时添加 |
| `activity` | `idx_act_latest(exploration_id, created_at DESC)`、`idx_act_result_usage(exploration_id) INCLUDE (...)`、`idx_act_node` 等 | 现有设计正确，保持 |
| `findings` | `idx_findings_task(task_id, created_at DESC)`、`idx_findings_status`、`idx_findings_report_state`、`idx_findings_time`、`idx_findings_asset_ids` GIN | 当前足够；数据增长后候选 `findings(task_id, severity)` 或筛选组合索引，以实测为准 |
| `asset_refs` | `idx_asset_refs_plane_local(plane, local_id)`、`idx_asset_refs_scope_plane_live` 等 | 谓词修复后 Hash Anti Join 已足够；候选部分索引 `idx_asset_refs_external_archived` 仅在大规模归档时添加 |
| `assets` | 共 35 个索引 / 16 MB。`idx_av2_task_ids` GIN 占 13 MB；另有 technologies、c_segment、canonical_key、bound_domains、country_code 等索引 | 先建立固定窗口 delta；映射每个索引的实际查询与写入成本。若任务关联读取迁到 `task_asset_links/refs`，优先评估是否还需要 `$1 = ANY(task_ids)` 的 GIN。**不得凭重启后的 0 scan 直接删除** |
| `task_asset_links` / `task_asset_refs` | 两表各 254,633 行，按 task_id / asset_id 查询的复合索引 | 与 5.11 的三处关联治理一起评估；先确定唯一权威模型，再决定哪些兼容索引可下线 |
| `settings` | PK(`key`) | 96 行小表，不需要新索引；优化方向是批量查询 / 缓存，不是索引 |
| `risk_intel_cves` | `risk_intel_cves_pkey`、`idx_risk_intel_disclosed`、`idx_risk_intel_kev`、`idx_risk_intel_assets` GIN 等 | 先定位 Seq Scan 调用方；不盲目新增 |

**索引规范**

- 新增索引前必须给出 `EXPLAIN (ANALYZE, BUFFERS)` 前后对比、索引大小、写入频率评估。
- 生产环境用 `CREATE INDEX CONCURRENTLY`，避免锁写。
- 不使用 `CREATE INDEX` 一次加十几个；每轮只处理一个确认的热点。
- 索引删除同样要有证据：部署后显式记录时间，连续至少一个完整业务周期（建议 24 小时）观察 `pg_stat_user_indexes.idx_scan` 与写入耗时；排除外键 / 唯一约束所需索引和夜间低频但关键的查询后，再逐个 `DROP INDEX CONCURRENTLY`。
- `assets.task_ids` 的 GIN 占该表索引空间约 80%，是写入放大的首要候选，但它同时服务任务归属查询和删除 / 合并路径；必须先完成调用方清单和替代查询验证，不能把它当普通“未使用索引”删掉。

### 5.10 数据库参数、连接与临时文件

- 当前参数：`shared_buffers=128MB`、`work_mem=4MB`、`effective_cache_size=4GB`、`max_connections=100`；数据库 553 MB，内存 7.7 GiB，空闲时 19 个连接。当前缓存命中率 99.9%，先不改全局参数。
- `temp_files=43`、`temp_bytes≈202 MB`：说明有查询排序 / 聚合落盘；优先用 `pg_stat_statements` + `log_temp_files=0` 找出 SQL 再改（例如增加局部 CTE 裁剪、减少 `DISTINCT` / 大排序），不要直接把 `work_mem` 调大。
- 启用统计（需一次性重启 PostgreSQL，安排维护窗口）：

```sql
-- postgresql.conf / ALTER SYSTEM，然后重启
ALTER SYSTEM SET shared_preload_libraries = 'pg_stat_statements';
ALTER SYSTEM SET pg_stat_statements.track = 'top';
-- 重启后：
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;
-- 排障期间可临时：
ALTER SYSTEM SET log_min_duration_statement = '300ms';
ALTER SYSTEM SET log_temp_files = 0;
```

  扩展创建后先记录 `clock_timestamp()` 作为 T0，确认业务完成一次预热再运行 `SELECT pg_stat_reset()`；至少采集 1 小时后以 T0/T1 的 delta 对比，不直接比较容器重启后的累计值。采集记录必须带部署 revision（本轮数据来自 `c2ea4ae`），否则会把旧版本问题算到新版本上。
  然后按 `total_exec_time / calls / mean_exec_time` 排序，聚焦调用量大且单次不低的查询（如 `TaskListMetricsAll`、`settings`、资产聚合、认证 JOIN、评分状态更新），不要只看单次最慢的批处理 SQL。
- 连接池：当前 14 个 idle + 1 active，远低于 `max_connections=100`，空闲时不需要调整 `maxOpenConns=32`。但池上限只是保护，不是取消机制：热路径的无 context 查询在客户端超时后仍继续占用连接，可能把 32 个槽位排满。先给认证、任务列表 / 详情、发现、资产、设置等高频读路径传 `r.Context()` 或 query timeout；SSE 仅短查询传 context。再记录 `sql.DB.Stats()` 的 `WaitCount / WaitDuration / MaxOpenConnections / InUse`，并结合 `pg_stat_activity` 的 active / idle in transaction 长事务判断是否需要调整池。

开启后可定期运行以下 SQL 定位真正的高频热点（示例，按需调整窗口）：

```sql
-- 1) 总耗时 / 调用次数 / 平均耗时 Top 20
SELECT calls, round(total_exec_time::numeric, 1) AS total_ms,
       round(mean_exec_time::numeric, 2) AS mean_ms,
       round(total_exec_time / NULLIF(calls, 0), 2) AS per_call_ms,
       rows, left(query, 140) AS query
FROM pg_stat_statements
WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
ORDER BY total_exec_time DESC
LIMIT 20;

-- 2) 顺序扫描放大（调用多、每调用读取行多）
SELECT relname, seq_scan, seq_tup_read,
       round(seq_tup_read::numeric / NULLIF(seq_scan, 0), 1) AS rows_per_scan
FROM pg_stat_user_tables
ORDER BY seq_tup_read DESC
LIMIT 20;

-- 3) 临时文件来源
SELECT calls, round(temp_blks_written * current_setting('block_size')::bigint / 1048576.0, 1) AS temp_mb,
       left(query, 140) AS query
FROM pg_stat_statements
WHERE temp_blks_written > 0
ORDER BY temp_blks_written DESC
LIMIT 20;
```

观测原则：

- 调用次数高 × 单次成本中等的查询（如轮询接口）通常比偶发的一次性慢查询更值得先修；
- `shared_blks_read` / `shared_blks_hit` 异常大说明做了不必要的宽表 / 全表读取，优先裁剪查询范围；
- 只有确认是 `work_mem` 不足导致的小型排序落盘，才对该会话 / 查询调大 `work_mem`（`SET LOCAL work_mem`）；不要全局盲目调大。
- 不使用未 reset 的累计值下结论：`stats_reset` 为空但容器重启后计数从零开始是当前实际现象；`n_live_tup` 滞后、索引 0 scan、短时间样本都不足以单独证明“未使用 / 空表 / 可删除”。
- 方法统一为：固定窗口 delta + 调用次数 / 单次真实耗时 / buffers / 临时文件 / 响应体大小 + 部署 revision；优化前后在同规模数据与同一观察时长下比较。

### 5.11 数据治理与维护

1. **三张业务表的容量核查（纠正“空表膨胀 114 MB”的早期误判）**：经 `COUNT(*)` 与 `pg_class` 复核：
   - `task_asset_links`：254,633 行，总 62 MB（heap 35 MB + 索引 27 MB），覆盖 1,407 个任务、1,698 个资产，PK `(task_id, asset_id)` 无重复；
   - `task_asset_refs`：254,633 行，总 35 MB（heap 19 MB + 索引 16 MB），PK `(task_id, asset_ref_id, role)` 无重复；
   - `side_question_sessions`：106 行（106 个不同 `session_key`，每会话 1 行），总 17 MB，其中 heap 16 KB + 索引 80 KB，其余几乎全部在 TOAST；`snapshot` JSONB 平均约 134 KB/行、最大约 271 KB，是真实会话快照。

   结论：三张表都是**活跃业务数据**，不是空表膨胀。`pg_stat_user_tables.n_live_tup = 0` 只是统计信息滞后（实际 `COUNT(*)` 为 25 万 / 106）。**不要对它们执行 `TRUNCATE` 或把 `VACUUM FULL` 当“清理”动作**（`VACUUM FULL` 只会重写/压缩，不会删除 25 万行业务数据，还会持 `ACCESS EXCLUSIVE` 锁）。`task_asset_links/refs` 每任务约 180 条资产关联，若确实需要降低关联规模，应作为独立的“任务-资产关联保留/归档策略”评估；`side_question_sessions` 每会话只有 1 行，17 MB 来自单行快照过大，若要降低占用需限制/裁剪快照内容，而不是清理表。
2. **评分历史重复快照的根因（不能只做 retention）**：`asset_entry_score_history` 现有 111,159 行 / 约 189 MB，78,703 行（70.8%）与前一条同一 `score_id` 的 `snapshot_json` 完全相同。部署镜像 `c2ea4ae` 已包含 `UpsertAssetEntryScore` 的 `IS DISTINCT FROM` 去重，仍新增 1,083 条重复，因此问题不在“旧版没部署”。
   - 代码里存在绕过历史的直接状态写入：`ClaimAssetScoreRecomputeJobs` 把所有待重算分数改为 `recompute_pending`（`db/asset_priority_queue.go:203`）；人工业务影响 / 合并等路径改为 `stale` 或 `recompute_pending`（`db/asset_priority.go:538`、`:649`、`db/asset_merge.go:1399`）；失败路径改为 `error`（`db/asset_priority_queue.go:269`）。
   - 下一次重算时 Upsert 把状态改回 `current`，数据库判断“有变化”并追加一条历史；但历史快照中的业务内容与更早那条 `current` 完全一样，于是产生相邻重复。`action_new_evidence` 与 `asset_profile` 两类触发占复核后重复的大多数。
   - 正确修复顺序：先决定 `score_status` 的语义——它是**可重算的派生分数字段**，还是必须完整审计的状态机。若只是任务运行状态，把 `pending / error` 移到队列 / 独立 `score_recompute_state` 表，不要污染 `asset_entry_scores`；`stale` 也应作为独立 freshness 标记或通过统一的 `Transition...` 接口写入。若必须进入历史，则所有状态变更必须走同一个带 `trigger_reason` 的写函数，禁止散落的直接 `UPDATE`，并明确一次“人工置 stale → 重算 current”应记录几条事件。
   - 增加回归测试：同分重复重算 0 条历史；入队 / claim / 完成不产生业务快照历史；人工置 stale 后重算按约定的语义只追加可解释状态；并发重算不产生重复；合并 / 失败路径不绕过审计。
   - 根因上线后连续 24 小时用 `lag(snapshot_json)` 检查新增重复为 0，再处理存量与长期格式：历史表是 append-only，不能直接 `DELETE` 78,703 行；先设计新的压缩 / 去重表或归档迁移（content hash + 引用、增量 diff、或旧表只读归档），再制定例如 180 天的保留 / 分区方案。不要把“删触发器”当清理手段。
3. **侧边问答快照的读取放大**：历史会话不在内存 latest 中时，`SideSnapshot` 为拿 `captured_at / model` 会执行 `SELECT snapshot` 并反序列化 134 KB JSONB；history 每 2 秒调用一次时，TOAST 读取和 JSON 解码完全浪费。历史列表只查轻量元数据（把 `snapshot_at/model/available_reason` 落到独立列或内存索引），完整快照只在真正开始一次侧边问答 / SSE 重建上下文时读；同时按 4.3 降低 history 兜底频率。
4. **任务-资产关联的三处表示**：`assets.task_ids` 数组、`task_asset_links`、`task_asset_refs` 各保存同一批关联，`sync_task_asset_links` 与 `trg_task_asset_links_ref` 触发器在写入时同步镜像。两表各 25 万行、`idx_av2_task_ids` GIN 13 MB，且每次任务 fan-out 要改数组、GIN 和两张关联表。
   - 先做读写清单：哪些 API / SQL 读 `task_ids`、哪些读 `task_asset_links`、哪些读 `task_asset_refs`，哪些只做兼容；测量创建任务与关联资产时的触发器耗时、锁等待和死元组。
   - 目标模型应只有一个权威关联（倾向 plane-aware 的 `task_asset_refs`；兼容期用视图或单向同步给旧读路径），不要长期三写。迁移步骤：先建立双读校验和回填，再切读，最后停写旧镜像并单独评估删除表 / GIN；每一步都要有可回滚方案。
   - 在治理完成前不做 `TRUNCATE` / `DROP TABLE`，但必须把三写及其索引成本列为后续迭代项，不能仅“观察增长”。
5. **风险表 retention 已有模块**（`db/risk_review_retention.go`）：确认调度器启用并观察 `risk_review_suggestions` / `risk_verification_requests` 的清理效果；`risk_review_suggestions` 现有 5,398 dead tuples，依赖 autovacuum。
6. **统计信息**：大批量导入（资产、CVE、风险匹配）后执行 `ANALYZE`（已有 autovacuum，但低峰期可手动 `ANALYZE assets; ANALYZE findings;`），确保谓词变更后行数估算准确。
7. **备份 / 磁盘**：数据库 553 MB（复核时 556 MB），`data` 目录约 13 GB；清理 Docker 缓存前先确认备份任务（`scripts/backup.sh`）正常。

### 5.12 数据库专项实施顺序与验收

**数据库 / 接口性能预算（建议作为后续回归闸门）**

| 接口 / 查询 | 测试规模 | 目标 |
| --- | --- | ---: |
| `GET /api/tasks?page=1&limit=20` | 约 4,800 条任务 | p95 < 100 ms，响应体 < 200 KB，不随历史任务数线性增长 |
| `GET /api/tasks/summary` | 同上 | p95 < 30 ms，响应 KB 级，SQL 条数固定（不随任务数增长） |
| `GET /api/tasks/{id}` | 1,517 条关联资产的最大任务 | p95 < 100 ms，响应 < 50 KB，不再返回全量 `asset_refs` |
| `GET /api/stats?scope=task`（单任务） | 任意节点数 | p95 < 20 ms，不读取 payload、不查 traffic / assets；节点 1,000+ 时仍稳定 |
| 普通 API 认证 | 单个有效会话 | 每请求 ≤ 1 条认证 SQL（缓存命中 0 条） |
| SSE activity 回放 500 条 | 单个有效会话 | 认证 SQL ≤ 1 条 + 周期重验，不随回放记录数增长 |
| `sql.DB.Stats()` | 正常 / 并发轮询 | `WaitCount` 不持续增长，`WaitDuration` 不出现秒级排队 |
| `GET /api/settings` | 96 行 settings | p95 < 10 ms，SQL ≤ 1 条（缓存命中 0 条） |
| `GET /api/assets/counts` | 1,786 条资产 | p95 < 10 ms（缓存命中 < 1 ms），buffers < 500 |
| `GET /api/assets/overview` | 同上 | 未缓存 p95 < 50 ms；缓存命中 < 2 ms |
| `GET /api/findings?page=1&limit=20` | 36 条（当前） | p95 < 100 ms；数据 10 万级时重新评估索引 / 游标 |
| `GET /api/findings?view=compact&limit=8`（或摘要附带） | 36 条（当前） | 不解析资产 / case，p95 < 20 ms |
| 首页整轮轮询（全部请求并发） | 测试库规模 | 单轮请求数下降 ≥ 30%，任务相关响应体下降 ≥ 90% |

**查询 / 索引评审规范（写入 PR 检查项）**

- 列表接口必须显式限制返回行数（默认 limit + 硬上限）；新增无上限列表接口需要说明理由。
- 计数 / 汇总查询不得读取宽列（`payload`、报告正文、响应体等）；先过滤 / 分页，再做聚合。
- 对 NOT NULL 列（如 `assets.quality`）不得再写 `COALESCE(col, default) = value`；这会让统计信息失效并改变执行计划。
- 同一请求内同一张表的 N 次单键查询改批量 `ANY($1)`；同一请求多次读取同一配置改用请求级缓存。
- 请求级读查询必须传 `r.Context()` 或 query timeout；前台高频 API 禁止再新增无 context 的 `Query / QueryRow`。
- 长连接鉴权不得按事件、回放行或渲染 tick 查库；只在握手和周期重验时执行。
- 返回 DTO 前检查每个字段是否有消费者；任务详情等轮询接口禁止附带无上限数组。
- 新索引必须回答三个问题：哪个查询、当前执行计划为什么差、加索引后 `EXPLAIN (ANALYZE, BUFFERS)` 的前后差异；并评估写放大。
- 索引条件与查询 `WHERE` / 部分索引谓词保持一致；生产使用 `CREATE INDEX CONCURRENTLY`。
- 每次 SQL 改写都保留前后 `EXPLAIN` 输出（可贴在 PR 描述或本文件附录 A）。
- 性能优化提交单独提交，混入行为变更时拆分为独立 commit，便于回滚和对比。

**顺序**

1. `settingsPayload` 批量读取 + 首页 settings 降频；`/api/stats` 加 `scope` 并改 `GROUP BY kind,state`（低风险，先验证）。
2. 认证合并 `GetSessionPrincipal`，SSE 改握手 + 周期校验；先消除每请求 / 每事件的二次查询。
3. 任务列表分页 + `TaskListMetricsByTasks` + 首页摘要；任务详情 `asset_refs` 改摘要 + 懒加载（最大收益，需前端配合）。
4. 资产查询移除 `COALESCE(quality,'ok')` + 加 15–30 秒缓存（先 hot paths：CountsByType、Overview、Facets、Health）。
5. 全站轮询预算落地：首页发现摘要、导出 Provider / 侧栏角标、侧边问答元数据、终态停止；请求超时 + `allSettled` 保留旧数据。
6. 高频读路径补 `QueryContext` / timeout，接入 `sql.DB.Stats()` 与慢请求日志。
7. 开启 `pg_stat_statements`，显式 reset 后固定窗口观察至少 24 小时，再决定：
   - 是否需要 `idx_findings_task_severity`、`idx_asset_refs_external_archived` 等候选索引；
   - `assets` 35 个索引与 `idx_av2_task_ids` 的真实访问 / 写放大，以及任务-资产三处关联的收敛方案；
   - risk / calendar 查询是否需要缓存或预聚合；
   - 临时文件来源与 `work_mem` 是否需要局部调整。
8. 先修评分状态写入根因，验证新增重复为 0 达 24 小时，再设计历史压缩 / 归档 / 保留策略；最后执行 Docker 安全清理（见 6.2，不使用无条件的 `-af`）。

**验收（DB 专项）**

- `EXPLAIN (ANALYZE, BUFFERS)` 与基线对比有记录；所有改写不改变接口返回字段与排序（除明确的性能优化项）；分页前后 `{tasks,active}` 旧形状仍可用，任务页各过滤 / 排序组合逐页结果与改造前一致；首页 `total`、`by_status`、`recent` 与现 UI 一致（`recent` 仍按 last activity，而非 created/id）。
- 任务列表第一页 `< 100 ms`、响应体 `< 200 KB`；全量任务数从 1 万增长到 10 万时，首页任务摘要耗时基本不变。
- 最大关联任务（1,517 条引用）详情响应 < 50 KB，5 秒轮询无完整 `asset_refs`；`/api/stats?scope=task` 不再读取 `payload`、不查 traffic / assets；单任务 404 节点 ≤ 1 ms。
- 普通 API 每请求认证 SQL ≤ 1 条；500 条 activity 回放认证 SQL ≤ 1 条 + 周期重验；长连接事件数增长不线性增加查询。
- 连接池无持续 `WaitCount` 增长；客户端主动取消后，`pg_stat_activity` 中的对应查询在短时间内消失（长连接本身除外）。
- `/api/settings` 单次请求 SQL 数从约 27–28 条降到 1 条（批量；缓存命中时 0 条），首页不再每 5 秒请求；`pg_stat_statements` 中 `settings` 的 calls 明显下降并能解释剩余来源。
- 资产计数查询 `< 1 ms`（1,786 条资产）且 buffers 显著低于 5,626；缓存命中后进一步下降。
- `pg_stat_statements` 中不再有由轮询引起的百万级 seq_scan；`temp_bytes` 的来源可解释；新增索引全部有前后对比。
- 评分历史新增记录中相邻重复快照为 0，根因修复验证前不把 `VACUUM`、保留策略或分区当作重复治理手段；`assets` 索引变更都有固定窗口证据。
- 所有改写通过现有关键测试：`go test ./db ./server ./intercept`（Kali Go 环境）+ 前端 `npx tsc --noEmit`、Biome、`next build`。

## 6. 可观测性与部署资源

### 6.1 应用慢请求日志

- 目前没有按路由记录请求耗时；建议在 HTTP 中间件加“慢请求日志”：`method/path/status/duration_ms/response_bytes/request_id`，阈值 500 ms（可配置），SSE / 下载 / 导出单独标记。
- 或使用现有 `server_logs` 表（`level/tag/text`）写入慢请求摘要，避免日志爆炸；与 `pg_stat_statements` 配合定位前端轮询放大的接口。
- 前端可在开发/诊断模式记录长任务（>200 ms 的轮询处理、JSON 解析）到 console，不采集用户数据、不上报。
- 认证路径额外记录（限频 / 聚合）：每请求认证 SQL 数、SSE 握手与周期重验次数、回放条数、关闭原因；避免把 token 或用户敏感字段写入日志。
- 数据库每 30–60 秒采集一次 `sql.DB.Stats()`（`OpenConnections / InUse / Idle / WaitCount / WaitDuration`）与 `pg_stat_activity` 中超过阈值的查询摘要，指标落到现有日志即可，不新增监控系统。
- `pg_stat_statements` 报表固定记录 `captured_at / revision / 窗口长度`，并同时保留调用次数与总耗时；否则单独的慢查询排行会漏掉高频小查询。

### 6.2 Docker 磁盘清理

实测根分区 197 GB 已用 153 GB（82%），其中：

- 镜像 172 个，总 35.5 GB，33.8 GB 可回收；
- 构建缓存 27.7 GB（全部可回收）；
- 卷 107 个，总 15.33 GB，7.7 GB 可回收；
- 容器 13 个（9 running）。

**不要**把 `docker image prune -af` / `docker builder prune -af` 无条件写进 `scripts/update.sh` 或 `scripts/deploy-kali.ps1`：

- `-a` 会删除**所有**未被容器引用的镜像，不只是 `<none>` 悬空镜像；手工保留的回滚镜像、其它项目的旧镜像都会被删；
- `builder prune -af` 会清空全部构建缓存，之后每次构建都全量重来（更慢，且依赖网络重新下载）。

建议：

```bash
docker system df
docker image prune -f            # 仅清理 dangling（<none>）镜像，安全
docker builder prune -f --filter "until=168h"   # 按需保留近 7 天构建缓存，语法先在目标 Docker 版本确认
```

- `docker image prune -af` / `docker builder prune -af` 仅作为**人工维护**命令：先 `docker image ls` 列出候选项，确认需要保留的回滚镜像（必要时先 `docker tag` 固定），再执行；
- 卷清理必须人工确认（`docker volume ls` 核对未被引用的卷），部署脚本禁止自动 `docker volume prune`；
- 保留 `deploy-kali.ps1:47` 已有的“可用空间 < 8 GiB 时拒绝构建并提示清理”检查，并可增加根分区 > 85% 告警；
- 上述 33.8 GB 镜像 / 27.7 GB 构建缓存 / 7.7 GB 卷是审计时点（复核时未变）的快照，执行前重新 `docker system df`。

### 6.3 其它部署资源

- `data` 目录当前约 13 GB，`scripts/backup.sh` / 任务归档存储应纳入监控；
- 当前 `docker-compose.yml` 已有日志轮转（10 MB × 3），保持；
- 4 核 7.7 GiB 对当前单面板 + 扫描节点足够；如果后续并发任务/扫描节点增加，优先解决数据库轮询放大后再评估扩容。

## 7. 总实施顺序与边界

### 7.1 实施顺序

1. **第一批（直接改善卡顿与 DB 放大）**
   - `settingsPayload` 批量读取；`/api/stats` 聚合化 + `scope` 裁剪全局 traffic / assets 副作用；
   - 认证合并单条 session+user 查询；SSE 改握手鉴权 + 周期重验，去掉逐事件 / 逐回放鉴权；
   - 任务列表分页 + task metrics 只算当前页 + 首页任务摘要 + 选择器轻量接口；
   - 任务详情 `asset_refs` 摘要 + 全量懒加载；任务详情单轮询 + 终态停轮询；高频读路径传 context；
   - Worker `claimNext` 错误分类退避 + 终态协程退出。
2. **第二批（减少无谓流量）**
   - 首页删死轮询、发现摘要、settings 降频、usage 按需加载；导出 Provider / 侧栏角标 / 侧边问答元数据与可见性治理；
   - 请求默认超时 + `allSettled` + 保留旧数据 + 503 错误语义；
   - 资产查询去掉 `COALESCE(quality,'ok')` + 聚合缓存；
   - Token 图修正。
3. **第三批（观测与治理）**
   - 慢请求日志、`sql.DB.Stats()`、`pg_stat_statements` 固定窗口与 `log_temp_files` 分析；
   - 按实测评估候选索引、`assets` 35 个索引与任务-资产三处关联收敛；
   - 先修评分状态写入根因，验证新增重复为 0 后再设计压缩 / 归档 / 保留策略；
   - Docker 安全清理与磁盘告警（不做“空表回收”，见 5.11 纠正）。

### 7.2 总验收

- 首页 / 任务页 / 任务详情页在测试库（4,784 个历史任务）下不再出现明显主线程卡顿；Network 中轮询响应体显著下降（任务摘要 KB 级，任务页第一页 < 200 KB）。
- 最大关联任务详情 < 50 KB；`/api/stats?scope=task` 不查 traffic / assets；普通 API 每请求认证 SQL ≤ 1 条，500 条 SSE 回放不再逐条查库。
- 隐藏标签页不请求；接口失败不清空已显示数据；请求超时后能自动恢复。
- 完成 / 失败任务不再被 3–5 秒轮询，也不留下周期 UPDATE / 空转协程。
- `pg_stat_statements` 确认无 `settings` / `assets` / `tasks` / 认证的高频查询放大；数据库关键接口 p95 达标；连接池没有持续等待。
- 评分历史新增记录不再出现相邻重复快照；重复根因修复有回归测试与 24 小时观察证据。
- 不新增中间件、消息队列、Redis、独立服务；不改 Planner 状态机语义；不默认删除业务数据。

### 7.3 明确不做

- 不重写 Planner / Worker 状态机；不引入 Redis / 消息队列 / HA。
- 不做覆盖全页面的通用前端查询框架或通用缓存平台。
- 不为所有列表统一改 keyset 分页；只改已证实的热点（任务列表优先）。
- 不盲目新增索引；所有索引必须有执行计划前后对比。
- 不凭重启后的 0 scan 删索引，不直接绕开 append-only 触发器删除存量评分历史；先修重复写入根因。
- 不把任务-资产关联的三处存储当“先删表就解决”；先确定权威模型和迁移回滚。
- 不把 `work_mem` 等全局参数大幅调高来掩盖 SQL 问题。
- 预算 / 成本账本相关项暂不建设（公司使用专门 token 额度）。
- 不因为文件大就集中拆页面，只随功能修改顺手拆。

## 附录 A：实测记录（2026-12-29，测试库只读）

### A.1 环境与数据量

```text
主机: 4 vCPU / 7.7 GiB RAM / 根分区 197G 已用 153G (82%)
数据库: 553 MB（复核时 556 MB）
tasks: 4,784 条未删除（审计时点；复核时约 4,800），平均行 1,516 B，合计约 7.25 MB
exploration_nodes: 5,185 行
activity: 27,494 行 / 29 MB
findings: 36 行
assets: 1,786 行 / 22 MB
asset_refs: 1,786 行（external 1,786，archived 0）
risk_review_suggestions: 29,957 行 / 18 MB
risk_verification_requests: 17,803 行 / 6.6 MB
risk_intel_cves: 18,421 行 / 21 MB
asset_entry_score_history: 审计时 110,451 行 / 187 MB（遗漏专项复核时 111,159 行 / 约 189 MB）
task_asset_links: 254,633 行 / 62 MB（heap 35 MB + index 27 MB；真实业务数据）
task_asset_refs: 254,633 行 / 35 MB（heap 19 MB + index 16 MB；真实业务数据）
side_question_sessions: 106 行 / 17 MB（heap 16 KB + index 80 KB + TOAST ≈17 MB；快照合法数据）
```

> 口径说明：以上行数为 2026-12-29 审计快照，系统仍在写入；遗漏专项复核时 `tasks` 约 4,800、`asset_entry_score_history` 111,159 / 约 189 MB、数据库 556 MB。`pg_stat_user_tables.n_live_tup` 严重滞后：复核时 `task_asset_links` / `task_asset_refs` 的 `n_live_tup` 均为 0，但 `COUNT(*)` 各为 254,633；不得用 `n_live_tup` 判断空表。

### A.2 关键 SQL 对比

> 以下均为单次 `EXPLAIN (ANALYZE, BUFFERS)` 的实测值（非 p95 压测）。`settings` 批量查询样本为 6 个 key，不是 27–28 个 key；全量批量需实施时复测。

```text
# TaskListMetricsAll：全量（4,782 行）
Execution Time: 79.893 ms
Buffers: shared hit=117184 read=117
findings: Seq Scan × 4782 loops

# TaskListMetricsByTasks 等价：先分页 20 行
Execution Time: 0.648 ms
Buffers: shared hit=586 read=1
Index Scan idx_tasks_alive + Incremental Sort，仅回表 20 行

# 任务状态计数
SELECT status, count(*) FROM tasks WHERE deleted_at IS NULL GROUP BY status;
Execution Time: 0.759 ms / Buffers: shared hit=93 read=19

# /api/stats 等价：GROUP BY kind,state（exploration 1920，404 个节点）
Execution Time: 0.323 ms / Buffers: shared hit=119

# settings 批量查询
SELECT key,value FROM settings WHERE key = ANY($1);
Execution Time: 0.025 ms / Buffers: shared hit=2

# 资产类型计数
COALESCE(quality,'ok')='ok' + NOT EXISTS:
  Execution Time: 2.376 ms / Buffers: shared hit=5626 read=10
quality='ok' + NOT EXISTS:
  Execution Time: 0.637 ms / Buffers: shared hit=349
```

### A.3 PostgreSQL 统计（约 5.5 小时窗口）

```text
xact_commit=1,279,166 / xact_rollback=14,782 / deadlocks=0
blks_hit=53,264,726 / blks_read=50,819 / hit_pct=99.90%
temp_files=43 / temp_bytes=202,113,024
seq_scan / seq_tup_read 前端:
  assets                   17,966 / 31,769,546
  settings                282,682 / 27,137,472
  risk_intel_cves             835 / 15,381,535
```

复核时 `settings` 已增长到 `293,781 / 28,202,976`，与“每 5 秒轮询 + 单次约 27–28 条单键查询 + 其它请求内标志读取”的持续放大一致；具体占比待 `pg_stat_statements` 确认。

### A.4 复现命令

```bash
ssh kali
cd ~/Projects/Suncrow
docker compose exec -T postgres psql -U suncrow -d suncrow -P pager=off
```

进入 `psql` 后使用 `\timing on` 与 `EXPLAIN (ANALYZE, BUFFERS, TIMING) <SQL>;` 对比；所有测量均为只读查询，不修改线上数据。

### A.5 二轮 review 修订记录（2026-12-29）

| 原稿结论 | 复核结果 | 修订 |
| --- | --- | --- |
| `task_asset_links` / `task_asset_refs` / `side_question_sessions` 为空表膨胀共 114 MB | 实际分别 254,633 行 / 62 MB、254,633 行 / 35 MB、106 行 / 17 MB（TOAST 快照），均为真实业务数据；`n_live_tup=0` 是统计滞后 | 删除“空表回收 / TRUNCATE / VACUUM FULL”建议；改为增长观察，5.11 重写 |
| `settingsPayload()` 每次约 30 次查询；settings 28 万次扫描都来自它 | 逐项计数为 27–28 条（依并发开关）；`settings` 读取还来自其它轮询/请求路径，不能全部归因 | 摘要、5.2 热点表、D8、5.5 改为 27–28 条并拆分归因；补充分类批量 API、secret 解密与缓存失效边界 |
| 首页摘要返回 `{total, by_status, recent<=8}`、`GROUP BY status` 即可 | 首页 `recent` 实际取 5 条并按 last activity 排序，表格需要 9 个字段；`resolvedTaskStatus` 与 `tasks.status` 列不完全一致 | 3.1/5.3 补全字段、排序、pinned-first、company 过滤下推与非终态 Go 侧计数 |
| `/api/tasks` 直接返回 `{items,total,page,page_size,active}` | 现 `api.tasks()` 返回 `{tasks,active}`，4 处调用；任务页还依赖前端过滤/排序（含 duration/status 定制）与跨页多选 | 3.1 增加兼容策略、调用方迁移清单、过滤/排序下推范围与 duration 排序成本提示 |
| 全量替换 40 处 `COALESCE(quality,'ok')` | 非测试 Go 代码共 41 处：37 字面量谓词 + 2 参数化谓词 + 1 SELECT 输出列 + 1 CASE 比较；仅热点谓词需改 | 5.6 改为“只改热路径谓词”，逐类说明保留项 |
| 部署脚本执行 `docker image prune -af` + `docker builder prune -af` | `-a` 会删除所有未被容器引用的镜像（含回滚镜像）并清空全部构建缓存 | 6.2 改为默认仅 `docker image prune -f` + 按时间过滤构建缓存，`-af` 仅人工维护 |
| 首页用 `findingStats` + `limit=8` 即可替代 `findings` | 首页还需要 24h 新增数、最近 8 条渲染字段；分页 DTO 会解析资产/case 属额外开销；现状 >500 条会少算 | 5.7 拆为 stats（加 `last_24h`）+ 轻量 compact 最近 8 条，并注明总数口径修正 |

### A.6 遗漏专项 review（11 轮，2026-12-29）

目标不是重复确认前两轮结论，而是检查“原方案没有覆盖、但会让实施后仍卡 / 仍浪费 / 仍写错”的路径。以下均为代码与 Kali 测试库只读核实；数据库数值为复核时点动态值。

| 轮次 | 关注面 | 新增发现 / 根因 | 落点 |
| ---: | --- | --- | --- |
| 1 | 数据采样方法 | `pg_stat_statements` 未安装；容器重启后表 / 索引统计清零，当前大量 0 scan 不能当删除证据；`n_live_tup` 仍明显滞后 | 2.3、5.10、D22 |
| 2 | 任务详情 DTO | `getTask` 每 5 秒返回全量 `asset_refs`：平均 181、p95 180、最大 1,517 条；UI 只用是否存在非外网引用 + 最多 8 个徽标 | 3.4、D14 |
| 3 | `/api/stats` 副作用 | 任务计数之外还执行 SQLite traffic `COUNT(*)` 与全局 `CountsByType()`；三个前端调用方都不读这两个字段 | 3.2、5.4、D16 |
| 4 | 普通请求认证 | 每个 API 请求 `GetSession + GetUserByID` 两次查询，单首页约 146 请求/分钟即约 292 次认证查询/分钟 | 3.5、D15 |
| 5 | SSE 与长连接 | activity 回放 500 条逐条鉴权，最多 1,000 次额外查询/批；日志 1,000 行、access 2s、side question 250ms、shared browser 逐事件均放大；回放数量与查询数线性相关 | 3.5、D15 |
| 6 | 评分历史正确性 | 111,159 行 / 约 189 MB 中 78,703（70.8%）与前一条快照相同；已部署镜像仍新增 1,083 条。根因是 queue / stale / merge 直接改 `score_status` 绕过历史，重算回 `current` 时重复追加同样业务快照；只做 retention 无效 | 5.8、5.11、D17 |
| 7 | 关联与索引架构 | `task_ids` + `task_asset_links` + `task_asset_refs` 三处保存同一关联，双触发器镜像；两表各 254,633 行；`assets` 35 个索引 / 16 MB，`idx_av2_task_ids` 一个 GIN 占 13 MB | 5.9、5.11、D18、D19 |
| 8 | 查询取消与连接池 | 连接池上限 32，但热路径大量 `Query / QueryRow` 不传 context；客户端超时后数据库查询继续，连接可能排队耗尽；`sql.DB.Stats()` 等待指标未观测 | 4.2、5.10、D20 |
| 9 | 全站前端轮询 | 漏算了 `ExportJobsProvider`（20s / 2s）、侧栏两个角标（5s / 15s）、访问计数 30s、侧边问答 2s；后者虽然只返回元数据，历史会话在内存无 latest 时服务端仍读取并反序列化 134 KB TOAST snapshot | 4.3、5.11、D21 |
| 10 | 小表与统计陷阱 | `findings` 只有 36 行，却已有约 2.38 万次 Seq Scan；不能用“表小”代替调用方分析，也不能用 Seq Scan 字样直接加索引 | 5.7、D22 |
| 11 | 方案一致性 / 实施顺序 | 原 5.11 只写评分历史保留策略，遗漏“为什么持续写重复”；原 5.9 没审 `assets` 35 个索引；原验收没有认证查询数、SSE 回放查询数、最大任务详情响应、连接池等待；全部补入顺序与闸门 | 1、1.1、5.12、7、D17–D22 |

### A.7 落地后持续 review（第 13–42 轮，2026-12-29）

前 11 轮是“方案有没有漏”。本段是第一批落地提交之后，对**已改代码**逐条回归和补漏，目标是确认没有“修了热点、留下竞态 / 泄漏 / 行为回退”。全部结论均经 Kali 真实 PostgreSQL 临时库与前端构建验证。

| 轮次 | 关注面 | 结论 / 新发现 | 落点 |
| ---: | --- | --- | --- |
| 13 | SSE 日志 / 活动流逐事件鉴权 | `streamRevalidateDue` 先做内存 `pwdVersion` 判断再按 20 秒窗口查库；保留逐事件 JWT 解析是有意的（密码版本变化必须立即关流，测试依赖），高频事件上的重验已从每事件一次 DB 查询降为每 20 秒一次 | `server/principal.go`、`server/server.go`、`server/stream_auth_test.go` |
| 14 | 首页最近发现 compact 投影 | `ListFindingCompact` 与原 `ListFindingSummariesFiltered` 的 `where()/orderBy()`、任务描述口径一致；只投影 7 个字段，不再 hydrate 资产引用和流量绑定 | `db/findings.go`、`server/server.go` |
| 15 | 终态 runtime 回收竞态 | 修复“恢复为非终态 → 旧 runtime 清理 → 新 `Run` 看到旧 started 提前返回”的窄窗口：清理后复查状态，若非终态用父 context 重新 `Run(rt.parent, t)`；身份比较保证旧协程不会拆掉新注册 | `server/engine.go` |
| 16 | 新增 context 版本的资源释放 | 逐个核对 `rows.Close()/rows.Err()`，无泄漏；未改变错误语义 | `db/asset_facets.go`、`db/assets.go`、`db/asset_ref_links.go`、`db/task_archives.go`、`db/exploration.go` |
| 17 | 前端默认超时边界 | 默认 15s 仅覆盖无 signal 的短 GET；SSE 走 `sse.ts` 原生流式 fetch，不受影响；下载 / 导出 / 截图 / 报告 / traffic blob 走白名单豁免；`riskRead` 使用自己的 20s `withDeadline` | `web/src/lib/api-fetch.ts`、`web/src/lib/api.ts` |
| 18 | 仍绕过可见性治理的轮询 | 资产详情截图（5s）与自动补全（3s）、资产同步运行时（15s）、问题详情报告生成（2.5s）、页面监控（15s）、扫描节点注册等待（4s）、聊天桥状态轮询改为 `setVisibleInterval`；截图轮询在命中或达到上限时调用 stop | 资产 / 同步 / 问题 / 页面监控 / 扫描节点 / 聊天桥页面 |
| 19 | 首页轮询分组 | `Promise.allSettled` + 保留旧数据 + 可见性调度已覆盖 live / slow / ops；`interceptPending` 仍返回列表但首页只展示前三条 | `web/src/app/(main)/overview/page.tsx` |
| 20 | 任务详情终态轮询 | 终态任务此前仍保留 5 秒空转定时器（`load` 提前返回但 timer 继续）；改为 `taskTerminal` 变化即停轮询，`taskTerminalRef` 保证在途请求不覆盖终态 | `web/src/app/(main)/function/tasks/detail/page.tsx` |
| 21 | Overview Tab 轮询 | 仅激活 Tab 挂载（Radix 默认卸载非激活内容）；`terminal` 时停止 3 秒轮询；`taskCoverage` 独立失败不阻塞意图 / 发现 | `web/src/app/(main)/function/tasks/detail/_tabs/overview-tab.tsx` |
| 22 | 慢请求中间件与 SSE 兼容 | `statusWriter` 实现 `Flush` 与 `Unwrap`；`isStreamingRequest` 按 `Upgrade` / `Accept: text/event-stream` / `/stream` / `/events` 放行；全部 SSE 路由均匹配 | `server/observability.go` |
| 23 | 连接池观测 | `runDBStatsMonitor` 对 `pg` 为空的测试环境跳过；`pg_stat_activity` 查询带 3 秒超时且错误不致命 | `server/observability.go` |
| 24 | 终态回收状态来源 | `TaskStatus` 与 `lifecycleSnapshot` 都读同一把 `lifecycleMu` 下的 `Status`，视图一致，不会立即再次误回收 | `server/manager.go`、`server/engine.go` |
| 25 | Worker 错误退避 | `claimNextErr` 把 `ReadyFrontier` / `ClaimIntentToken` 错误完整上抛；`workerLoop` 800ms 起指数退避至 15s + 抖动，成功认领后复位；ctx 取消立即退出 | `server/engine.go` |
| 26 | 侧边问答元数据迁移 | `0179_side_session_meta.sql` 与 `schema.sql` 同步；旧库回填用 `COALESCE/NULLIF` 兼容空值；`sideSnapshotMeta` 优先内存索引，未命中只查 `snapshot_at/model` 两列，不读 TOAST；SSE 鉴权从 250ms tick 降为 20s heartbeat | `db/migrations/0179_side_session_meta.sql`、`db/side_questions.go`、`server/side_questions.go` |
| 27 | `/api/stats` 作用域 | `scope=status/task` 跳过 traffic 与资产计数；非法 scope 返回 400；全部前端调用方已传 scope，无“统计为空当 0”的误读路径 | `server/server.go` |
| 28 | 任务页乱序响应 / 去重 | `loadSeq` 只接受最后一次请求；`lastRef` 签名不变时不重渲染；切换筛选 / 分页的旧响应不会覆盖新页 | `web/src/app/(main)/function/tasks/page.tsx` |
| 29 | 进程内读缓存容量 | 原实现只在 `len>1024` 时清理过期项，但 TTL 内大量不同 query（如任意 `type` 值）仍可无限增长；改为清理后仍超过 1024 则整体重置，缓存仅作加速不保数据 | `server/query_cache.go` |
| 30 | 资产聚合缓存键 | 前端 `assetOverview/assetCounts/assetFacets` 不带时间戳 cache-buster；缓存键由 global data version + 身份 + query 组成 | `web/src/lib/api.ts`、`server/query_cache.go` |
| 31 | 方案条目对账 | 逐项核对 4.4 Token 图 `max(0, input − cache_read)`、5.5 `GetSettingsCtx` 批量读取、6.2 部署脚本只提示安全 prune；均已落地或按边界保留 | `overview/page.tsx`、`db/settings.go`、`scripts/deploy-kali.ps1` |
| 32 | 真实 PG 回归 | 临时库验证资产计数 / 概览 / 分面、发现分页与公司 / 资产过滤、任务归档阻塞、任务列表指标；新增 compact 发现与审批 `count_only` 契约测试 | `db/*_test.go`、`server/dashboard_poll_contract_test.go` |
| 33 | 发现列表 / 统计取消传播 | `ListFindingSummariesPageCtx`、`FindingStatsForFilterCtx` 覆盖 count、分页、严重度汇总、漏洞类 facet、任务下拉 4 条查询；server 处理函数传 `r.Context()` | `db/findings.go`、`server/server.go` |
| 34 | 扫描列表 / 统计取消传播与合并 | 新增 `ListScanJobsCtx / ScanJobProgressCtx / ScanJobNodesCtx / ListScanNodesCtx / ScanNodeStatsCtx`；`ScanNodeStats` 由 4 次顺序 count 合并为单条带子查询 SQL，节点页 5 秒轮询减少 3 次往返 | `db/scan_plane.go`、`db/scan_nodes.go`、`server/scan.go`、`server/scan_nodes_api.go` |
| 35 | settings 批量读取一致性 | `GetSettingsCtx` 一次 `key = ANY($1)` 并逐 key 解密；`settingsPayloadCtx` 用批量结果 + 内存值组装；未假设进程缓存一致（写路径可绕过 helper） | `db/settings.go`、`server/server.go` |
| 36 | 认证合并查询语义 | `GetSessionPrincipalCtx` 单条 session+user 查询后仍校验 subject 一致、session 活跃 / 未过期、用户未禁用；`TouchSession` 仍按 5 分钟节流（best effort） | `server/principal.go`、`db/users.go` |
| 37 | 审批角标索引 | `intercept_pending(status, created_at DESC)` 已存在，`count(*) WHERE status='pending'` 可走索引；`count_only=1` 不加载规则表也不映射 DTO | `db/intercept.go`、`server/intercept.go` |
| 38 | 发现索引 | 已有 `idx_findings_time(created_at DESC)`；compact 默认按时间倒序取 8 条，未在缺少 EXPLAIN 证据时新增部分索引 | `db/schema.sql`（不改） |
| 39 | 复核 Tab 与聊天页轮询 | 任务复核 Tab 原为 3 秒永久轮询发现列表：改为 15 秒可见性轮询，复核完成通过既有 `refreshVersion` 立即刷新；聊天页会话列表 2 秒 / 运行中消息 1 秒链式定时器改为 `setVisibleInterval`，`messagesPolled.running=false` 触发 effect 停止 | `retests-tab.tsx`、`chat/page.tsx`、`finding-retest-panel.tsx` |
| 40 | 其它定时器核查 | 任务页 1 秒时钟已受 `hasRunning` 条件约束；其余 `setInterval` 仅本地时钟（sessions 1.5s / broadcast 30s / llm 60s），不发请求；审批行详情 5 秒只在 pending/awaiting_result 时存在 | 对应页面 |
| 41 | 生命周期取舍确认 | 终态 runtime 被取消并从 `runtimes` 移除后，`Wait` 不再等待其已取消协程自然退出；这些协程已无新认领且由 ctx 立即取消，换取的是终态任务不再残留周期 goroutine | `server/engine.go` |
| 42 | 全量回归 | `go build ./...`、`go vet ./db ./server`、`go test ./...`（仅 `link.TestUpgradeAndYamuxHello` 为基线既有环境失败，与改动无关，单独复跑稳定复现）；PG 定向回归全过；`tsc`、Biome error 级、`next build`、前端 polling/deadline/i18n 单测全过 | 全仓库 |

**A.7 阶段结论**：方案内的 P0/P1 热路径与轮询治理已全部落地；本轮新增 21 个 context 版本、2 个契约测试，修正 6 类“可见性 / 终态 / 缓存 / 竞态”残留。未新增索引、未删除历史数据、未改 Planner 状态机语义。后续如果继续优化，仍按 5.9 / 5.11 的证据门槛推进（先建观察窗口，再决定关联表收敛与索引调整）。

### A.8 落地后持续 review（第 64–76 轮，2026-12-29）

本段继续检查“已落地优化是否引入新竞态、是否遗漏同一类调用方”。重点覆盖任务切换、SSE 回调身份、轮询回调返回值、导出分页和扫描节点请求取消。

| 轮次 | 关注面 | 结论 / 新发现 | 落点 |
| ---: | --- | --- | --- |
| 64 | 任务详情任务切换 | `taskTerminalRef` 只有布尔值：从终态任务切到非终态任务时，旧终态会先阻止新任务首次加载，且页面可能保留旧任务 DTO；改为按 task id 记录终态，并新增 `detailReset` 清空详情，保留全局 profiles | `web/.../tasks/detail/page.tsx`、`task-detail.reducer.ts`、新增 reducer 测试 |
| 65 | SSE 恢复与旧连接竞态 | 抽取 `openTaskStream` 后，旧 EventSource / 异步 LLM resolution 回调可能在切换任务或终态关闭后继续写状态；增加连接身份判断 `esRef.current === es`、`streamReadyRef`、task-id-aware 终态恢复条件，确保只在当前任务已 bootstrap 后重连 | `sessions-tab.tsx` |
| 66 | 轮询串行语义调用方 | `setVisibleInterval` 会 await Promise 防止重叠，但 15 处调用写成 `() => void load()`，实际把 Promise 丢弃；全部改为返回请求 Promise，慢请求期间不再叠发下一轮 | 任务 / 资产 / 发现 / Access / 侧边问答 / 审批 / 系统 LLM 页面 |
| 67 | 扫描节点部署弹窗 | `existingNodeIDs` 与内联 `onEnrolled` 随页面 5 秒轮询变化，导致等待注册的 effect 反复重启；且页面轮询先看到新节点后会把新节点并入基线造成永远匹配不到；改为发 token 时冻结基线，并用 ref 读取最新回调，effect 只依赖本次发 token 生命周期 | `scan/nodes/page.tsx` |
| 68 | 首页最近活动 | `ActivityLatest` 仍投影 `metadata` / `parts` 等大 JSONB；首页只用 worker / kind / tool / summary / time，改为轻量列投影并在 store 层限制 2000 行；补测试确认不泄漏重列 | `db/exploration.go`、`db/activity_page_test.go` |
| 69 | 扫描节点查询取消 | 节点页 5 秒轮询、节点详情 4 秒轮询仍调用无 context 的 `GetScanNode / ListScanNodeEvents / LatestScanNodeCommands / ListScanNodeCommands / ScanNodeWorkloads`；新增 Ctx 版本并贯通 `enrichScanNodes / enrichOneScanNode`，客户端断开后不继续占用连接 | `db/scan_nodes.go`、`db/scan_node_lifecycle.go`、`server/scan_node*_api.go` |
| 70 | 扫描观测 CSV 导出 | 导出每页都调用带 `COUNT(*)` 的查询，5 万行会重复约 100 次全量计数；拆出无 count 的 page 查询，第一页取一次 total，后续只取页；补 page 与完整查询一致性测试 | `db/scan_jobs.go`、`server/scan_jobs_api.go`、`db/scan_execution_test.go` |
| 71 | 扫描节点页渲染与 token 过期 | 节点 5 秒轮询每次 set 新数组导致整页重渲染；增加快照签名去重，同时保留 30 秒本地时钟刷新 token 过期状态，避免去重后 token 状态长期不更新 | `scan/nodes/page.tsx` |
| 72 | 扫描作业列表空闲轮询 | 详情已按 active 停止，但列表仍永久 5 秒；改为存在 queued / running / cancelling 作业时 5 秒，否则 15 秒 | `scan/jobs/page.tsx` |
| 73 | 任务引擎模式一致性 | `/api/stats` 与 `/api/tasks/{id}` 的 `taskEngineMode` 原来分别读取 `ActiveLLMCalls`，存在同一次响应内 `stalled` 与 `engine_mode` 使用不同快照的窄窗口；改为传入同一份 running / activeCalls / inFlight / last，避免重复读取 | `server/server.go` |
| 74 | 活动历史读取取消 | 会话 bootstrap / scroll-up 的 `CurrentMainSeg / ActivityMaxID / ActivityPage / ActivityPageForTerminalIntent / GetNodeWithSources` 仍未传 context；全部增加 Ctx 版本并接入 `r.Context()` | `db/exploration.go`、`server/server.go` |
| 75 | 阻塞意图批量重跑取消 | `BlockedIntentSnapshots / ReopenBlockedIntents` 增加 Ctx 并在 handler 传入请求 context；回滚仍走独立恢复路径，不因客户端断开而丢失回滚 | `db/exploration.go`、`server/server.go` |
| 76 | 全量回归 | Kali `go build ./...`、`go vet ./db ./server` 通过；真实 PostgreSQL 临时库 `go test ./db ./server -count=1` 全通过（db 约 500s、server 约 196s）；Windows `tsc --noEmit`、Biome error 级、polling 11/11 通过 | 全仓库 |

**A.8 阶段结论**：本轮新增的主要收益是防止“慢请求叠发 + 旧任务串状态”，并去掉导出逐页重复计数与最近活动大字段传输。未改数据库 schema，仅在已有 `0180` 迁移上保留扫描活跃租约索引。前端旧 `dashboard-page.reducer.test.mjs` 仍有 2 个与本次无关的 action 名漂移失败（测试使用 `liveLoaded / opsLoaded`，reducer 已是 `livePatched / opsPatched`），未在本批改动范围内修改。

### A.9 落地后持续 review（第 77–106 轮，2026-12-29）

本段接续 A.8，重点转向“工具组装/统计轮询的隐式数据库读”“列表请求取消”“并发缓存穿透”和“前端重复请求”。验证以 Kali 临时 worktree + 临时 PostgreSQL 库进行，不触碰部署库。

| 轮次 | 关注面 | 结论 / 新发现 | 落点 |
| ---: | --- | --- | --- |
| 77 | 工具组装设置读取 | `wireTools` 注册的两个开关钩子直接调用 `pg.GetBool`，每次工具 schema 组装/写入路径都会打 PostgreSQL；为 `Manager` 增加 `agentTrafficBinding` 内存镜像、`AgentTrafficBindingEnabled / SetAgentTrafficBindingEnabled`，新增 `wireToolsWithSettings` 由服务端传入 Manager 方法，保留 `wireTools` 原签名供测试使用 | `server/manager.go`、`server/assembly.go`、`server/server.go` |
| 78 | 设置读写一致性 | `toolBindFindingTraffic` 与 `settingsPayload` 改读内存镜像，`PUT /api/settings` 改走 setter；`finding_workflow_test` 清理与写路径同步改 setter；新增设置镜像回归测试，并验证 `wireTools` 相关旧测试仍走 DB 默认钩子全部通过 | `server/finding_workflow.go`、`server/finding_workflow_test.go`、`server/manager_traffic_binding_test.go` |
| 79 | 首页 5 秒状态轮询 | `/api/stats?scope=status` 仍会解析当前任务并执行 `StatsByKindStateCtx`；改为返回全局 `engine_mode / llm_configured` 后立即返回。新增单测：带 active task 的 Manager 下 `scope=status` 不触发任务统计，也不输出 `active_task / exploration` | `server/server.go`、`server/stats_status_scope_test.go` |
| 80 | 任务沙箱卡片初始化 | 初始同时 `load(false)` 与 `load(true)`，两个响应竞争写 `status`，旧响应可能覆盖带 stats 的结果；改为只请求带 stats 的超集 | `web/src/app/(main)/function/tasks/detail/_tabs/task-sandbox-card.tsx` |
| 81 | 系统沙箱页初始化 | 顺序 `await load(false); await load(true)` 首屏固定发两次请求；保留一次 `load(true)`，后续 8 秒可见性轮询不变 | `web/src/app/(main)/system/sandbox/page.tsx` |
| 82 | 资产筛选翻页请求 | 分页重置 effect 声明在列表 effect 之后：筛选变化时先按旧 page 发出一次请求，再被重置到 0 页发出第二次。把重置逻辑合入列表 effect，发现筛选变化且 page≠0 时先 dispatch 回 0 并直接 return，仅发一次请求；非数据 tab/其他 plane 的重置语义保持 | `web/src/app/(main)/function/assets/page.tsx` |
| 83 | 查询缓存并发 miss | `cachedJSONRead` 在 miss 时并发请求会各自执行 loader，热点概览/统计存在 stampede；改用 `singleflight.DoChan` 按最终 key 合并，flight 内二次检查缓存，失败不缓存可重试，等待方遵守自身 ctx 取消，共享 loader 使用去取消但 30 秒有界的 context；新增并发合并与错误重试单测 | `server/query_cache.go`、`server/server.go`、`server/query_cache_test.go` |
| 84 | 资产列表取消传播（DB） | 资产列表/计数仍使用无 context 的 `Query / QueryRow`；为按类型、公司、未归属、任务的 Sorted/Count、DSL 查询与计数、质量查询、`AttachAssetPriorities`、任务来源补水新增 Ctx 版本，旧方法保留为 `context.Background()` 兼容包装；`queryAssetList` 接收 ctx 并全部走 Ctx | `db/assets.go`、`db/asset_dsl.go`、`db/asset_quality_store.go`、`db/asset_priority.go`、`db/task_assets.go`、`server/assets.go` |
| 85 | 资产导出分页取消 | 导出构建器、旧 CSV/JSON 导出与 XLSX 导出都只依赖请求结束被动中断；在每个分页循环顶部检查 `ctx.Err()`，旧响应式导出在循环中检查 `r.Context()` 并中止，避免客户端离开后继续逐页扫描 | `server/assets.go`、`server/assets_export_builder.go`、`server/assets_xlsx.go`、`server/company_asset_export_builder.go` |
| 86 | 任务资产计数与质量报告 | `assetCounts?task_id=`、`/api/report` 的 `CountsByTypeForTask` 与 `/api/assets/quality` 的 `QualityReport` 仍未传 ctx；新增 `CountsByTypeForTaskCtx / QualityReportCtx` 并在 HTTP handler 传入 `r.Context()` | `db/assets.go`、`db/asset_quality_store.go`、`server/assets.go`、`server/server.go` |
| 87 | MCP 资产工具取消 | `mcpSearchAssets` 已传 ctx，`mcpAssetOverview` 仍调用无 ctx 的 `Overview`；两者改为接收 `mcpCallTool` 的 ctx 并分别走 `queryAssetList(ctx, …)` 与 `OverviewCtx`。其余按 id 的低频 MCP 查询暂不扩改 | `server/mcp_server.go` |
| 88 | 代理节点安装弹窗轮询 | 安装弹窗内节点详情每 4 秒永久轮询，节点已 online/draining/revoked 后无意义；依据 `liveNode.status` 在终态停止 interval，仅保留打开时一次即时刷新 | `web/src/app/(main)/proxy/nodes/page.tsx` |
| 89 | 扫描作业详情基线列表轮询 | 基线作业下拉每 30 秒永久刷新最多 200 条作业；保留首载，只在作业 active 时启动 30 秒可见性轮询，作业终态后自动停止 | `web/src/app/(main)/scan/jobs/detail/page.tsx` |
| 90 | 可见性轮询基础设施复核 | 复核 `setVisibleInterval`：隐藏页暂停、focus 立即刷新、`running` 防重叠、cleanup 清定时器并移除 `visibilitychange` 监听；结论正确，无需修改 | `web/src/lib/polling.ts` |
| 91 | 数据库连接池与 HTTP 超时 | 连接池 max open/idle 已按配置设置、30 分钟连接寿命、5 分钟空闲回收；HTTP `ReadHeaderTimeout=10s`、`ReadTimeout=30m`、`IdleTimeout=2m`，`WriteTimeout` 有意留空以支持 SSE 长连接，维持现状 | `db/db.go`、`cmd/suncrow/main.go` |
| 92 | `assets` 索引与 seq scan | 检查真实迁移后索引：已有 `(company_id,type)`、`(quality,type,last_seen)`、`(type,last_seen)`、`task_ids GIN`、tags/technologies/c_segment 等；累计 seq scan 平均每次约覆盖小表大部分行，规划器选顺序扫描合理，未凭计数盲加索引 | `db` schema / Kali `pg_indexes` |
| 93 | `risk_intel_cves` 索引与 seq scan | 已有主键、disclosed/kev/due 部分索引与 matched_assets/matched_companies GIN；seq scan 来自全量匹配/聚合，先不改索引，避免增加写入与维护成本 | `db/risk_calendar.go` / Kali `pg_indexes` |
| 94 | 导出任务 worker 复核 | 运行中导出每秒 `Get` 状态、每 15 秒 `Heartbeat`，取消在 1 秒内可见；goroutine 通过 done/ctx 有界退出，失败/成功写回用独立 context 防止任务悬挂。当前收益主要来自取消及时性，维持现状 | `server/export_jobs_worker.go` |
| 95 | 读取缓存键与容量复核 | cache key 含 namespace、全局 data version、用户身份与规范化 query；命中前校验过期；超过 1024 先清过期再整表重置；singleflight flight 内再次校验，避免并发写入覆盖较新值 | `server/query_cache.go` |
| 96 | 对话页轮询复核 | 运行中消息 1 秒、会话列表运行中 2 秒/空闲 5 秒，均走可见性轮询与 `inflight` 保护；空闲列表需要较快感知其他来源新会话，未强行降频 | `web/src/app/(main)/chat/page.tsx` |
| 97 | 扫描详情 diff 轮询 | 资产 diff 的 15 秒轮询仅在 `jobActive && baseJobID` 时启动；作业终态后停止，符合预期 | `web/src/app/(main)/scan/jobs/detail/page.tsx` |
| 98 | 扫描作业/节点列表轮询 | 作业列表 active 5 秒/空闲 15 秒；扫描节点 5 秒轮询用于心跳与租约可见性且有快照签名去重，不降频 | `web/src/app/(main)/scan/jobs/page.tsx`、`web/src/app/(main)/scan/nodes/page.tsx` |
| 99 | settings payload 键清理 | 将 `agent_traffic_binding` 从批量 DB 读取 keys 移除改用内存镜像，与 `traffic_capture` 一致；`boolValue` 仍被其它配置使用，构建确认无未用变量 | `server/server.go` |
| 100 | 资产质量与计数的轮询链路 | 资产页 10 秒可见性轮询的 `assetQuality / assetOverview / assetHealth / counts / facets` 全部已在缓存或 Ctx 路径上；本轮补齐 task counts 与 quality 后，未再发现该页无 ctx 列表查询 | `server/assets.go`、`db/asset_quality_store.go` |
| 101 | 报告与低频接口 | `/api/report` 的资产类型计数已补 Ctx；`ListAllByKind` 仍为无 Ctx 分页读取，但仅按需报告生成触发、不在轮询热路径，记录为后续可选优化不扩大本次改动 | `server/server.go`、`db/exploration.go` |
| 102 | 前端静态验证 | `npx tsc --noEmit` 通过；改动文件 Biome 无 error（仅既有 warning/info）；`npm run test:polling` 11/11、assets reducer 测试 6/6 通过；`NEXT_EXPORT=1 next build` 通过 | 前端全量 |
| 103 | Go 构建与静态检查 | Kali 临时 worktree `gofmt -w`、`go build ./...`、`go vet ./db ./server` 通过；`golang.org/x/sync` 已在 go.mod 直依赖，无需改依赖 | 全仓库 Go |
| 104 | Go 真实 PG 定向回归 | 新增缓存 singleflight/错误重试、`scope=status` 轻量、设置内存镜像测试全过；finding workflow 3 项、tool 绑定/迁移 11 项、资产列表/质量/XLSX/健康/导出/未归属 API 与 db 资产分页/排序/新鲜度/优先级测试全部通过 | `server`、`db` 定向测试 |
| 105 | 无 schema 变更与测试库隔离 | 本批未新增迁移；Go 测试通过 `SuffixTestDatabase` 使用临时库后缀（`<临时库>_db/_server`），未连接部署库；验证后清理临时数据库与 worktree，保持部署数据不动 | 验证环境 |
| 106 | 阶段总检 | 本批修复集中在“热路径隐式 DB 读、无取消查询、重复请求、轮询不收敛、缓存并发穿透”五类；未改业务状态机与数据库结构。仍保留：dashboard 旧 reducer 测试 action 漂移（既有、非本批）、报告 `ListAllByKind` 无 ctx、部分低频 MCP 查询无 ctx、导出 worker 1 秒状态查询，均属可观测的后续低成本优化项 | 全仓库 |

**A.9 阶段结论**：本轮新增的主要收益是去掉工具组装与首页状态轮询的隐式数据库读，补齐资产列表/导出/计数链路的取消传播，合并缓存并发穿透，并把沙箱、代理节点安装弹窗与扫描详情等前端重复/永久轮询收敛为单次或终态停止。Go 定向回归与前端构建均通过；无数据库 schema 变更，部署后即可生效。

### A.10 落地后持续 review（第 107–136 轮，2026-12-29）

本段继续检查热路径读取的取消传播、批量查询语义、前端轮询竞态与验证环境隔离；所有结论均以当前代码和 Kali 临时 worktree / 临时 PostgreSQL 测试库核实，未触碰部署库。

| 轮次 | 关注面 | 结论 / 新发现 | 落点 |
| ---: | --- | --- | --- |
| 107 | 审批 / 拦截规则查询取消 | 为 `ListInterceptRules / ListPendingIntercepts / ListAllIntercepts / ListTaskIntercepts` 及分页版本补齐 context 包装，HTTP handler 传入 `r.Context()`；逐项检查 `rows.Close / rows.Err`，旧无 ctx 方法保留为兼容包装 | `db/intercept.go`、`server/intercept.go` |
| 108 | `/api/intercept/pending` 过滤契约 | 支持 `task_id` 与 `limit`（1–200，越界 400），带 limit 时返回匹配过滤条件的 `total`；空 task / 无 limit 保持原行为；新增服务端契约测试覆盖任务过滤、分页总数、非法 limit 与 count_only 过滤 | `server/intercept.go`、`server/dashboard_poll_contract_test.go` |
| 109 | 首页审批载荷收敛 | 首页由全量 `interceptPending()` 改为 `limit=3` 的轻量请求，并用服务端 `total` 显示完整待处理数量；reducer 补 `pendingTotal` 默认值与测试，修正旧测试 action 名 `liveLoaded / opsLoaded` 漂移 | `web/src/app/(main)/overview/page.tsx`、`dashboard-page.reducer.ts`、`dashboard-page.reducer.test.mjs` |
| 110 | 侧栏代理待处理角标 | 不再每次调用聚合全量节点的 `proxySummary()`，改为 `proxyNodes({status:'pending', limit:1})`；核对 `ProxyNodeStore.Count` 复用同一 filter（含 status），确认 `total` 是 pending 总数而非返回页大小 | `web/src/app/(main)/_components/sidebar/nav-main.tsx`、`db/proxy_nodes.go` |
| 111 | 公司列表 scope 批量读取 | `ListCompaniesCtx` 用一次 `company_scope WHERE company_id = ANY(...)` 替换逐企业 `GetScope`；核对 `ORDER BY company_id, id` 与旧排序一致，空列表提前返回，并显式关闭主游标后再发后续查询 | `db/companies.go`、`server/assets.go` |
| 112 | 公司 logo 批量读取 | 用固定查询批量解析 uploaded / auto favicon / 已批准域名 fallback；逐项对照 `AutoCompanyLogoURL` 的优先级（root_domain、favicon 优先、id 次序、scope 兜底）与 `applyCompanyLogo` 的 source 语义，保持兼容 | `db/company_logos.go`、`db/company_list_context_test.go` |
| 113 | Proxy Coverage 批量聚合 | 将逐企业 `ProbeScope / coverageNodes / coverageReachability` 改为一次授权快照、一次 company_scope、一次在线 tunnel 节点、一次 24h reachability 批量读取；核对多授权去重、空 scope 跳过、授权上限交集与 overreach 语义 | `db/proxy_reachability.go`、`db/proxy_coverage_batch_test.go` |
| 114 | Coverage 最新探测记录 | 同一节点多条 reachability 不再首条命中后跳过后续更新；排序固定为 `last_verified_at DESC, port ASC`，`ProbePort / LastVerifiedAt` 取最新探测；修正测试 SQL `$2` 同时推断 text 与 cidr 的 `42P08`，新增 8443 最新端口回归 | `db/proxy_reachability.go`、`db/proxy_coverage_batch_test.go` |
| 115 | 批量读取连接占用 | 发现 `Coverage` 的授权游标只用 `defer Close`，在后续批量查询期间继续占用连接；改为扫描结束后先 `Rows.Err + Close` 再发下一查询，错误路径仍由 defer 兜底 | `db/proxy_reachability.go` |
| 116 | 页面监控轮询拆分 | 首载 / 手动刷新调用 `loadAll`（公司 + 监控），15 秒可见性轮询只刷新监控列表；增加 `monitorSeq` 丢弃旧响应，`quiet` 轮询失败保留快照、不反复 toast；创建/修改/删除后走非静默刷新 | `web/src/app/(main)/scan/page-monitors/page.tsx` |
| 117 | 扫描作业列表 / 详情竞态 | 两处 `load` 增加请求序号保护：筛选、分页、基线或观测页切换时旧响应不得覆盖新状态；`loading` 仅由最新请求收尾，错误 toast 也不被旧请求触发 | `web/src/app/(main)/scan/jobs/page.tsx`、`scan/jobs/detail/page.tsx` |
| 118 | 扫描计划列表竞态 | 计划列表与内置维护计划改为 `Promise.allSettled` 并发读取；`loadSeq` 防旧响应覆盖，15 秒轮询传 `quiet` 避免后台错误刷屏，旧控制面缺少维护计划接口时不阻塞主列表 | `web/src/app/(main)/scan/schedules/page.tsx` |
| 119 | 任务归档列表竞态 | `TaskArchivesPanel` 增加 `loadSeq`，分页 / 搜索 / 状态筛选切换时旧响应不覆盖；恢复进度检查只在最新请求内应用，保留已选集合只收敛到当前可见项 | `web/src/app/(main)/function/tasks/page.tsx` |
| 120 | 任务列表轮询叠发与浮空 Promise | 任务列表 `load` 改为 async 并返回 Promise 给 `setVisibleInterval`，慢请求期间不叠加下一轮；所有事件刷新点显式 `void load()` 标明不等待，修复 Biome 报出的 10 处 `noFloatingPromises` | `web/src/app/(main)/function/tasks/page.tsx` |
| 121 | 首页 settings 轮询 | settings 读取改为 async 返回 Promise，避免慢请求时 60 秒轮询在上一请求未结束时重入；保留 `alive` 卸载保护和失败时沿用旧 settings | `web/src/app/(main)/overview/page.tsx` |
| 122 | LLM 用量 / 预算取消传播 | 增加 `TaskLLMSpendCtx`、`UsageByProfileDaysCtx`、`UsageByModelCtx`、`UsageByTaskCtx`、`UsageDailyCtx`、`llmProfilePricesCtx`、`applyCostCtx / applyDailyCostCtx`，归档聚合走 `ArchivedAggregateStatsCtx`；任务预算配置批量读取两项设置；对应 HTTP handler 传 `r.Context()` | `db/llm_usage.go`、`db/config.go`、`db/task_budget.go`、`db/task_archives_restore.go`、`db/task_archive_aggregate_stats.go`、`server/commands.go`、`server/llm_settings.go`、`server/task_budget.go` |
| 123 | LLM pool / 规则回归编译修复 | `ListProfilesCtx` 接入 profile 列表与 pool status；`llmPoolStatus` 增加 context 参数并更新全部 HTTP 调用点；修正 `checkRuleRegressionChange` 引用不存在的 `r.Context()` 编译错误，改为显式传入 handler context | `server/llmpool.go`、`server/server_mgmt.go`、`server/intercept.go` |
| 124 | 页面监控 / 扫描计划读取取消 | `ListPageMonitorsCtx`、`ListScanSchedulesCtx`、`ListScanMaintenanceSchedulesCtx` 增加取消传播；列表接口全部改走 Ctx 版本，旧方法保留兼容 | `db/page_monitors.go`、`db/scan_schedules.go`、`db/scan_maintenance.go`、`server/page_monitors_api.go`、`server/scan_schedules_api.go`、`server/scan_maintenance_api.go` |
| 125 | 聊天 / MCP / 回归样本读取取消 | `mcpListCompanies(ctx,...)`、`operatorIngestCompanies(r)`、`ingestCompaniesForActor(ctx,...)` 与 `regressionRuleExists(ctx,...)` 改走 `ListCompaniesCtx / ListInterceptRulesCtx`；检查跨文件签名调用点并更新所有调用方 | `server/mcp_server.go`、`server/conversations.go`、`server/mention_outbox.go`、`server/intercept_regressions.go` |
| 126 | 任务 / 流量 / 聊天桥剩余无 ctx 读取 | 补齐 `TaskListMetricsAllCtx` 与 `TaskArchiveBlockersCtx`；任务列表 duration 排序、非分页列表与归档阻塞查询改传 `r.Context()`；流量页 5 秒轮询的企业 host 读取改 `companyHosts(ctx, id)`；聊天桥 task metrics 使用 ctx 版本 | `db/exploration.go`、`db/task_archives.go`、`server/server.go`、`server/assets.go`、`server/chatbridge_commands.go` |
| 127 | `count_only` 与 `task_id` 一致性 | 发现 `count_only=1&task_id=` 仍忽略任务过滤而返回全局计数；统一为 `CountPendingInterceptsFilteredCtx(ctx, taskID)`，并在契约测试中断言指定任务计数为 2、不存在任务为 0 | `server/intercept.go`、`server/dashboard_poll_contract_test.go` |
| 128 | 取消 / 错误语义复核 | 逐个核对新增 Ctx 包装：旧无 ctx 方法仍用 `context.Background()` 兼容；取消错误透传而非吞掉；`TaskBudgetConfigForCtx` 设置读取错误显式返回 500；`llmPriceCurrencyCtx` 读取失败仍回退默认币种，行为边界与现状一致 | `db/*_context.go`、`server/*.go` |
| 129 | 前端静态错误检查 | `biome check --diagnostic-level=error` 初报 11 个 error（10 个任务页浮空 Promise、1 个 `api.ts` 格式问题）；逐项修复后改动文件 error 为 0，未批量改既有 warning / info（`useSortedClasses`、`noNestedTernary` 等） | 改动前端文件 |
| 130 | 前端类型与单测 | `npx tsc --noEmit` 通过；`npm run test:polling` 11/11、`npm run test:reducers` 170/170 通过（含修复后的 dashboard reducer 断言） | 前端全量 |
| 131 | Go 格式化与静态检查 | Kali 临时 worktree `gofmt` 后 `go build ./...` 与 `go vet ./db ./server` 通过；新增 `context` import 后无编译遗漏 | 全仓库 Go |
| 132 | 真实 PostgreSQL 定向回归 | 清理历史状态不一致的临时测试库 `suncrow_db / suncrow_server` 后重建并复跑：企业批量 scope/logo、覆盖批量与最新端口、page monitor / scan schedule / intercept / hot read 取消全部通过；部署库 `suncrow` 未触碰 | `db`、`server` 临时测试库 |
| 133 | 关联回归与扩展覆盖 | `TestCompanyLogoOverridesAndAutoFallback`、`TestTaskListMetrics*`、`TestTaskArchiveBlockersIgnoreQueuedDependents`、`TestTaskInterceptPendingSummary`、`TestTaskListPaginationAndSummary`、`TestListTasksFiltersByCompany`、`TestScanScheduleAPI`、`TestGetTrafficMasksGlobalProxy` 全通过 | `db`、`server` |
| 134 | 前端生产构建 | `NEXT_EXPORT=1 npx next build` 通过，63 个静态页面生成成功；未新增 API 路由、未改导出协议 | `web` |
| 135 | 边界与后续项 | 本轮未改数据库 schema、未新增索引、未创建预算目标；确认 `ListAllByKind`、低频 MCP 按 id 查询与导出 worker 1 秒状态读仍为可接受的后续可选优化，不阻塞本轮上线 | 全仓库 |
| 136 | 提交前总检 | `git diff --check` 无空白错误；仅显式提交本轮相关文件，排除既有未跟踪导出/修复临时文件与无关文档；验证命令、测试库重建和临时 worktree 清理完成后进入提交与 Kali 同步部署 | 全仓库 |

**A.10 阶段结论**：本批以“消除热读 N+1、补齐请求取消、消除轮询竞态与真实回归验证”为主，覆盖企业列表 / 公司 logo、Proxy Coverage、审批待办、页面监控、扫描计划与作业、LLM 用量、任务列表/归档、流量企业过滤及对应前端轮询。前端静态错误清零、单测与生产构建通过，Go 构建 / vet 与真实 PostgreSQL 定向回归通过；无 schema 变更，部署后即可生效。

## 附录 B：ARTEX 上游近期更新评审（2026-12-26，保留）

范围：`upstream/main` `5bac165c`，相对本地上次缓存 `9c5069c6`（12-17）共 429 个提交，其中 80 个功能提交。按 `docs/UPSTREAM.md`：不 merge，人工适配，提交信息记录上游 commit。以下只列对 Suncrow 有实际价值或容易被误判的。

### 功能：值得做，按性价比排序

| 上游提交 | 能力 | 为什么对 Suncrow 有价值 | 成本 | 建议 |
| --- | --- | --- | --- | --- |
| `b750e3f2` | `report_finding` 引用流量按漏洞类型做语义校验；缺失头/版本类发现按主机合并；连续被拒两次后暂停用运营方账号登录 | `server/finding_verification.go:140` 目前只校验引用存在性和 CORS 证明，缺开放重定向、XSS、越权等分类型校验；登录保护能避免锁掉客户给的测试账号 | 中：oracle 约 320 行，整体 3000 行含测试，需适配 Suncrow 的 traffic/evidence 模型 | 最值得做 |
| `abd3de2f` | 按主机的 `attack_state`（来自 capability ledger）+ `recent_facts` 保留配额 | 多主机任务里未验证事实会挤掉已确认的访问能力；Suncrow 有 capability ledger（`agent/capability.go`）和资产平面，但没有主机级状态汇总 | 中：Agent+DB 约 12 个文件，无迁移 | 第二梯队 |
| `3c7e4722` | 主机级封禁冷却：该主机意图等待、其他主机继续，全部长时间封禁才暂停任务 | Suncrow 只有请求级 429/503 退避（`egress/egress.go:272`）和 BotCheckpoint 检测（`egress/checkpoint.go`），被封后仍会继续派意图 | 大：Suncrow 没有 target health 跟踪，上游该提交约 4000 行含测试 | 价值高成本高，独立项目；可先做按 Retry-After 冷却的简化版 |
| `9fcfc19e` | 高危/严重发现通过证据检查后，由独立会话只凭录制流量复现（clean-room） | 复验是发现可信度最大的杠杆；Suncrow 已有 `server/finding_retests.go` | 大：4000+ 行 | 后置，先做 oracle |
| `3f763994` | `py_exec` 持久 Python 解释器：变量、import、已登录 HTTP 会话跨调用保留，走与 Bash 相同的审批/guard/审计 | worker 目前只有一次性执行的 Bash / execPython，真实渗透脚本反复登录、丢状态很常见 | 很大：65 个文件，涉及 runner、intercept、guard | 价值真实，排最后 |

### 功能：中等价值，按需

- `adb6f524` 死胡同记忆（planner/worker 看到最近 8 条无结果意图的结尾）值得借鉴；“连续失败后换第二个 LLM profile 接管”是产品决策。
- `bdf14a1c` findings 增加规范化 CWE 字段：findings 表目前没有 CWE 列（`db/schema.sql:1291`）。
- `56e6f802` 按 LLM profile 覆盖响应超时：目前只有全局 `SUNCROW_LLM_RESPONSE_HEADER_TIMEOUT_SECONDS`（`agent/llm_timeout.go:55`）。
- `cbdf9e14` worker 启动时探测 sandbox 内工具可用性写进 prompt；`3657df56` 耗尽意图 checkpoint 化并从 planner 视图隐藏。
- `9b6ab874` worker 拿到有界 Grep：受限 Grep 已实现（`agent/filetools.go:43`）但在 worker 中被刻意排除（`agent/worker.go:652`、`:657`），是否恢复是取舍。
- `8c283998` 审批提示结构化标题，Suncrow 审批 UI 不同，需重做。

### 功能：不适用

- wire/race/desync 探测（`168fa124`、`10cd3e4d`、`d37faf47`）：Suncrow 没有 `wire` 包。
- OOB 回连关联（`bd4c3f9a`）：没有 `oob` 包；白盒 sourceintel（`56b5c921`、`c1458550`）：没有 `sourceintel`；JEPA/Dreamer：没有对应模块；OpenTelemetry（`a0204f86`）：无 OTel 依赖。
- 任务出口上游代理（`256e94ae`）：已有 `EgressUpstreamNet` 中继（`sandbox/types.go:127`、`sandbox/docker.go:1088`）。
- CTF 模式与共享任务目录（`339f1981`）：产品决策 / 安全敏感；技能内容新增（`fca1f10d`、`4e8aee3d`）：技能库已覆盖同类主题。

### 性能与可靠性提交

- `707d37ce` 四个子项：worker 唤醒/原子认领 → Worker 空任务轮询（本方案 3.3）；延迟加载内置工具（Suncrow 已有 Deferred/Unlock，但只用于 MCP；worker 固定带 38 个内置工具，约 20 个偏专用）→ 先量工具 schema 的 token 占比再决定，上游实现需联动 Tool RAG、guard、poll 等；技能门控 MCP 延迟连接（每个 worker run 会连接全部可见 + 门控 MCP，自带技能只有 2 个用 `mcps:`）→ 有条件再做；traffic 批量提交 + `synchronous=NORMAL`（已是 WAL，但每记录单独提交）→ 持久性取舍，有 fsync 瓶颈再评估。
- `dfde78ed` Token 图重复计数 → 本方案 4.4。
- `f3895deb`、`a7079489`、`d2caa8d8` → `db/exploration.go` 的 `LastActivityAll` 仍是 activity 全表 GROUP BY，已有 `idx_act_latest`，可改成按 exploration 的 LATERAL 探测；工具调用与结果错配、MCP 会话重建按触发条件处理。

### 已核实不适用的修复

- `24a787de` 命令超时 >120s：Suncrow 原样透传 `TimeoutMS`（`agent/sandbox.go:174`）。
- `ad53660b` skill 包边界：已有 20MB/文件、100MB 总量、4000 条目和路径校验。
- `71a6db5b` Origin 收紧、`2f438ced` Bearer 大小写：现有校验已足够，客户端始终发送标准 `Bearer `。
- `f95dfe9d` 上传临时文件、intercept fail-closed 系列：Suncrow 没有对应代码路径。
- `299b21ed` 中断恢复（约 1100 行）：高风险，不做。
