# Agent 认证态复用（A5）与并发吞吐（A8）度量报告

> 状态（2026-12-31）：**度量完成**。结论：A5 按门禁**不立项**（数据不支持）；A8 **维持默认 3 workers**（记录基线）。
> 数据来源：Kali 部署实例的 PostgreSQL（`suncrow` 库）只读查询 `tasks` / `exploration_nodes` / `activity` /
> `tool_usage` / `task_credentials`，以及面板容器 `/app/data/tasks` 工作区文件清点。
> 方案上下文见 [`agent-pentest-capability-plan.zh-CN.md`](agent-pentest-capability-plan.zh-CN.md) 的 A5 / A8 节。

## 0. 样本范围

- 全库 `tasks` 4972 行，`exploration_nodes` 5375 行（`intent` 69、`finding` 36、`fact` 5265、`digest` 3、`goal` 2），
  `activity` 28198 行，`tool_usage` 1835 行，`task_credentials` **0 行**。
- 只有 **1 个任务（#1670，`exploration_id=1920`）** 存在 intent；其余 4971 个任务为无 intent 的风险验证任务。
  因此本报告是 **n=1 任务 / 69 intents** 的基线，不是多任务统计。
- #1670：69 个 intent（全部有 worker 活动），其中 65 个执行过 Bash，共 945 条 Bash 命令；
  时间窗 2026-12-21 11:01:35 → 2026-12-23 12:16:33 UTC（49.5 小时）。

## 1. A5：认证态跨 intent 复用

### 1.1 度量口径与结果

| 指标 | 结果 | 说明 |
| --- | --- | --- |
| 已保存任务凭据 `task_credentials` | **0** | 全库没有任何已保存账号凭据，不存在 Workers 可用的真实登录态来源 |
| 登录/认证类 POST 命令（粗筛） | 94 条 | `curl` + `-d/--data/-X POST/--form` + `login/signin/auth/session/token/oauth/password` 关键词 |
| 其中响应带 `Set-Cookie` | 13 条 | 全部为 WAF/访客/匿名 cookie：`__cf_bm`、`gr-wc-*`、`frontify-session-id`、`GCP_IAP_XSRF_NONCE_*`、`auth_flag=;`、`gss=0;` 等；未发现真实账号登录成功的证据（多处 API 返回 `{"anonymous":true}`） |
| 带 cookie jar 的 curl 命令 | 43 条 / 41 个路径 | 全部是各自 run dir 内相对路径 |
| 跨 intent 或绝对路径 cookie jar 引用 | **0** | 不存在会话文件被跨 intent 复用 |
| 任务根目录（深度 ≤2）文件 | **0** | 所有 worker 产物都在各自 run dir `i<intentID>/` 下，没有 cookie/session 文件被写到共享任务根 |
| 跨 intent 的 Bash 文件访问 | **49 条命令 / 11 个 intent**，引用 63 个其他 `i<id>` 路径 | 均为**只读**复用前序 intent 的侦察产物（如 `19934` 读 `/workspace/i19759/gen.py`、`20223` 读 `/workspace/i20120/out/*.hdr`），不是会话复用 |
| worker 并发槽 | 3（work#1..#3） | 同一槽位串行，相邻 intent 运行区间无重叠 |

### 1.2 结论（按 A5 阶段验收）

A5 的验收前置是“先交付度量数据和做/不做结论；数据不足时不进入实现”。本次度量：

- **没有**可确认的“同任务同 host 跨 intent 重复成功登录”（凭据 0、`Set-Cookie` 均为 WAF/匿名会话）；
- **没有**会话文件跨 intent 共享（0）；存在的跨 intent 文件访问是只读的前序侦察产物；
- 并发 intent 存在（3 槽），但没有被复用的受管/明文会话。

因此结论是：**A5 不立项**——不新增任务会话租约的 schema、工具或默认绑定，保持现状；
不制造“伪安全”的 credential/session 注入能力。若后续真实任务出现 `task_credentials > 0` 且多个 intent
对同 host 有重复成功登录，再按本报告口径复核并另写威胁模型（task+host 绑定、secret 生命周期、租约/锁、审计）。

