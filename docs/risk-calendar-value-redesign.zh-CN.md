# 风险日历价值重做：从 CVE 情报列表到可处置暴露

> 状态：Review v3 完成；P0-A / P0-B / P0-C、P1 首屏与结果指标、P2 版本证据缺口闭环均已实现、部署并完成线上真实验证（见下方“实施进度”）。  
> 日期：2026-12-31。  
> Review 基线：线上 `390d6392`，仓库 `main`。  
> 范围：`/scan/risk-calendar`、风险匹配、风险复核与自动验证、外网资产指纹证据。  
> 证据来源：线上 PostgreSQL 实际数据、当前前后端代码。本文不把历史设计稿当作现状。

## 实施进度（2026-12-31）

- **P0-A 自动验证止损：已实现。** 建议 digest 排除 `risk_verification` 写入的 observation（且不再带自增 ID）；`risk_verification_requests.fact_fingerprint` + 自动请求唯一部分索引；自动入口按稳定事实基线判重；无版本证据时自动剔除 `version_probe`。对应迁移 `0185_risk_verification_fact_fingerprint.sql`。
- **P0-B 组件与两层结果：已实现。** `server/risk_components.go` 组件解析（结构化优先、严格版本、conflict）；三值规则求值；`risk_intel_matches.match_evidence` + `risk_intel_leads`（迁移 `0186_risk_intel_leads.sql`）；`risk-matcher-v5`；`cleared → active` 重置 `first_matched_at` / `first_seen`；历史 `confirmed_present` 迁移保留 42 条存在性证据。顺带修复全量重算漏查 13,419 条只有 `match_rules`、无 vendor/product/CPE 的 CVE。
- **P0-B 线上影子对账（只读）：** 16,588 条规则全部参与评估；已确认匹配 0；版本待核实线索 302 条 / 21 个 CVE / 86 个资产；产品组 Craft CMS 256（64 资产 × 4 CVE）、jQuery 7、Envoy 14、nginx 6 等；泛词 `HTTP` 线索已通过“标签必须包含强产品词”过滤。（导出仅统计 `risk_intel_leads` 的同构结果，生产表尚未写入。）
- **P0-C 已实现：**
  - `GET /api/scan/risk/exposure-overview`：已确认 / 待核实 / 已到期 KEV / 已处理 + 覆盖事实 + 待核实产品组，风险日历首屏已接入“暴露总览”面板。
  - **主日历口径分离：** `CalendarV1` 默认只读当前范围（`company_id=0` 也限定为有 active match / lead 的资产）——日期格 `confirmed` / `leads` 为当日“进入暴露或 CISA 截止”的不同资产数，`kev` 为当日截止的在范围 CVE 数；`events` 仅返回进入暴露（`date_roles: ["exposed"]`）或到期（`["cisa_due"]`）的在范围 CVE，带 `matched` / `lead` / `lead_assets` 区分两层；`cisa_due_passed` / `cisa_due_in_7d` 同时统计已确认与待核实并分别给出 `confirmed_count` / `lead_count`；`upcoming` 同样并入 lead。`intel` 在默认口径恒为 0，不再泄漏全球 CVE。
  - **行业动态独立入口：** `GET /api/scan/risk-calendar?industry=1&industry_days=30|90|180|0`（`0` = 全部历史，默认 90；其它值 400）。行业模式下按 `disclosed_at` / `kev_added_at` 统计新披露与新收录 KEV、返回行业事件（不按公司过滤），带 `industry` / `industry_days` / `industry_since` 回显；不返回内部 findings，也不影响“我们的暴露”任何指标。窗口是展示预设，不是风险判定；窗口外数据保留，切“全部历史”仍可查。
  - **leads 明细分页：** `GET /api/scan/risk/leads?company_id=&product_key=&status=unverified|confirmed&limit=&offset=`，返回 CVE 标题/严重度/CVSS/KEV/截止日、资产名与 URL、产品、`reason`（`version_missing` / `version_conflict`）、`presence_state`、`first_seen` / `last_seen` 及 `total` / `has_more`。暴露总览的产品组可点击展开线索明细并分页加载（“下一步补版本”为 P2，本次只做提示，不显示可执行成功）。
  - **前端：** 风险日历新增“我们的暴露 / 行业动态”切换与 30/90/180/全部历史时间窗选择；主口径 KPI、日期格、图例、事件行按“已确认 / 待核实”两层展示；总览页 7 日风险日历改用同一暴露口径。
  - **测试：** `db/risk_calendar_scope_pg_test.go` 覆盖默认日历不泄漏全球 CVE、confirmed/leads 拆分、到期 KPI 拆分、行业窗口 30/90/180/全部历史差异、leads 分页与筛选；`server/risk_calendar_api_test.go` 覆盖新增参数校验。
- **P1 首屏布局重做（已实现，commit `c6caa83e`）：**
  - **暴露工作台（默认视图）：** 顶部一行四组结果（已确认受影响 / 版本待核实 / 范围内已到期 KEV / 已处理）+ 可展开的覆盖事实；已确认受影响区显示空态或匹配明细；版本待核实按产品聚合为表格行（资产数、CVE 数、KEV 数、最高 CVSS、到期状态、已暴露天数），点开看 CVE × 资产线索（严重度、KEV、CISA 截止、首次暴露、长期未修复标记）并分页。
  - **日历视图：** 删掉重复的两层 4 卡 KPI，改为一条紧凑指标行；月历为主列、选中日详情为右侧 360–420px 列，选中日指标并入详情卡头部；行业动态保留为日历内独立开关与 30/90/180/全部历史时间窗。
  - **高级处置队列：** 收进第三个页签（AI 复核、规则建议、批量 POC、旧队列原样保留），`?state=...` 深链仍直达队列。
  - **数据：** 产品组新增 `kev_cves` / `max_cvss` / `overdue_kev_cves` / `next_kev_due_at`，线索新增 `disclosed_at`；`db/risk_exposure_pg_test.go`、`db/risk_calendar_scope_pg_test.go` 同步断言。
