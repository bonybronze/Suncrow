# Suncrow 性能审计与数据库查询优化方案

> 状态：方案稿（已完成二轮 review 并修订，待评审后实施）  
> 基线：`main` / `a23aa4e3`（2026-12-29 线上实测；2026-12-29 二次复核修订）  
> 范围：控制面 API、任务 / 发现 / 资产查询、Engine Worker、前端轮询、PostgreSQL 与部署资源  
> 原则：先用数据定位，再做服务端裁剪和 SQL 改写；不引入新中间件、队列或独立服务。

## 1. 结论摘要

线上空闲时没有算力瓶颈：Kali 4 核 / 7.7 GiB，load 0.18；面板约 0.4% CPU / 378 MiB，PostgreSQL 约 0.6% CPU / 804 MiB。当前卡顿主要来自**数据量 × 轮询频率 × 前端主线程序列化**，以及少数被高频调用的数据库查询和 Worker 循环，而不是机器配置。

确定要做的优化：

1. **任务列表全量返回**：`/api/tasks` 一次返回全部 4,784 条未删除任务（基础行约 7.2 MB），首页 5 秒、任务页 10 秒轮询一次，浏览器还要 `JSON.stringify` 整份数组；随历史任务增长线性恶化，是当前最大的卡顿源。
2. **首页与任务详情轮询过重**：首页约 146 请求/分钟且存在死请求；任务详情页父组件 5 秒、Overview Tab 3 秒重复拉取 `task + stats`，且对已完成任务也不停。`/api/stats` 为计数读取最多 10 万条 intent、1 万条 goal 的完整节点。
3. **数据库查询按调用频率被放大**：`TaskListMetricsAll` 对所有任务做 5 个 LATERAL 聚合；`settingsPayload()` 每次约 27–28 次单键 `GetSetting` 查询；资产聚合因多余 `COALESCE(quality,'ok')` 导致统计失真、走低效 Nested Loop Anti Join。
4. **Worker 错误处理与终态生命周期**：`claimNext` 吞掉数据库错误后 800 ms 热循环；已完成任务的 planner/worker/sweep 协程不退出，直到删任务或重启。
5. **前端请求缺超时且整组耦合**：`http()` 无默认超时，首页多个接口用 `Promise.all`，一个请求挂起或失败会让整组卡片停更。
6. **数据治理**：追加型评分历史 110,451 行 / 187 MB 无保留策略；`side_question_sessions` 106 行因 JSONB 快照占用 17 MB（TOAST，合法数据，不是空表膨胀）；Docker 约 69 GB 可回收，根分区已用 82%。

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
| D11 | 运维 | 评分历史 187 MB 无保留策略；`side_question_sessions` 快照 17 MB；43 个临时文件来源不明 | PostgreSQL | 5.10、5.11 |
| D12 | 运维 | Docker 约 69 GB 可回收，根分区 82% | Kali 主机 | 6.2 |
| D13 | 可观测性 | 无按路由慢请求日志，未启用 `pg_stat_statements` | `server`、PostgreSQL | 5.10、6.1 |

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
| `assets` | 1,786 行 / 22 MB | `quality` 已是 `NOT NULL DEFAULT 'ok'` |
| `asset_refs` | 1,786 行，外部指向 1,786 条，归档 0 条 | 每条资产一条 ref |
| `risk_review_suggestions` | 29,957 行 / 18 MB | 含 5,398 个 dead tuple |
| `risk_verification_requests` | 17,803 行 / 6.6 MB | 有 retention 模块 |
| `risk_intel_cves` | 18,421 行 / 21 MB | 5.5 小时 835 次顺序扫描（约 1,538 万行读取） |
| `asset_entry_score_history` | 110,451 行 / 187 MB，平均 2,427 B/行 | append-only 触发器，无保留策略 |
| `task_asset_links` | 254,633 行 / 62 MB（heap 35 MB + index 27 MB） | 真实业务数据：覆盖 1,407 个任务、1,698 个资产；PK `(task_id, asset_id)` 无重复 |
| `task_asset_refs` | 254,633 行 / 35 MB（heap 19 MB + index 16 MB） | 真实业务数据：覆盖同样的 1,407 个任务；PK `(task_id, asset_ref_id, role)` 无重复 |
| `side_question_sessions` | 106 行 / 17 MB（heap 16 KB + index 80 KB + TOAST ≈17 MB） | 真实数据：`snapshot` JSONB 平均约 134 KB、最大约 271 KB，占用来自 TOAST 内容，不是空表膨胀 |

### 2.3 PostgreSQL 统计（约 5.5 小时窗口）