### 1.3 复现要点

```sql
-- 凭据总数
SELECT count(*) FROM task_credentials;
-- 有 intent 的任务
SELECT t.id, count(*) FILTER (WHERE n.kind='intent') AS intents
FROM tasks t JOIN exploration_nodes n ON n.exploration_id=t.exploration_id
WHERE n.kind='intent' GROUP BY t.id;
-- 某个 exploration 的 Bash 命令（detail 为 JSON，command 字段为命令文本）
SELECT node_id, detail FROM activity
WHERE exploration_id=1920 AND worker LIKE 'work#%' AND kind='tool_use' AND tool='Bash';
-- 某个 exploration 的 worker 活动时间线
SELECT node_id, created_at FROM activity
WHERE exploration_id=1920 AND worker LIKE 'work#%' ORDER BY created_at;
```

工作区清点（面板容器内）：

```sh
find /app/data/tasks -maxdepth 2 -type f | wc -l          # 0：任务根没有共享文件
find /app/data/tasks -maxdepth 4 -type f | grep -iE 'cookie|session|jar|token|auth'  # 全部在 i<id>/ 内
```

## 2. A8：Worker 并发与唤醒吞吐

### 2.1 度量口径与结果（#1670）

| 指标 | 结果 |
| --- | --- |
| intent 创建 → worker 首次活动 | p50 86s，p90 405s，max 856s（14.3 分钟） |
| worker 活动时长（首个→末个 activity，间隔 >10 分钟拆段） | p50 989s（16.5 分钟），p90 3088s（51.5 分钟），max 69311s（含暂停后恢复） |
| 各槽忙碌时长（51.5h 窗口内） | work#1 6.6h（9 段）、work#2 6.5h（10 段）、work#3 6.2h（10 段） |
| 槽位总忙碌 / 容量 | 19.3 slot-hours ÷ (3 × 49.5h) = **13.0% 利用率** |
| 至少 1 个槽忙碌的时间内，3 槽全忙占比 | **59.0%**（全忙 4.7h，占整个窗口 9.5%） |
| 槽位内并发 | 每槽串行（同一 worker 名相邻 intent 运行段无重叠），真实并发 ≤3 |

### 2.2 结论

- 这是一条 **n=1 大任务** 基线：任务活跃时 3 槽全忙占活跃时间 59%，且 p90 排队约 7 分钟，
  说明活跃阶段 worker 池可能形成排队；
- 但整体槽位利用率只有 13%（大量时间任务空闲/暂停），而且只有一条任务，**不足以修改默认值**；
  调大 `defaultWorkers` 会增加目标侧请求压力与 LLM 并发成本，且需要更多样本支撑。
- 结论：**维持默认 `Workers()=3`，不新增/修改参数**。运维如需提高并发，已可通过设置调整 `workers`
  （`Manager.SetWorkers`，任务启动时读取）；后续新增生产任务用同一口径复核后再决定是否调默认值。

### 2.3 复现口径

- 窗口：该 exploration 所有 worker `activity` 的最小/最大 `created_at`。
- 忙碌段：每个 worker 名按时间排序的活动点，相邻点间隔 >10 分钟则断开为一段；段内视为忙碌。
- 等待：`exploration_nodes.created_at (intent)` 减去该 intent 第一条 worker `activity.created_at`。
- 并发：按 3 个 worker 名（work#1..#3）忙碌段的并集做时间扫描，统计 ≥1 槽忙碌、3 槽全忙的时间。

## 3. 与方案的关系

- [`agent-pentest-capability-plan.zh-CN.md`](agent-pentest-capability-plan.zh-CN.md)：A5 按门禁结案（不立项），
  A8 度量完成（维持默认）。两项不再列为“待实施”。
- A5 若未来立项，必须先补充多任务样本与威胁模型（见方案 A5 节）；
  A8 若未来要调默认值，应先积累多条生产任务的同口径基线。