- **P1 结果指标与 P2 版本证据闭环（已实现并线上验证，commit `99fda745`）：**
  - **缺口与证据模型：** 迁移 `0187_risk_version_evidence.sql` 为 `asset_collection_gaps` 增加 `subject_key`（同一资产按产品区分多个版本缺口）、`last_attempt_outcome` / `last_attempt_detail`，新增 external v2 缺口模板；新增 `asset_version_evidence` 保存严格版本证据及来源，新增不可变 `risk_version_resolution_events` 记录 CVE × 资产 × 产品的确认 / 排除 / 待核实 / 冲突结果。
  - **真实尝试语义：** `product_version_missing` 由 active `risk_intel_leads` 按资产 × 产品检测，优先级由 KEV 逾期 / KEV / CVSS 决定；自动刷新不增加 `attempt_count`，只有真实进入 HTTP 采集队列才 +1；无 URL、无实时任务、无有效公司授权、队列满、已有采集在途均记为 blocked 原因，不伪造成功。快速完成的 worker 结果不会被迟到的 `queued` 写入覆盖（时间戳守卫）。
  - **只读 HTTP 补版本：** `enrich/version_evidence.go` 只从响应头、`meta generator`、静态资源路径提取严格版本（不根据正文普通文字或模糊 token 猜测）；`POST /api/scan/risk/version-evidence` 校验授权与任务范围后投递只读 HTTP 采集，完成后只重算受影响资产的 active lead CVE，复用 `riskMatcherVersion`、组件解析和三值逻辑。
  - **写回与审计：** 版本证据写回普通 `technologies` 并保留原始来源；`confirmed` 直接建立/更新 match（可按需创建 finding），`not_applicable` 清除 lead，`still_unverified` / `conflict` 保留待核实并显示最近尝试与原因；缺口关闭原因、重算结果与事件均落审计。
  - **工作台与缺口页：** 暴露总览新增 `version_evidence` 结果指标（确认 / 排除 / 待核实 / 冲突 / 关闭缺口数）；线索行显示尝试次数、最近结果，并提供“补充版本 / 重试补版本”，confirmed 行可直接“创建 finding”；资产缺口页执行产品版本缺口时走真实采集路径并显示 blocked 原因；展开的线索列表改为内嵌卡片，避免与产品分组列错位。
  - **测试：** `enrich/version_evidence_test.go` 覆盖严格版本提取边界；`db/risk_version_evidence_pg_test.go` 覆盖按产品拆缺口、刷新不虚增尝试、worker 快速完成竞态、确认/排除关闭与汇总；`db/asset_collection_gaps_pg_test.go` 覆盖刷新不增加尝试数。
  - **线上验证（2026-12-31）：** 迁移 `0187` 已执行；`/api/asset-gaps/refresh?company_id=1006&plane=external` 生成 27 个 `product_version_missing` 缺口且 `attempt_count` 全为 0；对 AvePoint（公司 1，有效授权）资产 `www.avepoint.com/agentpulse-access` 的 jQuery 发起 `POST /api/scan/risk/version-evidence`，真实只读 HTTP 采集完成后自动重算，缺口 `still_unverified`、`attempt_count=1`、lead 保留且写入 1 条 resolution 事件与结果明细；对无有效授权的 Superhuman 资产请求返回 412 且缺口 `attempt_count` 保持 0。

## 0. 结论

当前风险日历体现不出价值，核心不是页面布局，而是三处产品与数据断层：

1. **精确匹配变成 0 结果。** `risk-matcher-v4` 要求结构化产品与版本证据，但线上 1786 个外网资产里 `service_product`、`service_version`、`service_cpe` 全部为空，只有 353 个资产有 `technologies`。严格匹配没有输入，当前 active 匹配为 0。
2. **自动化在自触发空转。** 历史 v3 只有 320 个被验证过的匹配，却生成了 18,509 次验证请求、31,528 条被 supersede 的建议。根因是验证写入的新 observation 会改变 review facts digest，进而使建议过期、重新生成，并再次触发自动验证。
3. **页面展示的是系统中间态，不是用户结果。** 默认页是一张密集的 CVE × 资产队列表，混杂 AI 建议、stale/outdated、批量 POC、授权配置等内部机制；全局月历又按全部 CVE 披露数量着色。用户看不到“我确认了什么、下一步做什么、做完有什么变化”。

因此不应继续微调筛选器和配色，而应重做为一个以**可处置暴露**为中心的工作台：

- 先诚实展示覆盖率和当前能得出什么结论；
- 把“已确认受影响”与“产品存在、版本待核实”分成两层，绝不混称；
- 以资产组件为单位保存证据，支持一台主机同时有多个产品和版本；
- 按“资产/产品暴露”聚合，给出一条明确动作；
- 自动验证只消费证据，不能把自己的输出再次当成新的输入无限触发；
- 日历只展示与当前范围有关的到期与变化，全球 CVE 动态降级为可选背景。
- **“老 CVE 没用”不能靠按年份删除解决。** 必须区分“情报年龄”（什么时候披露）和“暴露年龄”（什么时候确认落在自己资产上）：与当前资产无关的老情报才退出默认视图；当前仍命中的老 CVE、逾期 KEV 照常保留并标为“长期未修复”。

## 1. 线上数据核实