- 事务提交 1,279,166，回滚 14,782；缓存命中率 99.90%；死锁 0。
- `temp_files = 43`、`temp_bytes ≈ 202 MB`：存在排序 / 聚合落盘，但尚无 `pg_stat_statements` 无法定位到具体 SQL（见 5.10）。
- 顺序扫描热点：`assets` 17,966 次 / 3,177 万行读取；`settings` 282,682 次 / 2,714 万行读取；`risk_intel_cves` 835 次 / 1,538 万行读取。
- `pg_stat_user_tables.n_live_tup` 有明显滞后（如 `asset_entry_score_history` 显示 2,434，实际 `COUNT(*)` 为 110,451；`task_asset_links` / `task_asset_refs` 曾显示 0，实际各 254,633 行），容量判断一律以 `COUNT(*)` 为准，不能把 `n_live_tup = 0` 当作空表。

### 2.4 前端与 Engine 侧事实

- 首页有任务列表 5s、live 组 7 个接口 5s、slow 组 8 个接口 15s、ops 组 4 个接口 15s、风险日历 60s 等轮询。
- 任务详情：父组件 5s 拉 `api.task + api.stats`；Overview Tab 3s 拉 `task/stats/intents/findings/coverage/tokens/goals/constraints`；Findings Tab 3s；Sessions Tab 有 2s/5s/10s 三组；Budget 卡片 5s。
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

**实测**

- 404 个节点的 exploration：`GROUP BY kind, state` 为 0.323 ms / 119 buffers（Bitmap Index Scan on `idx_expnodes_part`）。
- 当前 69 个 intent 的全量读取只要 0.114 ms / 50 buffers，但读取 143 KB payload，并且成本随 intent 数线性增长；一旦任务有数千个 intent，每次 3 秒轮询都会变成 MB 级读取。

**验收**

- `/api/stats` 执行 SQL 数从多条降为固定数量，不读取 `payload`；耗时与 intent/fact 总数无关。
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

### 4.3 其它高频轮询

- 任务归档面板每 2 秒轮询（`web/src/app/(main)/function/tasks/page.tsx:1855`）；仅在归档处理中有 pending 任务时保持 2 秒，其余时间 15–30 秒。
- 问题详情 2.5 秒（`web/src/app/(main)/function/findings/issue/page.tsx:194`）；内容不变时降频或由事件驱动。
- Sessions Tab 有 2s / 5s / 10s 多组轮询；只在会话运行且 Tab 可见时轮询，终态会话降频。
- 扫描作业详情 4 秒、作业列表 5 秒、节点页 5 秒：数据量小，可保留；但作业完成后停止状态轮询。
- 侧栏审批角标只取数量时，可增加 `GET /api/intercept/pending/count` 或 `?count_only=1`，避免为了角标返回完整待审批列表（当前待审批为 0 条时无压力，但历史记录表曾有 64 条、单行 41 KB，增长后会放大）。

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
| P1 | `settingsPayload()`（`server/server.go:5065`） | 约 27–28 次单键 `GetSetting`；`settings` 表 5.5 小时被顺序扫描 282,682 次 / 2,714 万行（多条读取路径叠加） | 单次 `key = ANY($1)` 批量查询 / 短 TTL 缓存；见 5.5 |
| P1 | `AssetStore.CountsByType*` / `Overview` / `Facets` / `Health` | `assets` 5.5 小时顺序扫描 17,966 次 / 3,177 万行读取；计数一次 2.376 ms / 5,626 buffers | 去掉 `COALESCE(quality,'ok')`；短期缓存；见 5.6 |
| P1 | `overview` 的 `api.findings()` | 无分页时最多 500 条完整 DTO，每 5 秒拉一次，页面只做计数 / 最近 8 条 | 改 `findingStats` + `limit=8`；见 5.7 |
| P2 | `activity` 指标 / `latest_activity` | 现有 `idx_act_result_usage`、`idx_act_latest` 已走 Index Only Scan，单任务成本低 | 保持索引；分页后自然减负；见 5.8 |
| P2 | `risk_review_suggestions` / `risk_verification_requests` / `risk_intel_cves` | `risk_intel_cves` 835 次顺序扫描 / 1,538 万行；风险表 3 万 / 1.8 万行 | 先用 `pg_stat_statements` 定位调用方；风险页 60s 缓存；见 5.8 |
| P2 | `asset_entry_score_history` | 110,451 行 / 187 MB，append-only，无保留策略 | 保留策略 / 分区；历史查询已有 `(score_id, created_at DESC)` 索引；见 5.11 |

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

**改写**