以下数字来自 2026-12-31 线上数据库快照，只用于定位问题，不写成产品逻辑。

### 1.1 当前没有任何有效匹配

| 指标 | 数值 |
| --- | ---: |
| `risk_intel_matches` active 匹配 | 0 |
| 这些匹配覆盖的 CVE | 0 |
| 这些匹配覆盖的资产 | 0 |
| CVE 情报总量 | 20,793 |
| 其中 CISA KEV | 1,884 |
| 历史 v3 匹配 | 286 条，18 个 CVE，80 个资产 |
| 历史 v3 中自动验证确认“产品存在”的匹配 | 42 条（10 个 Craft CMS 资产 × 4 个 CVE，2 个 jQuery 资产 × 1 个 CVE） |

`risk-matcher-v4` 在 2026-12-29 全量重算时撤销了 v3 的全部匹配，之后没有产生任何 active 匹配。所有历史 suggestions 都是 `superseded`。

### 1.2 匹配器缺输入，而不是缺规则

线上资产证据覆盖：

| 指标 | 数值 |
| --- | ---: |
| 外网资产总数 | 1,786 |
| `quality = ok` | 1,786 |
| 有 `technologies` | 353 |
| 有 `service_product` | 0 |
| 有 `service_version` | 0 |
| 有 `service_cpe` | 0 |

v4 已保存 16,588 个 CVE 的结构化 NVD 匹配规则，但资产侧没有任何 `service_version` / `service_cpe`。绝大多数 CVE 规则带版本条件，因此严格匹配必然返回 0。

同时，扫描器实际把软件识别结果写入 `technologies`，其中 124 个资产含冒号后缀。样本中既有 `Discourse:2027.1.0`、`Ghost:6.84`、`MkDocs:1.6.1` 这类可解析组件，也有 `Facebook Pixel:2.9.444` / `2.9.445` 同时出现、`Marketo:165`、`Bootstrap:<hash>` 以及扫描描述文本。因此不能把所有冒号后缀都直接当成可靠版本证据。匹配器目前只读取单个 `asset.Version`（来自 `service_version`），既不解析 per-technology 版本，也无法表达一台主机同时运行多个组件、各自版本不同的情况。

结论：

- 当前 0 匹配不是“真的没有风险”，而是**证据模型接不上**。
- 不能简单退回 v3 产品名兜底并把它叫作“受影响资产”，那会重新引入噪声和误报。
- 也不能保持 0 结果的严格匹配而不给用户任何下一步，这等于功能不可用。

### 1.3 自动验证存在自触发循环

历史 v3 匹配期间：

| 指标 | 数值 |
| --- | ---: |
| 自动验证请求 | 18,509 |
| 被验证过的不同匹配 | 320 |
| 平均每个匹配请求数 | 57.8 |
| 单个匹配最高请求数 | 149 |
| `confirmed / present` 的不同匹配 | 42 |
| `not_reproduced` 的不同匹配 | 274 |
| 历史 suggestions | 31,528（全部 superseded） |

代码路径：

- `RiskReviewFacts.Digest()` 把最近 observation 的 `ID` 和结论一起纳入摘要，见 `db/risk_review.go:208`。
- `loadRiskReviewFacts` 每次读取资产最近 10 条 observation，见 `db/risk_review.go:448`。
- 自动验证完成后会写入新的 observation。
- 新 observation 改变 facts digest，下一轮 sweep supersede 旧建议并生成新建议。
- `ListRiskAutoVerificationCandidates` 只判断“该建议创建后有没有新验证请求”，新建议天然满足，于是又创建一次验证请求，见 `db/risk_verification.go:1025`。

结果是同一资产、同一 CVE 每 30 分钟重新验证，历史 42 条“已确认产品存在”的价值也被 18k 次重复请求淹没。当前因为 active 匹配被清空，循环暂时停止；一旦恢复匹配会立即复发。

更关键的是验证目标错位：历史 `confirmed / present` 的结论为 `http_fingerprint=matched_present; version_probe=no_match`，而 `version_probe` 的原始原因直接写着 `asset has no recorded version to probe`。也就是说，重复执行只能反复确认“产品存在”，无法补出版本，更不能证明或排除“版本受影响”。只修改 observation 去重仍然不够，必须同时给自动验证加上“同一稳定事实基线只执行一次”的幂等约束。

### 1.4 页面口径互相矛盾

- 默认模式是队列，active 匹配为 0 时用户只会看到空队列。
- 日历在未选择公司时，`riskCompanyFilter` 对全局 CVE 恒真，因此仍展示 20,793 条行业情报及 1,884 条 KEV 的披露数量。
- 选择公司后，同一日历因 active 匹配为 0 而全部变成 0。
- 用户于是同时看到“很多 CVE / KEV”和“影响资产为 0 / 队列为空”，但没有页面解释为什么、覆盖缺口在哪里、下一步怎么办。

### 1.5 噪音与重复

- 同一产品暴露会按 CVE × 资产展开：例如 64 个 Craft CMS 指纹资产 × 4 个 CVE，会变成 256 条近似行，用户无法先看到“64 个站点使用 Craft CMS，版本未知，关联 4 个 KEV”这个真正的决策单元。
- 当前队列列包括 CVE、强度、KEV、AI 建议、规则建议、新版本提示、stale、严重度、EPSS、资产、证据、处置、验证状态与多个动作。首屏被系统状态占满，业务动作不突出。
- `technologies` 中还混入了 103 条长度超过 60 的描述性文本，其中 38 条为 `profile-fill...` 叙述、18 条为“none disclosed/observed live”等说明。这些文本不应参与产品规则匹配。

### 1.6 “老 CVE”在数据里到底是什么

对 `risk_intel_cves` 与历史 v3 匹配的年龄分布核查（2026-12-31 快照）：

| 指标 | 数值 |
| --- | ---: |
| CVE 情报总量 | 20,793 |
| `disclosed_at` 在近 2 年 | 19,416（93.4%） |
| `disclosed_at` 在近 3 年 | 19,581（94.2%） |
| `disclosed_at` 早于 2 年 | 1,377（6.6%） |
| CISA KEV 总量 | 1,884 |
| 近 2 年加入 KEV | 645 |
| 近 3 年加入 KEV | 831 |
| 历史 v3 的 18 个 CVE 中披露于 2012–2021 年 | 6 个：CVE-2012-1823、CVE-2014-0130、CVE-2016-0752、CVE-2019-5418、CVE-2020-11023、CVE-2021-41277 |

结论：

- 情报库本身并不“老”，93.4% 是近两年披露的。按 `disclosed_at` 删除老 CVE 最多只能去掉 6.6% 的语料，解决不了用户感受到的噪音。
- 用户之所以觉得“全是老 CVE”，是因为历史 v3 把 2012–2021 年的漏洞和 2024–2026 年的 CVE 混在同一张不分层、不区分“情报 / 我们的暴露”的表里；上述 6 个老 CVE 的 CISA 截止日（2022-04-15 至 2025-07-28）全部已过，却与近期 CVE 同样平铺展示。
- 这 6 个老 CVE 在 v3 中对应 18 条资产匹配（1/3/3/3/7/1），若资产今天仍在运行对应版本，它们就是真实且长期未修复的暴露。用年份一刀切会误删这类最该被看见的技术债。

## 2. 新的产品定义

风险日历不负责告诉用户“世界上今天又发布了多少 CVE”。它只稳定回答四个问题：

1. **它对我们的哪些资产/产品成立？** 证据到哪一步？
2. **今天先处理哪几组？** 为什么优先？
3. **下一步动作是什么？** 补版本、验证、修复、建发现、忽略还是已关闭？
4. **做完之后结果如何？** 确认了什么、排除了什么、还缺什么？

### 2.1 两层证据，绝不混称

| 层 | 含义 | 展示用词 | 能否叫“受影响” |
| --- | --- | --- | --- |
| 已确认受影响 | 有可核验的结构化组件版本并满足漏洞版本规则；仅有 HTTP 指纹确认产品存在不算 | 已确认受影响 | 可以 |
| 已确认被利用 | 在已确认受影响基础上取得受控执行/利用证据 | 已确认被利用 | 可以，且优先级最高 |
| 待补版本证据 | 具体产品明确存在，但版本缺失/不可解析，无法完成版本判定 | 产品存在 · 版本待核实 | 不可以 |
| 不适用 | 产品不存在，或已知版本在受影响范围之外 | 不适用 | 不进入待办 |
| 未覆盖 | 缺少采集能力或资产事实，无法判断 | 未覆盖 | 不进入待办，只进入覆盖提示 |

“产品存在 · 版本待核实”是真实且有价值的暴露线索，但它是**核实任务**，不是漏洞结论。也不能把 v3 的产品名 token 兜底重新包装成这一层。

### 2.2 数据单位从单值资产改为组件

一台主机必须能表达多个组件：

```text
asset_ref: external:123
  components:
    - product: craft-cms, version: unknown, evidence_field: technologies, evidence_kind: product_tag
    - product: jquery,    version: 1.12.4, evidence_field: technologies, evidence_kind: versioned_tag
    - product: php,       version: 8.2.12, evidence_field: service_product/version/cpe, evidence_kind: structured
```

匹配器对每个组件独立求值 NVD 规则。产品名、版本和证据字段必须分开，不能继续让一台主机的所有产品共用一个 `service_version`。`evidence_kind` 表示证据类型，不是统计置信度；当前 technology 数组合并后无法还原逐项来源，P0 不补造 source/confidence。

### 2.3 本轮 Review 修正的落地约束

原方案方向成立，但如果直接按“加组件表、让 v4 也产出待核实匹配、改一下 digest”实施，会带来新的语义和兼容问题。本轮修正如下：