```sql
SELECT kind, state, count(*)
FROM exploration_nodes
WHERE exploration_id = $1
GROUP BY kind, state;
```

- Go 侧返回值可以是 `map[string]int`（key 为 `kind + "\x00" + state`）或新结构 `NodeStats{ByKindState map[KindState]int}`；保持 `/api/stats` JSON 字段不变。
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

- `findings` 表当前仅 36 行，`idx_findings_task(task_id, created_at DESC)`、`idx_findings_status(status, created_at DESC)`、`idx_findings_report_state(report_state, created_at DESC)`、`idx_findings_time(created_at DESC)` 已存在；当前不是瓶颈。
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

### 5.8 Q6：风险、活动与历史表的观察

- `risk_review_suggestions`（29,957 行，5,398 dead tuples）与 `risk_verification_requests`（17,803 行）：`riskReviewMetrics` 每次执行 3 条全表 `COUNT(*) FILTER (...)` 聚合（`db/risk_review_metrics.go`），当前规模单次约毫秒级；风险页轮询 30 秒，保留。建议定期 `ANALYZE`，让 dead tuple 回收；不要为每种 filter 组合盲加索引。
- `risk_intel_cves`（18,421 行）5.5 小时出现 835 次 Seq Scan（约 1,538 万行读取），主要来自风险日历 / 风险匹配聚合（`db/risk_calendar*.go`、`db/risk_review.go`、`db/risk_triage.go` 等）。调用频率约 0.04 次/秒，目前成本可控；开启 `pg_stat_statements` 后确认 top SQL，再决定是加 60 秒缓存还是预聚合每日统计，不在没有数据前新增索引。
- `activity`（27,494 行 / 29 MB）：任务指标用的 `SUM(...) WHERE kind='result'` 走 `idx_act_result_usage`，最近活动走 `idx_act_latest`，都是 Index Only Scan（见 3.1 执行计划），**索引设计正确，不需要改**；真正的问题是调用次数（全量任务聚合）。
- `asset_entry_score_history`（110,451 行 / 187 MB）：查询按 `score_id` 使用 `idx_asset_entry_score_history_lookup`，单资产历史查询成本可控；风险在于 append-only 无保留策略，长期占用磁盘和备份时间。见 5.11 制定保留 / 分区策略。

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
| `settings` | PK(`key`) | 96 行小表，不需要新索引；优化方向是批量查询 / 缓存，不是索引 |
| `risk_intel_cves` | `risk_intel_cves_pkey`、`idx_risk_intel_disclosed`、`idx_risk_intel_kev`、`idx_risk_intel_assets` GIN 等 | 先定位 Seq Scan 调用方；不盲目新增 |

**索引规范**

- 新增索引前必须给出 `EXPLAIN (ANALYZE, BUFFERS)` 前后对比、索引大小、写入频率评估。
- 生产环境用 `CREATE INDEX CONCURRENTLY`，避免锁写。
- 不使用 `CREATE INDEX` 一次加十几个；每轮只处理一个确认的热点。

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

  然后按 `total_exec_time / calls / mean_exec_time` 排序，聚焦调用量大且单次不低的查询（如 `TaskListMetricsAll`、`settings`、资产聚合），不要只看单次最慢的批处理 SQL。
- 连接池：当前 14 个 idle + 1 active，远低于 `max_connections=100`，不需要调整连接池。若未来 worker 并发提高，观察 `pg_stat_activity` 的 active / idle in transaction，避免长事务持有 `asset_entry_score_history` 等表的锁。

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

### 5.11 数据治理与维护

1. **三张业务表的容量核查（纠正“空表膨胀 114 MB”的早期误判）**：经 `COUNT(*)` 与 `pg_class` 复核：
   - `task_asset_links`：254,633 行，总 62 MB（heap 35 MB + 索引 27 MB），覆盖 1,407 个任务、1,698 个资产，PK `(task_id, asset_id)` 无重复；
   - `task_asset_refs`：254,633 行，总 35 MB（heap 19 MB + 索引 16 MB），PK `(task_id, asset_ref_id, role)` 无重复；
   - `side_question_sessions`：106 行（106 个不同 `session_key`，每会话 1 行），总 17 MB，其中 heap 16 KB + 索引 80 KB，其余几乎全部在 TOAST；`snapshot` JSONB 平均约 134 KB/行、最大约 271 KB，是真实会话快照。

   结论：三张表都是**活跃业务数据**，不是空表膨胀。`pg_stat_user_tables.n_live_tup = 0` 只是统计信息滞后（实际 `COUNT(*)` 为 25 万 / 106）。**不要对它们执行 `TRUNCATE` 或把 `VACUUM FULL` 当“清理”动作**（`VACUUM FULL` 只会重写/压缩，不会删除 25 万行业务数据，还会持 `ACCESS EXCLUSIVE` 锁）。`task_asset_links/refs` 每任务约 180 条资产关联，若确实需要降低关联规模，应作为独立的“任务-资产关联保留/归档策略”评估；`side_question_sessions` 每会话只有 1 行，17 MB 来自单行快照过大，若要降低占用需限制/裁剪快照内容，而不是清理表。
2. **评分历史保留策略**：`asset_entry_score_history` 110,451 行 / 187 MB，触发器 `asset_entry_score_history_append_only` 禁止 UPDATE / DELETE。需通过迁移定义保留窗口（例如 180 天）与归档方式：
   - 方案 A：按时间分区，过期分区 `DROP TABLE`（不改触发器语义）；
   - 方案 B：保留期外数据先导出归档，再以受控方式清理（需调整触发器 / 专用维护函数）。
   先确认业务对历史评分回溯的需求，再定窗口；不要简单把触发器删掉。
3. **风险表 retention 已有模块**（`db/risk_review_retention.go`）：确认调度器启用并观察 `risk_review_suggestions` / `risk_verification_requests` 的清理效果；`risk_review_suggestions` 现有 5,398 dead tuples，依赖 autovacuum。
4. **统计信息**：大批量导入（资产、CVE、风险匹配）后执行 `ANALYZE`（已有 autovacuum，但低峰期可手动 `ANALYZE assets; ANALYZE findings;`），确保谓词变更后行数估算准确。
5. **备份 / 磁盘**：数据库 553 MB（复核时 556 MB），`data` 目录约 13 GB；清理 Docker 缓存前先确认备份任务（`scripts/backup.sh`）正常。

### 5.12 数据库专项实施顺序与验收

**数据库 / 接口性能预算（建议作为后续回归闸门）**

| 接口 / 查询 | 测试规模 | 目标 |
| --- | --- | ---: |
| `GET /api/tasks?page=1&limit=20` | 约 4,800 条任务 | p95 < 100 ms，响应体 < 200 KB，不随历史任务数线性增长 |
| `GET /api/tasks/summary` | 同上 | p95 < 30 ms，响应 KB 级，SQL 条数固定（不随任务数增长） |
| `GET /api/stats`（单任务） | 任意节点数 | p95 < 20 ms，不读取 payload；节点 1,000+ 时仍稳定 |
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
- 新索引必须回答三个问题：哪个查询、当前执行计划为什么差、加索引后 `EXPLAIN (ANALYZE, BUFFERS)` 的前后差异；并评估写放大。
- 索引条件与查询 `WHERE` / 部分索引谓词保持一致；生产使用 `CREATE INDEX CONCURRENTLY`。
- 每次 SQL 改写都保留前后 `EXPLAIN` 输出（可贴在 PR 描述或本文件附录 A）。
- 性能优化提交单独提交，混入行为变更时拆分为独立 commit，便于回滚和对比。

**顺序**

1. `settingsPayload` 批量读取 + 首页 settings 降频（低风险，先验证）。
2. `/api/stats` 改 `GROUP BY kind,state`（低风险，行为不变）。
3. 任务列表分页 + `TaskListMetricsByTasks` + 首页摘要（最大收益，需前端配合）。
4. 资产查询移除 `COALESCE(quality,'ok')` + 加 15–30 秒缓存（先 hot paths：CountsByType、Overview、Facets、Health）。
5. 首页发现列表改摘要/8 条 + 请求超时与 `allSettled`。
6. 开启 `pg_stat_statements` / 慢请求日志，观察 24 小时后再决定：
   - 是否需要 `idx_findings_task_severity`、`idx_asset_refs_external_archived` 等候选索引；
   - risk / calendar 查询是否需要缓存或预聚合；
   - 临时文件来源与 `work_mem` 是否需要局部调整。
7. 维护窗口执行评分历史保留策略、Docker 安全清理（见 6.2；不使用无条件的 `-af`）；`task_asset_links/refs`、`side_question_sessions` 只做增长观察，不做清理。

**验收（DB 专项）**