| 问题 | 原方案风险 | 修正后的落地口径 |
| --- | --- | --- |
| 组件证据存在哪里 | “存储/派生”未定；当前 `technologies` 是合并后的字符串数组，没有逐项来源或置信度 | P0 不新增持久化组件表，先在匹配同步时把结构化字段和干净的 `technologies` 规范化为内存组件列表；`service_*` 为结构化证据，technology 条目为产品标签证据，不伪造 per-tag confidence。若后续需要长期来源，再在采集写入口补 provenance，不能从现有数组合并结果反推来源 |
| 产品如何和 NVD 规则对齐 | 展示名（如 `Craft CMS`）与 CPE product（如 `craft-cms`）若各自规范化，容易漏配或造第二套别名 | 组件 `product_key` 直接复用规则侧的 token/别名规范化结果，显示名与 key 分开；新增映射必须通过现有 `riskProductPhrases`/规则语料测试，不在 UI 或前端建别名表 |
| 是否复用 `risk_intel_matches` 存待核实项 | 该表 active 行代表已确认匹配，并被月历、公司过滤、自动验证、发现创建等大量查询依赖；直接写入待核实项会重新造成“技术标签=受影响”的误读，且 `UNIQUE(cve_id, asset_ref_id)` 无法表达多个组件证据 | 保持 `risk_intel_matches` 只存**规则确认的匹配**；新增可重建的派生表 `risk_intel_leads` 存“版本待核实”暴露，键至少为 `(cve_id, asset_ref_id, product_key)`，带 `matcher_version / reason / version_state / presence_state / active / first_seen / last_seen / cleared_at`。旧 `matched_assets` 兼容数组也只写 confirmed，lead 永远不写入。首次重建时从历史 `evidence_level=confirmed_present` 迁移 `presence_state=confirmed`，保留 42 条已有存在性证据 |
| 已确认匹配上的组件证据 | 现有 match 只有 reasons 数组，展示时无法知道命中的是哪个产品/版本 | 给 match 增加可空的 `match_evidence JSONB`，保存本次命中的 `components[]`（product、version、rule/range、证据字段）。保持原唯一键和处置状态不变，重算时仅更新命中的组件摘要，不覆盖人工处置 |
| 怎样判断“版本待核实” | 退回 v3 token fallback 会把泛词、长文本、环境条件都当成命中 | 按每条 NVD 规则做**三值求值**：真、假、未知。产品不匹配=false；产品匹配且版本满足=true；版本已知且超出范围=false；产品匹配但版本缺失或冲突=unknown。AND/OR 按 Kleene 逻辑合并，NOT 遇到 unknown 仍是 unknown。只有“所有必须成立的环境条件都已 true，且正向 vulnerable 条件仅因版本缺失/冲突为 unknown”时才生成 lead；依赖 NOT 环境或缺少厂商证据的 unknown 不得包装成版本待核实 |
| `Name:Version` 解析 | 直接按冒号 split 会把 `Marketo:165`、哈希、说明文本误当版本；同一资产还可能冲突 | 优先使用 `service_product/service_version/service_cpe`；`technologies` 只接受短产品标签和规范版本后缀（如数字点分段及明确后缀）。长叙事、换行、说明句、`profile-fill`、非法值不参与匹配。同一产品出现多个不同版本时保留观察值并标为 `conflict`，不得任取一个确认；先作为待核实/冲突展示 |
| 自动验证只靠 digest 去重 | observation ID 去掉后，结论集合变化或扫描波动仍可能再次生成新建议并重跑 | 两道防线：① 建议有效性 digest 只包含稳定业务事实（CVE、资产组件、人工/规则关联），不含自动验证写入的 observation；验证结论作为并列证据展示，不用于 supersede 建议；若 AI 建议需要引用新证据，只标记“有新证据”，由用户或显式策略重跑；② 给 `risk_verification_requests` 增加 `fact_fingerprint`（稳定组件事实 + CVE 规则版本 + mode/checks 的摘要），为自动请求建唯一部分索引 `(match_id, fact_fingerprint, mode) WHERE requested_by IS NULL`。同一稳定事实基线自动验证最多一次；人工重试不受限。对版本待核实项不自动跑 `version_probe`，因为当前实现明确返回 “asset has no recorded version to probe”；产品存在最多做一次 HTTP 指纹确认，然后转入补版本缺口 |
| 缺口闭环是否现成 | 现有 `asset_collection_gaps` 只有证书、截图、HTTP 详情、授权四类缺口，没有产品版本缺口 | P2 必须新增 `product_version_missing` 的 detector、gap 模板和可执行动作，并确保补全完成后的现有外网重算回调覆盖 `risk_intel_leads`；不能只改文案就宣称复用完成 |
| 物化与性能 | 每次打开页面实时对 20k CVE × 全部组件求值会拖慢接口 | 匹配同步按 `product_key` 建倒排索引，只对规则产品出现在资产组件中的候选求值；confirmed 写入现有 match 表，leads 写入派生表。队列、日历和分组只读物化结果，不在页面请求里全量求值 |
| 公司为 0 的全局口径 | 当前未选公司时公司过滤对全部 CVE 恒真，风险指标被行业情报污染 | “全部公司”也必须先限定到当前有匹配/线索的资产范围；全球情报单独查询并明确标注未关联本公司。月历、到期 KPI、覆盖率使用同一范围口径 |

### 2.4 聚合、排序与计数口径

- 暴露组主键：`(公司/未归属范围, product_key, 证据层)`。同一公司的同一产品聚合为一个主行，例如“Craft CMS · 64 个资产 · 4 个 CVE”；不把 CVE × 资产当主列表。
- 组内计数必须去重：资产数按 `asset_ref_id` 去重，CVE 数按 `cve_id` 去重；同一资产同时命中多条 CVE 不能重复计资产。
- 组内首要日期取最紧迫的 CISA 截止日；同时展示最早逾期和最近到期，不能平均日期。
- 确定性排序，不引入黑盒总分：已确认被利用 → 已确认受影响 → 版本待核实；同层按 KEV 已逾期 → 7 天内到期 → 其他 KEV → EPSS/CVSS → 关联资产数。
- “产品已存在并经 HTTP 指纹确认”只是 `presence_state = confirmed`，不能把整组提升为“已确认受影响”；它仍属版本待核实。

### 2.5 时间维度与老化策略：区分情报年龄与暴露年龄

系统里存在三条互不相同的时间线，任何一条都不能替另外两条做决定：

| 时间线 | 字段 | 含义 | 能否用来“淘汰”风险 |
| --- | --- | --- | --- |
| 情报年龄 | `risk_intel_cves.disclosed_at`、`kev_added_at` | 世界什么时候知道这个漏洞 | 只能用于限定“行业情报动态”的资讯窗口，不能判定我方风险是否仍成立 |
| 暴露年龄 | `risk_intel_matches.first_matched_at`、`risk_intel_leads.first_seen`、关联发现 `created_at` | 我方什么时候确认它落在自己资产上 | 用于展示“已暴露多久”，不用于隐藏 |
| 到期状态 | `risk_intel_cves.kev_due_at` 相对今天 | 监管/厂商要求的修复期限 | 过去 = 逾期（更紧急），永远不等于“过期失效” |