- `EXPLAIN (ANALYZE, BUFFERS)` 与基线对比有记录；所有改写不改变接口返回字段与排序（除明确的性能优化项）；分页前后 `{tasks,active}` 旧形状仍可用，任务页各过滤 / 排序组合逐页结果与改造前一致；首页 `total`、`by_status`、`recent` 与现 UI 一致（`recent` 仍按 last activity，而非 created/id）。
- 任务列表第一页 `< 100 ms`、响应体 `< 200 KB`；全量任务数从 1 万增长到 10 万时，首页任务摘要耗时基本不变。
- `/api/stats` 不再读取 `payload`，耗时不随节点 payload 增长；单任务 404 节点 ≤ 1 ms。
- `/api/settings` 单次请求 SQL 数从约 27–28 条降到 1 条（批量；缓存命中时 0 条），首页不再每 5 秒请求；`pg_stat_statements` 中 `settings` 的 calls 明显下降并能解释剩余来源。
- 资产计数查询 `< 1 ms`（1,786 条资产）且 buffers 显著低于 5,626；缓存命中后进一步下降。
- `pg_stat_statements` 中不再有由轮询引起的百万级 seq_scan；`temp_bytes` 的来源可解释；新增索引全部有前后对比。
- 所有改写通过现有关键测试：`go test ./db ./server ./intercept`（Kali Go 环境）+ 前端 `npx tsc --noEmit`、Biome、`next build`。

## 6. 可观测性与部署资源

### 6.1 应用慢请求日志

- 目前没有按路由记录请求耗时；建议在 HTTP 中间件加“慢请求日志”：`method/path/status/duration_ms/response_bytes/request_id`，阈值 500 ms（可配置），SSE / 下载 / 导出单独标记。
- 或使用现有 `server_logs` 表（`level/tag/text`）写入慢请求摘要，避免日志爆炸；与 `pg_stat_statements` 配合定位前端轮询放大的接口。
- 前端可在开发/诊断模式记录长任务（>200 ms 的轮询处理、JSON 解析）到 console，不采集用户数据、不上报。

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
   - `settingsPayload` 批量读取；`/api/stats` 聚合化；
   - 任务列表分页 + task metrics 只算当前页 + 首页任务摘要 + 选择器轻量接口；
   - 任务详情单轮询 + 终态停轮询；
   - Worker `claimNext` 错误分类退避 + 终态协程退出。
2. **第二批（减少无谓流量）**
   - 首页删死轮询、发现摘要、settings 降频、usage 按需加载；
   - 请求默认超时 + `allSettled` + 保留旧数据 + 503 错误语义；
   - 资产查询去掉 `COALESCE(quality,'ok')` + 聚合缓存；
   - Token 图修正。
3. **第三批（观测与治理）**
   - 慢请求日志、`pg_stat_statements`、`log_temp_files` 分析；
   - 按实测添加候选索引；
   - 评分历史保留策略、Docker 安全清理与磁盘告警（不做“空表回收”，见 5.11 纠正）。

### 7.2 总验收

- 首页 / 任务页 / 任务详情页在测试库（4,784 个历史任务）下不再出现明显主线程卡顿；Network 中轮询响应体显著下降（任务摘要 KB 级，任务页第一页 < 200 KB）。
- 隐藏标签页不请求；接口失败不清空已显示数据；请求超时后能自动恢复。
- 完成 / 失败任务不再被 3–5 秒轮询，也不留下周期 UPDATE / 空转协程。
- `pg_stat_statements` 确认无 `settings` / `assets` / `tasks` 的高频顺序扫描放大；数据库关键接口 p95 达标。
- 不新增中间件、消息队列、Redis、独立服务；不改 Planner 状态机语义；不默认删除业务数据。

### 7.3 明确不做

- 不重写 Planner / Worker 状态机；不引入 Redis / 消息队列 / HA。
- 不做覆盖全页面的通用前端查询框架或通用缓存平台。
- 不为所有列表统一改 keyset 分页；只改已证实的热点（任务列表优先）。
- 不盲目新增索引；所有索引必须有执行计划前后对比。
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
asset_entry_score_history: 110,451 行 / 187 MB（复核时 111,006 行）
task_asset_links: 254,633 行 / 62 MB（heap 35 MB + index 27 MB；真实业务数据）
task_asset_refs: 254,633 行 / 35 MB（heap 19 MB + index 16 MB；真实业务数据）
side_question_sessions: 106 行 / 17 MB（heap 16 KB + index 80 KB + TOAST ≈17 MB；快照合法数据）
```

> 口径说明：以上行数为 2026-12-29 审计快照，系统仍在写入，复核时 `tasks` 约 4,800、`asset_entry_score_history` 111,006、数据库 556 MB。`pg_stat_user_tables.n_live_tup` 严重滞后：复核时 `task_asset_links` / `task_asset_refs` 的 `n_live_tup` 均为 0，但 `COUNT(*)` 各为 254,633；不得用 `n_live_tup` 判断空表。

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