落地规则：

1. **默认风险工作集不设 CVE 年龄门槛。** 是否出现只由“当前资产证据是否成立”（confirmed 或 lead）决定。老 CVE 只要当前仍精确命中或仍满足 lead 条件，就照常进入默认风险，身份是“长期未修复”，不是“可以忽略”。
2. **不因年龄降级或降权。** KEV、`confirmed_exploited`、已确认受影响、关联未关闭发现一律无龄限；排序沿用 2.4 的确定性规则，不引入“新 CVE 加分 / 老 CVE 减分”的时间衰减分数，否则会重演按资讯热度排序的老问题。
3. **版本待核实 lead 不因老而消失。** 若 lead 长期未补齐版本（默认滞留超过 30 天，阈值可配），在覆盖提示与组内额外标注“版本待核实已滞留 N 天”，引导走补版本动作，而不是静默隐藏。
4. **暴露年龄的计算与保留（实现约束）：**
   - match 的暴露起点用 `first_matched_at`。现有 `ReplaceRiskCVEMatches` 的 `ON CONFLICT` 已保留该值（`db/risk_calendar.go:391`），matcher 升级与规则重算不得重置它。
   - 但当前同一 SQL 在 `cleared → active` 重新激活时也会保留旧值；应改为视为新一轮暴露（`first_matched_at = now()`），否则“已排除后又出现”会被算成从未解决。
   - lead 的 `first_seen` 同样：重算保留，`cleared → active` 重置；从历史 `confirmed_present` 迁移的样本，`first_seen` 继承原 match 的 `first_matched_at`，不得写 `now()` 冒充新线索。
   - 暴露天数只从系统第一次记录匹配起算，界面不得用 `disclosed_at` 或估算去补一个更早的开始时间。
5. **行业情报动态独立且带默认时间窗。** 仅在“行业情报动态”入口出现：默认近 90 天（CVE 新披露按 `disclosed_at`，KEV 新收录按 `kev_added_at`），提供 30 / 90 / 180 天与“全部历史”。90 天是展示预设，不是风险有效性判定，上线后按真实数据校准；行业动态永远不计入“我们的风险”指标与主日历，超过窗口的条目折叠到“历史情报”，数据不删除、仍可搜索。
6. **页面时间文案以暴露和到期为主。** 风险行主日期展示 `kev_due_at` 与逾期状态、以及暴露时长（如“自 2025-06-23 已暴露 N 天”）；`disclosed_at` 只作次要信息。披露超过 3 年且当前仍命中的，展示标签“长期未修复”正面提示技术债，不作为过滤理由。

## 3. 目标体验

### 3.1 顶部：覆盖与结果，而不是资讯数量

首屏固定显示四组数字：

- **已确认受影响**：CVE / 资产组数量；
- **版本待核实**：暴露组数量、涉及资产数；
- **已到期 KEV**：只统计当前范围内已确认或待核实的暴露，明确区分两层；
- **已处理**：已关联发现 / 已验证 / 已排除数量。

紧邻数字显示覆盖事实：

> 外网资产 1,786 · 有 `technologies` 353 · 有结构化版本/CPE 0  
> 规范化后：可映射到 NVD 风险产品的资产 X · 有可解析版本 Y · 已确认受影响 0 · 版本待核实组 Z

其中 X/Y/Z 必须由统一组件解析接口返回，不能把 `Facebook Pixel:2.9.444` 这类与漏洞无关或不可信的标签算成“风险版本覆盖”。覆盖事实必须能下钻到具体组件和来源字段。

数量必须说明口径，不能用行业总量制造“我们风险很多”的错觉。

### 3.2 默认列表：按暴露组聚合，一行一个动作

不再默认按 CVE × 资产展开。以“资产 + 产品（+ 同产品 CVE 集合）”为聚合单元：

```text
Craft CMS · 64 个外部站点（其中 10 个已通过 HTTP 指纹确认产品存在）
产品存在，版本未记录 · 关联 4 个 CVE，4 个均为 KEV
最高 CVSS 10.0 · 4 个 CISA 截止均已过
下一步：补充版本证据  [开始采集] [查看 64 个资产] [标记不适用]
```

其中“HTTP 指纹确认存在”只说明组件存在，版本待核实层不会因此变成已确认受影响。展开后再看具体 CVE、资产、截止日和验证结果。默认只展示用户可采取的动作，高级验证、AI 复核、批量 POC 收进二级入口。

### 3.3 日历：自己的到期，不是行业新闻

- 主日历只统计当前范围下的暴露组到期：已确认、待核实分开着色。
- 没有当前范围的匹配时显示解释和补证据入口，不展示 1,884 个全球 KEV 当作“待办”。
- “行业情报动态”保留为独立开关/页签，明确“未关联本公司资产”，默认只看近 90 天（可切 30 / 90 / 180 天与全部历史），默认不作为风险日历主体，也不计入任何风险指标。

### 3.4 验证结果要稳定且可见

每条匹配只保留一个当前结论：

- 未验证；
- 验证中；
- 已确认组件存在；
- 已确认受漏洞影响（需要版本或权威 POC 证据）；
- 未复现；
- 已排除/已关闭。

“未复现”是稳定结果，不自动重跑；只有组件事实变化或用户明确重试才重新验证。

## 4. 分阶段实施

### P0：先止损并恢复真实可见性

1. **修复自动验证自触发循环。**
   - 建议有效性 digest 排除自动验证写入的 observation；最近证据只作为展示和验证结果，需要引用时按 `kind + 规范化结论` 去重，不带自增 ID。
   - 增加稳定 `fact_fingerprint` 与自动请求唯一部分索引，保证同一匹配、同一事实基线、同一 mode/checks 只跑一次；不依赖 suggestion 重建时间判断是否重跑。
   - 新 observation 只更新最新验证结果，不 supersede 现有建议；只有资产组件事实、关联发现或规则版本变化才重算建议。
   - 对版本待核实项禁止自动执行已知无效的 `version_probe`；产品存在最多确认一次，之后转补版本缺口。
   - 测试覆盖：同一结论重复写入、结论集合波动、建议被重新生成，都不产生第二次自动请求；人工重试仍可创建；新版本事实可以创建新的基线请求。
2. **引入组件级指纹模型。**
   - 新增规范化函数：把 `service_product/service_version/service_cpe`、干净的 `technologies` 条目、`web_server/app_name/service_name` 转成 `[]RiskIntelComponent`。首期按资产内存派生，不改写原始 `technologies`。
   - 严格解析版本：结构化字段优先；technology 后缀仅接受规范版本形式。长叙事、说明句、`profile-fill`、哈希、非法值不参与匹配；同一产品多版本冲突标为 `conflict`。
   - 明确证据来源只有字段级：`service_*`、`technology_tag`、`banner`；当前 technology 数组无逐项来源，不编造 confidence。
   - 不恢复模糊 token 兜底，不把技术标签直接当作精确版本。
3. **三值规则求值与两层结果。**
   - 规则求值返回 true / false / unknown；只有“环境条件已满足、正向 vulnerable 条件仅因版本缺失/冲突未知”才写入 `risk_intel_leads`。
   - `risk_intel_matches` 继续只存版本证据成立的确认匹配，并增加 `match_evidence JSONB` 保存命中的组件与规则范围。
   - 已确认受影响与版本待核实分开统计、排序、筛选、着色；lead 不计入“受影响资产”。
4. **恢复真实覆盖与空态。**
   - 风险页、月历和总览统一使用匹配/线索范围；未选公司时也不得把全部行业 CVE 当成公司风险。
   - 明确显示可映射 NVD 产品的组件覆盖、可解析版本覆盖、待核实原因与下一步入口。
   - leads 先影子重算并对账历史样本（至少核对 v3 的 18 个 CVE / 80 个资产与 42 条 `confirmed_present`），确认没有泛化误命中后再切为页面正式数据；不在生产上直接覆盖旧匹配。

P0 发布顺序固定为：**P0-A 自动验证止损与数据对账 → P0-B 组件解析/三值规则/leads 影子生成 → P0-C 对账通过后切换页面数据源**。P0-A 可单独先上线；P0-B/C 不能跳过影子对账直接改线上统计。新增读取路径需有开关或独立接口，保留 v4 confirmed 结果与原队列可回退。

### P1：重做首屏和日历，让价值可感知

1. 默认风险页改为“暴露组工作台”，顶部四组结果 + 覆盖摘要。
2. 按资产/产品聚合，展开看 CVE 明细；保留现有 CVE 搜索与深链能力。
3. 高级能力（AI 复核、规则建议、批量 POC、stale/outdated）移入二级面板，不再占据默认首屏。
4. 日历主视图改用暴露组到期口径；全球情报动态明确降级并加默认 90 天时间窗（30 / 90 / 180 天与全部历史可选）。
5. 增加结果指标：确认受影响数、补版本后确认/排除数、关联发现数、关闭数，而不是显示验证请求次数。
6. 风险行主日期改为到期状态与暴露时长，`disclosed_at` 降为次要信息；披露超过 3 年且当前仍命中的标“长期未修复”。

### P2：把“补版本”接到现有资产缺口闭环（已实现）

在 P0/P1 的稳定线索基础上扩展 `asset_collection_gaps` 与其自动重算机制；当前缺口表没有产品版本类型，需要新增检测器和模板，不能直接假定已有能力：

1. 新增 `product_version_missing` 缺口模板与 detector，对版本待核实暴露组生成缺口，而非普通人工待办。
2. 执行补全或主动指纹识别后，新组件事实写回资产并触发规范化组件重算。
3. 自动重算受影响的 CVE 匹配：
   - 版本满足漏洞范围 → 已确认受影响，生成/更新暴露组；
   - 版本不满足 → 不适用并关闭；
   - 仍无法确定 → 保留待核实，显示已尝试次数与下一次能力边界。
4. 已确认受影响可直接创建或关联发现，最终在同一工作台显示处理结果。

这样才形成“情报 → 我们的暴露 → 补证据 → 结论 → 发现/处置 → 关闭”的价值闭环。

## 5. 代码落点

| 工作 | 主要位置 |
| --- | --- |
| 组件级资产证据 | `db/risk_calendar.go:442` 的 `RiskIntelAssets` 改为加载结构化字段 + 规范化组件；新增纯函数解析器与表驱动测试；首期不改原始 `technologies` |
| NVD 三值规则求值与 lead | `server/risk_match_rules.go`（三值结果、冲突/缺失版本）、`server/risk_intel.go:909` 的 `RiskMatchIndex`、`db/risk_match_rules.go` |
| 结果存储与重算 | 新迁移：`match_evidence JSONB`、`risk_intel_leads` 及唯一键/索引；`db/risk_calendar.go:293` 的 `ReplaceRiskCVEMatches` 与同步事务一起重建 confirmed 和 leads，失败不清空旧快照 |
| 自动验证止损 | `db/risk_review.go:208` 的 digest 与 `:448` 最近证据；`db/risk_verification.go:1025` 自动候选；`server/risk_verification.go:222` 自动入口；新迁移增加 `fact_fingerprint` 与唯一部分索引 |
| 聚合队列与统计 | `db/risk_triage.go`、`db/risk_review.go`、`server/risk_triage_api.go`；lead 专用查询不能计入 confirmed 指标 |
| 首屏与日历 | `web/src/app/(main)/scan/risk-calendar/page.tsx`、`_components/risk-queue-panel.tsx` |
| 缺口闭环 | `db/asset_collection_gaps.go`、`db/asset_gap_product_version.go`（`product_version_missing` detector / 尝试与结果记录）、`db/risk_version_evidence.go`、`enrich/version_evidence.go`、`server/risk_version_evidence.go`（定向重算 API）、`server/asset_completion.go`、`server/asset_gaps_api.go`、`db/migrations/0187_risk_version_evidence.sql` |
| 时间与老化 | `db/risk_calendar.go:391` 的 `ON CONFLICT` 保留 `first_matched_at`（`cleared → active` 改为重置为新一轮）；`risk_intel_leads.first_seen` 同规则且历史迁移继承原 match 的 `first_matched_at`；`db/risk_calendar.go:782` 的 `fillIntelDays` 与 `:876` 的 `fillDistribution` 把全局 `disclosed_at` / `kev_added_at` 计数拆到独立“行业动态”查询并加时间窗参数，不再混入主日历；前端风险行/日历时间文案 |

## 6. 验收标准

### 覆盖与空态

- 当没有任何 active 匹配时，页面必须明确显示“当前没有已确认匹配”及原因（产品/版本证据覆盖 0），而不是只给一个空表或 20k 条行业 CVE。
- 外网资产、有规范化组件资产、可映射 NVD 产品资产、有可解析版本资产数可从接口按同一口径核对；不要把无关追踪像素版本算成风险覆盖。
- 未选择公司时，全球 CVE 数量不得进入“我们的风险”指标；行业动态必须单独标识。

### 两层匹配

- 有明确产品标签但无版本时，只出现在“版本待核实”，不计入“受影响资产”。
- 有真实版本且命中 NVD 版本范围时，才进入“已确认受影响”。
- 三值求值覆盖 AND/OR/NOT、版本区间、环境限制、多 configuration；NOT/缺失环境导致的 unknown 不能生成版本待核实 lead。
- `2.4.5` 与 `2.4.50`、仅 banner、长叙事 technology 文本、哈希/非法后缀不得产生错误确认；同资产同产品多版本冲突不任取一个。
- 一台主机多个组件各自版本可分别匹配，互不覆盖；`match_evidence` 可追溯到命中的组件与规则范围。
- 历史 v3 的 Craft CMS / jQuery 线索重新计算后必须归入“已验证组件存在但仍待核实版本”“版本待核实”或“不适用”，不能直接标成受影响，也不能丢失 42 条已确认产品存在的证据。

### 自动验证

- 同一稳定事实集下重复写入或结论变化的自动验证 observation，都不会改变建议有效性 digest 与 `fact_fingerprint`。
- 自动验证对同一匹配 + `fact_fingerprint` + mode 只创建一次请求，数据库唯一索引兜底；完成后不会因自身输出或 suggestion 重建再次排队。
- 版本待核实项不会自动执行 `version_probe`；现有 `asset has no recorded version to probe` 情况不再被轮询。
- 274 个未复现匹配不再持续增长请求；42 个已确认存在的匹配保持“已确认组件存在”且不被 supersede 淹没。
- 资产版本变化或用户手动重试时允许再次验证。

### 价值结果

- 首屏能一眼回答：已确认多少、待核实多少、逾期多少、已处理多少。
- 用 64 个 Craft CMS 指纹资产（10 个已确认产品存在）验证：默认展示为一个 Craft CMS 暴露组，计数去重为 64 个资产 / 4 个 CVE，而不是 256 条 CVE × 资产行或把 64 个都算成已确认受影响。
- 点击“补版本”后可以看到任务状态；采集完成后，暴露组自动变为已确认/不适用，并保留审计记录；产品版本缺口未接入前不得显示可执行成功。

### 时间与老化

- 当前 confirmed 或 lead 的老 CVE（含 v3 的 6 个 2012–2021 样本）必须出现在默认风险集合中并标“长期未修复”，不得因 `disclosed_at` 早于任何年限被过滤或降层；排序不因年龄变化。
- `kev_due_at` 已过的 KEV 无论 CVE 多老都计入逾期，不得归入历史或“过期”。
- 没有任何当前匹配 / lead 的全球 CVE 不进入默认风险与主日历；行业动态默认只返回近 90 天，切 30 / 90 / 180 / 全部时数量与接口条件一致，窗口外条目仍可在“全部历史”中查到且未被删除。
- 规则重算、matcher 升级不重置 `first_matched_at` / `first_seen`；`cleared → active` 重新激活按新一轮暴露起算；从历史 `confirmed_present` 迁移的 lead 不出现 `first_seen` 晚于原匹配时间的迁移痕迹。
- 暴露天数只来自系统记录，不以 `disclosed_at` 或其他估算替代。

## 7. 不做的事

- 不把全量 CVE 情报删除，只把它从默认风险判断中分离。
- 不按披露年份硬删除或硬隐藏当前仍命中的老 CVE；不把“老”当作失效理由，也不引入随时间衰减的风险分数。
- 不把弱 token 兜底重新当作正式匹配。
- 不为追求“有结果”而把版本未知直接写成受影响。
- 本轮仍只处理外网资产；内网、云的风险匹配继续保持明确的未覆盖状态，不显示为 0 风险。
- 不继续堆更多筛选器、徽标和 AI 自动化入口来掩盖证据链缺失。
