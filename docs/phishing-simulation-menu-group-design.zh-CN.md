# Suncrow 钓鱼演练模块设计方案（含 Evilginx 等价会话对抗场景）

> 状态：设计定稿，可进入实施；尚未编写功能代码  
> 版本：5.2 · 2026-12-28  
> 基线：Suncrow `v0.1.3`，数据库迁移至 `0178`  
> 范围：一个「钓鱼演练」菜单组内的两种联动场景、共享业务模型、权限、界面、接口、数据模型、代理网关、任务、安全边界与验收  
> 内部代号：`phishing`；场景模式：`awareness`（意识演练）/ `aitm`（会话对抗）

## 0. 结论摘要

Suncrow 新增一个独立菜单组 **钓鱼演练**。它不是两套产品，而是**同一模块、同一批业务对象、同一条活动流水线中的两种互补场景**：

1. **意识演练 `awareness`，默认模式。** 参与者访问受控静态页面，不出现真实登录表单，不接收密码、验证码或会话材料；重点是识别、揭示和培训。
2. **会话对抗 `aitm`，Evilginx 等价能力。** 使用签名站点适配器、专用反向代理网关、逐人 Lure、训练域与证书、加密会话证据和只读会话校验；重点验证 SSO、MFA、条件访问和检测体系能否识别代理式登录。

两种模式共享：

- 公司、授权窗口、演练计划、收件对象、固定名单、抑制名单；
- 邮件模板、培训内容、场景编排、发件人、SMTP、训练域、Webhook；
- 活动、审批、冻结快照、计划与窗口、逐人链接、重发、暂停、结束、撤销；
- 事件总线、培训进度、报告、导出、通知、审计和保留策略。

两种模式的区别只在**场景执行面**：

- `awareness` 的链接进入无输入控件的内容页面；
- `aitm` 的链接进入专用网关，由签名适配器把请求代理到已授权的真实身份提供商。

因此它们可以互相补充：同一演练计划可以针对同一批对象、同一主题，分别开展“意识演练”和“会话对抗”，复用邮件与培训，在同一报告中比较识别率、培训完成率和会话风险；也可以从一个意识场景克隆出会话对抗变体。**联动不等于原地切换**：活动模式在提交时冻结；把意识活动改为会话对抗必须生成新场景版本或新活动，重新满足高阶权限与审批。

Evilginx 能力不再是独立菜单或独立产品，而是 `phishing` 模块里的高阶场景。为控制风险，它仍然拥有独立能力位、独立开关、双人审批、隔离的数据面、加密保险库和急停，但这些只是同一模块内部的分级控制。

Suncrow 不内嵌 GoPhish 或 Evilginx，不兼容原始 phishlet，不接受任意 JavaScript，不提供反检测、会话导出或任意回放。

## 1. 定位与边界

### 1.1 一个模块、两种场景

| 维度 | 意识演练 `awareness` | 会话对抗 `aitm` |
| --- | --- | --- |
| 主要目标 | 识别演练、即时教育、培训闭环 | 验证身份链路对实时反代、凭据中继和会话风险的检测与阻断 |
| 页面来源 | Suncrow 固定组件生成的无输入页面 | 签名站点适配器代理的真实身份提供商页面 |
| 凭据 | 永不接收、永不转发 | 只在网关内存中随同一次登录请求转发上游，不落地明文 |
| 会话材料 | 不读取、不保存 | 默认仅保存不可逆证明；显式批准后才保存加密会话证据 |
| 默认结果 | 链接访问、明确参与、培训完成、主动上报 | 增加登录观察、凭据证明、会话证据、只读校验结果 |
| 执行面 | 面板内的独立公共页面监听（`suncrow` 进程，见 13.3.1） | 独立 `phishing-gateway` 数据面 |
| 权限 | `PhishOperate` | `PhishOperate + PhishAiTMOperate` |
| 适用对象 | 全员、部门、新员工、常规合规演练 | 已单独授权身份域与上游主机的红队、身份安全评估 |

### 1.2 联动关系

联动有四层，缺一层都不算真正整合：

1. **对象联动。** 两种模式使用同一 `Program / Audience / Recipient`。会话对抗不另建一套通讯录或抑制名单。
2. **内容联动。** 同一个主题可以建立一个 `awareness` 场景和一个 `aitm` 场景变体，两者共享邮件、培训、分类与标签；报告能按主题族、场景和模式汇总。
3. **活动联动。** 同一计划下可创建多个互补活动；同一封邮件可以指向不同场景的链接；同一收件人可以在不同活动中分别参与意识和对抗演练。参与者链接仍按“活动—参与者”唯一，不混用。
4. **结果联动。** 两种模式进入同一活动漏斗、事件和报告：意识模式看识别与培训；会话对抗模式额外看代理登录、凭据证明与会话校验；培训完成和主动上报按同一口径统计。

明确不做“自动升级”：把一个已经发送的意识活动直接改成会话对抗，会绕过收件人预期、审批和授权确认。转换只能通过 `克隆为会话对抗场景 → 生成新版本 → 新活动 → 高阶审批` 完成。

### 1.3 安全不变量

以下约束按模式生效，不是页面开关可以绕过的建议。

**全模块共同约束：**

1. 有效公司授权、有效演练计划、有效活动审批和当前门禁全部满足后才能投递或激活。
2. 只使用已证明归属的训练域和发件人域；只允许已批准身份域与上游主机。
3. 提交后冻结快照；任何影响对象、内容、模式、时间、限额或执行面的修改都会使审批失效。
4. 公司边界、站点边界和角色能力都做服务端校验，前端隐藏不是权限控制。
5. 撤销和终止不可逆；撤销后旧链接永久失效。暂停是可恢复状态，但恢复必须重新通过门禁；改变范围、模式或窗口才需要重新审批。
6. 不做检测规避，不根据安全网关、沙箱、爬虫、地理位置或客户端隐藏或替换内容。
7. 不提供任意 HTML/JavaScript/代理 URL，不接受原始 phishlet，不提供会话导出或任意回放。
8. 管理面与公共演练面隔离；公共请求不解析 Suncrow 管理 Cookie。

**`awareness` 额外约束：**

- 页面只渲染固定组件，无登录表单、密码框、OTP 输入或任意脚本。
- 不代理任何上游请求，不建立目标站点会话。
- 公共事件参数只接受闭集动作和一次性 nonce，拒绝任何凭证样式字段。

**`aitm` 额外约束：**

- 只允许签名适配器声明且与当前授权快照相交的上游主机；没有任意 `proxy_url`、CONNECT 隧道或开放重定向。
- 网关保持上游 TLS 校验，只终止自己训练域的证书；不得冒充上游域名。
- 明文密码、OTP、恢复码只存在于请求内存，不进入数据库、日志、事件、导出或错误页。
- 会话证据必须由公钥封装并单独加密，管理 API 不返回秘密值，页面不提供复制或下载。
- 会话有效性只允许调用适配器声明的固定只读端点；不做任意请求重放、账号操作或交互式接管。
- 默认关闭 `phishing.aitm.enabled`；高阶能力、双人审批、短时运行包和急停全部满足后才可运行。

### 1.4 明确不做

- 发件人伪造、Reply-To 欺骗、邮件头隐藏、邮件网关或安全设备规避。
- 相似域名、Punycode、短链、跳板域名或域名轮换建议。
- 伪装银行、支付、政务、消费邮箱等与本次授权无关的品牌或服务。
- 自定义浏览器脚本、远程脚本、第三方统计、iframe 代理、反沙箱或反爬虫逻辑。
- 保存明文密码、验证码、恢复码；导出 Cookie / Token；把会话交给浏览器接管。
- 把演练结果自动接入惩戒、绩效、离职或账号停用流程。
- 把模块与扫描、C2、WebShell、通用流量代理或 AI Agent 自动串联；Agent 和模型不能创建、批准、激活会话对抗活动。

### 1.5 合规前提

部署方必须确认适用法律、劳动合同、员工代表协商、隐私影响评估、内部政策和跨域要求。每次演练至少具有：

- 企业记录和一项有效 `company_authorizations`；
- 明确业务目的、负责人、沟通与投诉渠道；
- 收件范围、起止时间、处理流程和保留期限；
- 内容审批与发送审批；默认不能由创建人独自批准；
- `aitm` 场景还必须列出授权身份域 / 租户、上游主机、训练域、捕获模式和停止责任人。

## 2. 参考能力对标

| 能力 | GoPhish / Evilginx 中的含义 | Suncrow 统一模块中的实现 | 场景 |
| --- | --- | --- | --- |
| 收件人分组 | 手工或 CSV 管理对象 | 公司收件对象、固定/派生名单、抑制名单、导入预览 | 共用 |
| 邮件模板 | HTML/文本、变量、追踪 | 结构化邮件、固定变量、受控素材图片、纯文本替代；无追踪像素、无附件 | 共用 |
| 投递配置 | SMTP 主机、账号、发件人 | 已验证发件人、TLS SMTP、限额、只写密钥、健康检查 | 共用 |
| 活动编排 | 选模板、页面、分组和时间 | 草稿、提交、审批、冻结快照、调度、暂停、结束、撤销 | 共用 |
| 培训 | 培训页、完成记录 | 结构化培训、测验、服务端完成判定、宽限链接 | 共用 |
| Lure | 可投递的诱饵链接 | 逐人高熵令牌、过期、撤销、重发与归因 | 共用 |
| 时间线与统计 | 发送、打开、点击、提交、错误 | 统一漏斗；会话对抗增加代理和会话风险事件 | 共用并扩展 |
| Webhook / API | 事件推送与 REST 管理 | 事务 outbox、HMAC、SSRF 防护、统一人员 API | 共用 |
| 静态演练页 | 点击后展示的页面 | 固定组件、无输入控件、揭晓与培训入口 | `awareness` |
| Phishlet | 反向代理和站点适配 | 签名、不可变的 `SiteAdapter` 版本 | `aitm` |
| 反向代理 | HTTP/HTTPS 代理 | 独立 `phishing-gateway`，固定上游和目标门禁 | `aitm` |
| 域名与 TLS | DNS、证书、训练域 | DNS TXT 归属验证、证书引用、SAN/指纹与到期管理；v1 不内置 ACME 签发 | 共用，代理主机限 `aitm` |
| 凭据处理 | 采集表单值 | 只在内存中证明并转发，不保存明文 | `aitm` |
| Cookie / Token | 捕获并用于接管 | 可选加密会话证据；不可导出 | `aitm` |
| JS 注入 | 自定义脚本 | 仅平台签名内置浏览器桥 | `aitm` |
| 会话校验 | 使用会话访问站点 | 固定只读端点和租户匹配，不做任意回放 | `aitm` |
| 隐身、爬虫过滤 | 隐藏演练、规避检测 | 不实现 | 全部 |

### 2.1 对标边界

“对标”指覆盖安全演练闭环所需能力，不承诺兼容或等价替代：

- **对 GoPhish**：名单、模板、SMTP、排程、链接追踪、培训、报告、Webhook/REST 均有对应，并增加审批、公司隔离、审计与 `aitm`；但不接受 GoPhish 的任意 HTML/Jinja 模板，不兼容其 API，也不提供 GoPhish 数据导入。现有名单可走 CSV 导入重配，邮件/页面需按结构化模型重建。
- **对 Evilginx**：代理、lure、凭据中继不落地、会话观察、加密证据与只读校验有对应；不提供任意 phishlet、任意 JS、Cookie/Token 导出、浏览器接管、任意回放、反检测或爬虫过滤，协议支持以 13.8 的矩阵为上限。
- **覆盖面**：`aitm` 只能使用已签名、已通过兼容套件的适配器版本（首批范围见 13.8.1）；目录中没有的身份提供商不能创建会话对抗场景，不用通用透传兜底。这是与 Evilginx 社区 phishlet 数量相比的已知差距。

## 3. 产品架构

```text
          统一控制面：Suncrow server（API + 单例后台角色）+ PostgreSQL
           Program / Audience / Content / Scenario / Delivery / Campaign
             ├─ mode=awareness ──► 公共页面路由 + 无输入内容 + 培训
             └─ mode=aitm ───────► 同一活动状态机 / 链接 / 事件 / 报告
                                      │ 签发 Runtime Bundle
                                      ▼
                              phishing-gateway 数据面
                  Lure 校验 → SiteAdapter → 固定上游 → 证据封装
                                      │
                                      ├─► 真实身份提供商（TLS 校验）
                                      ├─► mTLS 闭集事件 → Suncrow 控制面
                                      └─► mTLS 密封证据 → phishing-evidence-worker
                                                               │ 每条证据独立 KMS key
                                                               ▼
                                                      只持久化 KMS 密文信封
```

### 3.1 为什么是一个模块

- 用户看到的是一个菜单组、一个活动列表、一个内容工作台和一个报告体系。
- 程序、名单、抑制、邮件、培训、审批、导出、通知和审计只有一套。
- 场景决定执行方式，活动只引用场景版本，不在 UI 中复制两套活动概念。
- 联动统计由同一 `campaign_id`、活动模式和事件血缘产生，不做跨库拼接。

### 3.2 为什么 AITM 数据面要隔离

代理和管理面隔离是技术边界，不是产品拆分：

- `phishing-gateway` 不访问 PostgreSQL、对象存储、通用抓包或管理会话；
- 只连接控制面同步地址、运行包声明的固定上游和受信证据 worker；证据包直接密封给 worker，不经过面板或通用存储；
- 不持有会话保险库解密私钥，只拿证据封装公钥；
- 运行包有租约，控制面不可达或授权失效时按到期失败关闭；
- 这样既保留同一产品闭环，也避免高敏感代理流量进入 HAR、回放、搜索或通用导出。

运行授权租约默认有效期为 90 秒，每 30 秒续租，接收端最多容忍 10 秒时钟偏差；单个活动硬窗口不超过 8 小时。控制面完全不可达时，网关最迟在本地租约到期后停止新请求和采集，不等待管理员再次操作。控制面可达时，吊销通过已建立的 mTLS 控制流向在线网关推送，运营目标是 10 秒内让新请求返回中性 410 并停止建立新会话；接口不会把“推送成功”当成所有离线网关已经停止。

同一个 `proxy` 精确主机同时只能由一个活动网关持有租约。HA 采用主备而不是多个网关同时服务同一主机：主节点失联后，备用节点只有在旧租约确定过期或吊销后才能接管；已有浏览器会话不迁移，旧入口按中性 410 结束，参与者可通过仍有效的 Lure 建立新会话。运行包和租约带单调递增的 revision 与网关身份，旧包、重复包和跨节点重放一律拒绝。

主备切换依赖入口也保持“单写者”：每个 `proxy` Host 的 443 只能指向当前持租约的一个网关，例如可迁移 VIP、按活动网关切换的目标组，或能按精确 Host 更新后端的管理入口。不能把同一个 Host 配成多个网关的普通轮询池，再期待没有租约的实例自行兜底；备用节点不接该 Host 的生产流量，直到取得新租约。控制面发布切换前要核对目标组摘要，旧节点确认或租约过期后入口才切到新节点。

### 3.3 运行时组成

模块只增加两个独立进程，不另建产品或控制面：

| 组件 | 职责 | 明确不负责 |
| --- | --- | --- |
| `suncrow` 面板 | 管理 API、公共意识页面、培训、控制面状态机、租约签发、事件与报告 | 不在公共请求线程内代理解密会话证据 |
| `phishing-gateway` | 专用 `proxy` 主机的 HTTP(S) 反向代理、Lure 与会话校验、最小证明、把证据密封给 worker、急停执行 | 不连 PostgreSQL、对象存储、通用抓包或管理会话，不持有证据解密私钥，不把待导入信封交给面板落库 |
| `phishing-evidence-worker` | 唯一持有 ingress 解包私钥；把网关证据导入每条证据独立的 KMS key；按短租约完成固定只读校验 | 不接受任意重放参数，不返回原始响应，不持有网关控制私钥，不回传导入前的明文信封 |

发送、调度、清理等短任务在 `suncrow` 内通过现有 `addSingletonRole` 注册为单例后台角色；小型单面板部署仍是一个服务进程。聚合报告导出复用现有 `export-job-worker` 和 `export_jobs`，只增加 `phishing_report` 类型；明细导出按 14.4 同步流式生成、不落库。`docker-compose.yml` 中的 `suncrow-worker` 是任务沙箱镜像的构建占位，不是本模块的通用后台进程，也不承载钓鱼演练。

### 3.4 部署拓扑

| 入口/网络 | 流量路径 | 网络与秘密约束 |
| --- | --- | --- |
| `page` 训练域 | 公网 TLS 入口按登记 Host 转到 `suncrow` 的独立公共页面监听（`SUNCROW_PHISHING_PAGE_LISTEN_ADDR`，见 13.3.1） | 只允许 `/t/*`、`/e/*` 的静态页面、培训与闭集事件；管理 `/api/*` 不能从该公开 Host 暴露 |
| `proxy` 训练域 | L4/TLS 透传或由网关终结，流量直接到 `phishing-gateway`，不到面板公网监听 | 每个精确 Host 只登记一个活动网关；不在入口层终止后把明文代理请求发给网关，也不在上游域签发训练证书 |
| 控制面私有网 | 网关/证据 worker → 面板内部 mTLS 监听；worker → KMS；网关 → worker | 使用独立容器网络或等价网络策略，只开放列出的端口；不挂默认网关、不挂数据库/Docker socket/共享抓包卷 |
| 运维与观测 | 面板/网关/worker 日志和指标到现有观测设施 | 网关访问日志默认关闭正文和查询串；至少保留闭集结果、字节数、时延和请求 ID，且请求 ID 不来自 Lure Token |

新增 `Dockerfile.phishing-gateway`、`Dockerfile.phishing-evidence-worker` 与 Compose 可选 profile，镜像必须按 digest 固定。`suncrow` 和 worker 可共用构建缓存，但最终镜像不同：网关镜像不包含 `db`、管理认证、Common Crawl/HAR、浏览器接管或对象存储 SDK；worker 镜像不包含数据库驱动和面板会话签名密钥。部署方案应把网关放在能直接承接训练域 443 的位置；只挂到反向代理后面的普通 HTTP 服务路径不算完成。

Compose 单机 profile 只能让一个 gateway 监听该主机地址；多节点 HA 必须由部署层提供上面的精确 Host 单后端切换能力。generic Kubernetes `Service` 负载均衡或普通反向代理 upstream 轮询不满足该条件，除非有独立控制器按 `/api/phishing/status` 中已确认的 host claim 将目标组精确切到一个 ready 实例。面板的网关“在线”心跳不能替代入口目标核对。

## 4. 权限与审批

### 4.1 新增能力

- `PhishOperate`：管理意识演练所需的收件对象、内容、场景、活动和报告。
- `PhishAiTMOperate`：在 `PhishOperate` 基础上管理站点适配器、创建会话对抗场景与活动、查看会话元数据、请求只读校验和停止会话对抗活动。
- `All` 包含两者；`Operator` 和 `Viewer` 默认都不包含。
- 拥有 `PhishOperate` 不能查看或修改 `aitm` 适配器、会话证据或激活会话对抗活动。
- 服务端把“有效的 AITM 操作能力”定义为同时具备 `PhishOperate + PhishAiTMOperate`；单独持有 `PhishAiTMOperate` 不生效。下文涉及 AITM 操作时均按此交集判断。
- 现有角色映射是固定的（`admin → All`、`operator → Operator`、`viewer → Viewer`），因此这套位落地后的实际效果是：只有 `admin` 持有 `PhishOperate` / `PhishAiTMOperate`，公司 grant 只负责把管理员限定到具体公司；`viewer` 仅能在有 `view` grant 的公司看聚合；`operator` 没有任何钓鱼能力。若部署需要“非管理员专职演练操作员”，必须另立可配置角色/成员体系，不能靠在实施时把新位塞进 `Operator` 来实现。直接推论：AITM 双人审批要求同一公司至少有两名持有 `operate + aitm_allowed` grant 的 `admin`，不足时该公司的 AITM 保持不可用。

下表中的公司数据操作还必须命中该用户的活跃 `phishing_company_grants`，具体边界见 4.1.1；没有 grant 的全局能力不自动获得业务数据访问。

| 操作 | 所需能力 |
| --- | --- |
| 查看概览、活动元数据和聚合报告 | `View`，且模块启用 |
| 查看姓名、邮箱、部门与逐人意识演练状态 | `PhishOperate` |
| 创建意识演练内容、场景与活动 | `PhishOperate` |
| 批准意识活动 | `PhishOperate + ApprovePolicy`；`two_person` 必须不是创建人，只有活动按 4.2 冻结为 `single_admin` 时允许同一创建人自批 |
| 管理意识页面、邮件、培训、投递 | `PhishOperate` |
| 创建/编辑会话对抗场景、适配器草稿 | `PhishOperate + PhishAiTMOperate` |
| 批准会话对抗活动或切换为会话证据模式 | `PhishOperate + PhishAiTMOperate + ApprovePolicy`，且不是创建人 |
| 查看会话元数据、请求只读校验 | `PhishOperate + PhishAiTMOperate` |
| 紧急暂停、结束或撤销任意活动 | `PhishOperate`；停止是风险降低动作，授权比创建和激活更宽 |
| 企业级停止本公司全部模式 | `PhishOperate`，只能停止调用者有公司范围的全部活动，包括当前操作者未获详情权限的 `aitm` 活动；`company_id=0` 不能扩成全系统 |
| 全系统停止 | `SystemAdmin + PhishOperate`；只枚举调用者本来有权管理的公司，每次停止写公司范围和操作人审计 |
| 管理训练域、发件人、SMTP、Webhook | `SystemAdmin`（即 11.3 的 `/delivery/*` 写接口；不要另开一套「或现有配置权限」的旁路） |
| 管理代理网关、信任根、证书引用、AITM 总开关 | `SystemAdmin`；全局策略还需 `ApprovePolicy` |
| 管理 `AITMPolicy`、授权身份域与上游范围 | `SystemAdmin + ApprovePolicy` |

任何 API 都不返回明文密码、OTP、Cookie 或 Token。会话证据即使对 `PhishAiTMOperate` 也只返回元数据。

AI Agent 与 MCP 不获得任何创建、批准、激活、恢复、停止或修改能力；后续如开放 MCP，最多只能读取聚合概览，不返回适配器、网关管理入口、会话元数据或证据。紧急停止由持证人员通过管理界面或 CLI 执行。

#### 4.1.1 公司范围不能复用现有全局公司权限

当前 Suncrow 的 `companies`、`ListCompanies` 和公司 API 是全局对象，没有用户—公司成员关系；`company_authorizations` 是演练法律授权，也不是操作者访问权。若只增加 `PhishOperate`，任何持有者都能选择所有公司，不能作为可落地的租户边界。因此 0179 增加模块专用的 `phishing_company_grants`，不改动其他模块的公司语义：

| 字段/状态 | 语义 |
| --- | --- |
| `user_id + company_id` | 一条有效授权；主键唯一；指向现有用户/公司，不删除历史操作者引用 |
| `access_level` | `view` 只允许聚合和汇总报告；`operate` 允许该公司的内容、对象、活动和相应报告。详细姓名/邮箱仍要求全局 `PhishOperate` |
| `aitm_allowed` | 仅表示该操作者可把已有 AITM 能力用于这家公司；不授予 `PhishAiTMOperate`，且 `proof_only/session_evidence` 仍需场景和审批门禁 |
| `granted_by/at`、`expires_at`、`revoked_at/reason` | 每对 `user_id + company_id` 只有一行**当前状态**（联合唯一，重新授予复用同一行）；每次授予、续期、改权限或撤销都追加 `phishing_audit_events`（操作者、旧/新值与原因），续期需重新写审批记录，不默默延长。过期或撤销立即失去范围，历史轨迹只在审计里而不靠多行 grant |

有效公司操作是“全局能力 ∩ 活跃 grant ∩ 公司对象归属 ∩ 模块门禁”。普通用户不能只凭 `View` 查看未授予公司的对象；错误公司统一 404。`SystemAdmin` 为配置、审计和紧急停止保留受审计的跨公司管理能力，但不能拿这个例外代替常规公司操作员授权。全系统紧急停止只枚举管理员可管理且模块中的公司，不接受任意公司 ID 列表扩权。

授予、续期、降权、撤销或令 `aitm_allowed` 失效时，必须在同一数据库事务把该用户在该公司范围内仍未消费的 `phishing_step_up_grants` 和 `phishing_step_up_flows` 置 `invalidated_at=now()`，再提交 grant 新状态与审计；`operate → view` 或收回 `aitm_allowed` 至少使公司级全部 purpose 失效，任何永久失效的作用域凭证都不能因日后重新授权而复活。法律授权 `company_authorizations` 被撤销时也同样失效该公司全部未消费 step-up，并向活动写停止意图；回调即使晚到也只能被已失效的 flow 条件更新拒绝。只读查询的五分钟窗口只是在凭证有效期间最多可重复使用，不是撤销/降权后可继续五秒、五分钟或复活旧凭证的豁免。

必须区分两种“授权”：计划绑定的现有 `company_authorizations` 是开展演练的法律/业务授权，它到期或被撤销时，引用它的所有模式活动立即进入 `revoked`，不能靠暂停、补票或重新登录恢复；`phishing_company_grants` 是某个管理员能否操作该公司的人员访问控制，单个普通操作者或创建人的 grant 到期/撤销只立即阻断该用户，不自动把公司内其他仍有效审批的活动全部撤销。若失去资格的人正是 AITM 当前批准票的审批人、或公司不再有两名合格候选，则按审批失效流程暂停并重开审批轮次；若只是无关操作者离开，活动继续按原审批和窗口运行。公司仍有合法授权但已没有任何持有活跃 `operate + PhishOperate` 的停机操作者时，系统生成管理告警并允许 `SystemAdmin` 走急停，但不能把“无人在线”伪装成法律授权撤销或自动延长窗口。

授权由具备 `UserAdmin + PhishOperate` 的管理员维护并执行 `company_grant_write` step-up；授予或撤销 `aitm_allowed` 还需要 `ApprovePolicy`。角色是固定映射（`admin` 才持有 `UserAdmin`，且 `All` 已含两个钓鱼能力位），所以维护 grant 不要求维护者自己先持有目标公司 grant，首个 grant 不会死锁；跨公司维护本身写 `phishing.company_grant.*` 审计锚点。管理员给自己授予 `aitm_allowed` 只增加一名合格候选，不能绕过两人门槛。创建者和审批人仍必须是两个不同用户。计算 AITM 获批资格时，只统计未禁用、有活跃 `operate + aitm_allowed` grant 且同时持有 `PhishOperate + PhishAiTMOperate + ApprovePolicy` 的用户；某公司不足两人就让该公司新 AITM 激活门禁失败。审批票是历史事实，不因后来降权而删除，但只有在门禁时审批人仍满足同一公司、同一能力与 grant 条件才计入；离开公司、禁用、角色/能力变化、grant 到期或撤销、`aitm_allowed` 被收回，都使该票失去未来效力。激活、恢复和每次续租都必须重验所依赖的票与公司仍有两名合格候选，不能把“当时批过”当成永久授权；失效时撤销新租约并把活动停在安全状态，须产生新的审批轮次才能继续。

现有 `/api/companies` 与全局公司选择器继续服务其他模块；钓鱼页面只显示 `/api/phishing/status` 返回的可用公司集。当前选中的全局公司不在其中时，钓鱼页面显示无权限而不向业务接口发请求。仅在前端过滤列表不构成权限控制。

### 4.2 审批与模式联动

- `two_person` 是默认和规范模式：创建人不能批准自己的活动。
- 只有 `awareness` 允许 `single_admin` 例外：它是“创建人不得批自己”的唯一例外，允许同一名同时具备 `PhishOperate + ApprovePolicy` 与目标公司 `operate` grant 的管理员批准自己创建的 awareness 活动；仍须逐次提交固定确认短语并填写原因，页面持续显示“单人审批”告警，decisions 记录 `approval_mode=single_admin` 与自批关系。该模式只冻结在本次提交快照，不能作为账号级豁免；后续改成 `two_person` 必须重新提交，`single_admin` 票也永远不能用于 `aitm` 或跨公司复制。
- `aitm` 永远不允许 `single_admin` 或同人双角色；公司中必须至少有两个满足相应 grant 与 `PhishOperate + PhishAiTMOperate + ApprovePolicy` 的活跃用户，否则该公司的会话对抗功能保持不可用。
- 这里的“双人审批”是职责分离而不是两张批准票的法定人数：`aitm` 只需一名与创建人不同的当前合格审批人提交一条 `approve` 决定，前提是公司此刻仍有至少两名合格候选；创建人本身是否在这两名候选人中不改变“批准人必须不同”的要求。第一个 `approve` 原子推进对象状态与 `revision`（**不**改动 `approval_round`；轮次只由 `submit`/`reopen-approval` 递增）后，第二个并发或随后到达的 `approve` 只能按已改变的对象 revision 与当前状态收敛，不能再追加第二张批准票或再次推进状态。`reject` 同样只需一名当前合格的非创建人，且一旦拒绝即为终态。并发安全由数据库唯一性兜底而不能只靠先读后写判断：`phishing_approval_decisions` 除同一审批人同轮唯一外，还对 `(campaign_id, approval_round)` 在 `decision='approve'` 和 `decision='reject'` 上分别建部分唯一索引，同一轮至多落一条批准和一条拒绝；并发输家不插入第二行，批准对已离开 `pending_approval` 的对象返回 `invalid_state`，拒绝遇到已确定终态只做幂等重放或返回当前状态。
- `awareness` 审批人需要该公司的 `operate` grant、`PhishOperate + ApprovePolicy`。
- `aitm` 审批人需要该公司的 `operate + aitm_allowed` grant、`PhishOperate + PhishAiTMOperate + ApprovePolicy`，且必须单独确认身份域、捕获模式和固定只读校验范围。
- 克隆意识场景为会话对抗场景时：保留邮件、培训目标、建议受众和主题关联，但创建新的场景草稿；原意识场景不变。
- 已批准的意识活动可以“克隆为会话对抗活动”，系统预填共享内容并强制进入新的 `draft`；不能直接修改 `mode`。
- 会话对抗活动不能降级为意识活动以绕过撤销和审批；需要结束旧活动后新建意识活动。
- 暂停、结束、撤销不需要二次审批；安全动作必须快于流程。
- 停止权限与启动权限分离：持有该公司的活跃 `operate` grant、没有 AITM 操作能力的 `PhishOperate` 仍可紧急停止该公司所有演练，但不能查看会话详情、恢复或重新激活。

### 4.3 功能开关

- 每个开关分两层：部署环境变量是硬上限，数据库设置是管理员在界面中控制的期望值。有效值只能是两者同时为真；UI 不能打开环境变量未允许的能力。
- `SUNCROW_PHISHING_ENABLED=0`（默认）时整个菜单组对普通用户不可见，除 `GET /api/phishing/status` 外的模块 API 返回统一的 `phishing_disabled`（`/status` 仍返回 200 的 `effective_enabled=false`，供前端隐藏入口与部署探针使用）；设为 `1` 后才允许管理员设置运行时 `phishing.runtime_enabled`。
- `SUNCROW_PHISHING_AITM_ENABLED=0`（默认）时意识演练可正常运行；会话对抗场景、适配器、网关路由和历史会话元数据对普通用户不可见，`SystemAdmin` 可看到配置入口和“未启用”横幅。
- 关闭 AITM 时，所有运行中的 `aitm` 活动先进入强制撤销：撤回 Lure、运行包和网关路由，再关闭开关。
- 全局关闭不删除历史活动；历史数据按保留和销毁策略处理。
- 若目标公司中不足两名具备 grant 与 `PhishOperate + PhishAiTMOperate + ApprovePolicy` 的审批人，系统阻止激活 AITM 活动并在设置页说明原因；不能用 `single_admin` 绕过。

### 4.4 配置来源与启动门禁

高风险配置不使用扁平键值 `/api/settings` 保存：开关上限来自环境变量，运行期望值和版本化策略来自 `phishing_settings` / `phishing_aitm_policies` 等类型化记录，秘密只保存密钥库或文件引用。具体来源如下：

| 配置 | 来源 | 规则 |
| --- | --- | --- |
| 模块/AITM 部署上限 | `SUNCROW_PHISHING_ENABLED`、`SUNCROW_PHISHING_AITM_ENABLED` | 默认 `0`；只在进程启动时读取；AITM 上限为 1 而模块上限为 0 时面板拒绝启动并给出明确错误 |
| 运行期开关、保留上限、全局停止 | 数据库类型化配置与管理 API | 不能超过部署上限；每次签发、续租和执行急停前重读，不能使用进程缓存覆盖已生效的停止 |
| AI 辅助生成 | 部署硬上限 `SUNCROW_PHISHING_AI_ASSIST_ENABLED`（默认 `0`）+ `phishing_settings` 的 `ai_assist.enabled`（默认 `false`）；模型复用现有全局 LLM（`s.globalProviderWithProfile()`，即 `llm_profiles` 活动配置或环境配置） | 两层开关同时为真且全局 LLM 可用时才提供内容草稿建议；不在本模块另存模型密钥或 provider 配置；LLM 不可用/超时/输出不合 schema 时只禁用或报错，不影响人工编辑、提交流程和已发布内容 |
| 私有控制监听与信任锚 | 面板的 `SUNCROW_PHISHING_INTERNAL_LISTEN`、服务端证书/私钥、客户端 CA；网关/证据 worker 的 `SUNCROW_PHISHING_CONTROL_URL`、客户端证书/私钥、服务端 CA | 必须为私有 mTLS 网络；文件缺失或证书不可读时，AITM 上限只能保持关闭；不能复用公共 API 的明文反向代理信任链 |
| 控制面恢复围栏 | 面板/网关外部配置 `SUNCROW_PHISHING_CONTROL_GENERATION`、固定签名根与 key_id，密钥私钥由 HSM/密钥库持有；网关本机有独立受信配置 | generation 只能由部署外部在恢复/重新登记时单调提高，普通设置 API、数据库回档和活动写入都不能修改。缺失或不一致时 AITM 保持 `blocked`；普通运行不轮换，恢复流程按 16.1 先切断入口、重新登记后再开放 |
| 证据封装/解包 | 网关只读 `SUNCROW_PHISHING_EVIDENCE_WORKER_URL`、`SUNCROW_PHISHING_EVIDENCE_WORKER_CA_FILE`、`SUNCROW_PHISHING_EVIDENCE_PUBLIC_KEY_FILE`；证据 worker 独占 ingress 私钥并监听 `SUNCROW_PHISHING_EVIDENCE_LISTEN_ADDR` | 公钥可按 `key_id` 多版本；私钥不得挂载到面板或网关。证据不先经过面板；该项缺失时只允许 `proof_only`，`session_evidence` 保持不可用 |
| 可销毁证据密钥 | `SUNCROW_PHISHING_EVIDENCE_KMS_URL`、worker 的短时 mTLS 凭据和密钥命名空间 | 每条证据使用可独立撤销/销毁的 KMS key；没有可用 KMS 时 `session_evidence` 不可用，不能退化为长期静态 DEK 或普通数据库备份 |
| 网关门禁与监听 | `SUNCROW_PHISHING_LISTEN_ADDR`、mTLS 证书/私钥/CA、`SUNCROW_PHISHING_GATEWAY_ID`、状态目录 | `phishing-gateway` 任一必需项缺失即退出；不接受明文控制通道或把私钥放入运行包 |
| 证据 worker | mTLS 凭据、控制 URL、ingress 解包私钥、KMS 凭据 | worker 任一必需项缺失即退出；不得回退到任意浏览请求或把私钥交给面板代检 |
| SSO step-up 回调 | 面板新增可选 `SUNCROW_PHISHING_STEPUP_OIDC_MICROSOFT_REDIRECT_URL`；client id/secret、tenant 和 allowed tenants 复用现有 `SUNCROW_OIDC_MICROSOFT_*` | 未设置、普通 Microsoft 登录回调未配置或配置无效时，纯 SSO 账号没有 step-up（本地密码账号不受影响）。该值必须是可解析的绝对 `https://` URL，无 userinfo、query、fragment，路径精确等于 `/api/phishing/step-up/oidc/microsoft/callback`，且规范化后的 host（含显式端口）必须与现有 Microsoft 登录回调 URL 相同；启动时对解析结果比较，不做字符串前缀匹配。缺失或不一致时禁用 OIDC step-up 并给出配置原因，不能把任意 Host 当回跳页；同一 Entra 应用仍需登记第二个重定向 URI，并沿用现有允许租户校验 |
| 训练域证书（`proxy` 主机） | 网关本地只读证书卷里的 PEM 证书/私钥对，或密钥库引用；面板数据库只存引用 ID、SAN、指纹与到期时间 | 证书与私钥不进入数据库、管理 API、运行包或日志；网关服务该 Host 前核对证书 SAN、指纹与引用一致，不符即拒绝该 Host；v1 不内置 ACME 客户端，签发/续期由运维完成，面板只做到期告警并到期前阻止新活动 |
| 公共页面监听 | 面板的 `SUNCROW_PHISHING_PAGE_LISTEN_ADDR`，以及 `SUNCROW_PHISHING_PAGE_TLS_CERT_FILE` / `_KEY_FILE` 或显式 `SUNCROW_PHISHING_PAGE_BEHIND_TLS=1` | 监听地址为空时页面域不可用并在 `/status` 报出；地址非空时必须二选一：证书对直接 TLS，或显式确认由受信 TLS 入口终止并保留原始 Host；两者都没有时面板拒绝启动。证书不覆盖已登记的页面域时该域保持不可用，不回退到明文或通配证书 |
| 客户端地址与受信代理 | 复用现有 `SUNCROW_TRUSTED_PROXIES`（`server.ParseTrustedProxies`，逗号分隔 CIDR，空表示不信任任何代理）与 `clientIP(r, s.trustedProxies)` 的取址规则 | 只有 TCP 对端落在受信 CIDR 内才解析 `X-Forwarded-For`，且从右向左跳过受信跳点、取第一个非受信跳点；对端不受信时忽略任何客户端自报头，只取对端地址。取址结果只用于 `step-up` 与公共页面的短期限速摘要（见 11.5.1、13.3.1），不写入事件、审计、日志或报告，也不参与 `Origin` 同源判定（13.3.1 的期望 scheme/端口仍只来自监听配置） |

启动与 `ready` 不是同一件事：结构性配置错误阻止相应进程启动；审批人不足、无健康网关、无可用适配器或存储降级只使 AITM 模式不可用，并把原因写入 `/api/phishing/status`，不影响已运行的意识模式和面板本身。部署 smoke test 必须分别覆盖 `proof_only` 在无证据 worker 时可用、`session_evidence` 在 worker 缺失时不可用。

step-up 可用性按用户计算而不是全局开关：有本地密码的账号可走当前密码；纯 SSO 账号只有在 Microsoft OIDC 已配置且能返回可验证的新鲜 `auth_time` 时才可用。没有任何高阶认证方式的用户可以浏览其普通权限范围，但 AITM 审批、逐会话详情和其他需要 step-up 的动作保持禁用；紧急停止仍可用。这不能通过回退到普通登录会话绕过。

## 5. 菜单与信息架构

### 5.1 侧边栏

只保留一个分组和三个一级入口：

```text
钓鱼演练
  ├── 概览       /phishing             Gauge          View
  ├── 活动       /phishing/campaigns   Send           View
  └── 内容       /phishing/content     PanelsTopLeft  PhishOperate
```

- 概览回答“现在怎样、风险在哪里、有什么待办”。
- 活动回答“正在跑什么、涵盖哪些模式”。
- 内容回答“用什么邮件、页面、培训、场景和适配器”。
- 会话证据、站点适配器、网关状态不单独占菜单。

### 5.2 路由表

| 路由 | 页面 | 说明 |
| --- | --- | --- |
| `/phishing` | 概览 | 运行态、待办、授权风险、近期活动和 AITM 风险摘要 |
| `/phishing?view=insights` | 洞察 | 趋势、场景/模式对比、培训闭环 |
| `/phishing/campaigns` | 活动 | 可按模式、场景、状态、负责人、公司筛选 |
| `/phishing/campaigns/new` | 新建活动向导 | `PhishOperate`；会话对抗需额外能力 |
| `/phishing/campaigns/detail?id=...` | 活动详情 | 动态显示场景对应 Tab |
| `/phishing/campaigns/detail?id=...&tab=report` | 活动报告 | 共享漏斗与按模式扩展 |
| `/phishing/campaigns/detail?id=...&tab=sessions` | 会话证据 | 仅 `aitm` 且具备 `PhishAiTMOperate` |
| `/phishing/audiences` | 对象库 | 工作流子页面 |
| `/phishing/content` | 内容工作台 | `tab=emails / pages / training / scenarios / adapters` |
| `/phishing/content/scenario?id=...` | 场景编排器 | 选择意识页面或会话对抗适配器，绑定邮件与培训 |
| `/system/settings#phishing` | 系统设置 › 钓鱼演练 | 复用现有 `SettingsLayout` 分类；定位到 `phishing` 分类，内部项为策略、域名、发件、SMTP、Webhook、会话对抗 |

列表筛选、Tab、分页写入 URL query。详情统一使用 `?id=`。系统设置页当前由本地 reducer 和 `SettingsLayout` 管理分类，路由中没有 `section` 参数；实施时给它补一个最小 hash 定位器（`#phishing` 选择分类，`#phishing-policy` 等定位条目），不能只在文档里假定参数已经存在。

侧边栏始终只有 5.1 的三个一级入口；`/phishing/audiences` 是对象库/工作流子页面，只能从概览待办、内容工作台和活动向导中已有受众链接进入，不新增第四个常驻菜单，也不改变 `View`/`PhishOperate` 的导航边界。

### 5.3 联动入口

- 场景编辑器提供“基于此意识场景创建会话对抗变体”，只复制邮件、培训、主题和标签，创建新草稿。
- 活动列表支持按同一计划或同一主题查看意识演练与会话对抗的并列结果。
- 报告可在同一计划下，用互斥参与者快照或非重叠时间窗比较两种模式；重叠时显示受污染提示，且不把同一员工跨活动拼成个人画像。
- 适配器 Tab 仅对有 `PhishAiTMOperate` 的用户显示；没有能力的用户看到的是同一内容工作台，但不会看到适配器入口。

## 6. 领域模型

### 6.1 演练计划 `Program`

公司内长期治理容器，字段至少包括：

- `company_id`、名称、目标、状态、负责人、沟通与投诉负责人；
- `authorization_id`、业务时间窗、时区、审批模式；
- 每日发送上限、单活动人数上限、保留策略；
- `allowed_recipient_domains` 与可用投递配置关联；
- 可选的一对一 `AITMPolicy` 关联：允许的授权身份域、上游主机、捕获模式和网关范围。没有该策略时只能创建意识场景。该关联在 0180 扩展迁移中建立，不修改 0179 的已发布列定义。

`AITMPolicy` 是计划下由 `SystemAdmin + ApprovePolicy` 单独批准的窄范围：授权身份域 / 租户、允许的上游主机、允许的捕获模式、允许的网关、最大租约和会话证据保留上限。策略带版本与摘要；场景、活动和网关运行包只能取当前批准版本集合的子集，不能自行扩大。

`Program.status ∈ {draft, active, archived}`：`draft` 可编辑但不能绑定或提交活动；只有 `active` 才能新建活动并提交，且必须同时有有效的 `company_authorizations` 与计划授权窗口；`archived` 只读保留，不能新建活动或修改，已有活动仍按自身状态运行/暂停/撤销，重新满足权限与授权门禁后可恢复为 `active`。计划只在 `draft` 且从未被任何活动或场景修订引用时允许删除，否则只能归档；归档或删除计划不删除活动、审批、审计或证据，也不取消进行中的停止与证据销毁任务。

修改计划的 `authorization_id`、业务时间窗、时区、`allowed_recipient_domains`、每日上限、单活动人数上限、保留策略或 `AITMPolicy` 关联时，新值只对之后提交的活动生效，但保存事务必须同时重算所有未终态活动与新限制的交集：仍满足的继续使用原审批票，不再满足的按 7.3 写 `scope_changed` 并停止（法律授权被撤销时为 `revoked`），不能只约束新活动而放任已提交活动超出新限制；保存前界面显示受影响的活动数量，不静默扩大或放宽任何既有冻结范围。

### 6.2 收件对象与名单

- `Recipient`：邮箱密文、邮箱查找 HMAC、可选显示名密文、语言、部门键与部门密文、外部伪名引用。
- 邮箱只接受裸 `addr-spec`，不接受带显示名的整段字符串、控制/换行字符、注释或路径；域名按 IDNA 规范化后转小写 A-label，本地部分做 Unicode NFC 但默认不强行小写。v1 不自动去除 Gmail 点号、`+tag` 或厂商别名，避免把不同邮箱误合并或绕过抑制；确认策略允许时才可按域规则生成运营去重键，且必须同时保留原始规范化键。每条对象记录 `canonicalization_version`，只有在公司锁下回填并验证无碰撞后才能升级规则；`company_id + 规范化邮箱 HMAC` 唯一，HMAC 输入是上述版本化规范值，不是界面上的大小写变体。
- `Audience`：固定成员或派生条件；派生名单提交时必须展开并冻结成参与者快照。
- 角色邮箱、共享邮箱、外部域、抑制对象默认拒绝。
- 两种演练共用同一对象库和抑制名单，但记录必须有作用域与来源：`all` 硬抑制阻止两种模式的后续投递与重发，`training_only` 只阻止培训邀请，不阻止评测邮件；手动加入、参与者退订、法务/外部拦截和导入命中不能混成一条没有来源的布尔值。加入在任何投递领取前即时生效，历史发送事实不删除；解除 `all` 需要目标公司 `operate`、`PhishOperate` 和一次性 `suppression_release` step-up，并写旧/新状态、原因与操作者，平台级/法务来源不能由本模块解除；`training_only` 只能由同一参与者的显式重新订阅或管理员带原因纠正，不能因发新活动自动清空。解除是追加释放事实，不能抹掉原先加入抑制的审计。
- 收件对象/名单导入分两步：先上传到大小上限内的临时区并做只读预检，返回总行数、规范化后重复、坏邮箱、外部域、角色邮箱、抑制命中与逐行闭集错误；操作者确认后再以单个数据库事务创建批次、对象、名单成员和审计，任何一行未通过整批不生效，不能“先导成功一部分”。文件只接受有固定表头的 UTF-8 CSV/JSON，重复列、未知列、超长行、公式前缀和二进制内容都拒绝或作为纯文本，不执行任何单元格公式/链接；错误响应不回显整份邮箱。导入成功后立即删临时文件，失败最迟 1 小时清理，重试以请求幂等键和文件摘要判重，不能靠客户端文件名。

### 6.3 内容与公共部分

`Email`、`Page`、`Training` 都使用不可变 `Revision`：

- `awareness` 的 `Page` 只能是固定组件、无输入控件、无任意脚本的静态演练页。
- `Email` 的按钮只使用抽象动作 `primary_lure` 或培训入口，不写死目标 URL；`primary_lure` 在发送时由活动按场景模式解析。因此同一邮件版本可以复用于意识场景和会话对抗场景。
- 邮件不接受任意 URL；可选的固定按钮只能指向已发布的培训版本或组织内部上报入口。
- `Email` 不提供附件、内嵌远程资源、自定义追踪像素或已读回执：v1 没有 `email_opened` 事件，也不注册像素路由，“打开”只按 `/t/` 入口的 `link_opened` 计；图片只能引用 6.3.3 素材库或平台内置素材，经同源内容寻址路径提供，纯文本替代版本用文字与 alt 文本表达同样信息。
- `Training` 对两种模式共用，完成判定在服务端。
- 模板变量只含展示字段，不含密码、Token、链接或用户输入。
- **语言口径**：一个活动冻结一个场景修订，因而只有一个 `locale`；所有参与者收到同一语言的内容，不按 `Recipient.language` 在发送时切换模板或做机器翻译。多语言演练用同一计划下的多个活动（各自选对应 `locale` 的场景修订）并保持互斥参与者快照；`Recipient.language` 只用于名单筛选与报告按语言聚合。参与者语言与活动 `locale` 不同时，向导在提交前显示数量提示但不阻断，发送内容仍以活动冻结的 `locale` 为准。

联动培训按 `(campaign_id, participant_id, training_revision_id, trigger)` 只创建一次邀请事实，`trigger` 为闭集 `manual / after_proof / after_session_check / campaign_end`；同一事实的 SMTP 临时失败重试与操作者显式“重发培训提醒”都只新增发送尝试（重发会撤销旧培训链接并签发新链接，见 6.7），不产生第二条邀请事实或第二个培训实例。

| `trigger` | 事实何时创建 | 允许发送的状态与窗口 |
| --- | --- | --- |
| `after_proof` | `running` 期间首个闭集凭据证明提交时 | 仅 `running` 且未进入结束意图；`paused` 时暂不领取，恢复后仍在 `send_until` 内且门禁通过可继续，`finish`/`revoked` 或授权失效则取消 |
| `after_session_check` | `running` 期间一次终态校验得到允许的闭集结果时（`provider_error` 不算完成，`wrong_realm` 也不能冒充有效演练结果） | 同 `after_proof` |
| `campaign_end` | 活动**正常**进入 `completed` 的同一事务（从 `running/paused` 排空完成或自然到期后确认完成），仅对尚未 `training_completed` 且未被抑制的参与者 | 仅 `completed` 且未撤销、授权仍有效，并在进入 `completed` 时刻起 24 小时补发窗与培训链接到期之前发送；窗口结束仍未发出的任务转 `cancelled`；`window_expired_before_start`、`activating` 超时或 `cancelled` 不产生此触发 |
| `manual` | 有权限操作者通过 11.2 的培训邀请接口显式触发时 | 仅 `running/paused/completed`，且不晚于授权结束与培训链接到期；`draft/pending_approval/scheduled/blocked/cancelled/revoked` 一律拒绝 |

所有触发在创建事实、每次领取发送与重发时都重验：活动未撤销、法律授权有效、参与者未被 `all` 或 `training_only` 抑制、尚未 `training_completed`。暂停不领取新发送但保留未到期任务，`finish`、`revoked`、法律授权失效或参与者被移除时未领取任务立即转 `cancelled`，不补发迟到邮件；培训修订之后转 `retired` 只阻止新场景引用，不影响本活动已冻结快照继续邀请与完成（与 6.3.2、6.4.1 一致）。同一参与者获取多条会话、重复打开、重复调用邀请接口或 SMTP 重试都命中同一触发键；已经 `training_completed` 的参与者不再收到任何邀请或提醒。“培训完成后才允许结束”只存在于人工流程提示，不阻塞暂停、结束或撤销。

培训邀请与提醒的邮件内容不复用 lure 的 `Email` 修订，也不接受作者或 AI 编辑：统一使用随 Suncrow 发布的固定系统模板（按活动冻结 `locale` 渲染，缺该 locale 时回退平台默认 `en`），正文与纯文本替代版只包含计划/活动显示名、培训标题、一个指向活动冻结 `page` 主机的 `/e/{opaque-education-link}` 绝对链接、有效期说明与退订说明，不含 lure 文案、模板变量或作者 HTML。发送沿用活动冻结的已批准发件人、SMTP 配置、限额与抑制校验；每个邀请事实的显式提醒最多 3 次（`link_rotations ≤ 3`，每次撤销旧培训链接并签发新链接），超过返回 429 `rate_limited`，SMTP 自动重试不计入该次数。

#### 6.3.1 AI 辅助内容草稿

内容工作台提供可选的 AI 辅助起草：模型只帮助有 `PhishOperate` 且具备该公司 `operate` grant 的操作者写**草稿建议**，不拥有身份、不调用任何状态变更接口、不进入 MCP/Agent 工具，也不能保存、提交、批准或发布。人点击“采用为草稿”后，才走 6.3 的正常创建接口写入新的 `draft` 修订；AI 输出在未采用前不构成任何 `Revision`。这延续 4.1“模型不能创建、批准、激活”，不是给模型授权。

| 生成任务（闭集） | 允许产出的字段 | 硬性限制 |
| --- | --- | --- |
| `email_copy` | 主题、预览文本、结构化正文块（标题/段落/抽象按钮 `primary_lure` 或培训入口） | 变量只能引用已注册的展示字段（如 `{{first_name}}`、`{{department}}`）；不得写 URL、HTML 标签或像素 |
| `training_copy` | 培训卡片文案、单选/多选题干与选项、解释 | 正确答案由人工在编辑器中确认；不生成自由文本答题 |
| `page_draft` | 从平台发布的固定布局目录中选 `layout_id` 与主题预设 `theme_id`，按该布局的槽位规则从固定组件目录挑选组件、排序，并填充标题、正文、揭示/教育文案与按钮文案；可选图片只能取批准素材库的 `asset_id` | 输出是结构化 JSON（布局 ID、主题 ID、组件实例与槽位文本），必须整份通过目录与槽位 schema 校验；按钮动作仅 `continue_to_training` / `close`；不生成 HTML/CSS/JS、自由布局或颜色值、图片 URL、表单、输入控件、iframe、外链或跳转逻辑 |
| `page_copy` | 仅对已有意识页草稿的槽位文本做改写 | 不改布局、组件、主题、动作；同样拒绝 HTML/URL/脚本与未知占位符 |
| `scenario_meta` | 名称、分类、难度、预计时长、培训目标、标签 | 只能从现有 taxonomy 选择，不新建分类 |

- **明确不生成**：`aitm` 适配器 manifest、代理页模板或改写规则、任何真实 IdP/品牌登录页、凭据或 OTP 收集/回传文案、反检测或规避文案。请求涉及这些内容时直接中性拒绝并写审计，而不是生成后再过滤。
- **提示词数据边界**：发给模型的只有操作者写的有界 `brief`（≤2,000 字符）、所选 `kind`/`locale`/模板与组件 schema、允许的 taxonomy。绝不发送名单、邮箱、姓名、参与记录、事件、会话元数据、证据、SMTP/Webhook/密钥配置或任何公司秘密。调用走现有全局 provider（`s.globalProviderWithProfile()`），`CompletionRequest` 不带 `Tools`，单次超时 ≤20 秒并限制 `MaxTokens`。
- **输出按不可信输入处理**：只接受严格 JSON schema 允许的字段，未知字段丢弃并计数；每个字符串有长度上限，拒绝控制字符、`<`/`>`、`javascript:`、任何 URL scheme 和未知变量占位符。`page_draft` 中任何不在目录里的 `layout_id`／`component_id`／`theme_id`／`asset_id`、超出槽位数量或长度、或违反布局允许组件集合的组合整份拒绝，不做部分采纳；前端只用目录里的固定渲染器渲染纯文本，绝不把模型输出当 HTML。
- **主题护栏**：生成主题必须命中组织已启用的演练 taxonomy 分类；默认不启用冒充高管、恐吓威胁、财务欺诈类主题，需管理员在 taxonomy 中显式开启。请求和输出做品牌/凭证关键词检查，命中即拒绝。
- **采纳与溯源**：`POST /api/phishing/content/ai-drafts` 只返回建议与 `generation_id`，不落业务表；采用时在既有内容创建请求里带 `ai_generation_id`，服务端确认它属于当前用户/公司、30 分钟内有效且未被采用后，才创建 `draft` 修订并记 `origin = ai_assisted_draft`。页面草稿保存的是结构化页面定义（`layout_id`、`theme_id`、组件实例与槽位文本），编译成静态 HTML 仍由现有内容编译器完成，编辑器的只读预览用同一编译器渲染；编辑器先以 diff 展示“将写入的内容”，不自动覆盖已有草稿。审批页对含该来源的修订显示“AI 辅助草稿”标签，审批要求不因 AI 辅助而降低。
- 采纳在同一事务先插入修订，再以 `UPDATE phishing_ai_generations SET adopted_revision_id=$new WHERE id=$id AND company_id=$company AND user_id=$caller AND expires_at>now() AND adopted_revision_id IS NULL` 条件占用，影响行数必须为 1，否则整个修订回滚；表对 `adopted_revision_id` 建部分唯一索引。代做/转交请求不能改生成记录的 owner/company，模型输出未落库因此服务端只保证来源标识与单次占用，不把它宣称为内容逐字一致证明。
- **配额与审计**：按用户限速与令牌预算（默认每 10 分钟 10 次、每日 100 次，可下调），预算和 provider 并发闸门保存在跨面板共享的数据库原子状态中，调用前预留、失败按实际是否发出请求回补，不能靠每实例内存或前端禁用绕过。`phishing_ai_generations` 只保存公司、任务、语言、模型 profile、用量、状态码、输出摘要、操作者、时间和被采纳的修订 ID，不保存原始 `brief` 或输出全文；保留 90 天。开关、配额、采纳、拒绝和 provider 失败都写审计，日志不含提示词正文。
- **失败与降级**：开关关闭、未配置 LLM、超时、限流或输出不合 schema 时返回稳定错误码或禁用入口并说明原因，不自动重试成多份草稿，也不影响内容的人工编辑、保存、提交或已发布修订。
- **数据与合规边界**：开启 AI 辅助会把操作者手写的 `brief` 与所选目录/schema 发给部署方配置的全局 LLM provider（可能是外部服务），默认关闭即默认不发；开启前部署方须自行确认该 provider 的数据处理条款、数据留存与跨境要求，并在界面告知操作者。`phishing_ai_generations` 只存输出摘要，服务端无法证明最终修订与模型建议逐字一致——`ai_assisted_draft` 是来源标注与审批提示，不是内容正确性背书。

#### 6.3.2 内容修订生命周期

`Email`、`Page`、`Training` 共用一个状态机，避免“内容能改、场景快照却已冻结”这类歧义：

- `phishing_content` 是内容对象：`company_id`、`kind ∈ {email, page, training}`、`name`、`current_draft_revision_id`；页面布局与组件组合存在修订里，不放对象上。`POST /api/phishing/content` 创建对象时在同一事务写入 `revision_no = 1` 的 `draft` 修订并回填指针，不允许出现没有修订的对象。列名沿用 `current_draft_revision_id`，但语义是对象“最新修订指针”：发布不会清空或回退它，因此它可能指向未发布的 `draft`，也可能指向刚发布的 `published` 修订；发布动作只接受该指针当前指向的 `draft`，下一次保存以它作 `expected_revision_id` 基准生成新 `draft` 并前移。
- 修订状态只有 `draft → published → retired`。每次保存都新增一条 `draft` 修订（行本身不再改写，只有 `current_draft_revision_id` 指针前移）；发布动作把指定 `draft` 置 `published` 并写 `digest`，同内容上一版 `published` 同时转 `retired`；`published`/`retired` 修订由触发器禁止改内容列或删除，只允许这个有限的 `status` 转移。`draft` 修订不出现在场景可选列表里。
- 发布前必须通过 13.2 的 awareness 内容编译器与 13.3 的公共发布校验（结构化字段、闭集组件/动作/变量、长度、无脚本/URL 等）。经 6.3.1 采纳生成的修订标 `origin = ai_assisted_draft` 并保留 `ai_generation_id`，与人工修订走同一校验和发布动作，AI 不能直接发布。
- 场景修订只能引用 `published` 的邮件/培训/页面修订，并记录 `revision_id + digest`；活动提交时冻结场景修订，所以某内容修订之后 `retired` 不影响已在途或历史活动的快照与展示；新建场景只能选当前 `published` 版本。
- 修改已发布内容 = 保存新草稿 → 发布新修订；不允许对 `published` 行原地改文案、布局或动作。删除内容对象只在它没有被任何场景修订/活动快照引用且没有 `published` 修订时允许，否则只能 `retired` 并在引用清空后归档。
- 每次保存草稿必须携带 `expected_revision_id`（首次保存用对象当前指针），在同一事务中锁内容对象、校验它仍等于 `current_draft_revision_id`，再分配内容内唯一的下一 `revision_no`、插入新草稿并条件更新指针；并发保存只能一个成功，另一个返回 `revision_conflict`，不能静默覆盖别人的编辑。发布只允许指定当前草稿修订并带其摘要，锁内容对象后再次核对指针/摘要、编译结果与发布人；编译可先在事务外完成，但提交时发现草稿已变化必须重编译或返回冲突，不能把旧编译结果发布成新修订。

#### 6.3.3 素材库与图片

邮件、意识页面与培训页面引用的图片只能来自受控素材库，不接受外链、`data:` URL 或内容作者自带二进制。`phishing_assets` 是公司范围对象；平台内置素材以 `company_id IS NULL` 的只读行提供。

- **字段**：`company_id`、`kind ∈ {image}`、`mime ∈ {image/png, image/jpeg, image/webp}`、`bytes`、`width`、`height`、`content_hash`（SHA-256）、`status ∈ {approved, rejected, retired}`、`created_by/at`；不保存原始文件名、EXIF、GPS 或 ICC 之外的附加数据段。
- **上传**：`POST /api/phishing/assets` 是专用二进制上传入口（11.1 的 JSON-only 规则只对导入、导出与素材上传路由例外），需 `PhishOperate` + 公司 `operate`，写审计。硬上限 1 MiB、8192×8192、解码后总像素 ≤ 1600 万；服务端只解码再重编码为同格式的静态单帧图，拒绝 SVG、GIF、动画、多帧、超大尺寸、解码失败或尾部夹带载荷，重编码剥离元数据与尾随字节，返回新的 `content_hash`；原始上传字节不保留、不落日志。
- **隔离与生命周期**：`asset_id` 只能被同公司内容修订引用，平台内置素材只读可引用；跨公司引用、猜测 ID 或把 `asset_id` 当 URL 使用都返回 404。没有草稿引用、也没有任何 `published/retired` 修订引用的素材可以删除；仍被引用时只能 `retired`，已发布修订继续可渲染；素材随所属公司授权与内容保留策略处理，不进入任何报告或明细导出。
- **渲染**：页面与邮件只经 `/t/assets/{content-hash}/{name}` 输出，`Content-Type` 严格按存储 MIME、`X-Content-Type-Options: nosniff`、不可变缓存与固定 CSP `img-src`；`name` 为服务端生成的安全文件名，不使用上传者文件名，不列目录；`content_hash` 不匹配即 404。
- **AI 边界**：`page_draft` / `page_copy` 只能输出本公司 `approved` 素材或平台内置素材的 `asset_id`（或留空），绝不生成图片 URL、`data:` URI 或图片内容；越权、不存在或未批准的 `asset_id` 使整份建议被拒绝。

### 6.4 场景 `Scenario`

场景是把邮件、页面或适配器、培训组合成可审批流程的版本化对象：

- `mode`：`awareness` 或 `aitm`，创建后不可改；
- `name`、`locale`、`category`、`difficulty`、预计时长、培训目标、标签；
- `email_revision_id`、`training_revision_id`（`awareness` 必填，`aitm` 可选）；
- `page_revision_id`：仅 `awareness`；
- `aitm_adapter_version_id`：仅 `aitm`；
- 可选 `aitm_options`：捕获模式（`proof_only` / `session_evidence`）、是否允许固定只读校验、培训跟进时机（`none` / `manual` / `after_proof` / `after_session_check` / `campaign_end`）；选择 `none` 时不得要求完成培训；
- 可选 `source_scenario_id`：记录“由哪个意识场景克隆而来”的血缘，不改变源场景。

规则：

- 一个意识场景和一个会话对抗场景可以对应同一邮件/培训/主题，但它们不是同一个不可变版本的别名。
- 克隆只复制可复用内容，必须生成新的场景草稿和版本。
- `aitm` 场景必须引用已签名适配器版本，且适配器的身份域、上游主机必须落入计划的 AITM 策略。
- `awareness` 场景不含代理主机、Cookie 规则、令牌选择器或请求改写。
- 适配器分两级信任：一级是随 Suncrow 发布的平台签名目录；二级是组织以声明式表单生成、由组织信任根签名的适配器，需 `SystemAdmin + ApprovePolicy` 审查，仍不接受代码或脚本。M3 先只启用一级目录，二级适配器在评审通过后再开放。
- 固定只读校验只能与 `session_evidence` 同时启用；`proof_only` 不含可校验的会话材料，不能伪造“校验成功”。

#### 6.4.1 场景修订生命周期

场景和内容用同一套不可变规则，避免“场景还能改、活动已按旧场景批准”：

- `phishing_scenarios`：`company_id`、`mode`、`name`、`source_scenario_id`、`current_draft_revision_id`；`mode` 在创建时写定，场景与修订都不可改。
- `phishing_scenario_revisions`：`revision_no`、`status ∈ {draft, published, retired}`、`email_revision_id` / `training_revision_id` / `page_revision_id` 或 `aitm_adapter_version_id` 及各自 `digest`、`aitm_options`、`digest`、创建/发布人与时间。状态转换与 6.3.2 相同：保存新增 `draft`，发布后不可改内容列，只允许 `retired`，同场景上一版 `published` 发布时同时 `retired`。
- 场景保存同样以当前草稿指针做乐观并发，`(scenario_id, revision_no)` 唯一，并发保存只能一个前进指针。发布在场景行锁内确认目标仍是当前草稿、所有引用仍是同公司 `published` 内容且摘要未变、适配器未撤销/未 degraded；发布过程中别的管理员把引用内容退役或把适配器降级时，事务必须失败并返回冲突/`adapter_revoked`，不能留下“场景看起来已发布、但依赖已退役”的悬空版本。
- 发布前机械校验：所有引用必须是指向同一公司的 `published` 内容修订（适配器必须是已签名且未撤销版本）；`awareness` 不得含代理主机、Cookie 规则、令牌选择器或改写字段；`aitm` 必须有适配器版本且捕获模式为允许值；`session_evidence` 才可出现固定只读校验。`AITMPolicy` 的授权交集不在场景发布时冻结，而是在活动提交与每次门禁时按当时的策略版本重验（见 7.2）。
- 活动向导只能选 `published` 场景修订；活动提交冻结场景修订 ID 与摘要，`retired` 不影响已提交/历史活动。
- `POST /scenarios/{id}/clone` 复制邮件/培训/分类等可复用引用，创建**新的场景对象与新草稿修订**并写 `source_scenario_id` 血缘；源场景与其修订不变，变体不继承未批准的适配器或捕获模式。
- 场景删除仅在没有被任何活动修订/提交快照引用、且没有 `published` 修订时允许；否则只能 `retired`。

### 6.5 投递配置

- **训练域**：精确主机名、用途（`page` / `proxy`）、归属验证、证书、网关绑定、健康状态。两种模式共用验证体系，但同一主机名不能同时承担 `page` 和 `proxy` 用途。归属验证用 DNS TXT 挑战；`proxy` 主机使用精确主机名证书，由运维以 PEM 证书/私钥对（只读卷）或密钥库引用提供，面板只存引用 ID、SAN、指纹与到期时间。v1 不内置 ACME 客户端，签发与续期在 Suncrow 之外完成，面板做到期告警并在证书缺失/指纹不符时阻止该 Host 服务；默认不签通配符证书，也绝不为上游品牌域签发证书。
- **主机名规范化**：先规范化再比较与存储——去除一个尾部点、转小写，非 ASCII 域名按 IDNA 转 A-label；拒绝通配符（`*`）、IP 字面量、端口、路径、userinfo、空标签、超 63 字节的标签与超 253 字节的完整域名；`Example.com.` 与 `example.com` 视为同一主机，规范化后全局唯一且不能与 Suncrow 自身管理/回调 Host 冲突。
- **归属挑战**：TXT 记录固定写在 `_suncrow-challenge.<host>`，值格式 `suncrow-verify=<base32(token)>`，一次性、30 分钟后过期；校验只做整串精确匹配，不做前缀或子串匹配，不把多条 TXT 拼接，不跟随 CNAME 到未登记目标；只有权威解析结果中存在完全相等的 TXT 才置 `verified`。`verified_until = 最近成功时间 + 7 天`，`phishing-reconciler` 每日复验并在 NS/CNAME/TXT/证书变化时立即重验；失败先标 `degraded`，连续失败到配置窗口即停止新活动与新入口并告警，恢复必须来自新的成功结果，不能手工把过期验证改回有效。域名解绑、改属或验证过期后重新登记必须重新挑战，不继承旧验证状态或旧挑战值。
- 归属验证不是一次通过永久有效：每个域保存不可复用挑战、最近成功时间、下次复验时间与 DNS 结果摘要，`verified` 有明确到期；`phishing-reconciler` 定期重查，NS/CNAME、TXT 或证书绑定变化时立即重验。失败先标 `degraded`，停止新活动/新租约，连续失败到配置窗口即暂停现有页面或网关入口并告警；恢复需同一个域的新成功结果，不能用手动“忽略”把过期验证改回有效。验证 TXT 不复用其他域或用户的随机值，域名停用前不删除仍被运行活动引用的挑战记录。
- **主机占用**：`proxy` 主机由 AITM 活动独占，同一精确主机同时只能有一个运行中的会话对抗活动和一个持有租约的网关，网关因此可由 Host 唯一确定活动与适配器。`page` 主机可由多个 `awareness` 活动及培训跟进共享，但 Cookie 名和路径必须按活动公开盐值隔离；任何模式都不能在 `proxy` 主机上混放页面或第二个活动。
- **公司与主机归属**：每个训练域只属于一个公司；一个网关可以服务多个公司，但运行状态、适配器、证据键和缓存必须按 Host / 活动分区，不能按裸路径共享。跨公司主机、证书或运行包一律拒绝。
- **发件人**：显示名、From 地址、归属域和 SPF/DKIM/DMARC 摘要。
- 发件人必须绑定已验证且属于该公司授权范围的发送域；可见 From 与信封 MAIL FROM 使用同一授权域或 manifest 证明的受控子域，不能借其他租户/公共邮箱域，也不能在活动里临时换成收件人域。激活前用最新 DNS 记录检查 SPF/DKIM 对齐与 DMARC 策略，至少一种平台可证明的对齐认证方式有效；DMARC 为隔离/拒绝而无法通过时阻止新活动，不提供“模拟模式自动忽略 DMARC”的开关。认证记录或其选择器变化使摘要失效时暂停后续投递，显示名不能包含换行/Unicode 双向控制字符或伪装域名。
- **SMTP**：主机、端口、TLS、只写密钥、限额、健康。
- **Webhook**：HTTPS、签名、重试、死信。
- **AITM 配置**：网关节点、信任根、允许的捕获模式、会话证据保留上限。它属于同一投递与治理配置域，不是另一套投递系统。

### 6.6 活动 `Campaign`

草稿保存引用，提交时冻结：

- 计划、公司、时区、目标、授权与审批；
- `scenario_revision_id` 及派生出的 `mode`；
- 随机 `public_salt`：至少 128 bit 的密码学随机值并编码为固定长度 base64url，全局唯一（数据库唯一约束）；只用于共享 `page` 主机上的 Cookie 名和路径命名空间，以及 13.4.1 中 `aitm` 网关会话 Cookie 名的 `<salt>` 后缀，不编码公司、参与者或邮箱，因而可以公开但不可被猜测复用。活动克隆和重发不能继承旧盐；提交后不可改，暂停/恢复也不能换盐，否则旧 Cookie 会串到另一个命名空间或使原链接不可解释；
- 活动引用的 AITM 策略 ID、版本与摘要；
- 邮件、页面或适配器版本、培训版本与摘要；
- 受众展开后的参与者、投递配置与限额、开始/结束时间；
- `awareness` 的页面安全摘要；
- `aitm` 的身份域、上游主机、训练域、网关、捕获模式、只读校验开关、运行租约上限、会话保留期限；
- 提交人、审批模式。

`mode` 由场景冻结到活动，不能 PATCH。活动 `status` 表示流程状态，`health` 表示运行健康。

#### 6.6.1 时间窗、时区与立即开始语义

所有时间窗在提交时解析为 UTC 绝对时刻并冻结进快照，同时保留用于展示的 IANA 时区名与本地时间；运行期不得按服务器当前时区或最新的时区数据库规则重新解释已冻结的时刻。

- `Program`、`company_authorizations` 与活动各自带 IANA 时区名（如 `Asia/Shanghai`）与本地起止时间，时间一律写成带日期与秒的本地 `YYYY-MM-DDTHH:MM:SS`（不写裸时刻、不依赖浏览器时区）。保存时即解析并回填 UTC 时刻，提交与批准前再次确认无歧义；UTC 时刻进入 `snapshot_digest`，同一本地时间换一个时区名即改变摘要。
- 夏令时前跳造成的**本地不存在时刻**一律拒绝为 `invalid_request`，不得静默顺延到下一个整点或按 UTC 偏移猜测；回拨造成的**重复时刻**必须由提交者显式选择偏移（`fold`），未指定即拒绝。系统不做“取较早/较晚一个”的默认。活动窗口与计划、法律授权窗口取交集，交集为空或活动窗口超出授权窗口时按门禁失败（422）拒绝提交，不会自动裁剪。
- 提交后修改时区、起止时间、每日发送时段或计划/授权窗口，属于修改已批准范围：要么仍在 `draft` 时改并重新提交，要么按 7.3 记 `scope_changed` 后停止旧活动并克隆新草稿；不能在 `scheduled/running/paused` 上原地改窗或“顺延一小时”。
- “每天”的人数/封数配额与发送时段按**活动时区**的本地日历日切分（夏令时切换日自然为 23 或 25 小时），按本地日累计已提交的投递尝试并在领取任务时重读；限速桶、租约、幂等键、step-up 与页面/网关会话等“每 N 分钟/小时/天”的技术窗口一律按数据库 `now()` 的绝对 UTC 时长计算，不随本地日历或夏令时变化。跨零点时只允许在已批准的发送时段内领取新任务，已领取的 SMTP 请求自然结束。
- `start-now` 只在 `start_at <= now() < end_at` 且全部门禁通过时合法，语义是“不再等下一个调度节拍、立即开始”；它**不会**把 `start_at` 前移，早于 `start_at` 的请求返回 409 `invalid_state` 并提示等待或改窗后重新提交。自动启动同样只在窗口内发生：`scheduled` 到 `start_at` 后由调度器启动（`aitm` 先进入 `activating`），到 `end_at` 仍未开始则走 7.1 的 `window_expired_before_start`。
- `activating` 阶段的运行包与租约到期时刻不得超过 `end_at`；接近 `end_at` 仍未被网关确认时按 7.1 撤回启动意图、等 claim/租约收尾后转 `completed`，绝不先进入 `running` 再补结束。
- `resume` 同样要求 `start_at <= now() < end_at`、活动尚未写入结束意图且 `pause_reasons` 已清空，用户显式确认后才生效；暂停期间越过 `end_at` 不能恢复、续期或自动续跑，只能克隆新活动重新审批。暂停与恢复都不修改 `start_at/end_at`，也不延长任何链接的绝对到期。

### 6.7 链接与事件

链接分两类，同一张 `phishing_links` 表、同一套 32 字节随机令牌与 HMAC 存储，但用途和唯一性互不占用：

- **诱饵链接 `kind=lure`**：每个“活动—参与者”最多一个当前有效的 lure，两种模式完全共用。绝对过期、撤销、重发使旧链接失效；由场景模式决定路由：`awareness` 进入静态页面，`aitm` 进入网关入口；签发时绑定 `training_domain_id` 和域名用途，`awareness` 只能绑定 `page` 主机，`aitm` 只能绑定 `proxy` 主机，Host 不匹配时不解析。
- **培训跟进链接 `kind=training`**：只发给已产生培训邀请事实的参与者（6.3），绑定 `campaign_id`、`participant_id`、`training_instance_id`、`training_revision_id` 与触发来源 `trigger`，只落在 `page` 用途主机并进入 `/e/{opaque-education-link}`。`(campaign_id, participant_id, training_revision_id, trigger)` 在 `active/suspended` 上唯一；SMTP 临时失败重试复用同一 Token，显式“重发培训提醒”才撤销旧链接并签发新链接。
- 两类链接的令牌做**用途域分离**：HMAC 输入带 `kind` 前缀，`/t/{opaque-link}` 只接受 `kind=lure`，`/e/{opaque-education-link}` 只接受 `kind=training`；拿一类令牌访问另一类入口按未命中处理，不能互用。原始 Token 不出现在日志、审计、事件、报告或导出中。
- 链接各自的绝对到期在签发时冻结，任何重试、恢复或延长活动窗口都不延长它。诱饵链接到期即失效；培训链接的 `expires_at = min( 授权结束, 活动结束 + 7 天宽限, 签发时刻 + 30 天 )`，“宽限”只用于让已完成演练的参与者补完培训。
- 生命周期边界：活动 `revoked`、法律授权 `company_authorizations` 失效、公司/全局停止或参与者被移除时，两类链接**同时**立即失效；活动正常结束（`completed`）、`finish` 排空或 `paused` 只停止新的投递与培训邀请发送，**不**使已经签发的培训链接失效，它仍可按冻结的 `training_revision_id` 完成培训直到自身绝对到期。培训修订之后被 `retired` 也不影响已签发培训链接展示冻结版本与新提交答案（训练内容本身无凭据风险）；`paused` 期间不发送任何新培训邀请或提醒。

`awareness` 的 lure 查找由面板完成；`aitm` 的 `/t/{opaque-link}` 直接由持有该 Host 租约的网关完成，不能重定向到面板。控制面为每个 AITM 活动维护单调 `link_revision` 的签名 LinkSet：快照只含高熵 Token 的不可逆查找摘要、活动内伪名参与者引用、用途、Host 和绝对到期，不含原始 Token、邮箱或租户；增量只含新增和 tombstone。LinkSet 只包含 lure（`aitm` 的培训链接与网关门禁无关，绝不下发网关）。网关原子应用 LinkSet，只有命中且未撤销、未过期、Host/活动租约匹配时才建立浏览器会话。LinkSet 可随同步流作为独立有版本对象更新，但必须与 Runtime Bundle 引用同一个活动修订；控制面不可达时，单链接撤销最迟受 90 秒租约边界约束，不能宣称即时。

统一事件表按活动模式限定可用类型：

**共用事件：** `delivered`、`bounce`、`send_failed`、`link_opened`、`training_started`、`training_completed`、`reported`、`unsubscribed_from_training`。

**仅 `awareness` 可用：** `page_engaged`。

**仅 `aitm` 可用：** `proxy_visit`、`login_observed`、`credential_proof_recorded`、`session_evidence_recorded`、`session_validated`、`session_expired`、`realm_mismatch`、`upstream_error`。

所有事件使用闭集类型、幂等键和脱敏字段，不包含密码、OTP、Token、Cookie、原始请求/响应或自由文本。事件类型由服务端领域动作或入口/网关校验产生，客户端永远不能直接指定要写的事件类型：参与者的 `page_engaged`、`reported`、培训答题与退订只能通过 13.3.2 的闭集公共动作提交并由服务端映射；`training_completed` 只在服务端判定必答题全部答对后派生，`delivered`/`bounce`/`send_failed` 只来自投递器，`link_opened`/`proxy_visit` 等只来自入口校验或网关。客户端提交 `training_started`、`training_completed` 或任何投递类事件名一律拒绝，不能把它当作自报完成。

投递尝试结果与上表事件不是同一枚举：只有 SMTP 明确接受并返回最终 2xx 时才允许派生 `delivered`；连接超时、TLS/网络中断或无法判断是否已入队写尝试结果 `unknown`，它不生成任何 `delivered`/`bounce` 事件，也不自动转成第二次发送。`bounce` 只用于可归类的收件人/域拒收等明确失败，`send_failed` 用于发送前或永久通道拒绝；未知错误不能猜成其中任何一个。事件 `dedupe_key` 由服务端业务事实生成（如活动、参与者、投递尝试/链接、事件类型），不能取客户端上报值或仅取时间戳；同一次事实重试只更新投递尝试并命中同一事件键，`resend` 是新链接和新尝试，才可产生新事实与事件。

#### 6.7.1 事件信封与 payload 闭集

`phishing_events` 每一行使用同一信封列，跨报告、Webhook 投影与导出共用，不按模式各造一套字段：

| 信封列 | 约定 |
| --- | --- |
| `campaign_id`、`participant_id`、`mode` | `participant_id` 是活动内伪名引用，不是邮箱/姓名；`participant_id` 只在非参与者事件（如网关系统性错误）可为空。`mode` 必须与活动冻结模式一致，由写入函数/触发器强制 |
| `type`、`dedupe_key` | `type` 只能取 6.7 的闭集枚举并按模式校验；`dedupe_key` 由服务端业务事实生成且 `(campaign_id, dedupe_key)` 唯一，客户端不能提供或改写；同一事实重放只命中同一行 |
| `occurred_at`、`received_at`、`time_source` | `occurred_at` 由控制面时间锚点按 11.7 换算（`aitm`）或由服务端在事务内生成（`awareness`/培训）；`received_at = now()`；`time_source ∈ {server, anchor}`；锚点缺失时按 11.7 降级为 `received_at` 精度并标记，报告不为追平精度重新改写旧事件 |
| `payload` | 只允许下表对应 `type` 的闭集键与有界标量；不含自由文本、原始 URL/query、请求/响应头、IP、UA、Cookie、Token、密码、HMAC 或证据密文。未知键由写入路径拒绝而非静默丢弃 |

| `type` | 适用模式 | `payload` 闭集键 | `dedupe_key` 派生 |
| --- | --- | --- | --- |
| `delivered` / `bounce` / `send_failed` | 共用 | `delivery_attempt_id`、`attempt_no`、`result_category`（闭集） | `delivery_attempt:{id}:{type}` |
| `link_opened` | 共用（lure） | `link_id`、`link_kind=lure` | `link:{id}:link_opened` |
| `page_engaged` | `awareness` | 无（信封已含活动/参与者） | `campaign:{id}:participant:{pid}:page_engaged` |
| `training_started` / `training_completed` | 共用 | `training_instance_id`、`training_revision_id` | `campaign:{id}:participant:{pid}:training:{rid}:{type}` |
| `reported` | 共用 | 无 | `campaign:{id}:participant:{pid}:reported` |
| `unsubscribed_from_training` | 共用 | 无 | `campaign:{id}:participant:{pid}:unsubscribed_from_training` |
| `proxy_visit` | `aitm` | `aitm_session_id`、`adapter_version_id`、`gateway_id`、`participant_id`（必须与链接绑定一致） | `session:{aitm_session_id}:proxy_visit` |
| `login_observed` | `aitm` | `aitm_session_id`、`route_id`、`result_category`（闭集） | `session:{aitm_session_id}:login_observed:{route_id}` |
| `credential_proof_recorded` | `aitm` | `aitm_session_id`、`proof_id`、`field_category`、`length_bucket` | `proof:{proof_id}` |
| `session_evidence_recorded` | `aitm` | `aitm_session_id`、`evidence_id`、`token_category_count`（闭集计数区间） | `evidence:{evidence_id}` |
| `session_validated` / `session_expired` / `realm_mismatch` / `upstream_error` | `aitm` | `aitm_session_id`、`check_id`、`result_code`（分别固定为 `valid` / `expired` / `wrong_realm` / `provider_error`） | `check:{check_id}:{type}` |

`occurred_at` 只表示服务端可归因的业务时刻；同一会话一次登录尝试产生的多条事件按 `session_ref` 关联合并到同一 `aitm_session_id`，不把网关内原始 session ID、Cookie 值或浏览器会话 ID 写入事件。`proxy_visit` 在会话创建后首次成功入口写一次，`page_engaged`/`reported`/`training_completed` 等按上表去重，重开页面、重复校验与重试不产生第二个同键事件；导出与报告只读已存闭集事件、信封列与聚合结果，不再回溯原始请求。

### 6.8 AITM 支持对象

这些对象仍属于 `phishing` 聚合，不作为第二套产品模型：

- `SiteAdapter` / `SiteAdapterVersion`：签名、不可变、可撤销的站点适配器。
- `GatewayNode`：数据面节点、独立 mTLS 身份、注册审批、版本、健康与心跳；节点证书可吊销，不共享私钥。
- `RuntimeLease`：某活动在某网关上的签名运行包、版本、到期与吊销。
- `BrowserSession`（网关内存，见 13.4.1）：浏览器携带 `__Host-suncrow_aitm_<salt>` 请求网关时，网关当前 boot 内存中的临时会话；不落库、不跨 boot/租约迁移，绝对上限 30 分钟、空闲 10 分钟。
- `AITMSession`（`phishing_aitm_sessions`）：身份登录会话的持久元数据，与 `BrowserSession` 不是同一对象。网关在闭集事件里用 boot 局部 HMAC 伪名 `session_ref` 指代一次身份会话（不是 Cookie 值，也不含原始会话 ID）；控制面首次见到该引用时，校验它属于当前租约/boot 与对应参与者链接后按 `(campaign_id, session_ref)` 幂等建行，记录参与者、链路、适配器版本、状态与首次/最近观察时间。证据、校验与补救待办只引用持久 `aitm_session_id`；浏览器会话到期或重启后消失，已持久化的身份会话元数据仍按 90 天保留，同一 `session_ref` 重复上报也不产生第二行。
- `SessionEvidence`：`campaign_id`、`participant_id`、`link_id`、适配器版本、状态与元数据。
- `CredentialProof`：字段类别、长度分桶、HMAC 证明，无秘密值。
- `SessionToken`：类别、名称摘要、所属 `evidence_id` 引用与到期；既无明文列也不另存密文列，密文信封与 KMS 句柄只落在 `phishing_aitm_evidence`（见 12.2）。
- `SessionCheck`：固定只读校验的闭集结果，无原始响应。

## 7. 活动状态机与门禁

### 7.1 状态

| 状态 | 含义 | 可执行动作 |
| --- | --- | --- |
| `draft` | 可编辑草稿 | 编辑、删除、提交审批 |
| `pending_approval` | 快照冻结，等待决定 | 撤回、批准、拒绝 |
| `scheduled` | 已批准，等待时间窗 | 取消、在窗口内立即开始（`start-now`，不早于 `start_at`，见 6.6.1） |
| `activating` | 已签发启动意图，等待网关/投递分片确认；仅 AITM 必要 | 确认后进入 `running`；超时重验或进入 `blocked` |
| `running` | 窗口内运行 | 暂停、结束、紧急撤销 |
| `paused` | 人工暂停或运行降级 | 恢复、结束、撤销 |
| `blocked` | 开始前门禁失败 | 修复后重验、取消、撤销 |
| `completed` | 正常结束 | 克隆、导出报告 |
| `cancelled` | 开始前取消/拒绝 | 克隆 |
| `revoked` | 紧急终止，链接永久失效 | 克隆并重新审批 |

两种模式共用状态机与终态语义。`aitm` 的差异体现在门禁和运行租约上。

状态转换不是任意图遍历：`draft → pending_approval → scheduled → (activating →) running` 是正常启动路径；`pending_approval → draft` 的撤回会保留旧审批事实但让摘要失效；`scheduled` 可取消，`blocked` 可取消，`running/paused` 可结束；`blocked` 修复后重验通过且所依赖审批仍有效才回 `scheduled`，审批已失效只能先走新审批轮次；任何快照、范围或时间窗变化都不能沿用旧审批。审批资格在批准后失效时，不得继续使用旧票：检测事务必须先把 `scheduled` 原子转 `blocked` 并在 `pause_reasons` 加入 `approval_invalidated`，已是 `blocked` 的只追加该原因，同时立即拒绝新启动、新租约和新投递；`running` 先写暂停/撤回租约意图并等生效记录，流程状态只转 `paused` 后加入同一原因。检测本身不自动重开审批；有权限用户在系统标记的 `blocked/paused` 上显式调用 `reopen-approval`，才保留原快照进入 `pending_approval` 并递增 `approval_round`。新一轮通过后，原本未启动过的回到 `scheduled` 并立即重验其余门禁，其他阻断仍在则保持 `blocked`；运行过的只回 `paused`、移除 `approval_invalidated` 并等待显式 `resume`，不能因补票自动发送或重新激活。`running` 到达结束时间或收到 `finish` 时只写结束意图并按下一段排空，不能在仍有可领取任务或未失效网关租约时直接写 `completed`；`revoked` 可从任何非终态的活动立即写入，网关离线时其回执只记在独立生效字段，不能把终态回退成“等待网关”。每次转换递增 `revision`，同一动作重放不得重复创建 outbox。

窗口结束优先于“继续等待门禁”：`pending_approval` 到绝对结束时间仍未批准时，在同一事务拒绝后续 `approve/reject` 并写原因 `window_expired_before_approval` 后转不可逆 `cancelled`，不能用旧快照在过期后批准、启动或仅靠时钟回拨复活；`scheduled` 或 `blocked` 到绝对结束时间仍未启动时，不进入 `running`、不发送新邮件，也不永久停在可重试的 `blocked`，而是在同一短事务撤销未领取投递任务、拒绝后续启动并写闭集完成原因 `window_expired_before_start` 后转 `completed`；`activating` 到点或提前 `finish` 时先撤回启动意图和已签运行包，若已取得 Host claim 则等网关确认或租约到期后才释放并转 `completed`，绝不能先进入 `running` 再补结束。已经 `completed/cancelled/revoked` 的活动不能再被 `start-now`、`resume` 或自动到期任务复活；这些自动收敛也递增 revision、写审计与唯一 outbox，多个调度器并发时用当前状态和旧 revision 条件更新，只能一个提交。

自然到期或 `finish` 不是“直接改一个终态字段”：服务在同一事务中先持久化 `finish_requested_at`、递增停止代次，撤销所有未领取投递任务，并拒绝后续 `resume`、新会话授权与新租约；当前流程状态保持 `running`/`paused`，运行健康显示 `finishing`。只有调度/投递确认本地不再有新领取，且 AITM 所有在线网关已确认撤销或对应租约自然过期后，才写 `completed`；离线网关因此最多把完成延迟到既有租约边界。已交给 SMTP 的请求仍可能在终态写入后返回，结果必须按原 `campaign_id + participant_id + delivery_attempt_id` 幂等落为迟到结果，不能新建链接、启动第二次发送或把活动重新改成 `running`。界面在排空期显示剩余旧尝试/未确认网关数量，报表按 14.1 的接收水位处理迟到事件；终态写入后任何迟到结果都不能回退状态，也不能让旧链接重新生效。

### 7.2 开始门禁

共同门禁：

1. 模块启用、无全局停止；
2. 计划绑定的 `company_authorizations` 法律/业务授权仍有效、计划窗口和审批有效；
3. 审批有效且快照摘要未变化；
4. 存在合法参与者且未全部抑制；
5. 训练域验证与 HTTPS 可用；
6. 发件人域、SMTP 和限额正常；
7. 邮件、场景、页面或适配器、培训版本有效；
8. 无企业级/计划级停止。

`awareness` 增加：

- 页面版本通过结构安全检查，无输入控件、无任意 URL、脚本或表单。

`aitm` 增加：

- `phishing.aitm.enabled=true`；
- AITM 权限与双人审批满足；
- 授权身份域、身份租户、上游主机与签名适配器求交集非空；
- 网关在线、版本匹配、证书有效、训练域用途为 `proxy`；
- 所选 `proxy` 精确主机没有被其他运行中活动占用；
- Runtime Bundle 可签发且租约窗口不超过上限；
- 捕获模式为允许值；`session_evidence` 已单独确认；
- 选择 `session_evidence` 时，证据 worker、其 ingress 证书和可销毁 KMS 都健康且允许新建 key；任一不可用就保持 `blocked`，不能先运行再补存证据；
- 没有 AITM 企业级/全局停止。

任何门禁失败都进入 `blocked`，不允许“先运行一部分”。

`proxy` 主机占用在签发第一份启动包时取得，并覆盖整个 `activating` 阶段。确认超时或网关失联时不能立刻把主机交给另一个活动，因为旧网关可能已经应用了包；必须先写吊销 tombstone，再等该网关确认或原租约按 90 秒上限到期后才释放 claim。这样“启动失败后重试”不会造成两个网关短暂同时持有同一主机。

### 7.3 运行中失效

| 事件 | 行为 |
| --- | --- |
| 计划绑定的 `company_authorizations` 到期或撤销 | 所有引用它的模式立即 `revoked`，所有链接失效；人员 `phishing_company_grants` 变化不直接触发这一行，按 4.1.1 区分处理 |
| 发件人域撤销 | 停止后续投递，转 `paused` 或 `blocked` |
| 训练域/证书失效 | `awareness` 暂停页面；`aitm` 撤销运行包并暂停网关入口 |
| AITM 网关离线 | 立即停止新会话，活动转 `paused`；已进入上游的请求无法撤回 |
| 适配器版本撤销 | 下一次续租失败，活动转 `paused`，需新批准 |
| AITMPolicy、身份域、上游、捕获模式、证书或 `proxy` 主机用途变更 | 旧快照/策略摘要立即失效，写撤销或暂停意图；新租约不能续签，恢复或重新激活必须新修订与审批；正在被替换的证书旧连接按网关 TLS 生命周期终止 |
| 会话证据存储异常 | 停止采集会话证据；`proof_only` 可继续，`session_evidence` 活动转 `paused` |
| 计划/企业停止 | 按影响范围暂停或撤销，不能静默继续 |

`paused` 是可恢复状态：暂停 `aitm` 时把 Lure 置为 `suspended` 并撤回运行包，旧 URL 返回中性 410。恢复时若审批快照、范围、模式和窗口均未变化，只需重新验证全部门禁并由操作者确认恢复，系统签发新租约，不需要二次人工审批；需要改范围、模式、延长窗口或撤回旧修订时，必须重新审批。暂停与恢复都不修改 `expires_at`，只有原本未过期且未撤销的链接才能在租约生效后重新打开；暂停期间已到期的链接永远保持失效，不能靠恢复复活，只能在恢复后由有权限的人显式 `resend` 生成新 Token 和新的绝对到期，且不得越过活动原结束时间。`revoked` 只用于不可逆终止；两者不能混用。

恢复条件由服务端维护的活跃阻断集合 `pause_reasons` 决定，不能只看当前 `status=paused`，也不能让一个后到原因覆盖另一个：某原因首次成立时条件加入集合并记触发者/时间，修复时只按原条件闭合并记审计，清掉一个原因后仍须重新评估其余集合。`operator_paused` 只能由有权限操作者显式解除；`gateway_offline`、`evidence_dependency_unavailable` 等可恢复依赖在健康确认后才可由 reconciler 移除，移除本身不等于启动，仍要显式 `resume` 并重验全部门禁；只要集合里还有任一阻断就不能恢复。`approval_invalidated`（含审批人降权/离职或公司不足两名合格候选）只能走 `reopen-approval`，新批准只移除这一项，其他原因仍在时活动继续停在 `paused/blocked`。策略摘要、身份域、上游、捕获模式、证书绑定身份、训练域用途、快照或时间窗变化属于永久范围变化，加入不可清除的 `scope_changed`，不得对原活动 `resume` 或仅补票，只能在保留历史与证据的前提下停止旧活动并克隆新 `draft` 重新提交；普通的证书临期/依赖短时不可用不等同于绑定身份改变。计划绑定的 `company_authorizations` 到期、全局/企业停止与不可逆撤销进入 `revoked`，不能通过恢复绕过；普通操作者的 `phishing_company_grants` 到期或撤销不是法律授权撤销，不进入这一不可逆分支。超过原结束时间也不能“续命”，只能克隆新活动并重新审批。每次阻断集合变化必须写闭集原因、触发者和时间，历史只追加，不能靠后来覆盖抹掉。

`revoked` 只保证入口、租约和后续采集停止，不等于立即删除已收集的合规证据。证据默认按保留策略销毁；有权限的操作者可以执行“立即销毁证据”，该动作不可逆、需要二次确认并写审计。立即销毁活动证据时，同一事务拒绝该活动全部新校验请求并把所有未终态 `phishing_aitm_checks`（`queued/leased`）置 `cancelled`；已发给 worker 的在途任务返回时只记闭集取消，不再写任何结果或重新唤醒证据；对已进入 `destroying/destroyed/discarded` 的证据请求校验返回 409 `invalid_state`。无论暂停或撤销，任何界面和导出都不会返回秘密值。

停止 Suncrow 网关不会让身份提供商上已经建立的会话失效，也不能撤回用户已经提交给真实上游的密码。出现 `session_validated` 时，报告必须标记“需要身份侧处置”，按 `(campaign_id, aitm_session_id)` 唯一地创建站内处置待办并按 13.9 推送 `remediation.opened`（若配置了 Webhook）：同一身份会话的重复或后续 `session_validated` 只追加校验事实并更新最后验证时间，不再创建第二条待办或重复写 outbox；待办关闭后新到的校验事实只追加审计，不自动重开。建议由授权方在身份提供商侧撤销相关会话、重置测试账号或重新核验 MFA。系统不自动执行这些动作，也不把有效会话用于后续访问。

### 7.4 租约、证据和校验的子状态

这些子状态不新增第二套活动流程，只描述 `aitm` 外部动作是否已经真正生效：

- **RuntimeLease**：`issued`（签名包已生成，不等于网关已运行）→ `applied`（对应网关/修订确认）→ `running`；人工吊销后为 `revoking`，收到确认或租约自然过期后为 `revoked / expired`。面板根据 `applied` 推进 `activating → running`；状态查询分别显示“活动状态”和“网关生效状态”。
- 心跳窗口与租约有效窗口分开定义：网关按既有节拍每 30 秒续租，控制面在一次失败时只标 `sync_delayed`，连续两个周期没有有效心跳标 `degraded` 并停止签发新租约/新 Host claim，但旧租约在其 `expires_at` 前仍可能有效；只有确认吊销或租约到 90 秒上限后才标 `expired/offline` 并据此把无其他有效租约的活动转 `paused`。网关本机以单调时钟计算已签租约的剩余 TTL，到期立即拒绝新会话，不能依赖最后一次成功上联或系统墙钟回拨延长。看板同时显示 `last_renew_at`、租约绝对到期和当前关闭态，健康标签不代替实际生效状态。
- **SessionEvidence**：面板只看到 `available`（证据 worker 已用独立 KMS key 封装并持久化）→ `expired`，随后可进入 `destroying → destroyed`；导入前的密封包只存在于网关→worker 的短期 mTLS 请求和 worker 内存，范围不符即 `discarded`，面板、数据库与备份从不存在待导入信封。`available` 不代表会话仍然有效，只有独立校验结果能表达 `valid / expired / wrong_realm / provider_error`。
- **SessionCheck**：`queued → leased → succeeded | failed | cancelled`；结果码是闭集，`failed` 是 worker/上游执行失败，`wrong_realm` 是材料不匹配，两者不能混用。一个证据版本的同一 `check_id` 只有一个当前任务，重试递增 attempt 并保留旧结果审计。
- **CredentialProof**：只追加、不可更新，记录适配器版本、字段类别、长度桶、活动级 HMAC 和“上游响应已观察”的证明；它不是“账号凭据有效”的断言，也不能被用来重建原值。
- **Remediation**：`open → confirmed` 只能由人工登记外部身份侧动作并写审计；系统不把它自动改成 `confirmed`，也不会用 `session_expired` 替代人工确认。

## 8. 核心业务流程

### 8.1 统一准备

1. 配置公司授权、演练计划、收件对象、名单、抑制、发件人和 SMTP。
2. 配置共用邮件与培训内容。
3. 创建场景并选择模式：
   - `awareness`：绑定邮件、固定组件页面、培训；
   - `aitm`：绑定邮件、签名适配器版本、培训，并声明捕获模式和只读校验范围。
4. 如需从已有意识场景扩展会话对抗，使用“创建会话对抗变体”；系统创建新场景草稿并保留来源关系。

### 8.2 新建活动

1. 选计划与场景。场景模式决定后续步骤是否出现网关和会话选项。
2. 选名单并冻结参与者快照。
3. 审阅内容：
   - `awareness` 查看静态页面和培训；
   - `aitm` 查看适配器、身份域、上游、捕获模式和只读校验说明。
4. 选投递与时间；`aitm` 再选训练域、网关和短时激活窗口。
5. 运行统一门禁与场景专属门禁，提交给符合相应能力的审批人。

### 8.3 运行与参与

- 调度器按同一活动状态机启动。
- `awareness`：公共页面路由校验 Lure，渲染无输入页面，记录参与与培训。
- `aitm`：控制面签发 Runtime Bundle 和运行租约；网关校验 Lure 后按适配器代理到真实上游，记录最小证明；仅当模式允许且已批准时保存加密会话证据并执行只读校验。
- 培训对两种模式共用 `Training`、培训实例和完成口径：`awareness` 在页面揭示后开始；`aitm` 默认不打断代理页面，而是由同一活动按 `manual` / `after_proof` / `after_session_check` / `campaign_end` 触发（创建与发送窗口见 6.3 的触发表），复用发送 worker 发出独立培训链接或培训提醒。培训完成后仍写同一类 `training_started` / `training_completed` 事件。
- 重发、暂停、结束、撤销、企业级停止对所有模式使用同一套接口和事件。

### 8.4 联动复盘

- 同一活动报告显示共用主干（投递、链接访问、培训、上报）与模式分支：`awareness` 看明确参与，`aitm` 看代理与会话风险。
- 同一计划可按场景/模式对比“识别与培训”与“会话风险”，并提示样本量与口径差异。用于效果对比时，两组参与者快照必须互斥且活动时间窗不重叠；不满足时报告显示“受污染/不可作因果比较”，只保留描述性对比。
- 不把跨活动的个人数据拼接成“易受骗员工”画像。
- 可基于结果创建新的培训内容或新场景，但必须走正常发布和新活动审批。

## 9. 界面设计

### 9.1 概览 `/phishing`

- 运行态：活动数、发送中、待审批、授权风险、网关告警；
- 共用 KPI：投递、培训完成、主动上报；
- 仅 `awareness`：明确参与；
- 仅当用户具备有效 AITM 操作能力且 AITM 启用时显示：活跃会话对抗活动、有效证明数、只读校验成功数、租约与网关健康；
- 近期活动列表使用模式 Badge，可筛选 `意识演练` 与 `会话对抗`；
- 全局停止按钮对相应操作者可见，始终在标题区。

### 9.2 活动列表

- 列：名称、模式、场景、公司、状态、健康、开始时间、进度；
- 筛选：公司、计划、模式、状态、负责人、时间、场景；
- 可为意识活动提供“克隆为会话对抗”操作，但需要高阶能力并进入新的草稿/审批流程；
- 不提供批量批准、批量启动或批量切换模式。

### 9.3 新建活动向导

第 1 步基本信息，第 2 步参与对象与共享确认；后续步骤按模式展开：

- 第 3 步内容/场景：显示模式、邮件、培训；`aitm` 额外显示签名适配器、授权身份域、上游主机、捕获模式与只读校验；
- 第 4 步投递与时间：共用发件人和限额；`aitm` 选择专用 `proxy` 训练域、网关和短时激活窗口；
- 第 5 步检查与提交：统一门禁清单；`aitm` 显示高风险确认项，要求更高审批人和额外勾选会话证据风险；
- 提交后进入活动详情，不自动发送、不自动激活。

### 9.4 活动详情

动态 Tab：

1. **进度**：共用主干为投递、链接访问、培训、上报；`awareness` 增加“明确参与”，`aitm` 增加“代理访问 → 登录观察 → 凭据证明 → 证据记录 → 校验结果”，两分支不能强行拼成同一条漏斗。
2. **参与者**：`PhishOperate` 可见；`aitm` 的邮箱和身份关联还要求 `PhishAiTMOperate`，默认只显示伪名。
3. **事件**：闭集事件流，不显示请求体、响应、Cookie、Token、IP、User-Agent 或原始 URL 查询串。
4. **内容快照**：邮件、培训；`awareness` 显示页面，`aitm` 显示适配器版本摘要。
5. **会话证据**：仅 `aitm`。显示捕获模式、会话状态、令牌类别计数、到期时间和校验结果；不显示秘密值，不提供复制、下载或导入。
6. **审批与审计**：提交、批准、暂停、恢复、撤销、租约与停止时间线。

### 9.5 内容工作台

Tab：`邮件模板`、`演练页面`、`培训内容`、`场景`、`站点适配器`。

- 邮件、培训和意识页面沿用结构化编辑器；意识页面没有密码框、表单、iframe 或脚本。
- 邮件、培训、演练页面和场景编辑器提供“AI 辅助草稿”：填写简述并选语言后返回只读预览；演练页面可由模型从固定布局/组件/主题目录提议整页结构（`page_draft`）并填文案，也可只改写已有草稿的槽位文本（`page_copy`），预览按最终静态页渲染器呈现。操作者选择“采用为草稿”或放弃；采用后仍进入现有编辑器微调并保存，不自动覆盖现有内容。开关关闭、无权限或模型不可用时按钮禁用并写明原因；“站点适配器”编辑器不提供任何 AI 入口。
- “场景”卡片显示模式 Badge、邮件—执行面—培训流程；`awareness` 显示页面，`aitm` 显示适配器与捕获模式。
- 场景卡片支持“克隆”“创建会话对抗变体”；变体是新的不可变版本族，源场景不变。
- “站点适配器”只对有 `PhishAiTMOperate` 的用户显示：目录、版本、签名摘要、审查、部署状态；不提供在线代码编辑器。
- 适配器导入必须验签、schema 校验、预览试运行；原始 phishlet、第三方脚本和任意 URL 都不接受。

### 9.6 系统设置 › 钓鱼演练

Tab：`策略`、`训练域`、`发件人`、`SMTP`、`Webhook`、`会话对抗`。

- 策略：总开关、AITM 子开关、AI 辅助生成开关（受 `SUNCROW_PHISHING_AI_ASSIST_ENABLED` 硬上限约束，并显示全局 LLM 是否可用）、审批模式、默认保留期、全局停止，以及按公司查看/维护模块专用的 `phishing_company_grants`；跨公司配置只在管理员显式选择公司后显示，不把未授权公司混入普通操作者选择器；
- 训练域：共用归属验证；每条记录声明用途 `page` / `proxy`，`proxy` 必须绑定网关与证书；
- 会话对抗：网关节点、mTLS 身份、信任根、证书引用、Runtime Bundle 心跳、会话证据保留上限、AITM 停止。

### 9.7 报告与洞察

- 共用主干：已送达 → 打开链接 → 培训开始 / 完成 → 主动上报；`awareness` 在打开链路上增加“明确参与”，`aitm` 增加代理访问、登录观察、凭据证明、证据记录和会话校验分支，不能混成一条强包含漏斗。
- `aitm` 扩展区：代理访问、登录观察、凭据证明、会话证据、会话校验成功/失败、租户不匹配、网关错误；所有指标是聚合或伪名级。
- 出现 `session_validated` 时报告必须出现不可忽略的“身份侧处置待办”，包含撤销会话建议、负责人和处置状态；待办按身份会话唯一，同一会话的重复校验只更新最后验证时间，不重复生成待办；未关闭前不能把活动简单标为“全部完成”。
- 同计划下可按互斥参与者快照或非重叠时间窗并列对比意识/会话对抗；存在重叠时标注“受污染，不可作因果比较”，显示样本量，不给个人打分。
- 导出只含脱敏汇总和伪名；秘密值永不进入导出。

### 9.8 可访问性与国际化

- 高风险操作有明确二次确认、状态变化和错误反馈，不只依赖颜色；
- 向导、Tab、审批、停止确认可用键盘完成；
- 图表提供等价数据表；所有文案进入全部现有 locale；
- 训练域与 `proxy` 模式在移动端仍可完成停止和查看状态。

## 10. 前后端代码落点

### 10.1 后端

```text
phishing/
  model.go
  scenario.go                  # mode 与场景兼容性
  policy.go                    # 授权交集与场景门禁
  content/                     # 邮件、静态页面、培训编译
  ai/                          # 6.3.1 闭集草稿：prompt 构造、schema 校验、输出净化
  mail/
  smtp/
  token/
  report/
  webhook/
  aitm/                        # 同模块内的高阶场景核心
    adapter.go                 # 签名清单与摘要
    adapter_compile.go         # 闭集规则编译
    transforms.go              # 有限 Header / Cookie / 文本改写
    runtime_bundle.go          # 运行包与租约
    link_set.go                # 网关可验证的签名链接快照/增量
    proofs.go                  # 凭据证明
    session_evidence.go        # 公钥封装与保险库引用
    vault_contract.go           # KMS 创建/解密/撤销接口与错误语义

cmd/phishing-gateway/          # 独立数据面进程
  main.go
  server.go
  router.go
  proxy.go
  capture.go
  bridge.go

cmd/phishing-evidence-worker/  # 唯一持有会话证据解包私钥的校验进程
  main.go
  client.go
  verify.go
  kms.go

Dockerfile.phishing-gateway
Dockerfile.phishing-evidence-worker

db/
  phishing_company_access.go
  phishing_programs.go
  phishing_recipients.go
  phishing_content.go
  phishing_scenarios.go
  phishing_delivery.go
  phishing_campaigns.go
  phishing_events.go
  phishing_aitm.go
  phishing_reports.go
  phishing_settings.go
  phishing_ai.go               # phishing_ai_generations 记录与配额
  phishing_step_up.go
  phishing_idempotency.go      # 写入与重放终态响应，仅 2xx 与业务终态 4xx
  phishing_rate_limit.go       # 跨实例原子限速桶：按 namespace 的 UPSERT/条件扣减与过期清理
  phishing_operations.go       # 异步动作状态投影与按当前授权的读取
  phishing_service_identities.go
  phishing_evidence_store.go   # KMS 信封元数据、销毁状态机与条件更新

server/
  phishing_routes.go
  phishing_*_api.go
  phishing_public.go
  phishing_gateway_control.go
  phishing_evidence_control.go
  phishing_stepup_api.go
  phishing_ai_draft_api.go     # 唯一调用全局 LLM 的钓鱼辅助入口
  phishing_worker.go
  phishing_gates.go
  phishing_internal_auth.go
```

- `phishing/` 是领域包，不依赖数据库或 HTTP；意识与 AITM 共用场景、门禁和报告类型。
- `cmd/phishing-gateway` 是数据面，不导入 `db`、通用 `traffic` 捕获或主服务认证包。
- `cmd/phishing-evidence-worker` 不导入数据库或管理 API 存储层；它直接以 mTLS 接收网关密封包，通过带客户端证书的内部接口提交 KMS 密封结果、领取固定校验任务和回传闭集结果。
- 不新增通用脚本执行引擎。

### 10.2 前端

```text
web/src/app/(main)/phishing/
  page.tsx
  campaigns/
    page.tsx
    new/page.tsx
    detail/page.tsx
  audiences/page.tsx
  content/
    page.tsx
    scenario/page.tsx
web/src/components/phishing/
  campaign-wizard.tsx
  campaign-detail-tabs.tsx
  scenario-editor.tsx
  session-evidence-panel.tsx
  gateway-health-card.tsx
  report-funnel.tsx
web/src/hooks/use-phishing-status.ts
web/src/lib/phishing-api.ts
web/src/lib/phishing-types.ts
```

- 模式由服务端返回的 `mode` 驱动页面分支，不在前端自行猜场景类型。
- 删除、批准、激活、暂停、撤销使用 mutation 状态与错误映射，不用乐观更新伪造终态。
- 只在页面可见且存在非终态活动时轮询。

### 10.3 现有文件接入矩阵

这张表是实施边界；标为“新增”的文件不要求改动现有职责，标为“修改”的现有文件只加入下列最小钩子。

| 现有文件 | 实施变更 | 不能采用的捷径 |
| --- | --- | --- |
| `server/perm/perm.go` | 在 `uint16` 能力位末尾追加 `PhishOperate`、`PhishAiTMOperate`，加入 `names` 列表；`All` 显式包含两者，`Operator` / `Viewer` 不包含；当前已用 10 位（`Public` … `C2Operate`），追加后 12 位、仍余 4 位，不需要加宽 `Perm` | 不把新能力塞进 `Operate`，不改变 `ForRole` 的既有角色语义，不重排既有位序（会让持久化的权限组合失效） |
| `server/auth.go`、`server/oidc_microsoft.go`、`db/users.go` | 只开放当前用户密码校验、活跃 `UserSession`/identity 查询与现有 Microsoft OIDC 配置给新 `phishing_stepup_api.go`。因 `microsoftOIDCFromEnv` 写死登录回调路径、`authorizationURL` 写死 `select_account`、`microsoftIdentity` 不含 `auth_time`，需先把 provider 发现/JWKS/换码/验签抽成可传 redirect URL 与授权参数的共用函数（登录流程一律保持原参数）：step-up 用第二个 redirect URL 发起 `prompt=login&max_age=0`，验签结果带上 ID Token 的 `auth_time`；`sessionFreePaths` 精确表只新增 step-up callback 一条 | 不复用 `suncrow_oidc_state`、普通登录 callback 或登录签发的 state；不改登录流程的 `select_account` 行为和 24 小时/记住我 7 天会话含义；不退化为“session.created_at 很近”，不接受普通登录 token 当 step-up |
| `db/users.go`（会话撤销、凭据与角色变更函数） | 在 `SetUserPassword` / `SetUserRole` / `ChangeUserPassword` / `DisableUser` / `RevokeSession` / `RevokeUserSession` / `RevokeOtherUserSessions` / `RevokeUserSessions` 的同一事务里，把受影响用户/会话的 `phishing_step_up_grants` 与未消费 `phishing_step_up_flows` 置 `invalidated_at`（现为单条 UPDATE 的改为显式事务）；不改这些函数的对外签名、返回语义与既有审计 | 不靠“等会话过期或等 CASCADE”让认证状态自然消失，不在校验 SQL 里省掉会话/用户/公司活条件，也不只失效 action grant 而留下 flow；不把普通登出/登入流程改成无条件删除会话行 |
| `server/routes.go`、`server/routes_test.go` | 沿用 `s.handle(mux, pattern, p, handler)`（第三参是单个 `perm.Perm`；`oneCapability` 只是测试里的校验函数）；聚合读与 `/status` 用 `View`，对象、内容和动作用 `PhishOperate` 作为唯一路由位，`/api/phishing/company-grants` 用 `UserAdmin`；处理器内再按动作校验 `PhishAiTMOperate`（`requireAITMOperate`）、`ApprovePolicy` 与创建人关系（只有冻结的 awareness `single_admin` 可自批，其余均要求非创建人）和对应 step-up purpose。step-up callback 是唯一的 `perm.Public` 钓鱼路由，必须同时进 `server/auth.go` 的 `sessionFreePaths` 精确表和 `routes_test.go` 的 `wantPublicRoutes` 精确白名单；`required` 并集、`oneCapability` 白名单、Viewer/Operator 的 `denied` 列表加入两个新位，并补 step-up callback/路由权限代表项 | 现有测试要求每个非 Public 路由模式恰好一个能力位，且 `requireAuth` 豁免集合必须与 `perm.Public` 路由逐一相等；不要把两个能力位的组合直接传给 `handle`，也不要通过放宽 `sessionFreePaths` 前缀匹配放行 callback |
| `server/server.go` | 在 `apiRoutes()` 只注册管理接口；新增 `PhishingPageHandler()` 用独立 mux 提供 13.3.1 的闭集页面路由；在启动钩子（现有 `s.addSingletonRole` 列表处）注册 `phishing-scheduler`、`phishing-delivery`、`phishing-reconciler`、`phishing-webhook-dispatcher` 四个单例角色，并由单独的内部监听器启动 `phishing_internal_auth.go` | 不把 `/internal/*` 挂到公共 `apiMux`；不把 `/t/*`、`/e/*` 注册进管理 `Handler()`，也不让页面 mux 复用 `handlerFor()` 的鉴权链和内嵌前端；不启动名为 `suncrow-worker` 的常驻面板，后者只是 build-only profile |
| `cmd/suncrow/main.go` | 按 4.4 配置新增可选第三监听（页面监听）：独立 `http.Server` + `srv.PhishingPageHandler()`，支持证书对直接 TLS 或显式受信入口后私网明文，并与 `httpSrv` 共用 shutdown；启动日志只记地址、TLS 方式和页面域数量 | 不把页面路由挂到 `-addr` 主监听，不在未显式配置时对公网明文监听，不因页面监听失败而静默降级为管理端口兼办 |
| `.env.example`、`docker-compose.yml`、`docker-compose.ghcr.yml`、`Dockerfile` | `.env.example` 追加全部 `SUNCROW_PHISHING_*` 开关与页面/内部监听变量，默认 `0` 或空并写明含义；Compose 只透传环境变量和可选的页面监听端口映射（默认不发布），`Dockerfile` 仅补 `EXPOSE` 端口声明 | 不在仓库或镜像里放真实网关/证据私钥与证书，不在默认 compose 打开任何开关或发布 `phishing-gateway` 端口，不改现有 8787/8788/8443 端口与镜像标签约定 |
| `server/leader.go` | 只复用 `addSingletonRole` 和 advisory-lock 领导权，不改变锁协议 | 不用进程内 `sync.Once` 假设只有一个面板，也不让两个面板同时扫描同一活动 |
| `server/export_jobs_worker.go` | 增加 `phishing_report` kind 的**聚合报告**构建分支（新增一条 `lane(ctx, []string{"phishing_report"})`），沿用领取、15 秒心跳、进度、取消和 2 分钟陈旧任务回收 | 不新建第二套导出任务队列；不在 `export_jobs.result` 中放秘密、原始会话材料或明细行；不把明细导出塞进 `export_jobs` |
| `server/task_llm.go`、`server/phishing_ai_draft_api.go`（新增） | 6.3.1 的 AI 辅助只复用 `s.globalProviderWithProfile()` 的全局 provider，调用 `Complete(ctx, llm.CompletionRequest{...})` 时不带 `Tools`，设置短超时、`MaxTokens` 与温度；输入仅 `brief` + 选定 schema/taxonomy，输出经严格解析和净化后作为建议返回，不写业务表；`phishing_ai_generations` 只存元数据与输出摘要 | 不新建第二套 LLM provider 或密钥配置，不向 prompt 发送名单、邮箱、事件、证据或秘密，不把模型输出当 HTML 或直接写成 `Revision`，不给模型任何工具或回调 |
| `db/migrate.go`、`db/migrations/` | 追加 0179、0180；每个文件由现有加载器在一个事务中执行并写校验和 | 不改已发布迁移，不写依赖 goose 的表，不做不可逆回填 |
| `db/secrets.go`、`db/secrets_rotate_test.go` | 给 `secretColumn{...}` 增加行绑定方式和不可变行键解析，把钓鱼普通秘密列（SMTP/Webhook 凭据、收件邮箱与姓名密文、`phishing_step_up_flows.pkce_verifier_enc`）与 `phishing_data_keys.key_material` 注册进 `secretColumns` 白名单、行绑定 AAD 与轮换测试；加密、解密、重封装三条路径都传同一行键，证据列明确排除 | 不给网关/worker 通用 `secretBox`，不用普通根密钥解密会话证据，不让轮换把邮箱查找键或既有 AAD 静默改坏，不把摘要列（`state_hash`/`nonce_hash`）登记为密文列，也不允许调用方省略行键后退回静态 `表名.列名` AAD |
| `db/export_jobs.go` | 复用现有任务结构和领取语义，只补 `phishing_report` 的 kind 常量与排除筛选；`export_jobs.kind` 是 TEXT 且没有 CHECK 约束（0149），新增 kind 不需要改表 | 不复制 lease/heartbeat 表，不改既有 kind 的既有查询行为 |
| `server/finding_export_jobs.go`、`db/export_jobs.go`、`server/server.go`（导出路由段） | 通用导出端点在 DB 层排除 `phishing_report`：`ListForOwner` / `UnreadCount` / `Acknowledge` / `DeleteFinishedForOwner` 都要带 `kind <> 'phishing_report'`（或显式 allowlist）；对 `phishing_report` 的详情/下载/取消/重试/删除按 404 处理；新增 `/api/phishing/reports/exports…` 路由，处理器每次按 14.4 重算模块开关、能力与公司 grant；`/reports/detail` 同步流式生成 | 不在 handler 里把结果过滤掉就以为排除完成（`UnreadCount`、空 ids 的 `ack`、`cleanup` 会绕过）；不让 `phishing_report` 走只按 `exportJobOwner` 鉴权的通用下载/重试；不把“创建时校验过”当下载授权；不在服务端留存明细导出文件 |
| `db/companies.go`、`server/assets.go` | 在 `DeleteCompanyWithAssets` 已取的 `lockCompanyScopeMutation(tx)` 之后、`DELETE FROM assets` 之前，先查该公司是否存在任何钓鱼对象/保留记录；存在时返回新的哨兵错误 `ErrCompanyHasPhishingData`，`server/assets.go` 的 `DELETE /api/companies/{id}` 把它映射成 409（错误码 `company_has_phishing_data`，提示先撤销活动并执行保留/销毁流程）；钓鱼表对 `companies` 的 `ON DELETE RESTRICT` 只作兜底 | 不用外键级联删除审批、审计或证据，不把外键报错原样变成 500，也不先删资产后发现不能删公司 |
| `db/user_audit.go`、`server/users_api.go`、`server/audit_export.go` | `userAuditWhereSQL` 的基础过滤条件从 `user.% / auth.%` 扩为同时包含 `phishing.%`，让管理锚点在现有 UserAdmin 列表和审计导出可见；`AuthOnly` / `UserOnly` 过滤和 `SummarizeAuthAudit` 保持只统计 `auth.%` / `user.%` 不变；`PruneUserAudit` 现有 `DELETE ... WHERE action LIKE 'auth.%' OR action LIKE 'user.%'` 本身不会删 `phishing.%`，只补一条回归测试与注释把该豁免钉住；详细业务事件仍只在专用审计表 | 不把 `phishing.%` 加进任何清理分支，不在通用审计里放敏感明细，也不改动认证统计口径 |
| `web/src/navigation/sidebar/sidebar-items.ts` | 给 `NavGroup` 增加可选 `requiresPhishing?: boolean`；新能力加入 `perm.names` 后 `/api/auth/me` 的 `permissions` 会经 `perm.ForRole(role).List()` 自动带出 `phish_operate` / `phish_aitm_operate`，入口用既有 `NavItemBase.permission` 字段：钓鱼概览 `view`，活动/内容 `phish_operate`；AITM 二级入口再按 `/api/phishing/status` 的 `aitm_enabled` 过滤；新增 id 唯一的钓鱼演练组 | 不另造第二套前端权限名或平行数组，不从一个异步请求直接生成静态 `sidebarItems` 数组，不在前端写死角色名 |
| `web/src/app/(main)/_components/sidebar/nav-main.tsx`、`web/src/hooks/use-phishing-status.ts` | 新增 `usePhishingStatus`（仿 `use-access-status.ts`，只在有会话且页面可见时拉取并缓存）；`NavMain` 在现有 `groups` 计算处（即 `requiresAccess` 过滤所在位置）按 `requiresPhishing` 与状态过滤整组：普通用户无权限或模块关闭时隐藏；`SystemAdmin` 在关闭时只保留带禁用横幅的概览入口；首次加载完成前不闪出受保护入口 | 不在模块级常量上过滤，不只看前端角色名，也不在客户端伪造 AITM 启用状态；系统设置仍可从 `/system/settings#phishing` 到达 |
| `web/src/app/(main)/_components/sidebar/search-dialog.tsx` | 该文件的 `searchItems` 与 `recommendations` 目前是导入时求值的模块级常量，必须先移入 `SearchDialog` 内用 `usePhishingStatus` + `useMemo` 派生，再套用同一可见性规则，模块关闭时搜不到钓鱼标题与路径 | 不保留基于静态 `sidebarItems` 的导入时常量作为搜索来源，也不让搜索绕过导航可见性 |
| `web/src/app/(main)/system/settings/page.tsx`、`settings-layout.tsx` | 只对符合条件的管理员加入“钓鱼演练”分类和卡片；卡片调用专用 `/api/phishing/settings/*`；补 hash 定位 | 不把所有策略塞进现有扁平 `Settings` reducer，也不假定 `?section=` 已有支持 |
| `web/src/stores/company/company-store.ts` | 复用 active company，但钓鱼页只展示 `/api/phishing/status` 返回的 grant 公司；当前公司不可用时显示无权限，切换时取消旧查询并清空页级选择 | 不改全局公司可见性，不另建钓鱼公司 store，也不把前端 company id 或“列表里过滤掉了”当成服务端授权 |
| `web/src/lib/api.ts`、`lib/api-fetch.ts` | 只复用现有鉴权、CSRF、错误和 401 处理；模块方法集中到新的 `phishing-api.ts` | 不绕过统一 fetch、不自行保存另一份 token |
| `web/src/i18n/locales/*.json` | 为当前全部 locale 增加同一组 key，缺译时回退英文但不得把中文模板写死在组件内 | 不新建独立翻译加载器 |

后端公司范围不能沿用“所有登录用户都可见所有公司”的现状，而使用 4.1.1 的模块专用 grant。所有列表、详情、动作和导出先解析并校验 `company_id`、对象所属公司和活跃 grant，再执行能力检查；错误公司统一 404。全局紧急停止只枚举调用者有 grant（或受审计管理员例外）的公司，不能因请求带 `company_id=0` 获得跨公司权限。

路由职责保持单一：`phishing_routes.go` 只注册；API 文件只做绑定、能力/二次确认和错误映射；`phishing/` 做纯领域校验；`db` 做事务和锁。这样 `routes_test.go` 仍可机械验证注册能力，而模式相关的组合能力由 handler 行为测试覆盖。

## 11. API 设计

### 11.1 通用约定

- 全部管理 API 位于 `/api/phishing/*`，不新增独立 `/api/aitm/*` 产品前缀。
- 需正常会话、CSRF、公司归属和对应能力。对象级/公司级无权访问与不存在统一返回 404 防枚举；调用者缺少全局能力位（`perm` 中间件）、缺少 step-up、不满足审批资格时是 403（业务码见 11.6）；状态冲突、门禁未满足、依赖不可用分别是 409/422/503。
- 所有注册路由只声明一个基础能力位：聚合状态/概览用 `View`，内容、对象、活动与管理动作用 `PhishOperate`；AITM、审批和近期再认证是 handler 内的业务门禁。这样符合 `apiMux` 和现有 `routes_test.go` 的单能力约束，也能给出稳定的业务错误码。
- 普通写接口要求 `Idempotency-Key`；暂停、结束、撤销、取消、单链接暂停/撤销和紧急停止属于安全动作，不进入通用幂等表，仍要求鉴权与合法原因，但不因缺少幂等键或复用键的摘要不同拒绝执行，重复请求按当前状态、同一停止代次和唯一 outbox 事实收敛。
- 状态转换用动作路径，不接受客户端直接 PATCH `status` 或 `mode`。
- 错误码稳定，只用 11.6 表的闭集 `code`（如 `step_up_required`、`snapshot_stale`、`approval_required`、`aitm_disabled`、`gateway_unavailable`、`adapter_revoked`、`revision_conflict`）；step-up 过期、已消费或 purpose 不符统一返回 `step_up_required`，不另设 `authorization_expired`。
- 组合写操作返回事务提交后的完整活动聚合或 `{ "accepted": true, "operation_id": ... }`；网关异步生效不能伪装成立即完成。需要近期再认证的接口若认证时间超限返回 `step_up_required`，不泄露对象细节。
- 所有返回 `operation_id` 的异步动作都可通过 `GET /api/phishing/operations/{id}` 查询，结果只含 `queued / running / succeeded / failed / cancelled`、闭集结果码、关联对象 ID 和有界时间戳，不回传任务 payload、错误栈、网关地址或秘密；每次读取都重算当前公司 grant 与对象能力，无权/未知统一 404。终态操作摘要保留 24 小时供页面刷新后收敛，不以 `operation_id` 代替业务幂等键或授权凭证；需要继续观测外部生效时，响应同时指向活动/租约的独立状态字段。
- 管理 API 只服务 Suncrow 同源前端，不开放任意 `Access-Control-Allow-Origin`，也不支持 `null` origin 或跨域携带凭据；所有状态改变请求沿用全局 CSRF 校验，若浏览器带 `Origin` 则必须等于配置的面板 origin，不能只看 CSRF header 是否存在。响应默认 `Cache-Control: no-store`、`X-Content-Type-Options: nosniff`，错误和列表不带可被共享缓存保存的授权内容；CLI/自动化仍走正常 bearer 与非浏览器客户端规则，不为方便调试放宽 CORS。
- 列表与搜索统一使用公司范围内校验过的键集/游标分页（排序键 + 唯一 ID），默认 25、硬上限 100，禁止负 limit、无界 offset、客户端 SQL 排序和嵌套展开；游标不含秘密且绑定调用者可见范围/筛选摘要，跨公司或篡改游标按 404/400 处理。筛选字段、枚举、时间范围与字符串长度均有闭集上限，模糊搜索不建立邮箱/姓名明文索引；批量 `participant_ids` 等数组单次最多 200，超过要求拆分或走异步导入，不能用一个请求塞任意数量对象。前端若只拿到下一页游标不能据此推断全公司总人数。
- 除专用导入、导出与素材上传路由外，管理 API 只接受 `application/json`（UTF-8，不许压缩请求体或用 multipart 混成对象），默认正文硬上限 1 MiB；导入使用单独受限入口，初始硬上限 16 MiB/50,000 行，超过在读取前列拒绝，阈值只能在完成 16.2 压测后提高。素材上传只接受 `image/png`、`image/jpeg`、`image/webp` 的单个二进制正文，硬上限 1 MiB，不接受 multipart 或混入文本字段。未知媒体类型返回 415、正文/字段超限返回 413，不能一边读入内存一边截断再报成功；数组深度、对象键数、单字符串长度与查询参数个数另有上限。大文件解析在请求内存之外的有界工作区完成，且与普通 JSON 接口的并发/租约分开，不能借导入占满管理面板。

### 11.2 共用接口

共用接口包括：

- `/api/phishing/status`、`/overview`、`/programs`；`/programs/{id}/aitm-policy` 为会话对抗策略、身份域与上游范围，读写需 `SystemAdmin + ApprovePolicy`；
- `/api/phishing/settings`（类型化运行期开关、保留策略、全局停止；读与写都需 `SystemAdmin`，写审计）、`/api/phishing/audit`（模块管理审计列表；需 `PhishOperate` + 公司 grant，不含正文或秘密）；
- `/api/phishing/company-grants` 维护模块专用的公司访问；读需 `UserAdmin + PhishOperate`，写同一组合，修改 `aitm_allowed` 还需 `ApprovePolicy`。路由只登记 `UserAdmin` 一个能力位（满足 `routes_test.go` 单能力约束并为非管理员直接 403），处理器内再校验 `PhishOperate`、`ApprovePolicy` 与 `company_grant_write` step-up。`/status` 返回当前用户可用公司，而不是复用全局公司列表；
- `/recipients`、`/audiences`、`/suppressions`；新增/导入命中即时生效，`POST /api/phishing/suppressions/{id}/release` 只追加释放事实并需目标公司 `operate`、`PhishOperate` 和 `suppression_release` step-up，平台/法务来源一律 403/404；公开培训页的参与者重新订阅只释放自己的 `training_only`，不能调用管理接口释放他人或 `all`；
- `GET/POST /api/phishing/content`（按 `kind=email|page|training` 列表/创建对象）、`POST /api/phishing/content/{id}/revisions`（每次保存新增 `draft` 修订，采纳 AI 建议时带 `ai_generation_id`）、`GET /api/phishing/content/{id}/revisions/{rid}`、`POST /api/phishing/content/{id}/revisions/{rid}/publish`（编译器校验通过后 `draft → published`，旧发布版转 `retired`）、`POST /api/phishing/content/{id}/revisions/{rid}/retire`；
- `GET/POST /api/phishing/scenarios`、`POST /api/phishing/scenarios/{id}/revisions`（新增 `draft` 修订）、`GET /api/phishing/scenarios/{id}/revisions/{rid}`、`POST /api/phishing/scenarios/{id}/revisions/{rid}/publish`（6.4.1 校验，`draft → published`，旧发布版转 `retired`）、`POST /api/phishing/scenarios/{id}/revisions/{rid}/retire`、`POST /api/phishing/scenarios/{id}/clone`（可指定 `mode=aitm` 创建变体，产生新场景与新草稿）；`/delivery/*`；
- `GET /api/phishing/assets` 列出本公司可用图片（`asset_id`、`mime`、尺寸、`content_hash`、状态；平台内置素材只读展示）、`POST /api/phishing/assets` 上传上述专用二进制图片（服务端校验并重编码，需 `PhishOperate` + 公司 `operate`）、`POST /api/phishing/assets/{id}/retire` 退役素材（仍被引用的不能删除）；内容修订只能引用同一公司或平台内置的 `approved` 素材；
- `POST /api/phishing/content/ai-drafts` 生成受限草稿建议（`kind` 取 6.3.1 的闭集，另带 `brief`、`locale` 与可选的 `layout_id`／`component_id` 偏好）；`page_draft` 以结构化建议 `{layout_id, theme_id, components:[{component_id, texts:{slot: …}, action?}]}` 返回，由服务端按固定目录与槽位 schema 校验，不写业务对象、不返回 HTML；采用时在既有内容创建请求里带 `ai_generation_id`。权限 `PhishOperate` + 公司 `operate` grant，并受限速与开关约束；
- `/campaigns`（`GET/POST`）、`DELETE /api/phishing/campaigns/{id}`（仅 `draft` 可删）、`POST /api/phishing/campaigns/{id}/clone`（按 7.1 允许克隆的状态产生新的 `draft`，`target_mode` 只能同模式或 `awareness→aitm` 且后者需 `PhishAiTMOperate`，现有活动不变）、`/campaigns/{id}/validate|submit|withdraw|reopen-approval|approve|reject|cancel|start-now|pause|resume|finish|revoke`（`cancel` 用于 `scheduled/blocked`；`reopen-approval` 只用于系统标记的 `approval_invalidated`，不代替批准动作）；
- `/campaigns/{id}/participants|links|events|snapshot|audit`；`POST /api/phishing/links/{id}/suspend|restore|revoke` 用于单链接控制；
- `POST /api/phishing/campaigns/{id}/participants/{pid}/resend`（以及带 `participant_ids` 上限的 `POST /campaigns/{id}/resend`）：仅对 `running`/`paused` 活动的未撤销参与者有效；每次重发产生新的投递尝试和新的 `kind=lure` 的 `phishing_links` 行（新 Token），同一 `(campaign_id, participant_id)` 的旧 lure 链接立即失效（培训链接不受影响），不产生第二个参与者；受活动限额与频率约束；投递尝试为 `unknown` 的参与者不能自动重发，只能走 11.6 的人工“确认未收到后补发”；
- `POST /api/phishing/campaigns/{id}/participants/{pid}/training-invite`（以及带 `participant_ids` 上限 200 的 `POST /campaigns/{id}/training-invites`）：仅当活动冻结快照选择 `manual` 触发且活动处于 `running/paused/completed`、法律授权与门禁有效、目标参与者未被抑制且未完成培训时有效；首次调用为该参与者创建唯一 `trigger=manual` 邀请事实并排队发送，重复调用幂等返回已有事实，带 `resend=true` 时撤销旧培训链接、签发新链接并新增发送尝试但不新增事实，同一邀请事实显式提醒最多 3 次、超过返回 429 `rate_limited` 且不轮换链接；`none` 或其他触发模式返回 409 `invalid_state`，不改变活动流程状态。需 `PhishOperate` + 公司 `operate`，写审计，接受 `Idempotency-Key`；
- `/reports`、`/reports/exports`（创建聚合报告导出）；`/reports/exports/{id}`、`/reports/exports/{id}/download|cancel|retry` 每次都重算模块开关、能力与公司 grant；`/reports/detail` 为明细导出（同步流式、不落 `export_jobs`），见 14.4；
- `GET /api/phishing/operations/{id}`：按 11.1 读取异步动作的状态投影（`phishing_operations`，12.1）；路由基础位为 `View`，handler 内按关联对象与产生该动作所需的能力、公司 grant 重算授权，无权与未知统一 404，不返回任务 payload、错误栈或网关地址；
- step-up：`POST /api/phishing/step-up/local`、`POST /api/phishing/step-up/oidc/microsoft/start`、`GET /api/phishing/step-up/oidc/microsoft/callback`（唯一的 `perm.Public` 钓鱼路由，同时在 `sessionFreePaths` 精确白名单，详细契约见 11.5.1）；
- `/delivery/senders`、`/delivery/smtp`、`/delivery/webhooks`、`/delivery/certificates`：发件人、SMTP 通道、Webhook endpoint 与证书引用的管理（写需 `SystemAdmin`；加密凭证只写不读，`/delivery/domains` 见 11.3）；

场景接口返回 `mode`；创建/更新 `aitm` 场景需要 `PhishOperate + PhishAiTMOperate`。活动批准时服务端按冻结模式选择审批能力，不信任客户端声明。

- `GET /api/phishing/status` 是前端可见性与部署探针的唯一状态源（模块关闭时也返回 200，不要求 `PhishOperate`）：`{module: {env_enabled, runtime_enabled, effective_enabled}, aitm: {env_enabled, runtime_enabled, available, reasons: [closed-enum]}, page_listener: "ok|disabled|degraded", ai_assist: {available, reason}, step_up: {methods: [local_password, microsoft_oidc]}, companies: [{id, name, access_level, aitm_allowed}]}`；`companies` 只列调用者有活跃 grant 的公司，管理员另给 `manageable_companies`；`step_up.methods` 按 4.4 对当前用户实时计算（有本地密码、Microsoft OIDC 已配置且可用），前端据此选择再认证方式或禁用高风险入口，不在前端按角色或登录方式推断；不包含秘密、域名验证 token、网关地址或适配器内部细节。`reasons` 用闭集代码，如 `no_gateway`、`no_adapter`、`approvers_required`、`evidence_unavailable`、`policy_missing`，前端只按代码映射提示文案；`reasons` 是与 11.6 错误 `code` 分开的命名空间，两者不可互相替代或混用。

### 11.3 会话对抗扩展接口

| 方法与路径 | 作用 | 权限 |
| --- | --- | --- |
| `GET/POST /api/phishing/aitm/adapters` | 适配器目录与签名导入 | `PhishOperate + PhishAiTMOperate` 读；导入需 `SystemAdmin + ApprovePolicy` |
| `GET /api/phishing/aitm/adapters/{id}/versions` | 版本、摘要、审查和撤销状态 | `PhishAiTMOperate` |
| `POST /api/phishing/aitm/adapters/{id}/versions/{v}/review` | 审查/撤销版本 | `SystemAdmin + ApprovePolicy` |
| `GET/POST /api/phishing/delivery/domains` | 共用训练域，含 `purpose` | `SystemAdmin` |
| `POST /api/phishing/delivery/domains/{id}/verify` | 归属验证与复验 | `SystemAdmin` |
| `GET/POST /api/phishing/aitm/gateways` | 网关节点与心跳查看 | 读 `PhishOperate + PhishAiTMOperate`；写 `SystemAdmin` |
| `GET /api/phishing/campaigns/{id}/sessions` | 会话元数据 | `PhishOperate + PhishAiTMOperate`，且活动为 `aitm` |
| `POST /api/phishing/campaigns/{id}/sessions/{sid}/validate` | 固定只读校验 | `PhishOperate + PhishAiTMOperate`，写审计 |
| `POST /api/phishing/campaigns/{id}/evidence/destroy` | 立即销毁该活动的会话证据 | `PhishOperate + PhishAiTMOperate`，二次确认并写审计 |
| `POST /api/phishing/campaigns/{id}/remediations/{rid}/close` | 登记身份侧撤销会话/重置结果 | `PhishOperate + PhishAiTMOperate`，写审计 |
| `POST /api/phishing/campaigns/{id}/aitm-stop` | 仅停止该会话对抗活动全部入口 | `PhishOperate`，写审计 |
| `POST /api/phishing/aitm/emergency-stop` | 停止调用者公司范围内的 AITM | `PhishOperate`，写审计 |
| `POST /api/phishing/emergency-stop` | 停止调用者公司范围内的全部模式，或由系统管理员停止其可管理范围的全部模式 | 公司范围 `PhishOperate`；全系统范围 `SystemAdmin + PhishOperate`，写审计 |

任何接口都不返回秘密材料；会话证据只返回类别、数量、到期和校验状态。

上表“权限”列写的是**业务有效权限**；按 11.1 的单能力位约束，这些路由在 `routes.go` 注册的基础位统一是 `PhishOperate`（`/aitm/adapters`、`/aitm/gateways`、`/sessions`、`/evidence/destroy` 等读/写接口也一样），`PhishAiTMOperate`、`SystemAdmin`、`ApprovePolicy` 与对应 step-up 全部在 handler 内二次校验；`/delivery/domains` 这类基础设施路由的注册位本身就是 `SystemAdmin`。实现时不能把表里的组合权限直接传给 `s.handle`。

公司范围的 `POST /api/phishing/aitm/emergency-stop` 与 `/api/phishing/emergency-stop` 只接收闭合 JSON `{"company_id": <id>, "reason_code": "<closed-enum>"}`，不接受活动/会话/网关 ID、原因自由文本、选择器或范围猜测参数；目标集合完全由公司内当前状态推导。调用者只须有 `PhishOperate` 和该公司的有效 `operate` grant，故意不要求 `PhishAiTMOperate`、`aitm_allowed` 或 step-up，以便看不到 AITM 详情的人也能求助；这是纯停机安全例外，不授予任何读取、证据、校验或配置能力。成功只返回“停止代次已接受”的通用结果，不返回受影响活动数、是否存在 AITM 或资源 ID；空范围与已有对象范围响应一致且重试幂等；普通越权枚举仍走 404。

### 11.4 公共入口

- `GET /t/{opaque-link}` 在已登记训练域上验证链接：
  - `awareness`：由 `page` 域上的面板校验并渲染无输入页面或 302 到页面；
  - `aitm`：由 `proxy` 域上的网关对签名 LinkSet 校验，按 13.4.1 建立短期 Host-only 浏览器会话（`__Host-suncrow_aitm_<salt>`，默认 `SameSite=Lax`）并进入代理入口，不经过面板。
- `GET /t/assets/...` 仅用于意识静态资产。
- `GET /e/{opaque-education-link}` 用于两种模式的独立培训跟进，只落在 `page` 用途训练域，不经过代理网关。
- `POST /t/events` 只挂载在公共页面监听上（见 13.3.1、13.3.2），是页面唯一可由浏览器触发的写入端点，只接受闭集客户端动作 `page_engaged`、`reported`、`training_answer`、`unsubscribe_from_training`；`training_started`、`training_completed` 等事件由服务端派生，客户端不能直接提交。必须同时通过登记页面 Host 校验、与动作同用途的页面/培训会话 Cookie、一次性 nonce、同源校验与 JSON Content-Type 校验，未知字段与凭证样式字段直接拒绝。管理 API 监听不注册该路径。
- `aitm` 的代理请求由专用 `proxy` 主机上的网关处理，不经过管理 API；网关内部事件通过 mTLS 回传。
- 公共入口只按登记的 Host 和域名用途路由；未知 Host、错误模式和已撤销链接统一中性失败。

### 11.5 高风险动作契约

对象级动作按表携带 `expected_revision`；编辑与流程推进（`submit`、`approve`、`reject`、`withdraw`、`reopen-approval`、`start-now`、`resume`、`restore`、`validate` 等）版本不匹配时返回 409 `revision_conflict`，必须先刷新对象。**安全降低风险动作是唯一例外**：`pause`、`finish`、`revoke`、`cancel`、`aitm-stop`、`emergency-stop` 以及 `links/{id}/suspend`、`links/{id}/revoke` 在对象于读取后被别人改过时也必须立即生效，不能因 `revision_conflict` 或缺少幂等键被挡住；这些请求可以省略 `expected_revision`，即使携带旧值也只作提示。它们仍校验公司、当前状态、能力与原因码，按当前 revision 写审计并返回最新 revision。服务端在同一事务中校验对象所属公司、当前状态、调用者能力、快照摘要和允许的下一步，再递增 revision、写审计与 outbox；已经被其他安全动作收敛到同一目标状态，或已处于同一停止代次与停止意图时，只返回当前状态，不重复写转移或 outbox；更强的撤销/紧急停止仍可覆盖较弱的暂停或排空意图。非安全动作在对象存在、公司可见且 revision 已匹配后，若当前状态不允许该转换，统一返回 409 `invalid_state` 并附当前状态，不能复用 `revision_conflict`、把活动悄悄改为目标状态或留下部分副作用。不能仅凭按钮调用一个“设置状态”接口。

| 动作 | 请求中的必要字段 | 成功后的可观察结果 |
| --- | --- | --- |
| `POST /scenarios/{id}/clone` | `target_mode`、`target_name`、`source_revision_id`、`copy: ["email","training","taxonomy"]` | 返回新的 `draft` 场景和 revision；`source_scenario_id` 只记血缘，不改变源对象；`aitm` 不自动带入未批准的适配器或捕获模式 |
| `POST /campaigns` / `PATCH /campaigns/{id}` | 计划、场景修订、受众、投递、窗口；可编辑请求只允许草稿 | 保存草稿并返回当前 revision；`mode` 由服务端从场景复制，出现客户端 `mode` 字段即拒绝 |
| `POST /campaigns/{id}/submit` | `expected_revision`、可选提交说明 | 状态 `draft → pending_approval`；冻结快照、把 `approval_round` 从旧值条件加一并返回 `snapshot_digest`、所需审批能力与缺失门禁；同一快照重试只能幂等重放，不能重复加轮次 |
| `POST /campaigns/{id}/reopen-approval` | `expected_revision`、系统生成的 `approval_invalidated` 原因码 | 只允许已经由服务端标记该原因的 `blocked/paused`；`scheduled` 必须先被检测事务封到 `blocked`，不能直接跳转以避免调度竞态。保留快照，`approval_round+1` 并进入 `pending_approval`，记录原状态作为批准后的返回点。该动作不修改策略、不恢复已撤销链接，也不签发租约；快照本身已变则拒绝并只能克隆新草稿 |
| `POST /campaigns/{id}/approve` | `expected_revision`、`decision=approve`、`snapshot_digest`；AITM 再填 `confirm.realm_digest`、`confirm.capture_mode`、`confirm.check_endpoint_digest` | 必须具备对应 `ApprovePolicy`；除冻结为 awareness `single_admin` 的创建人自批外必须不是创建人。首次批准进入 `scheduled`，`approval_return_status=paused` 的补票只回 `paused`，绝不自动恢复。摘要不匹配返回 `snapshot_stale`，不能批准“眼前版本”以外的快照 |
| `POST /campaigns/{id}/reject` | `expected_revision`、`decision=reject`、原因码、`snapshot_digest` | 与批准同一资格（`ApprovePolicy`、AITM 组合能力、非创建人）；`pending_approval → cancelled` 是不可逆终态，写入 `phishing_approval_decisions`，此后不可再批准、启动或恢复，只能重新提交新版本或克隆为新 `draft`；摘要不匹配返回 `snapshot_stale`，同一调用者以相同幂等键和摘要重试只重放原决定，其他调用或新请求不得对已 `cancelled` 活动追加第二条拒绝决定 |
| `POST /campaigns/{id}/withdraw` | `expected_revision`、原因码 | 从 `pending_approval` 回到 `draft`，旧提交与审批记录保留但标记失效；撤回本身不把轮号改回旧值，再次提交创建新快照、新 revision 并继续递增 `approval_round` |
| `POST /campaigns/{id}/start-now` / `resume` | `expected_revision`、原因码；可选的确认摘要 | 只在 `start_at <= now() < end_at`、无结束意图且门禁/阻断集合允许时创建或恢复运行意图；早于 `start_at`、已过 `end_at` 或对终态调用返回 409 `invalid_state`，不修改窗口。`awareness` 可直接 `running`；`aitm` 先进入 `activating`，收到网关应用确认后才 `running` |
| `POST /links/{id}/suspend` / `revoke` | `expected_revision` 可省略、原因码 | 安全动作，分别写 `active → suspended`、不可逆 `revoked`；客户端 revision 已过期也立即生效，不要求幂等键，重复暂停或撤销只返回当前状态且不重复写 outbox。对网关的生效状态单独返回，不用数据库成功冒充在线网关已停止 |
| `POST /links/{id}/restore` | 必填且精确匹配的 `expected_revision`、原因码、`Idempotency-Key` | 不是安全动作；仅允许 `suspended → active`，旧 revision 返回 409 `revision_conflict`。还必须同时满足活动可运行、链接未到绝对 `expires_at`、未被撤销/重发替代且网关租约仍在；恢复只改状态，绝不延长绝对到期或换发 Token。已过期/已撤销的链接只能拒绝恢复，由有权限用户在重新校验门禁后显式 `resend` 生成新链接 |
| `POST /campaigns/{id}/sessions/{sid}/validate` | `expected_revision`、固定 `check_id`；不接收 URL/Header/Body | 创建 `queued` 校验任务并返回 `operation_id`；完成事件只能为闭集结果，同一会话/版本重复点击复用活动中的结果或返回进行中任务 |
| `POST /campaigns/{id}/evidence/destroy` | `expected_revision`、`reason_code`、`confirm_phrase=DESTROY_EVIDENCE` | 先记不可逆销毁意图并使证据不可读，再异步删除密文/密钥；返回 `destroying`，全部副本达到策略后才 `destroyed` |
| `POST /campaigns/{id}/remediations/{rid}/close` | `expected_revision`、`outcome=revoked / reset / expired_confirmed / false_positive`、有界 `ticket_ref` | 只登记人工确认，状态 `open → confirmed`，不能把调用当作已经操作 IdP；同一调用重试不产生第二个关闭事件 |
| `POST /campaigns/{id}/aitm-stop` / `POST /aitm/emergency-stop` | 原因码、范围；紧急动作不要求 step-up | 持久化停止代次和撤销 outbox，立即拒绝新管理动作；在线网关通过控制流应用并回执，离线网关由 90 秒租约到期兜底 |

`snapshot_digest` 不是对数据库行或 JSONB 原文做哈希。服务端用带 `snapshot_schema_version` 的固定结构计算 SHA-256：UTF-8、对象键按字节序排序、数组保持语义顺序、整数采用固定十进制表示、拒绝浮点数和非有限数、时间统一为 UTC RFC 3339 秒精度；内容、场景、适配器、AITM 策略、受众展开结果与投递配置分别提供递归摘要，顶层再绑定公司/计划、活动修订号、模式、窗口、捕获模式、限额、收件人集合摘要和公开盐。凭证只引用版本/密文字段版本，绝不把秘密值放进摘要输入；SMTP/Webhook 凭据轮换不改变业务快照，但策略、收件人、场景、窗口或发送通道语义变化会改变摘要。返回审批页时同时给摘要与可展开的分节摘要，提交/批准/激活在同一事务锁内重算并比较，不能信任客户端或缓存中的摘要。

#### 11.5.1 与现实认证模型一致的 step-up

当前会话是 JWT（默认 24 小时，勾选“记住我”为 7 天）+ `user_sessions.created_at`，没有记录认证时刻的 `auth_time`，不能把“会话创建于 5 分钟内”当作高风险操作证明；OIDC 目前也只请求 `select_account`。方案不增加模块私有的登录密码，而是在现有认证链上增加短期再认证授权：

- `POST /api/phishing/step-up/local`：只接受当前登录会话的 bearer token 和当前密码，密码成功校验后写 grant；不在响应、日志或认证审计中记录密码、哈希或比较结果。它不得读写普通登录的 `loginLimit` IP 桶：共享出口上的失败不应把管理员锁死，也不能反过来拿该桶当登录限速探针。模块使用数据库中的有界原子限速状态，以当前 `session_id + user_id` 的不可逆摘要为硬限速键，以受信代理链解析出的源 IP 摘要为辅助维度；每次尝试在与 bcrypt 校验分离的短事务中预留一份配额，多面板并发只允许一处扣减，失败达小上限即返回 429 `rate_limited` 与 `Retry-After`，成功只清该会话桶。每用户另设跨实例有界的并发校验/排队配额与告警，不能因一个被盗会话的失败去阻断同一用户的其他会话；配额记录不存原始 IP/密码，短 TTL 到期清理。纯 SSO/未设置本地密码的账号直接不接受 local 方式，不发起空哈希或伪造哈希校验；口令错误统一返回 `step_up_required`，不说明账号是否有本地密码、还剩几次或失败原因。
- `POST /api/phishing/step-up/oidc/microsoft/start`：绑定当前 `session_id + user_id + purpose` 生成一次性 state，用 4.4 的第二个 redirect URL 和同一 Entra 应用发起 `prompt=login`、`max_age=0`；它需要 bearer 鉴权，不进入免会话路径。state 存在独立的 `phishing_step_up_flows`，浏览器只拿到固定名 `suncrow_phishing_stepup_state` 的一次性 Cookie：`HttpOnly; Secure; SameSite=Lax; Path=/api/phishing/step-up; Max-Age≤600`，有效期不超过对应 flow，不复用登录的 `suncrow_oidc_state`，不携带 Suncrow bearer token。start 与 callback 响应均为 `Cache-Control: no-store`、`Referrer-Policy: no-referrer`。callback 校验 issuer/audience/nonce/state、`oid/tid` 与当前会话用户已链接 identity 一致且当前会话仍有效，并要求 ID Token 的 `auth_time`（数字秒）存在且不早于本次 flow 开始时间（允许 30 秒时钟偏差）。provider 不返回或不能证明新鲜 `auth_time` 时不给 grant，不能仅凭最近签发的 ID Token 通过。
- 同一 `session_id + purpose` 只保留一个未终结 flow：start 在一个事务里锁会话对应的 flow 集合，先把旧的 `consumed_at IS NULL` 行写 `invalidated_at=now()`，再插入新 state；部分唯一索引 `(session_id, purpose) WHERE consumed_at IS NULL AND invalidated_at IS NULL` 作为并发兜底，两个同时 start 只有一个成功。旧浏览器页面的 callback 只能得到中性失败，不能消费新 Cookie 或把另一轮 flow 当成自己的 state。
- `GET /api/phishing/step-up/oidc/microsoft/callback`：校验成功后只登记 grant，再转向服务端配置的固定同源完成页。回跳地址不是请求参数，不接受 `return_to`、相对路径拼接或 Host 推断；任何成功、拒绝、state 不匹配或过期路径都先清掉本次 Cookie，再走固定成功页或固定失败页，不能变成开放重定向。它不创建第二个登录会话，也不把 grant 作为前端可复制 token。第一阶段只支持已实现的 Microsoft OIDC；其他身份源没有新鲜认证证明能力时保持不可用，不衍生通用 OIDC 客户端。该 callback 必须从 bearer 中间件白名单中单列，只靠签名 state + 一次性 HttpOnly cookie 校验，不能放宽为通用 auth bypass；普通登录 callback（`server/oidc_microsoft.go` 的 `/api/auth/oidc/microsoft/callback`）与 step-up callback（`phishing_stepup_api.go` 的 `/api/phishing/step-up/oidc/microsoft/callback`）各自只接受本流程签发的 state，不能互相消费，路由测试需断言两条路径各自拒绝对方 state。
- flow 的消费与 grant 创建必须在同一数据库事务中完成：先完成 token、Cookie、会话与身份绑定校验，再执行 `UPDATE phishing_step_up_flows SET consumed_at=now() WHERE id=$1 AND consumed_at IS NULL AND invalidated_at IS NULL AND expires_at > now()` 并强制检查恰好影响一行，随后才插入 grant 并提交。两个并发 callback 只能有一个赢得条件 UPDATE；输家不得插入或覆盖 grant，只返回同一中性失败页。token 校验失败不写 grant 也不修改其他 flow，仍清除本次浏览器 state Cookie，用户须重新 start；不能靠重复点击积攒 grant。
- `phishing_step_up_grants` 以服务端 `session_id`、用户、purpose、method、到期和 `used_at` 为键（`consumed_at` 只是 `phishing_step_up_flows` 的列，两者不混用）；读写每次都确认原会话仍活跃、用户未禁用。只读逐会话详情授予 5 分钟、同 purpose 可重复查询；`aitm` 审批、策略写入、适配器审查、网关登记、发起校验、立即销毁、关闭处置和敏感导出为一次性 action grant，并在业务状态事务中原子消费，失败回滚不消耗；逐动作映射见下表。
- purposes 至少包括 `company_grant_write`、`aitm_policy_write`、`adapter_review`、`gateway_enroll`、`aitm_approve`、`session_metadata_read`、`session_check`、`evidence_destroy`、`remediation_close`、`suppression_release`、`detail_export`。授权不跨用户、会话、公司或 purpose：grant 与 flow 都带可空 `company_id`，公司级 purpose 必填并在发起时校验调用者对该公司的活跃 grant，消费时要求目标对象公司一致；只有系统级 purpose（`company_grant_write`、`adapter_review`、`gateway_enroll`）为 NULL，不能拿 A 公司的再认证去批准 B 公司。退出、撤销会话、管理员重置或本人变更口令、角色变化或禁用用户，都使相关 grant 与未消费 flow 立即失效。

| 动作 | 需要的 step-up purpose | 形式 |
| --- | --- | --- |
| 创建/修改/撤销公司 grant（含 `aitm_allowed`） | `company_grant_write` | 一次性，与授权写事务原子消费 |
| 写/变更 `AITMPolicy`、身份域、上游范围 | `aitm_policy_write` | 一次性 |
| 导入适配器、审查或撤销适配器版本 | `adapter_review` | 一次性 |
| 登记、轮换或撤销网关节点或证据 worker 服务身份 | `gateway_enroll` | 一次性 |
| 批准 `aitm` 活动或切换为 `session_evidence` | `aitm_approve` | 一次性，与状态事务原子消费 |
| 读取逐会话元数据（会话列表/详情） | `session_metadata_read` | 5 分钟只读，可重复查询 |
| 请求只读校验 | `session_check` | 一次性 |
| 立即销毁活动证据 | `evidence_destroy` | 一次性，先写销毁意图再异步执行 |
| 关闭身份侧处置待办 | `remediation_close` | 一次性 |
| 解除公司 `all` 硬抑制 | `suppression_release` | 一次性，与释放状态/审计同事务消费；不能解除平台/法务来源 |
| 明细导出 | `detail_export` | 一次性，在任何行数据生成前消费 |
| 审批/撤回 `awareness` 活动、任意暂停/恢复/结束/撤销、紧急停止 | 不需要 step-up（仍要能力位；`awareness` 批准还需 `ApprovePolicy`，除冻结的 `single_admin` 外必须非创建人） | — |

- 紧急停止、撤销、暂停和结束永不被 step-up 阻塞。其他高风险界面没有有效 grant 时必须禁用并显示原因，不能只弹一个前端确认框冒充再认证。

### 11.6 幂等、并发与错误

- `Idempotency-Key` 只用于本模块明确支持重放的管理写接口，值为 1–128 个可见 ASCII 字符；作用域为“调用者会话 + HTTP 方法 + 规范化路由键”。路由键由命中的路由模板和解析后的资源 ID 组成，不能用原始 path/query 字符串或只取模板，否则不同对象会误重放。`request_hash` 覆盖方法、路由键、排序后的 query，以及对已解码、拒绝未知字段和重复字段后的类型化 DTO 重新编码所得的正文（对象键稳定排序，数组顺序保留）；原始 HTTP 字节不作为摘要输入。超出该接口正文上限的请求不进入幂等处理。服务端把 `request_hash` 与首个终态响应随业务变更同一事务保存 24 小时；同键不同摘要返回 409 `idempotency_conflict`，同键同摘要才重放。只固化 2xx 与反映业务终态的 4xx 拒绝（如 404/409/410/422、`invalid_request`）；`403`（能力或 step-up 不足）与 `429` 是满足前置条件即可重试的瞬时拒绝，不写终态缓存，网络中断、panic 或 5xx 同样不写，补救后可用同键重试。响应体编码后超过 64 KiB 时仍必须留下终态行（`response_status`、摘要与 `response_body=NULL`），同键同摘要重放返回相同状态码加 `replay_body_omitted: true` 的最小响应并提示改用 GET 重读，不能因为响应大就不写终态、让重试把已成功的写操作再做一遍；只有确实没有终态行的同键请求才按新请求处理。对象 ID 仍必须通过公司范围校验，错误重放也必须重新执行调用者当前鉴权。
- 11.5 列明的安全降低风险端点不进入通用请求幂等中间件，也不读写 `phishing_idempotency_keys`；请求即使携带 `Idempotency-Key` 也只忽略该头，不能因同键摘要不同、缺少终态行或旧键过期而返回 `idempotency_conflict`。重复暂停/结束/撤销/取消、单链接暂停/撤销和紧急停止由当前授权、允许的状态转换、同一停止代次及唯一 outbox 事实收敛，失败可马上重试；这一例外不扩展到 `restore`、`resume`、`approve`、`reject` 等可恢复或增加风险的动作。
- 活动状态更新使用 `revision` 乐观锁和条件 UPDATE；网关 host claim 与活动状态转换在同一数据库事务中竞争，唯一约束决定唯一赢家。
- 外部调用使用 `phishing_jobs` 的 `queued / leased / running / retry_wait / succeeded / dead / cancelled` 状态。每次领取生成不可复用的 `claim_token`、递增 `attempt` 并写 `lease_until`；领取、转 `running`、记录结果和释放都必须用 `WHERE id=$1 AND claim_token=$2 AND attempt=$3 AND lease_until>now()` 做条件更新并检查影响行数。每个外部动作前还要重读对象、修订、授权和停止代次，陈旧任务只能 `cancelled`，不得发送、续租或校验。对外副作用不能放进可自动回滚的数据库事务，因此先在短事务里把任务原子置为 `running` 并写本次 `action_token`，再连接外部系统；失去租约/发生接管后旧 owner 不得提交“成功”或重试同一动作。SMTP/Webhook 的单次请求本身不可被 fencing token 撤回，必须配合业务幂等键和 `unknown` 规则：没有拿到确定结果就保持未知并等待人工处置，不能凭新 owner 假设旧请求没发出。
- 网络结果不确定的 SMTP 结果写 `unknown`，不能自动重发成第二封；只允许人工作出“确认未收到后补发”的有记录决定。网关事件带 `(gateway_id, boot_id, sequence)` 去重，控制面以活动/事件业务键幂等接收。
- 用户可见错误分为：400 输入无效、403 能力/step-up 不足、404 不存在或无权枚举、409 状态/修订/幂等冲突、410 入口已结束或聚合导出已不可用、413 正文或字段超限、415 媒体类型不支持、422 门禁未满足、429 限额、503 依赖不可用。不得把上游响应、SQL、Token 或内部网关地址放入错误体。

错误体沿用现有 `{"error": "人类可读信息", "code": "机器码"}` 形状（`server/users_api.go` 已有 `writeErrCode`，钓鱼模块复用同形状 helper）。范围要说清：`requireAuth` / `requirePerm` 在进入 handler 之前返回的 401/403 是全站共用行为（`writeErr` 的 `{"error": ...}`、无 `code`；另有 `MustChangePassword` 的 `password_change_required` 来自 `writeErrCode`），本模块不改它们，前端沿用现有全局处理；只有**进入钓鱼 handler 之后**的业务拒绝才使用下表闭集 `code`，前端按 `code` 分支，不解析 `error` 文案。闭集码表：

| code | HTTP | 触发 | 前端处理 |
| --- | --- | --- | --- |
| `invalid_request` | 400 | 进入 handler 后的输入校验失败：JSON 语法/未知字段/重复字段、枚举与范围越界、游标被篡改或跨公司、查询参数非法 | 按字段提示修正输入；同一请求原样重试不会成功 |
| `phishing_disabled` | 404 | 模块或运行期开关关闭（`/api/phishing/status` 除外） | 隐藏入口并提示未启用 |
| `aitm_disabled` | 404 | 模块已开启但 `aitm` 环境/运行开关关闭，或启动门禁未满足（缺网关、适配器或策略） | 隐藏 AITM 入口，按 `/status` 的 `reasons` 显示原因 |
| `not_found` | 404 | 对象不存在、不属于调用者公司，或调用者没有该公司的活跃 grant（含 `operation_id` 读取） | 当作不存在处理，不枚举、不重试同一路径 |
| `revision_conflict` | 409 | 编辑、流程推进或恢复等非安全动作的 `expected_revision` 与当前对象不一致；安全降低风险动作不受此错误阻挡 | 刷新对象后重试；暂停、结束、撤销无需等待刷新 |
| `invalid_state` | 409 | 对象存在且调用者可见、revision 已匹配，但其当前状态不允许该非安全转换，例如恢复已撤销/过期的链接、对终态调用 `start-now`/`resume`、取消已经运行的活动；安全动作的重复请求按当前状态收敛，不返回此错误 | 刷新活动/链接并只显示当前允许动作；不自动重试同一转换 |
| `snapshot_stale` | 409 | 审批所对快照摘要已过期 | 回到草稿重新提交 |
| `idempotency_conflict` | 409 | 同一 `Idempotency-Key` 搭配不同规范化请求摘要 | 生成新请求键，不能自动换键重放同一用户意图 |
| `payload_too_large` | 413 | 管理 JSON、导入、过滤字段或数组超过本路由硬上限 | 缩小请求或改走受限导入，不在客户端静默截断 |
| `unsupported_media_type` | 415 | Content-Type/body 编码不在该路由允许集合内 | 按 API 约定改为 JSON 或专用导入格式 |
| `step_up_required` | 403 | 缺有效 step-up，或 purpose 不符/已消费 | 引导再认证后重试 |
| `approval_required` | 403 | 无 `ApprovePolicy`、`two_person` 下审批人是创建人、AITM 缺少组合能力，或自批不属于冻结的 awareness `single_admin` | 提示需要另一名合格审批人 |
| `approvers_required` | 422 | 目标公司合格 AITM 审批人不足两人 | 显示缺失的 grant/用户条件 |
| `gateway_unavailable` | 503 | 无健康网关或网关未确认租约 | 保持 `blocked`，稍后重验 |
| `evidence_unavailable` | 503 | 请求 `session_evidence` 但 worker/KMS 不可用 | 禁用证据模式或改用 `proof_only` |
| `adapter_revoked` | 409 | 场景或活动引用的适配器版本已撤销或进入 `degraded` | 拒绝提交/激活并引导改选已批准版本 |
| `ai_unavailable` | 503 | AI 辅助关闭、LLM 未配置/超时或输出不合 schema | 禁用该入口，保留人工编辑 |
| `report_export_unavailable` | 410 | 导出所依据的公司访问已失效或模块关闭 | 隐藏下载并刷新报告权限 |
| `company_has_phishing_data` | 409 | 公司删除被模块数据阻止 | 提示先撤销活动与清理保留数据 |
| `rate_limited` | 429 | 用户/公共入口限速或配额用尽 | 按 `Retry-After` 退避 |

新增或改名 `code` 属于 API 契约变更，必须同步本表、前端映射与契约测试；钓鱼 handler 不得写出表外的业务码，遇到未列出的通用失败时归入最接近的上表类别而不是临时造码。

### 11.7 私有控制面

网关和证据 worker 不通过公共 `/api/phishing/*` 使用用户 Cookie。面板另开只绑定私网或回环地址的 `SUNCROW_PHISHING_INTERNAL_LISTEN`，入口只接受预先登记的 mTLS 身份；TLS 必须在该监听器或可信前置层终止后重新校验客户端证书，不接受网关注入的用户 JWT。

内部 mTLS 证书按服务身份（证书链 + 叶证书 SPKI 指纹）绑定到唯一角色和节点，不把同一私钥同时发给 gateway 与 evidence worker，也不以可重复的普通主机名代替身份。轮换采用新旧 SPKI 短窗重叠：先登记新指纹、验证对应私钥持有，再撤销旧文件；每个新握手和每次内部授权都要检查证书有效期、角色与吊销状态，吊销缓存最长 30 秒且撤销服务身份时同时关闭已有控制流。控制面数据库不可用时，新握手失败关闭，不用过期的 active 缓存无限放行；内部连接不能靠“来自私网 IP”或 `X-Forwarded-Client-Cert` 信任自身。证书到期前需告警，过期为硬失败。

- `POST /internal/phishing/v1/gateway/sync`：普通 HTTPS 长轮询，单次最多挂起 5 秒，不使用 WebSocket；跨面板状态通过数据库中的单调 revision 观察，任一节点写入后最迟下一轮返回。网关上报自身 ID、boot ID、已应用的租约与 LinkSet revision/hash 和心跳；响应是按网关身份裁剪后的期望增量，包含签名 Runtime Bundle、LinkSet 快照/增量及 tombstone。请求带 `If-Revision`，低于已应用 revision 或摘要不符立即拒绝；不能靠“响应里没有”推测删除。
- `POST /internal/phishing/v1/gateway/ack`：确认包已原子应用、已拒绝或卸载，并提交受长度限制的闭集错误码；面板只有在有效确认后才把 AITM 活动置为 `running`，并记录实际开始时间。
- ack 必须同时匹配 gateway、boot_id、控制 generation、租约/包 revision 与摘要；服务端为每次确认保存唯一 ack key，同 key 重试只回原状态，旧 boot、旧生成或低于当前撤销代次的迟到 ack 只能记审计事实，不能把 `running/revoking/revoked` 回退。网关先完成本地原子应用再发 ack，收到网络超时后以同 key 重试；面板只有在 ack 的本地状态明确为 applied 且当前门禁仍有效时推进状态，单独“收到了请求”不是生效确认。
- 每个网关进程启动时生成至少 128 bit CSPRNG `boot_id`，重启/崩溃恢复后绝不复用；同一 boot 内的事件 sequence 严格递增，批次可重试但不得回卷。控制面按 `(gateway_id, boot_id)` 保存连续已确认水位，收到乱序高序号时先暂存已认证批次，出现缺口则不前移水位并让网关从最后确认处重发；只有相关批次全部持久化/去重后才确认，不能用“最新最大值”掩盖中间缺失。boot 登记和追加新批次必须匹配当前 `control_generation` 与该网关仍有效的租约，服务端从自己签发的租约读取 gateway/boot 绑定，不接受仅凭已登记服务证书或客户端上传的 boot 字段创建入口。没有有效租约时不能新开 boot、接受缺口补发批或追加新事件，只能继续幂等消化已经收下的连续批次并收敛水位；尚未补齐的缺口与未连续批次仍按到期规则清理并留丢失计数，待网关取得新有效租约后从最后确认水位重发，不能无租约补入。初始硬限额为每个 `(gateway_id, boot_id)` 最多暂存 64 个未连续批次、已认证载荷合计 4 MiB，首次暂存后 10 分钟到期（部署可下调；上调必须完成 16.2 压测并重新做内存/数据库容量评审）；每个网关同时最多保留 8 个打开 boot、全部待补齐载荷合计 8 MiB。boot 在租约仍有效或仍有未到期暂存批次时保持打开，即使暂存数为零也占用 8 个名额；租约自然失效、代次已撤销或收到明确停止且暂存数归零后关闭，按 12.3 清理并释放名额。达到行数、字节、打开 boot 数或时间上限时返回内部闭集 `resync_required`，不确认该批、不前移水位、不驱逐未连续批次来腾位；重复批次不得刷新原到期时间。网关必须保留未确认事件并从最后连续水位重发，服务端清理后才能重新接收；若网关本地也无法保留某事件，只能计入数据丢失指标并告警，不能跳过缺口后把后续事件宣称为完整。客户端提供的 boot/sequence 永远不被信任。
- 事件时间用控制面锚定值换算：每次 sync 响应带服务器发出的时间锚点与随机 nonce，网关以本地单调时钟记录自锚点起的 `elapsed_ms`，事件上传该 `(anchor_id, elapsed_ms)` 而不是自报墙钟；控制面据已签名锚点计算发生在服务时间的 `occurred_at`，并另存数据库 `received_at`。没有有效锚点、elapsed 超过锚点/重置窗或字节不单调的事件只以 `received_at` 收存并标精度降级，不进入精确漏斗/因果切面；浏览器时间戳、系统 UUID/Date 和客户端 query 时间一律不可信。这样网关墙钟回拨不会把旧事件放进过去或未来报告切面。
- 网关直接连接证据 worker 的 `SUNCROW_PHISHING_EVIDENCE_LISTEN_ADDR`，以双方 mTLS 身份提交短时密封包；worker 校验租约签名、解密到内存、验证 realm/tenant，再建立该条证据的 KMS key。worker 随后才调用面板的 `POST /internal/phishing/v1/evidence/store`，提交 KMS 句柄、闭集元数据和已加密信封。面板没有解包入口，也不接收或保存导入前信封。
- `POST /internal/phishing/v1/evidence/claim` / `result`：证据 worker 以自身 mTLS 身份领取单个已签名校验任务；任务只引用密文、算法版本、适配器固定 GET 定义和一次性 nonce。worker 回传闭集结果与任务签名，不回传原始响应。
- 网关事件与证明走独立批量接口，字段使用闭集枚举和大小上限；任何接口均拒绝 multipart 正文、HTML、原始请求/响应或任意 JSON 扩展字段。
- 内部接口也写操作审计，但只记服务身份、任务 ID、活动 ID、修订和结果码，不记访问令牌、Cookie、请求正文或上游原文。
- 本节的 ack 幂等记录、boot 序号水位、乱序批次暂存与时间锚点保存在 12.2 的 `phishing_aitm_gateway_boots` / `_batches` / `_acks` / `phishing_aitm_time_anchors`。boot、ack 与时间锚点只用于幂等、去重与时间换算，由网关身份与租约确定、不带 `company_id`；批次已经装有闭集业务事件，不能冒充无租户控制状态：每个批次必须只含同一 `company_id` 的事件、带不可为空的租户外键，服务端按该 batch 内每个 campaign/link 引用反查并强制归属一致，混合公司必须在验签/解析后整批拒绝且不入暂存，不能靠网关声明信任。四类状态都在事件真正入库前按 12.3 到期清理，批次中的公司数据不能越过公司删除阻断。

## 12. 数据模型

### 12.1 共用表

迁移建议：`0179_phishing_plane.sql`，后续增量按现有编号规则增加。

| 表 | 用途 | 关键约束 |
| --- | --- | --- |
| `phishing_company_grants` | 模块专用的公司访问范围 | 用户与公司联合唯一；`view/operate`、`aitm_allowed`、到期/撤销；不改变其他模块公司可见性 |
| `phishing_programs` | 演练计划 | 公司、授权、时区与时间窗、`status ∈ {draft, active, archived}`、每日上限、人数上限、保留策略、允许收件域；可选 AITM 策略；`archived` 只读且不能新建活动，`draft` 未被任何活动/场景引用时才可删除；修改限制时同事务重算未终态活动的交集，不满足者写 `scope_changed`（授权撤销则 `revoked`） |
| `phishing_program_recipient_domains` | 允许收件域 | 与计划联合唯一 |
| `phishing_program_sender_profiles` | 允许投递配置 | 联合唯一 |
| `phishing_recipients` | 公司收件对象 | 邮箱 HMAC 记录 `canonicalization_version`、密钥 ID 与规范输入域；“公司 + 当前规范化邮箱 HMAC”唯一，旧版本 HMAC 只在受控轮换窗验证，不能把脚本字段当邮箱 |
| `phishing_audiences` / `_members` | 固定/派生名单 | 成员联合唯一；提交后冻结 |
| `phishing_suppressions` | 抑制名单 | 公司与邮箱 HMAC、`scope ∈ {all,training_only}`、来源（手动/退订/法务/导入等）、加入时间、释放时间/操作者/原因；同一来源作用域只允许一条活跃记录，多个来源可以并存。解除只写释放，不删除加入记录；任一活跃 `all` 抑制都能阻止投递，平台/法务来源不可由模块 API 释放 |
| `phishing_content` / `_revisions` | 邮件、页面、培训 | 对象含 `kind in (email,page,training)`、`company_id`、`current_draft_revision_id`；修订含 `revision_no`、`status in (draft,published,retired)`、`digest`、`origin in (human,ai_assisted_draft)`、可空 `ai_generation_id`；`published` 后不可变，只允许 `retired` 转移 |
| `phishing_assets` | 受控图片素材库 | `company_id`（平台内置素材为 NULL）、`kind=image`、`mime ∈ {image/png, image/jpeg, image/webp}`、`bytes`、`width/height`、`content_hash`、`status ∈ {approved, rejected, retired}`、创建者/时间；服务端解码重编码后存储，不保存上传文件名、EXIF/GPS 与原始字节；同公司唯一 `content_hash`；被任何修订引用时只能 `retired` 不能删除 |
| `phishing_ai_generations` | AI 辅助草稿记录 | 公司、闭集任务、语言、模型 profile、用量、状态、输出摘要、操作者、签发/失效时间、可空且部分唯一的 `adopted_revision_id`、采纳时间；不存原始 `brief` 或输出全文，保留 90 天；过期/跨用户/跨公司/重复采纳均由条件 UPDATE 拒绝 |
| `phishing_scenarios` / `phishing_scenario_revisions` | 场景与不可变修订 | 场景保存 `mode`、`source_scenario_id`、`current_draft_revision_id`；修订含 `revision_no`、`status in (draft,published,retired)`、邮件/培训/页面或适配器版本与摘要、选项、变体来源与 `digest`；`published` 后不可变 |
| `phishing_training_domains` | 训练域 | 域名唯一；`purpose in (page,proxy)`；证书与网关绑定 |
| `phishing_domain_challenges` | DNS 挑战 | 一次性、过期、使用状态 |
| `phishing_sender_profiles` / `phishing_smtp_profiles` | 发件与通道 | 密钥密文、只写、健康 |
| `phishing_webhook_endpoints` / `_deliveries` | Webhook | HTTPS、只写签名密钥、状态 `pending/verified/expired/revoked`；保存后必须由 `webhook.verify` 测试投递收到 2xx 才转 `verified`，改 URL 或轮换密钥回到 `pending`；投递记录 `attempts`、`next_attempt_at`、`result_category`、`dead` 与 `expires_at`；重试口径见 13.9 |
| `phishing_campaigns` | 活动当前状态 | 公司、计划、模式、全局唯一 `public_salt`、状态、健康、`finish_requested_at`、`revision`（即 `expected_revision` 比对列，所有状态转换与可编辑字段修改都递增它；不另设第二个锁计数器）、`approval_round` 与仅待审批时使用的 `approval_return_status ∈ {scheduled,paused}`、仅 `paused/blocked` 使用的服务端维护 `pause_reasons` 闭集（可同时含多个未解除原因，按原因分别条件加入/移除，不保存客户端提交值）；`approval_round` 从 0 起，每次 `submit` 或 `reopen-approval` 进入 `pending_approval` 都按旧值条件加一，撤回、拒绝后克隆或审批失效都不回退，补票完成后清除返回标记。`status`、`pause_reasons` 与 `finish_requested_at` 只能由服务端领域转换同事务更新，请求方不能提交任意原因覆盖；历史原因只通过审计保留，排空期间状态保持但健康为 `finishing` |
| `phishing_campaign_revisions` | 活动快照 | 提交后不可变；保存模式与摘要 |
| `phishing_campaign_participants` | 冻结参与者 | 活动与收件对象唯一 |
| `phishing_links` | 统一链接（`kind ∈ {lure, training}`） | HMAC 唯一且按 `kind` 做域分离；绑定训练域与用途；`lure` 在 `(campaign_id, participant_id)` 上至多一个有效入口，`training` 在 `(campaign_id, participant_id, training_revision_id, trigger)` 上至多一个有效链接并保存 `training_instance_id`；支持 `active / suspended / revoked`，绝对到期在签发时冻结 |
| `phishing_page_sessions` | 公共页面与培训短期会话（`purpose ∈ {page, training}`） | Cookie 只含 256 bit 随机不透明 ID，库中存其 HMAC、`purpose`、campaign/participant/link、`training_instance_id` 与培训修订（仅 training）、Host、公开盐、到期、空闲时间、撤销时间与最小会话状态；不存自由正文或凭证。绑定不得跨 Host/活动/用途，有效期不超过原链接且绝对 ≤60 分钟、空闲 20 分钟，撤销/到期/恢复策略变化即条件失效，任一多实例面板都按同一表校验 |
| `phishing_page_nonces` | 公共事件的一次性动作凭证 | `nonce_hash` 唯一，绑定 session、动作闭集、请求摘要、创建/到期/消费时间与首响应摘要；与事件/outbox 事务原子消费。过期行按短期保留清理，原始 nonce 不进日志或数据库明文 |
| `phishing_rate_buckets` | step-up、AI 与公共入口的跨实例短时限速 | `(namespace, key_hash, window_start)` 唯一，`namespace ∈ {stepup_session,stepup_ip,stepup_user_concurrency,ai_user_short,ai_user_daily,ai_provider_concurrency,page_link_ip,page_session,page_host}`；`key_hash` 必须是 `phishing_data_keys` 速率用途子密钥算出的带密钥 HMAC（IPv4/IPv6 空间可穷举，裸 SHA-256 等于明文），窗口长度与对齐按 namespace 固定为服务端常量并取数据库 `now()` 计算 `window_start`，不取各实例本地时钟或客户端输入；只存该摘要、计数/并发租用和 `expires_at`，不存原始 IP/密码或提示词。每次以单条原子 UPSERT/条件 UPDATE 扣减，按 Host/命名空间限制活跃桶数量并提供总桶，过期清理；达到上限不能继续创建新键而不限流，`Retry-After` 由当前窗口剩余时间推出并有上限 |
| `phishing_training_instances` / `_answers` | 培训 | `(campaign_id, participant_id, training_revision_id)` 唯一，`/e` 与邮件入口只定位同一实例；实例保存 `answer_attempts`（条件递增、硬上限 50）与 `completed_at`；答案按 `(training_instance_id, question_id, attempt_no)` 追加，`correct` 由服务端按冻结修订计算，只有选项 ID、无自由文本；`training_completed` 仅在全部必答题各有一次正确作答后写一次 |
| `phishing_training_invites` | 培训邀请事实（6.3 的四元触发键） | `(campaign_id, participant_id, training_revision_id, trigger)` 唯一；`trigger ∈ {manual, after_proof, after_session_check, campaign_end}`；状态 `pending → sent / failed / cancelled`，SMTP 临时重试只增 `attempt_no` 不改触发键；保存 `training_instance_id`、当前 `training_link_id`、首次创建时间、`send_until`、`last_attempt_at` 与 `link_rotations`（条件递增且 ≤3）；每次领取与重试都重验活动/授权/抑制/完成状态；`resend=true` 只在额度内轮换链接并把状态置回 `pending`，不插入第二行 |
| `phishing_events` | 统一事件 | 闭集类型、幂等键；按模式限制可写类型 |
| `phishing_approval_decisions` | 审批 | `campaign_id`、`campaign_revision`、`approval_round`、`snapshot_digest`、`approver_user_id`、`decision ∈ {approve, reject}`、`mode`、本次决定依据的 `required_capability` 与 `approval_mode`、理由；`(campaign_id, campaign_revision, approval_round, approver_user_id)` 唯一（同人同轮只能有一条决定，重试不产生第二票），另有 `(campaign_id, approval_round) WHERE decision='approve'` 与 `(campaign_id, approval_round) WHERE decision='reject'` 两个部分唯一索引，保证不同审批人并发也不能在同一轮落下两张批准或两张拒绝；记录只追加。快照变化或新一轮审批不会删除旧票，但只有当前轮、当前摘要且审批人此刻仍合格的票才计入 |
| `phishing_audit_events` | 管理审计 | 追加写；操作、对象、原因、摘要 |
| `phishing_jobs` / `phishing_outbox` | 任务与领域事件 | 任务含 `status`、`claim_token`、`attempt`、`lease_until`、执行中的 `action_token` 与稳定业务幂等键；不能只用可复用的 `owner` 字符串证明持有权。领取/完成/重试均条件更新并校验 token+attempt；outbox 以聚合修订与事件键唯一，只带非敏感引用 |
| `phishing_operations` | 管理异步动作的只读状态投影 | 随机/不可猜 `operation_id`、company、发起者、动作/关联对象、闭集 `queued/running/succeeded/failed/cancelled`、结果码和时间；不复制任务 payload 或秘密。受理请求的同一事务写入 `queued` 行并返回其 `operation_id`，后续只按 `(operation_id, 当前状态)` 条件推进同一行，worker 不能另发第二个 ID 或把终态改回进行中；进入终态时写 `expires_at = 终态时间 + 24 小时`，由 `phishing-reconciler` 按该列清理，读取时仍按当前 grant 授权（无条件重算，不因投影过期前的状态被信任） |
| `phishing_idempotency_keys` | 管理写接口的幂等重放记录（11.6） | 主键 `(session_id, method, route_key, idem_key)`；`idem_key` 只存 1–128 个可见 ASCII，`route_key` 由路由模板与解析后的资源 ID 规范化得到；与业务变更同一事务写入 `request_hash`、终态 `response_status`、`response_body`（可空；编码后硬上限 64 KiB，超限时写 NULL 但终态行仍在）和 `expires_at`（24 小时）；只有 2xx 与业务终态 4xx（如 404/409/410/422、`invalid_request`）才写终态行，`403` 与 `429` 这类满足前置条件即可重试的瞬时拒绝不入表。同键不同摘要返回 409 `idempotency_conflict`，同键同摘要才重放；`response_body IS NULL` 的重放返回同状态码的小体积 `replay_body_omitted` 响应，不重新执行写操作。`session_id` 外键 `ON DELETE CASCADE`；为 `expires_at` 建清理索引，过期行由 `phishing-reconciler` 删除 |
| `phishing_settings` | 类型化运行期开关与全局停止代次 | 单键/版本校验；只能低于部署上限 |
| `phishing_step_up_grants` | 短期再认证授权 | `session_id`、`user_id`、`company_id`（系统级 purpose 为 NULL；非 NULL 时引用 `companies(id) ON DELETE CASCADE`）、`purpose`、`method ∈ {local_password, microsoft_oidc}`、`issued_at`、`expires_at`、`used_at`、`invalidated_at`；有效条件为 `used_at IS NULL AND invalidated_at IS NULL AND expires_at > now()`，action 单次消费用 `UPDATE ... SET used_at=now() WHERE id=$1 AND used_at IS NULL AND invalidated_at IS NULL AND expires_at > now()` 并检查影响行数；同一 `(session_id, purpose)` 的未消费行受部分唯一索引约束，签发新 grant 前先条件失效旧行（见 12.4）；不保存密码或可复制的认证 token |
| `phishing_step_up_flows` | 一次性 Microsoft OIDC step-up flow | `state_hash` 唯一、`session_id`、`user_id`、`company_id`（与 grant 同规则，非 NULL 时引用 `companies(id) ON DELETE CASCADE`）、`purpose`、`nonce_hash`、`pkce_verifier_enc`（注册进 `secretBox` 白名单的密文列）、`redirect_uri`（服务端配置值，不接受客户端传入）、`created_at`、`expires_at`（≤10 分钟）、`consumed_at`、`invalidated_at`；`(session_id,purpose) WHERE consumed_at IS NULL AND invalidated_at IS NULL` 部分唯一，start 先条件失效旧行。原始 state 只在 HttpOnly cookie 中明文出现，库里只存哈希；条件消费同时要求 `consumed_at IS NULL AND invalidated_at IS NULL AND expires_at > now()`，过期、失效或被消费的行由 `phishing-reconciler` 清理 |
| `phishing_data_keys` | 查找/链接/签名/证明/限速摘要密钥的版本与封装材料 | 用途和作用域绑定（含 `rate_bucket` 这一用途，只给 `phishing_rate_buckets.key_hash` 做 HMAC）；材料经现有 `secretBox` 封装；不含证据 KMS 密钥 |
| `phishing_service_identities` | 内部 mTLS 服务身份登记（11.7） | `identity`（客户端证书 SPKI/指纹的摘要，唯一）、`role ∈ {gateway, evidence_worker}`、状态（active/revoked）、到期、登记/撤销人与时间；只由 `SystemAdmin` 登记并写审计，登记、轮换或撤销都还要 `gateway_enroll` step-up（11.5.1）；内部监听每次握手按客户端证书匹配本表，未登记或已撤销即拒绝；网关的节点元数据另有 0180 的 `phishing_aitm_gateways` |
| `phishing_retention_policies` | 保留 | 公司或系统级；只能缩短上限 |

### 12.2 `aitm` 扩展表

`0180_phishing_aitm_plane.sql` 依赖 0179，但属于同一模块：

| 表 | 用途 | 关键约束 |
| --- | --- | --- |
| `phishing_aitm_policies` | 计划允许的会话对抗边界 | 公司、计划、版本/摘要、最大租约、捕获模式、证据保留上限 |
| `phishing_aitm_policy_realms` / `_upstreams` | 允许的身份域与上游主机 | 与计划联合唯一；只能由 `ApprovePolicy` 变更 |
| `phishing_aitm_adapters` / `_versions` | 适配器目录与签名版本 | 版本摘要唯一且不可变 |
| `phishing_aitm_gateways` | 网关节点 | 唯一节点名、mTLS 身份、版本与心跳；记录当前受信 `control_generation`、签名根指纹与重新登记时间，旧 generation 的 ack/续租不得匹配新 claim；另存 `open_boot_count` 与 `pending_bytes` 作为网关级乱序暂存计数的并发判据，只在该网关行锁内随 boot 打开/关闭及批次创建/删除同事务增减，禁止从客户端上报值更新 |
| `phishing_aitm_host_claims` | AITM 对 `proxy` 主机与活动网关的独占占用 | `training_domain_id` 在运行期间唯一；记录 `gateway_id`、到期与释放原因 |
| `phishing_aitm_cert_bindings` | 证书引用 | 只存元数据与密钥引用 |
| `phishing_aitm_runtime_leases` | 运行包租约 | 活动、网关、版本、`control_generation`、到期、吊销；generation 只来自部署侧受信恢复配置，变更不能由控制面普通写接口抬高 |
| `phishing_aitm_link_sets` / `_deltas` | AITM 链接查找快照与增量 | 活动级单调 revision；只含查找摘要、伪名引用和到期，不含原始 Token |
| `phishing_aitm_gateway_boots` | 网关进程 boot 的序列水位 | 主键 `(gateway_id, boot_id)`；`last_contiguous_seq`、`pending_batch_count`、`pending_bytes`、`updated_at`、`expires_at`；只有 `(gateway_id, boot_id)` 的批次连续时才前移，出现缺口不前移并让网关重发；计数与限额在同一事务条件更新。boot 到期不早于其租约失效或事件重放窗结束，也不早于任一仍存子批次的 `expires_at`；即使时间已到，也只有计数归零、重新确认无子行且本事务已锁父行时才可删除 |
| `phishing_aitm_gateway_batches` | 已认证但尚未能前移水位、只含单个公司事件的乱序批次 | `company_id NOT NULL` 外键引用公司并 `ON DELETE RESTRICT`；`(gateway_id, boot_id, first_seq)` 唯一，另存认证头中的 `last_seq`、`event_count`、批次摘要、受限大小的已认证载荷（只含 6.7 的闭集事件与伪名引用，不含请求/响应内容）、接收时间与首次固定、重试不延长的 `expires_at`；必须 `first_seq ≤ last_seq`、`event_count = last_seq - first_seq + 1` 且载荷逐事件序号连续无重复，范围与其他暂存批重叠整批拒绝。载荷中每个活动/会话引用都必须属于同一 `company_id` 与有效租约，混公司或混租户整批拒绝。连续水位推进时按其事件幂等键入库后删除；公司删除入口必须查出仍存批次并返回模块数据阻断。每个 boot 最多 64 批/4 MiB、首次暂存后 10 分钟到期，每个网关最多 8 个打开 boot/8 MiB 待补齐载荷；超过任一限额只返回 `resync_required` 且不驱逐已有批次，不无限暂存 |
| `phishing_aitm_gateway_acks` | 网关 ack 的幂等记录（11.7） | `ack_key` 唯一（gateway + boot + generation + 租约/包 revision + 摘要）；闭集结果、首次响应状态、时间与 `expires_at`；同 key 重试只回原状态，旧 boot/旧 generation 只记审计事实、不回退 `running/revoking/revoked` |
| `phishing_aitm_time_anchors` | sync 响应下发的时间锚点 | `anchor_id` 随机唯一、`gateway_id`、`issued_at`、nonce 摘要/签名、`expires_at`；只用于把网关单调 `elapsed_ms` 换算为服务时间 `occurred_at`，过期、缺失或超出重置窗时事件只按 `received_at` 降级 |
| `phishing_aitm_sessions` | 身份登录会话的持久元数据（不是 13.4.1 的网关浏览器会话） | `(campaign_id, session_ref)` 唯一；`session_ref` 只是网关 boot 局部 HMAC 伪名，不是 Cookie 值或原始会话 ID；记录参与者、链路、适配器版本、状态、首次/最近观察时间与证据/校验引用；由闭集网关事件幂等创建，90 天保留 |
| `phishing_aitm_proofs` | 凭据证明 | 仅 HMAC、类别、长度分桶；无秘密 |
| `phishing_aitm_evidence` | 每条加密会话证据的信封与销毁状态（7.4） | `capture_id` 唯一、`campaign_id`/`session_id`、`kms_provider`、`kms_key_ref`、创建/销毁 provider operation id、最后一次状态核对时间、`algorithm`（AEAD 与 KMS 封装算法版本）、KMS 重封装后的密文信封（`bytea`）、`status ∈ {available, expired, destroying, destroyed, discarded}`、`expires_at`、`destroy_requested_at`、`destroy_confirmed_at`；不含导入前信封、明文或可导出材料。销毁 task 先持久化 `destroying`/request id 并阻止读取，再调用 `RevokeAndWait(key)`，超时后用同 request id 查询而非重发新撤销；只有收到 KMS 不可解密/销毁确认的同一事务才可写 `status=destroyed`、`ciphertext=NULL` 与 `destroy_confirmed_at`。KMS 不可达或仍在处理时保持 `destroying`；销毁后只保留不含密文的提供方、资源引用与确认元数据到其保留期结束 |
| `phishing_aitm_tokens` | 加密会话材料条目 | `evidence_id` 引用、名称摘要、类别、到期；无明文，密文与 KMS 句柄只落在 `phishing_aitm_evidence` |
| `phishing_aitm_checks` | 只读校验 | 闭集结果，无原始响应 |
| `phishing_aitm_remediations` | 有效会话后的身份侧处置待办 | `(campaign_id, aitm_session_id)` 唯一：同一身份会话只有一条待办，重复的 `session_validated` 不新建行、不重复写 `remediation.opened` outbox；活动、会话、负责人、`open / confirmed`、关闭时间、关闭结论与摘要；关闭后不因新校验事实自动重开 |
| `phishing_aitm_adapter_reviews` | 适配器审查 | 审查人、摘要、结论、撤销 |

通用规则：

- 所有租户业务对象带 `company_id`；AITM 子对象通过 `campaign_id` 继承并用组合外键/事务校验公司，平台全局适配器目录、服务身份等按 12.4 白名单例外。
- Lure 只保存 HMAC；Token 不出现于 URL 之外的持久字段。
- `phishing_links` 建两个部分唯一索引：`(campaign_id, participant_id) WHERE kind='lure' AND status IN ('active','suspended')` 与 `(campaign_id, participant_id, training_revision_id, trigger) WHERE kind='training' AND status IN ('active','suspended')`；暂停不是撤销，两类链接互不占用唯一性，也不能为同一参与者产生两个当前诱饵入口或同一触发两个有效培训链接。
- 密码永不入库；会话证据先用网关内存中的一次性数据密钥作 AEAD 加密，再用证据 worker ingress 公钥封装该数据密钥。worker 导入时在 KMS 中为每条证据建立独立可销毁密钥，之后数据库只保存 KMS 密文信封和密钥句柄；普通数据库备份不含可直接解密所需的长期密钥材料。
- 事件表只追加；状态字段允许按生命周期更新。
- 清理先让对应 KMS key 进入不可解密/待销毁状态并等待其确认，再删除密文信封，最后清理元数据。只删除数据库行或一个共享 DEK 的引用不算销毁；KMS 确认后，即使存在更早的密文备份也不能再解包。

### 12.3 数据保留

建议默认值，部署方可缩短，延长需 `ApprovePolicy`：

| 数据 | 默认保留 | 到期处理 |
| --- | --- | --- |
| 意识页面原始事件 | 180 天 | 伪名化或删除，保留聚合 |
| 活动参与者与培训 | 365 天 | 删除或匿名完成计数 |
| 收件对象、受众与抑制名单（`phishing_recipients` / `phishing_audiences` / `phishing_suppressions`） | 模块启用期间保留，由操作者显式删除；公司删除按 12.4 的阻断与清理流程 | 未被活动快照引用的对象可删；抑制只追加释放事实、不删除原始加入记录；已进入活动快照的邮箱不随对象删除而消失，随参与者的保留期处理 |
| AITM 凭据证明 | 90 天 | 删除，保留聚合 |
| AITM 加密会话证据 | 7 天或活动结束 + 24 小时（取较早者） | 密钥与密文销毁，写销毁审计 |
| AITM 会话元数据、会话事件与只读校验结果 | 90 天 | 删除，保留聚合 |
| AITM LinkSet 快照与增量（`phishing_aitm_link_sets` / `_deltas`） | 活动结束后 24 小时 | 删除；所有网关租约到期或确认吊销后不再需要，网关不能再凭旧 revision 续租 |
| 网关非载荷控制状态（`phishing_aitm_gateway_boots` / `_acks` / `phishing_aitm_time_anchors`） | 租约自然过期或事件重放窗结束后（锚点 ≤24 小时） | 删除；只保留不含载荷的审计事实，清理后旧 boot/旧 ack 重放只能得到中性拒绝 |
| 单公司乱序事件批次（`phishing_aitm_gateway_batches`） | 首次暂存后 10 分钟 | 租约失效后不接收新批次，但已收连续批次仍可到期前幂等消化；到期按 13.1 锁序删除并同步扣减 boot/网关计数。审计只记数量与公司内部 ID，不复制载荷；公司删除流程在批次仍存时按 12.4 返回阻断，不能借保留清理跳过公司归属 |
| 适配器版本与摘要 | 3 年 | 保留签名摘要，不保留 secret |
| 审批与管理员审计 | 3 年 | 保留事实，不保留秘密 |
| AI 辅助草稿生成记录（`phishing_ai_generations`） | 90 天 | 删除元数据与输出摘要；表内本就不存原始 `brief` 或输出全文 |
| step-up grant / OIDC flow / 管理请求幂等键 / 页面 nonce | 到期或消费后 ≤24 小时 | 删除；已提交事件/审计不随短期凭证删除 |
| 公共页面/培训会话 | 到期或撤销后 ≤24 小时 | 清除会话状态，只保留闭集事件与审计的伪名引用 |
| 已失效的链接（`phishing_links` 中 `revoked`、被重发替代或已过期者） | 失效或活动结束后 30 天（撤销类立即不可用，不受此保留期影响） | 删除令牌 HMAC 行；`active/suspended` 且未过期的链接不清理；闭集事件与聚合保留不变 |
| 异步操作状态 / 短时限速桶 | 操作终态或桶窗口结束后 ≤24 小时 | 删除投影与原子计数；不删除关联业务审计/任务事实 |
| 未被引用的草稿修订（内容/场景） | 最后修改起 180 天 | 删除；仍是对象 `current_draft_revision_id`，或被任何 `published`/`retired` 修订、场景修订、活动快照引用的不清理 |
| 受控素材（`phishing_assets`） | 未被任何修订引用后 180 天 | 删除原始存储与元数据；仍被任意 `draft/published/retired` 修订引用的只能 `retired` 不清理；平台内置素材随目录版本保留 |
| Webhook 投递记录（outbox / deliveries） | 成功 7 天、dead 30 天 | 删除载荷副本，只留闭集状态与计数 |
| 聚合报告导出文件（`export_jobs`） | 7 天或更短 | 自动删除；每次访问都重算公司范围 |
| 明细导出 | 不落服务端存储 | 响应结束即无服务端副本；浏览器侧保存不在平台控制内，界面需明示 |
| 导入临时文件 | 完成后立即删除，失败最迟 1 小时 | 自动清理 |

公司删除、合并或归档不能通过外键级联删除仍在保留期内的审批、审计、乱序批次或加密证据。流程必须先停止全部活动、释放主机占用和运行租约，再由专用清理任务按保留策略销毁证据并让仍存批次到期清理；`phishing_aitm_gateway_batches` 的租户外键和公司删除前检查都不得排除这种短期业务数据。无法确认清理时进入显式待处理状态并告警。

### 12.4 迁移、回滚与数据约束

数据库遵循当前嵌入式迁移器，不引入 goose：`db/migrations` 中每个待执行文件与其 `schema_migrations` 行在同一个事务中提交，应用启动时按版本顺序执行并在名称/校验和不一致或出现倒序迁移时拒绝启动。`0179_phishing_plane.sql` 与 `0180_phishing_aitm_plane.sql` 只创建新表、索引、约束和触发器，不修改现有业务表，也不在启动期搬运数据；0180 外键依赖 0179。

落地前必须用迁移测试验证：全新库、升级到 0178 的库、重复启动、一个迁移内故意注入失败的原子回滚、已应用文件被修改时拒绝启动，以及 `db/migrate_test.go` 的顺序编号检查。上线后不提供破坏性 down migration；优先把应用回滚理解为“关闭功能、前向修复”，不是删掉表或恢复旧 schema。

当前迁移器不仅拒绝被修改的迁移，也会在数据库记录了 0179/0180 而待启动二进制不包含这些版本时拒绝启动。因此不能声称把镜像换成任意旧版本后它会自动忽略新表。确需代码回退时，必须制作一个兼容回退镜像：以旧版本业务代码为基线，原样包含已发布的 0179/0180 文件（名称、版本、字节和校验和不变），保持模块硬开关为 0，并通过无功能路由和数据库 smoke test；它仍需添加准确的迁移文件才能启动。不可用该方式时，只能停服并恢复升级前的完整数据库备份，这会丢失窗口内业务数据，必须单独审批，不能作为常规回滚。若 0179/0180 在开发分支尚未发布，可以在发布前重写；一旦进入任何共享/生产环境，只能追加 0181 修复。

最少列约束如下，JSONB 只存没有独立查询/引用需要的闭集结构，不存秘密或原始请求：

- 所有租户拥有的业务聚合根及其可变主表使用 `company_id NOT NULL` 与现有公司外键；AITM 子表同时带 `campaign_id`，并用组合外键/事务校验保证公司与活动一致。只有下列白名单可以没有非空 `company_id`：平台全局的设置/保留策略默认行、签名适配器目录与版本、服务身份、网关节点登记及其不含业务载荷的控制状态（boot 水位、ack 幂等记录、时间锚点，均由网关身份与租约确定，不存公司配置字段）；按系统 purpose 工作的 step-up grant/flow、数据密钥；只按调用者会话保存的管理幂等键；以及只按不可逆键摘要存在的短期限速桶（`phishing_rate_buckets`，不带任何公司业务字段，也不参与授权判定）。前一组不得携带任何公司业务数据，后一组不得扩展为业务对象；乱序批次已经承载公司事件，不在白名单内，必须按下一约束带非空 `company_id`。若 step-up、密钥、策略等同时支持公司范围，则公司行必须写非空 `company_id`，系统范围才允许 NULL，不能用 NULL 模糊作用域。
- `phishing_aitm_gateway_batches.company_id` 必须非空并引用 `companies(id) ON DELETE RESTRICT`；每行只允许同一公司的一批闭集事件，事务内对载荷每个活动/会话/链接引用校验租户一致，不能只信客户端或网关声明的公司。公司删除入口除现有业务表外还要查询该表并返回 `company_has_phishing_data`，直到租约停止且批次到期清理后才可删除；不许用 `ON DELETE CASCADE` 静默丢掉未入库事件或绕过阻断。
- 需要由父对象校验公司的子表必须保留冗余 `company_id`，父表建立 `(id, company_id)` 唯一约束，子表用 `(parent_id, company_id)` 组合外键指向；不能只写 `parent_id` 外键后再在 Go 里“顺便检查”。跨表引用（内容修订、适配器版本、训练域、策略版本等）也带公司或全局目录标记并用同类约束，若目标表是平台全局目录则只能引用其签名版本且不得写入公司数据。迁移测试逐一验证插入“父属于 A、子声明 B”失败。
- 所有租户业务表对 `companies` 使用 `ON DELETE RESTRICT`；`phishing_company_grants`、活动、受众、内容、链接、审批与证据也不例外，确保现有公司删除入口在事务内发现模块数据并给 409，不会删掉授权后留下孤儿记录。短期认证状态 `phishing_step_up_grants` / `phishing_step_up_flows` 与按保留任务清理的密钥元数据按下一条列明的规则处理，不能套用业务审计保留表。
- `phishing_step_up_grants` / `phishing_step_up_flows` 必须外键绑定 `user_sessions(id)` 与 `users(id)`，且用 `ON DELETE CASCADE`，不能用默认的 RESTRICT：`db/users.go` 已有 `DELETE FROM user_sessions WHERE expires_at <= now()` 的清理，默认外键会让它一旦遇到有效 step-up 记录就失败；这两张表是短期认证状态不是审计事实，删除会话后自然失效，审计留在 `phishing_audit_events`。部分唯一索引（`session_id + purpose`，条件 `used_at IS NULL AND invalidated_at IS NULL`）防止同一 purpose 并发创建多个有效 action grant；消费用条件 UPDATE（`used_at IS NULL AND invalidated_at IS NULL AND expires_at > now()`）判断影响行数；该索引谓词不含 `expires_at`，自然过期但未清理的行仍占槽，所以签发新 grant 的同一事务必须先对同 `(session_id, purpose)` 的旧未消费行做 `UPDATE ... SET invalidated_at=now() WHERE used_at IS NULL AND invalidated_at IS NULL`，再插入新行（与 flow 的 start 同款顺序）。并发撞唯一索引时整事务回滚后重读：若看见并发赢家已提交且当前有效，输家返回同样的中性成功并复用该服务端 grant，不得再把它失效或返回 500；看不见有效行才可重跑一次签发事务，重跑仍冲突则再次按赢家结果收敛，次数有上限。`user_sessions(expires_at)` 上已有 `idx_user_sessions_expires`，不需要再为会话清理加索引，只需给两张 step-up 表的 `session_id` 建索引。若用户被禁用、重置/变更口令或角色变化，则在同一事务里把受影响用户/会话的未消费 grant 与 flow 标为已失效，不等会话过期。
- `phishing_step_up_grants.company_id` / `phishing_step_up_flows.company_id` 在非 NULL 时必须引用 `companies(id) ON DELETE CASCADE`：这两张表只保存短期认证过程，公司删除后既不应继续可用，也不应反向阻止公司删除。系统级 purpose 的 NULL 行只引用用户会话，不能靠 NULL 跨公司消费；事件、审计和业务对象仍是 RESTRICT 所属公司。grant 与 flow 的读校验都联接会话、用户与公司边界，flow 的写侧失效同时更新 `invalidated_at`，不能只把 grant 标失效而留下可回调的一次性 flow。
- `phishing_campaigns` 至少有 `mode`、流程 `status`、`health`、`revision`、全局唯一 `public_salt`、当前场景修订、提交快照摘要、停止代次、`approval_round`、`approval_return_status`、`pause_reasons` 与 `finish_requested_at`；`pause_reasons` 只允许领域闭集值并被领域函数增删，任何一次增删都在同一行并发控制下完成，不能把数组当作客户端可写 JSON；`mode` 建不可变触发器，状态与这些控制字段只能由领域转换函数更新，同行并发用 `SELECT ... FOR UPDATE` 或 `UPDATE ... WHERE revision=$n` 串行化（不再另设第二套计数器）。
- `phishing_campaign_revisions`、场景/内容修订和适配器版本带 `digest`、创建人、创建时间；已发布后 UPDATE/DELETE 由触发器拒绝，只能新增修订或写撤销/审查记录。
- `phishing_links` 的令牌列只保存 HMAC/验证键 ID 与 `kind`，HMAC 输入含 `kind` 前缀做域分离；按上一约束建两类部分唯一索引，对原 Token 不建明文唯一索引。
- `phishing_events` 使用 `(campaign_id, dedupe_key)` 唯一，事件类型 CHECK 按模式由写入函数/触发器共同校验；payload 使用有 schema 的白名单 JSON，不包含任意文本字段。
- `phishing_outbox` 使用 `(aggregate_type, aggregate_id, aggregate_revision, event_type)` 唯一，事务内与状态更新一起提交；租约领取使用 `FOR UPDATE SKIP LOCKED`，不是仅靠进程内互斥。
- 索引按实际查询列出而非“所有外键都加一个”：任务表至少建可领取部分索引 `(next_run_at, id) WHERE status IN ('queued','retry_wait')` 与租约扫描 `(lease_until) WHERE status IN ('leased','running')`；事件按 `(campaign_id, occurred_at, id)` 分页、按去重键唯一；outbox 建到期可领取部分索引；step-up/idempotency/页面 nonce/会话/导出/证据/限速桶/终态操作投影各自建 `expires_at`（或 `expires_at` 等价的到期列）清理索引，限速桶的唯一键已含 `window_start`，清理按 `expires_at` 即可；Host claim 用活动状态的唯一/部分唯一约束作为正确性判据，索引只优化查询。`phishing_aitm_gateway_boots` 用主键按 boot 定位并建 `expires_at` 清理索引；`_batches` 用 `(gateway_id, boot_id, first_seq)` 唯一键补洞/去重，另建 `expires_at` 清理索引与 `(company_id, expires_at)` 供公司删除前检查和租户清理；`_acks` 用 `ack_key` 唯一键重放并建 `expires_at` 清理索引；`phishing_aitm_time_anchors` 用 `anchor_id` 唯一键定位并建 `expires_at` 清理索引。网关每网关/每 boot 限额以专用计数或可串行化条件写保证正确性，不靠扫暂存表计数。所有按公司过滤的列表至少有 `(company_id, 排序键, id)` 或等价键集分页索引，不对邮箱密文、Token、state/nonce 原文、证据密文建普通全文或可推断值索引；迁移用 `EXPLAIN` 样例验证高频查询不扫全表。
- `phishing_aitm_runtime_leases` 的 `gateway_id + revision` 唯一，当前有效租约对活动/主机的一致性由条件唯一索引和事务保证；吊销记录不覆盖历史字段。
- 证据 KMS 管的密文列只允许 `bytea`，另存 `key_id`、算法版本、nonce、AAD 摘要和创建/到期时间；经 `db.secretBox` 的普通秘密列使用 TEXT `enc:v1:` 格式且必须登记在 `secretColumns` 白名单里，不另设 `key_id`。既有非钓鱼列保留原 `表名.列名` AAD；本模块新增列按 13.7 使用带不可变行主键的行绑定扩展，不能为了沿用格式退回静态列 AAD。数据库 CHECK 禁止与 `password_plaintext`、`token_plaintext`、`raw_body` 相似的新增列。迁移评审把这两条作为明确检查项。
- step-up 的即时失效必须读、写、重授权三层都做：读时把 `phishing_step_up_grants` / `phishing_step_up_flows` 与 `user_sessions`、`users` 和公司范围联接，要求 `revoked_at IS NULL AND expires_at > now()`、`disabled_at IS NULL` 且 scope 仍匹配；现有 `RevokeSession` / `RevokeUserSession` / `RevokeOtherUserSessions` / `RevokeUserSessions` / `ChangeUserPassword` / `DisableUser` 都是软撤销，不删行，不能只等 `ON DELETE CASCADE`。写时在上述八个会话/密码/角色函数的同一事务里，把受影响范围的 `phishing_step_up_grants` 与未消费 `phishing_step_up_flows` 都置 `invalidated_at=now()`；目前是单条 UPDATE 的函数改为显式事务（或等价 CTE），对外签名和返回语义不变。`upsert/revoke phishing_company_grants` 与撤销 `company_authorizations` 的 store/service 路径也必须按 4.1.1 在同一事务失效对应公司范围的 step-up grant/flow，不能只靠后续读时鉴权；这类变化即使日后重新授权，旧行仍保持 `invalidated_at`。`ChangeUserPassword` 保留的当前会话、管理员用 `SetUserPassword` 重置/清除密码、`SetUserRole` 降权，以及权限日后被重新授予，都不能让旧 grant/flow 复活。最后，每次消费 grant 和每次允许五分钟只读查询时仍要用调用者当前 `perm.ForRole`、活跃公司 grant 与 `aitm_allowed` 重新判权，失效标记只是补充，不能代替实时能力交集。

## 13. 后端与网关实现

### 13.1 统一事务

`HTTP handler → 输入校验/能力检查 → service/store 事务 → 状态转换 + 当前记录 + 不可变快照 + 审计/outbox`。

多表写事务遵守固定资源类顺序：公司范围/授权 → 计划与 AITM 策略 → 活动/场景/内容 → 受众与参与者/链接 → 训练域与 Host claim → RuntimeLease/任务 → 网关控制状态 → outbox/审计 → 幂等键/限速桶/操作投影/step-up grant；当前路径没有的类直接跳过，不能反向先锁子表再锁活动。需要跨行推导时先锁活动，再用条件 INSERT/唯一约束竞争 Host claim，不能先拿 claim 后等待活动。网关控制状态内部固定为网关节点/级计数 → boot 行 → 批次行；登记 boot 或追加新批次前，先验证当前 `control_generation`、网关身份和由服务端签发且仍有效的租约均绑定目标 boot；接收带租户的批次必须先按资源类顺序对所属公司取得键共享锁并确认仍存在，再进入网关控制锁，不能先拿网关行/boot 后依赖 INSERT 时的外键检查去等公司行。首次看到某 boot 时再锁网关行，以 `open_boot_count + 1 ≤ 8` 为条件插入 boot 并增加网关计数，再锁该 boot；已存在 boot 只需锁网关行和 boot。接收乱序批次时先验证批次声明的单一 `company_id` 与每个闭集事件的 campaign/session/link 引用都同属该公司且落在该网关的有效租约内，再在 boot 锁内检查认证范围 `[first_seq,last_seq]` 必须连续无洞且与任何已存暂存批不重叠：完全相同范围且摘要/事件幂等键相同只返回原待补齐状态，不增加计数、不延长到期；同首序号或其他部分重叠但摘要/公司/范围不同一律拒绝。只有确认新批次后才同时以 `pending_batch_count + 1 ≤ 64`、boot 与网关两级 `pending_bytes + batch_bytes ≤ 各自上限` 的条件更新计数并插入带非空租户外键的批次，任一条件不成立整事务回滚。boot 登记失败不能留下空行或占用网关名额。新批次同时把 boot 的 `expires_at` 条件提升为 `GREATEST(旧值, 新批次 expires_at)`，只为覆盖仍存子行；重复批次不提升。ack 与时间锚点各自只改独立唯一行。清理也先锁网关行与 boot 行、复核仍到期后才能删批次并同事务扣减两级计数，最后在无租约、无子行时把 boot 关闭删除并扣减 `open_boot_count`，禁止先删子行后锁父行或只删批次不修计数；清理带租户批次如还需读取公司约束，也遵守公司行在网关控制状态之前，不能反向等待；不能把崩溃后的计数当授权依据。末四类业务副作用记录仍是主键/唯一键上的单行条件 UPDATE 或 UPSERT，只放在业务行之后、不得反过来等业务锁；跨出事务的锁顺序冲突由死锁重跑兜底而不是靠加锁超时。数据库报死锁或序列化失败时允许重跑**整个**幂等事务，次数有上限并退回 revision 冲突；不得在已调用 SMTP/网关/证据 worker 后再重试，因为外部动作不属于可回滚事务。锁持有期间禁止网络和文件 I/O。

连续水位推进不能把最多 64 个暂存批一次放进长事务。服务端只选择 `first_seq = last_contiguous_seq + 1` 且尚未到期的那一批，每批用一个短事务：插入该批闭集事件（以业务幂等键去重，重复事件不产生第二行或第二个副作用）、删除该批、同事务扣减 boot 与网关计数并把 `last_contiguous_seq` 从旧值条件推进到该批末序号；任一步失败全部回滚，已提交的前一批水位可以保留。批若在补洞前已到期，就不能借新到的前序批次把它“带过”，只能清理计数并要求网关重发。ack 或 sync 响应只能宣告事务提交后的水位，进程在事件入库后、ack 前崩溃时，网关重发会幂等去重并继续推进，不能重复计数或跳过该批。

SMTP、DNS 归属验证、Webhook、证书/到期状态同步、网关续租和会话校验等外部动作不能放在状态转换事务里；worker 每次动作前重读状态、租约和门禁。提交后任何影响模式、对象、内容、执行面、时间、限额或捕获模式的修改必须撤回并重新审批。

审计分两层：公司的业务动作写专用、追加式的 `phishing_audit_events`，保证本模块保留策略不会删除它；`phishing_company_grants`、step-up 管理动作、公司删除拒绝等跨越现有管理域的变更，另在同一事务写一条 `audit_events` 锚点，动作名以 `phishing.*` 开头，供现有 UserAdmin 审计界面发现。两层只共享对象 ID、动作、操作者和摘要，不复制邮箱、正文、Token 或秘密。`userAuditWhereSQL` 需要显式加入 `phishing.%` 才能让锚点出现在现有列表与导出里；`PruneUserAudit` 只删除 `auth.%` / `user.%`，因此天然不触碰 `phishing.%`，实施时只补回归测试防止后来被扩写成批量清理。

审计写入失败必须让所属业务事务回滚，不能先提交审批、授权、导出或销毁状态，再把审计当 best-effort 异步补写；handler 也不能在事务失败时返回成功。普通日志或指标不能替代审计表。紧急停止同样不能在未持久化审计与停止代次时声称成功：数据库/审计不可用时调用返回失败并允许立即重试，在线网关仍由既有租约到期失败关闭兜底；审计写入本身不得依赖 step-up、LLM、Webhook 或其他可失败外部服务。

### 13.2 场景编译

`awareness`：

- 校验邮件/页面/培训 JSON Schema、块和变量；
- 生成严格 CSP、同源静态资产、HTML 与纯文本；
- 断言内容修订中没有输入控件、任意 URL、作者提供的脚本/样式、内联事件属性或表单；页面交互只由平台签名、内容寻址的固定运行时脚本处理，该脚本不属于可编辑内容，也不能被模板覆盖；
- 发布不可变版本并计算摘要。

`aitm`：

- 适配器清单只能是签名闭集：路由、登录声明、令牌类别、有限改写、内置桥、固定只读校验端点；
- 校验所有上游主机在适配器和授权交集内，禁止任意 `proxy_url`；
- 编译为网关可执行的内存结构，不执行用户模板或脚本；
- 生成新版本和摘要，已使用版本不可变；撤销写入适配器审查表。

适配器清单字段限定为：`bindings`（训练域、固定上游、允许的路径）、`routes`、`login`（请求与字段类别声明）、`tokens`（允许观察的类别和身份域）、`rewrites`、`bridge`、`check`（固定只读端点）和 `limits`。它不包含任意代码、脚本 URL、通配上游或任意目标地址。

一个适配器可以声明多个上游 origin，但每个 origin 必须绑定精确 Host / 路径前缀，不能使用通配符或运行时发现；跨域跳转命中未声明的 origin 时直接阻断，不把训练域会话材料带过去。若浏览器桥被 CSP、Trusted Types 或页面结构阻止，系统只记录“桥不可用”，不能绕过页面安全策略；依赖该令牌类别的适配器不能通过试运行。

有限改写只允许：设置、删除或覆盖明确列出的请求/响应头；改写 `Location`、Cookie `Domain` / `Path` 等宿主相关字段；对边界明确、长度受限的文本片段做字面量替换；注入平台签名的内置桥；把静态资源映射到同一适配器声明的上游。禁止执行用户正则脚本、远程脚本、iframe、统计、反检测逻辑，禁止关闭上游 TLS 校验或把响应指向清单外 origin。

每条 `Set-Cookie` 按规范逐条解析，不能拼字符串或把多个 Cookie 合并后拆分；只处理 manifest 声明的名称，改写后的 Domain 必须是精确训练 Host 或省略为 Host-only，Path 必须落在该代理入口命名空间，删除 Cookie 的 Domain/Path 键要与原设置路径一一对应。安全前缀 `__Host-`/`__Secure-` 的约束只能保留或让整条拒绝，不能去掉 Secure、添加 Domain 或改名绕过；`SameSite=None` 不得在缺 Secure 时保留，将 `Lax/Strict` 放宽也必须是明确审查的改写。`Partitioned`/CHIPS、未知属性或超出属性长度上限的 Cookie 按不支持处理，不能由网关猜测其作用域；未声明 Cookie 可从浏览器响应中剥离或保留但其值不记录、不作为证据，具体选择在签名兼容矩阵中固定。

内置浏览器桥只读取适配器声明类别和名称的页面存储、片段或客户端令牌，并只向同源网关的固定接收路径发送加密载荷；不读取任意输入、正文或第三方站点数据，不加载远程代码，不调用外部地址。桥版本和摘要随适配器冻结与审计。

#### 13.2.1 适配器清单与验证规则

下面是闭集清单的结构示例；域名和路径仅作结构说明，不构成对真实品牌的授权：

```json
{
  "schema_version": 1,
  "id": "example-idp",
  "version": "2026.12.1",
  "trust": "platform",
  "bindings": [
    {
      "upstream": "https://login.idp.example",
      "path_prefix": "/",
      "tls": { "min": "1.2", "verify": true, "protocol": "http1", "ca_ref": "system" }
    }
  ],
  "routes": [
    { "id": "login-get", "method": "GET", "path": "/login", "upstream": "login.idp.example" },
    { "id": "login-post", "method": "POST", "path": "/login", "upstream": "login.idp.example", "body_profile": "login_form" },
    { "id": "asset", "method": "GET", "path": "/assets/*", "upstream": "login.idp.example" },
    { "id": "check-whoami", "method": "GET", "path": "/whoami", "upstream": "login.idp.example", "exposure": "validation_only" }
  ],
  "login": {
    "route": "login-post",
    "fields": [
      { "selector": "input[name=\"username\"]", "category": "username", "proof": "present" },
      { "selector": "input[name=\"password\"]", "category": "password", "proof": "hmac_length_bucket" }
    ],
    "proof_only_after": { "upstream_status": [200, 302], "observed_response": true }
  },
  "tokens": [
    {
      "category": "session",
      "source": "cookie",
      "name": "SESSION",
      "issuer": "https://login.idp.example",
      "audience": "https://app.example",
      "tenant_claim": "tid"
    }
  ],
  "rewrites": [
    { "kind": "location_host", "from": "login.idp.example", "to": "training.example" },
    { "kind": "cookie_domain", "from": "login.idp.example", "to": "training.example" }
  ],
  "bridge": { "version": "1", "reads": ["session_storage", "fragment"], "receive_path": "/__sc/bridge" },
  "check": {
    "id": "whoami",
    "method": "GET",
    "route": "check-whoami",
    "success": { "status": [200], "require_claims": ["sub", "aud", "tid"] }
  },
  "limits": { "request_bytes": 65536, "response_bytes": 1048576, "concurrency": 20, "upstream_timeout_ms": 8000 }
}
```

编译前执行以下机械验证，任一失败都只能保存为草稿，不能发布或运行：

1. schema 严格拒绝未知字段；版本、ID、摘要与签名密钥属于平台签名目录或组织已批准信任根，页面/会话证据不接受仅“自带校验和”的清单。
2. `bindings.upstream` 只允许 `https`、无 userinfo/query/fragment、精确主机和端口；主机解析后的所有地址都经过出站策略，禁止私网、回环、链路本地和元数据地址（除非部署策略把该精确解析结果加入单独的网络白名单）。不允许 `proxy_url`、通配主机、运行时 URL 参数、CONNECT 或升级协议。`bindings.tls.protocol` 只能取 `http1` 或 `h2`，省略时为 `http1`；`h2` 表示 TLS 上 HTTP/2，不能代表 `h2c`，且发布套件必须实际完成 ALPN 协商。
3. 路由使用“方法 + 固定路径/受限前缀”匹配；前缀只允许尾部 `*` 且不能越过绑定前缀。登录 POST 只能有一个声明，不能把请求体转发到另一个上游。服务端先对重复、冲突、编码绕过和路径归一化失败返回 400，绝不“先转发再判断”。
4. selector 语法只允许固定 tag、`name`/`id` 属性等号及闭集伪类；属性名和值长度受限，不支持 CSS `:has()`、脚本、正则或任意 DOM 遍历。字段类别只能是 `username / password / otp / recovery_code`，证明模式只能是 `present / hmac_length_bucket`，不能返回原值。
5. cookie/token 来源只能是 manifest 明确列出的名称和来源；值在内存中匹配 issuer/audience/tenant 后才可封装进证据信封。manifest 不知道的 cookie 丢弃而不写事件。`check` 端点只能由 `check.route` 指向已签名 `bindings` 中的精确 origin，且该绑定必须在发布审查中明确绑定到所校验的 token `issuer`/类别；首要规则是 issuer 与校验端同源，确需使用身份提供商文档规定的独立只读校验 host（例如图形 API）时，必须在签名版本和兼容矩阵中写明该关系并通过套件，运行时不做发现或猜测。端点使用固定 GET、无请求参数或正文，worker 只能填入已声明身份密钥；不得跟随 301/302/303/307/308，不读取或解析未在 `require_claims` 声明的字段，响应正文最多读取 64 KiB 后即截断并判失败。上游返回重定向、超限、非声明 Content-Type 或无法只按声明 claims 得出闭集结果时，只能记 `provider_error`，不能尝试另一个地址、使用浏览器 Cookie 或退回宽松匹配。
6. 改写操作是闭集结构，不允许拼接 shell、模板或用户正则。任何改写后的 Host/Origin/Location 必须仍落在绑定集合；重写失败则中断响应，不进行“尽量代理”。平台桥的版本/摘要由网关镜像固定，manifest 不能提供脚本或任意路径。

路由只按规范化 path 选中，query 永远不能更改 method、上游 origin、adapter 或捕获模式。每条路由在 manifest 中显式声明允许的 query 名、必须/可选、单值或多值、格式与长度上限，默认空表并拒绝任何 query；认证跳转参数也只能在已审查的 provider 流程中列出，不能接受任意 `redirect_uri`、`url`、`next` 目标。重复键、百分号编码差异、空字节/控制字符或超长 query 在转发前拒绝，不做“去重后随便取一个”；需要重写 query 时只允许闭集 add/remove/replace 规则并重新规范化，失败则中断而非带上原查询串。

平台验签根必须随镜像以 `key_id + 公钥` 固定，manifest 自己提供的公钥、“自带校验和”或组织自签都不能替代它；密钥轮换由当前受信根对下一组公钥做交叉签名并经历重叠窗，导入记录保存所用 key_id、签名摘要、目录版本与验证时间，旧版本不能事后改写成用新 key_id。签名密钥撤销视为该签名根签出的版本不可再用于新建/续租，必要时批量转 `degraded`；这与单个适配器因上游变化被撤销是两种事件。签名目录过期、版本回退或无法证明吊销列表新鲜时不接受新的 AITM 提交/激活，但允许查看已存历史摘要；运行时仍以已签发租约的到期和吊销 tombstone 为准，不因目录 HTTP 缓存猜测“仍有效”。

### 13.3 链接与公共路由

- 两种模式共用 32 字节链接密钥、HMAC 存储和验证逻辑。
- `awareness`：验证链接后建立短期 Host-only 页面会话（`__Host-suncrow_page_<salt>`，见 13.3.2），服务端生成一次性 nonce 绑定页面动作；共享 `page` 主机上的 Cookie 名必须带活动公开盐值，不能只按 Host 区分。培训链接走独立 `__Host-suncrow_edu_<salt>` 会话。
- `aitm`：`/t/{opaque-link}` 由该 `proxy` 域上的网关命中签名 LinkSet 后，按 13.4.1 的 Cookie 契约建立短期 Host-only 浏览器会话，再进入代理路径；Token 只在首次入口校验，不反复出现在代理路径，网关也不会把未知 Token 发到控制面或上游。
- 培训跟进链接使用独立的 `/e/{opaque-education-link}`，落在 `page` 用途训练域；它只进入共享培训模块，不经过代理网关，也不携带会话材料。
- 端点只在对应域名用途上生效：`page` 主机不加载代理路由，`proxy` 主机不渲染意识页面。
- 撤销事务更新活动/链接并使短期缓存失效；公共侧主动失效，不把“等 TTL”当设计目标。
- 原始 `/t/*`、`/e/*` 只出现在首次入口请求。若页面/网关前面还有 TLS 终结或负载均衡，其访问日志必须对该前缀关闭 `request_uri`、query 与上游地址记录或先做不可逆脱敏；部署验收要实际读取前置代理配置，不能只检查 Go 日志。入口校验并建立短期会话后转到不含令牌的稳定路径，平台固定运行时可在可信来源页面用 `history.replaceState` 移除当前地址栏原始路径，但这只是降低肩窥/历史残留，不代替 no-store、no-referrer、短期过期和一次性入口校验。

#### 13.3.1 公共页面监听独立于管理 API

现有 `cmd/suncrow/main.go` 只有管理 API 主监听（`-addr`，`server.Handler()` 同时提供 `/api/*` 和内嵌管理前端）与 agent mTLS 监听。`page` 域不能借用前者，否则公开 Host 会落到同一个 mux 和管理前端；因此增加一个可选、独立的第三监听：

| 项目 | 实施定义 |
| --- | --- |
| 启动 | `cmd/suncrow/main.go` 按 4.4 读取页面监听配置；地址为空则不启动并在 `/api/phishing/status` 报 `page_listener: disabled`。非空时构造独立 `http.Server`，Handler 用 `srv.PhishingPageHandler()`；有证书对走 `ListenAndServeTLS`，仅显式 `SUNCROW_PHISHING_PAGE_BEHIND_TLS=1` 时走明文私网监听。配置自相矛盾（有地址无 TLS 方式、只配半对证书文件）在监听前返回退出码 1；监听启动失败与现有监听一致按致命错误处理 |
| 关闭 | 与 `httpSrv` 共用同一 shutdown 上下文：先关闭监听停止接收，再排空，最后随进程退出；不复用 `agentSrv` 的 TLS 配置 |
| Handler | `server/server.go` 新增 `PhishingPageHandler()`，自建 `http.ServeMux`；不调用 `apiRoutes()`、`handlerFor()`、`requireAuth`、内嵌管理前端或 MCP 路径 |
| Host 解析 | 每个请求先取规范化 Host（小写、去端口、拒绝非法值），只匹配 `purpose = page` 且状态有效的登记域；不匹配、用途为 `proxy` 或已停用都返回同一中性 404，不跳转到规范域名、不提示正确 Host |
| 闭集路由 | `GET /t/{opaque-link}`（`awareness` 入口校验并渲染页面或 302）、`POST /t/events`（闭集客户端动作，见 13.3.2）、`GET /t/assets/{content-hash}/{name}`（已发布页面的内容寻址静态资产，只读、不列目录）、`GET /e/{opaque-education-link}`（培训入口，见 13.3.2）。其余路径一律 404，包括 `/api/*`、`/internal/*`、`/`、管理前端路径和 `/.well-known/*`；页面域上的 acme 挑战若需要，由入口层处理，不加入该 mux |
| 会话与请求约束 | 页面与培训会话 Cookie 为 Host-only、HttpOnly、Secure、SameSite=Lax、`Path=/` 且无 `Domain`，名字带活动公开盐值（`__Host-suncrow_page_<salt>` / `__Host-suncrow_edu_<salt>`，见 13.3.2），值是不透明随机会话 ID；处理器不读取 Suncrow 管理 Cookie/JWT，也不因请求带 bearer 头而放行。入口与事件响应 `Cache-Control: no-store`，内容寻址资产为不可变缓存；严格 CSP、无外部资源；正文与 Header 有大小上限，事件接口只接受闭集字段。默认限速：`/t/{link}` 与 `/e/{link}` 每 Host 每 IP 60 次/分钟，`POST /t/events` 每页面/培训会话 30 次/分钟；多实例使用下方定义的共享原子桶 `phishing_rate_buckets`，以带密钥的 HMAC 摘要为键（取址见 4.4），不落库原始 IP，超限返回 429 + `Retry-After`（该 429 为入口层响应，不经管理 handler 的闭集 `code`）；内容寻址静态资产不计入该桶 |
| 依赖边界 | Host 解析、链接验证、nonce 消费和事件 outbox 复用 13.3 的共享逻辑与 `phishing_data_keys`，不新建第二套链接格式；页面渲染只读已发布内容修订，不触达代理网关、证据 worker 或 KMS |

公共页面监听的所有响应，包括入口 302、活动页、培训页、错误页、限速页和静态资产，都必须带 `Referrer-Policy: no-referrer` 与 `X-Content-Type-Options: nosniff`；前者防止 `/t/{opaque-link}` 或 `/e/{opaque-education-link}` 出现在第三方 Referer，后者防止资产被误当作可执行文档。入口跳转只用固定相对 Location，不把原始 URL 或 query 复制到新位置。

页面 CSP 以 `default-src 'none'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'none'; worker-src 'none'` 为基线，只允许同源、内容寻址且带平台生成哈希的固定运行时脚本与样式（`script-src`/`style-src` 不开放 `unsafe-inline`、`unsafe-eval`、远程域或内容作者可写 hash），图片只从同源资产目录，`connect-src` 只到页面监听自身以发送 `/t/events`。模板里的平台运行时通过外链文件和完整性摘要加载，事件处理由脚本绑定，不渲染模型或编辑者给出的 HTML/CSS/JS；任何页面若必须放宽一项指令，都使内容校验失败而不是在运行时忽略 CSP。AITM 代理页不受这套 awareness CSP 生成器控制，也不能把上游 CSP 删掉来强塞桥脚本，见 13.8。

第三监听使用独立的 `http.Server` 超时和有界连接准入：默认读请求头 5 秒、整个请求 15 秒、写响应 20 秒、空闲连接 30 秒，最大头 32 KiB、单连接只允许一个小型闭集请求体；超时或超限立即关闭而非留下半开 goroutine。用有界 listener/信号量限制公开连接与正在处理的页面请求，超限快速 503/关闭，静态资产与小页正文不进入无上限缓冲；因为页面监听与面板同进程，公开路径不能调用无界查询、同步导出、KMS 或网关控制，资产缺失只 404。事件 outbox 插入失败返回 503 且不消费 nonce，已经提交的 outbox 才由 reconciler 重试，不能把未记录事件伪装成成功或让重试占满管理请求线程。阈值进入 16.2 压测后再固化，不能靠操作系统默认无限超时。

多面板部署下，入口/事件限速不能只用进程内令牌桶，否则请求分发到 N 个实例就把额度放大 N 倍。v1 用数据库短 TTL 原子桶（`phishing_rate_buckets`：键是带密钥 HMAC 的 Host/会话/IP 摘要，不存原始 IP，IP 取址见 4.4；每次扣减都是对 `(namespace, key_hash, window_start)` 唯一键的单条原子 UPSERT/条件 UPDATE，配额只扣一次，不出现每实例各扣一份）或在入口层实现等价共享状态，`/t/events` 的会话维度以服务器页面会话 ID 为准；静态资产不计费。每个 Host 还有总桶和桶行数硬上限，攻击者用大量源地址制造新键达到上限时回退到更严格的 Host 总限速，不能无限插桶拖垮数据库；过期限速状态按清理策略回收。限速判定在 nonce 消费与事件事务之前，超限不消耗合法页面会话。

对 `POST /t/events` 再补一层请求来源约束：若存在 `Origin`，它必须与当前页面请求的 scheme、Host 和有效端口精确同源，`Origin: null` 或多值一律拒绝；若同时存在 `Sec-Fetch-Site`，其值必须为 `same-origin`。这里的期望 scheme/端口只从实际 TLS 监听配置或显式 `SUNCROW_PHISHING_PAGE_BEHIND_TLS=1` 加受信入口配置得到，不读取客户端 `X-Forwarded-Proto`/`Forwarded`。缺少 `Origin` 时必须有 `Sec-Fetch-Site: same-origin` 才可通过，两者都缺、跨站或 `same-site`/`none` 都拒绝，不能仅凭 SameSite Cookie 或 nonce 猜请求来源。`Content-Type` 只接受 `application/json`（可带 UTF-8 charset），不接受 `text/plain`、表单编码或 multipart；因此跨站简单表单无法把 JSON 解析器当成宽松文本入口。此校验在 nonce 消费前完成，失败不消耗合法页面会话。合法请求的 nonce 条件消费、事件插入（`training_answer` 另含答案尝试行与可能的 `training_completed` 派生）与领域/Webhook outbox 在同一数据库事务提交；nonce 唯一键记录闭集动作的请求摘要，响应丢失后用同一 nonce+摘要重试返回首个成功结果，内容不同仍 409，不能重复写入事件。

验收必须覆盖：用页面监听请求 `/api/companies`、`/api/phishing/status`、任意 `/api/*` 事件路径、`/internal/*` 与根路径均 404；未登记 Host、`proxy` 用途 Host 均中性失败；同一 `page` Host 上两个 activity 的 Cookie/路径互不命中；`server.Handler()` 主监听不注册任何 `/t/*`、`/e/*` 公共处理器；证书缺失时不会以明文对外监听。Dockerfile 与 Compose 只新增该端口的发布声明和环境变量传递，不改变管理端口暴露面。

#### 13.3.2 公共页面/培训会话与客户端动作契约

`/t/{opaque-link}`（只接受 `kind=lure`）与 `/e/{opaque-education-link}`（只接受 `kind=training`）是仅有的两个公开入口，都只挂在页面监听上。入口校验通过的同一事务中创建会话并写入口事件，再按 13.3 的规则渲染页面或跳到不含令牌的稳定路径。

| 会话 | 入口 | Cookie | 绑定与有效期 |
| --- | --- | --- | --- |
| 意识页面会话 `purpose=page` | `GET /t/{opaque-link}`（`awareness` lure） | `__Host-suncrow_page_<salt>` | 绑定 campaign、participant、link id/revision、Host、`public_salt`、页面修订摘要；绝对到期 ≤ 入口时刻 + 60 分钟，空闲 20 分钟，且不超过链接到期；每次入口新建会话，同一链接最多 8 个活跃会话，超限回收最久空闲者 |
| 培训会话 `purpose=training` | `GET /e/{opaque-education-link}`（两种模式的培训链接） | `__Host-suncrow_edu_<salt>` | 绑定 campaign、participant、`training_instance_id`、`training_revision_id` 与摘要、link id/revision、Host、`public_salt`；同样 60 分钟绝对上限、20 分钟空闲，且不超过培训链接到期 |

- 两类 Cookie 共同属性：`Path=/`、无 `Domain`（Host-only）、`Secure`、`HttpOnly`、`SameSite=Lax`，满足 `__Host-` 前缀约束；值是 256 bit CSPRNG 不透明会话 ID，不携带任何业务字段；`phishing_page_sessions` 只存其 HMAC、`purpose`、绑定对象、到期与撤销时间，不存明文 ID；查表用常量时间比较，日志与指标只写伪名 `session_ref`。
- 会话用途不可互换：`purpose=page` 的 Cookie 不能做需要培训会话的动作，`purpose=training` 的 Cookie 不能写 `page_engaged`，两者也不与 AITM 的 `__Host-suncrow_aitm_<salt>` 或任何 Suncrow 管理会话互通。页面监听不读取管理 Cookie/JWT，`__Host-suncrow_page_` 与 `__Host-suncrow_edu_` 为保留前缀，不作他用。
- 会话失效：到期、空闲超时、链接撤销或过期、活动撤销、参与者被移除、法律授权失效、完成培训后退出会话或安全动作吊销会话时，条件失效该行并以相同属性 `Max-Age=0` 清除 Cookie，返回中性结果；`paused` 与正常 `completed` 不使已签发的培训会话立即失效（随培训链接的绝对到期）。同一 Cookie 换 Host、换活动（盐值不同）或改 `purpose` 都查不到记录。
- 会话只由 `GET` 入口创建，`POST /t/events` 不能创建或延长会话；请求只把空闲计时往后推，绝不延长绝对到期。培训入口成功即幂等写一次 `training_started`（去重键 `campaign + participant + training_revision`），重复打开同一 `/e/` 链接不重复写。

`POST /t/events` 是页面上唯一可由浏览器触发的写入端点，只接受下表闭集 `action`；表外 `action`、未知字段、凭证样式字段（password/otp/token/cookie 等）、自由文本与富文本一律拒绝。请求必须带有效同用途会话 Cookie、一次性 nonce、`Content-Type: application/json`，并通过 13.3.1 的 Origin/`Sec-Fetch-Site` 同源校验；限速在 nonce 消费之前用 `page_session` 桶判定（每会话 60 秒窗口 30 次，与 13.3.1 的默认口径一致）。

| `action` | 允许的会话 | 闭集字段 | 服务端效果 |
| --- | --- | --- | --- |
| `page_engaged` | 仅 `purpose=page` 且活动为 `awareness` | 无 | 写一次 `page_engaged`（`campaign + participant` 去重）；`aitm` 活动或培训会话提交即拒绝 |
| `reported` | 该参与者自己的 `page` 或 `training` 会话 | 无 | 写一次 `reported`（`campaign + participant` 去重，跨多次会话与链接只算一次）；不接受代报；v1 不把邮件回复或其他外部渠道计入，来源必须可验证到本人会话 |
| `training_answer` | 仅 `purpose=training` | `question_id`、`option_id`，都必须是冻结培训修订中存在的 ID | 追加一条答题尝试并由服务端判定对错；满足完成条件时同事务派生 `training_completed`；响应只回 `accepted/correct/completed` 与下一题的新 nonce |
| `unsubscribe_from_training` | 该参与者自己的 `page` 或 `training` 会话 | 无 | 仅对本人追加 `training_only` 抑制（来源 `participant_optout`），幂等；不能释放 `all`、不能代表他人、不影响其他参与者 |

- 客户端**不能**提交 `training_started`、`training_completed`、`delivered`、`bounce`、`send_failed`、`link_opened`、`proxy_visit`、`session_*` 等事件名或任意事件类型；这些只由入口、投递器、网关或服务端判定派生。公共监听上的错误是中性 HTTP 状态（400/403/404/409/413/415/429），不使用 11.6 的管理业务码闭集，也不返回内部原因。
- 答题规则：培训修订必须至少含 1 道必答题，否则发布校验失败；答案只接受修订内的选项 ID，无自由文本、无客户端 `correct` 字段；`phishing_training_answers` 按 `(training_instance_id, question_id, attempt_no)` 追加并由服务端计算 `correct`；答错可换新 nonce 重试，`attempt_no` 由服务端分配，每实例总尝试次数有硬上限（初始 50，达到后返回 429 中性拒绝且不再增长）；`training_completed` 只在**全部必答题都至少有一次正确作答**时写一次（去重键 `campaign + participant + training_revision`），不能被客户端伪造，也不能用答错记录凑数。
- nonce：页面渲染时为每个可提交动作签发绑定 `session + action + 题目（如适用）` 的一次性 nonce，答题响应带出下一题的新 nonce。nonce 消费、答题/事件写入与 outbox 在同一事务提交；响应丢失后同一 nonce 加同一规范请求摘要重试返回首个成功结果且不重复计次，内容不同按冲突拒绝。nonce 只能被同一会话使用，跨会话或跨 `action` 重放无效。
- 答题内容不写自由字段：事件只记闭集动作与结果类别，题目和选项用 `training_revision_id + question_id + option_id` 引用；试卷正文与解释只从冻结修订读取并受 13.3.1 的严格 CSP 约束，不引入脚本或外链。

### 13.4 AITM 请求管线

1. 按 Host / 路径识别 `proxy` 训练域与活动；
2. 校验 Lure、会话、租约、适配器签名与版本；
3. 路由到适配器声明的固定上游 origin，DNS pin 和最终拨号门禁；
4. 不自动跟随重定向；`Location` 必须满足清单与会话范围；
5. 登录字段只在内存中识别并原请求转发上游，不排队重试；
6. 记录不可逆凭据证明；会话证据模式才封装声明范围内的 Cookie / Token；
7. 使用平台签名的内置浏览器桥处理页面存储/片段令牌；
8. 上报闭集事件，不写请求/响应正文到日志。

出站连接每次新建时由受控解析器解析 manifest 的精确主机，对返回地址全集分类后才选可拨 IP，并在该连接全程 pin 实际地址；TLS 的 SNI/证书验证仍用原始主机名。连接池条目记录解析结果与到期 TTL，到期或有 DNS 变化时不再复用它，新旧重解析若出现私网/回环/元数据或不在部署白名单的地址，整个新连接失败而不是挑一个“看起来安全”的地址继续。已建立的 TLS 连接可自然结束，但撤销/适配器降级仍立即取消；解析失败时不回退到旧 IP 缓存。部署转发代理自身也必须对目标做同等分类，不能把网关 pin 语义原样当代理层的 DNS 防护。

浏览器请求里的 `Forwarded`、`X-Forwarded-For`、`X-Forwarded-Host`、`X-Forwarded-Proto`、`X-Forwarded-Port`、`X-Forwarded-Prefix`、`Via` 与其他 hop-by-hop 头全部在入口剥离，不得用于解析训练域、网关、上游、来源 IP 或会话绑定；网关只从已配置的受信控制连接/监控获取自身观测信息。客户端提供的 `Host`/`:authority` 只能用于精确匹配已登记 `proxy` 训练域以选中编译后的 Runtime Bundle，不能参与拼 URL、决定上游端口或透传给上游；发往上游的 Host/SNI 必须来自适配器 manifest 的固定 origin。绝对形式请求目标、`CONNECT` 和让网关代替客户端访问任意 URL 的语义一律拒绝，不能因为 Go HTTP 解析器接受了某种形式就默认转发。

Runtime Bundle 只包含执行所需的最小内容：发布签名的 `key_id`、部署侧 `control_generation`、活动 ID、网关 ID、租约 ID 与单调 revision、LinkSet 修订/摘要、允许的训练域与路径、编译后的适配器版本及摘要、固定上游与拨号规则、捕获模式、证据 worker 的固定地址/公钥/证书标识、控制面事件地址与到期时间。网关先用本机固定信任根验证签名、gateway 绑定、generation 与 revision，再校验证书/适配器摘要，全部通过才原子应用；签名无效、跨 generation 或比本机已应用值回退时保持原状态并上报闭集拒绝码，不能把未验证字段作为路由或续租依据。运行包不包含数据库凭据、管理会话、保险库私钥、其他公司数据或完整审计配置。

`proxy` 主机证书和私钥由网关从本地只读秘密卷/证书存储加载；运行包只带证书 ID、SAN 和指纹。网关启动 SNI 前必须确认当前证书与包中指纹及精确主机一致，不匹配就拒绝该 Host，不自动换成自签证书或通配证书。证书续期的私钥不经过数据库、管理 API 或运行包。

网关收到撤销 tombstone 后，原子地拒绝该活动的新请求，并取消仍绑定该活动的请求 context（目标 5 秒内全部结束）；已经离开网关发往上游的请求无法由网关撤回，但不继续把响应写回浏览器或做后续桥接。审计以本地单调时钟分别记录“不再接收”“本地连接终止”和“已向控制面确认”，不用单一布尔值掩盖这些差异。

证书绑定至少记录不可变证书指纹/SPKI、SAN、引用版本与部署 revision，不能只比较短暂相同的文件名；续期采用“并行装载”而不是覆盖旧文件：运维先放入只读新版本，reconciler 向网关下发带新指纹的候选绑定，网关在独立监听/handshake 自检通过后，只对指定精确 Host 原子切换为新证书。已有 TLS 连接可继续到自然结束，但新连接必须用新证书；任何 SAN/指纹/密钥对不匹配都保留旧绑定并拒绝该候选，不能整进程重载导致其他公司 Host 同时换证或短暂回落自签证书。多 Host 更新逐 Host 记 revision/生效时间，部分成功不会被报告为全局成功。

网关按活动执行并发、请求体、响应体、超时和速率上限；未声明的路径、方法升级、WebSocket、CONNECT 或透明代理请求直接拒绝。若上游要求客户端证书、证书固定或协议能力而当前网关未通过适配器验证，适配器不得激活，不能静默降级为校验宽松模式。

入口与转发前都要做消息边界复核：同时出现 `Content-Length` 与 `Transfer-Encoding`、重复且不一致的 `Content-Length`、非法或含观察空格的字段名、折叠/控制字符、非法的传输编码、未声明的 trailers，以及超出硬上限的请求一律 400 后断开，不做“任选一个长度继续读”。默认上限是请求头数量 100（含 trailers）、请求头总计 32 KiB；硬上限不随适配器放宽，超限返回中性 431/400 且不连上游。剥离所有逐跳头后由网关按目标协议重新生成长度或分帧，不能把浏览器原始分帧头复制给上游。浏览器到网关的 HTTP/2 只按 RFC 语义转换到声明的上游协议：上游默认 HTTP/1.1 over TLS，只有 manifest 明示并完成 `h2` ALPN 协商时才可发 HTTP/2；禁止 `h2c` 升级、`Upgrade` 隧道和用 HTTP/1.1 分帧细节影响 HTTP/2 语义。转换后若无法同时满足内容长度、禁止的 trailer 或 method 语义，就失败关闭，不“尽量代理”。

响应管线默认不向固定上游转发客户端的 `Accept-Encoding`，以 identity 请求并只接收声明的内容类型；若上游无视请求仍返回压缩体，只允许 manifest 明示且有独立实现/测试的 `gzip`，流式解压同时受压缩字节、解压字节、倍率和超时四个硬上限约束，超限或遇到未支持编码直接中断而不把部分内容交给浏览器。任何正文或长度相关头被改写后必须重新计算 `Content-Length` 或安全改用分帧，移除不再成立的 `ETag`、`Content-MD5`/摘要与压缩相关头；不能保留上游实体标签让缓存/浏览器误把修改后页面当原实体。头部也按 13.4 的上限和 hop-by-hop 规则重新生成，响应体与解压后大小计入活动配额。

#### 13.4.1 AITM 网关会话 Cookie 契约

`awareness` 的页面会话由 `page` 宿主上的面板签发；`aitm` 的会话由持有该 `proxy` 宿主租约的网关在入口建立，两者不共享 Cookie、名称、密钥或存储。`aitm` 会话 ID 是网关当前 boot 用 CSPRNG 生成的 256 bit 不透明随机值，只存在于该 boot 的内存查找表，不写数据库、备份、日志、事件、审计或运行包，也不使用 `phishing_data_keys` 或任何能被其他 boot / 其他网关验证的签名——主备切换或重启后旧 ID 必然查不到记录，这是有意的失败关闭，不是可用性缺口。

| 项目 | 契约 |
| --- | --- |
| 名称 | `__Host-suncrow_aitm_<salt>`，`<salt>` 取 `public_salt`（base64url）的前 8 个字符，只用于同一 `proxy` 宿主上前后两个活动的旧 Cookie 不互相命中，不随参与者、邮箱或链接变化；整个名称不超过 64 字节。`__Host-suncrow_aitm_` 是网关保留前缀，永不出现在上游可见的 Cookie 中 |
| 属性 | `Path=/`、`Secure`、`HttpOnly`、省略 `Domain`（Host-only），满足 `__Host-` 安全前缀的全部约束；默认 `SameSite=Lax`，不得为“省事”降为 `Strict` 使合法顶层导航丢会话，也不得无故放宽 |
| 写入时机 | 只在 `/t/{opaque-link}` 首次校验成功时 `Set-Cookie`（响应同时带 `Cache-Control: no-store`、`Referrer-Policy: no-referrer`），以及适配器确认登录完成标记后轮换会话 ID 并重写一次，防止会话固定；其余响应不重发 Cookie，不在 302 的目标页或错误页重写 |
| 绑定 | 会话记录绑定 `gateway_id`、`boot_id`、`control_generation`、`lease_id`、`campaign_id`、参与者伪名引用、链接 ID 与链接 revision、精确训练 Host、适配器版本摘要、捕获模式、创建时间、最近活动时间与绝对到期。这些绑定只存在于网关内存；Cookie 值本身除随机 ID 外不携带任何字段 |
| 有效期 | 绝对到期取「链接到期」「创建时刻 + 30 分钟」「租约仍由本 boot 持有」三者中先到者；空闲 10 分钟销毁。同一 `lease_id` 的正常续租既不缩短也不延长这个绝对到期，也不使会话失效——前提是续租后运行包的 Host 集合、适配器版本摘要、上游 origin 集合、捕获模式与公开盐值全部不变；任一变化、租约被吊销或 revision 出现回退、`control_generation` 变化、收到停止/撤销 tombstone、网关关闭或主备接管，都立即销毁受影响会话。控制面不可达时租约在 90 秒内到期，会话随之失败关闭 |
| 生命周期 | 空闲/绝对到期、入口校验失败、适配器报 `login_schema_mismatch`、命中适配器声明的登出路由、活动撤销、参与者被移除或链接撤销，都删除内存记录并以 `Set-Cookie: <name>=; Max-Age=0; Path=/; Secure; HttpOnly; SameSite=<同原值>` 清除，响应为不揭示原因的闭集中性结果。进程崩溃或重启后旧 Cookie 查不到记录，同样按无效会话中性失败，不迁移、不重建、不复用旧 ID |
| 隔离 | 网关只用当前已应用运行包的精确 Host 与租约定位会话，Cookie 不参与路由、不决定上游、不改变适配器或捕获模式；同一 Cookie 发到其他 `proxy` 宿主、其他 boot、其他 generation 或旧 lease 一律无效。网关不读取 Suncrow 管理 Cookie/JWT，也不因请求携带 bearer 或管理会话头而放行；会话 ID 查找用常量时间比较，访问日志与指标只写 boot 局部的 HMAC 伪名 `session_ref`，不写 Cookie 值 |
| 上游不可见 | 网关转发任何请求前，按规范逐条解析 `Cookie` 头并整条剥离名称带 `__Host-suncrow_aitm_` 前缀的条目（只做完整名称前缀匹配，不做子串匹配，也不把剩余条目拼成新值后破坏原编码）。上游 `Set-Cookie` 中同前缀的条目整条丢弃并计入健康计数，不改名转发；`rewrites` 不得设置、删除或覆盖保留名。网关会话 Cookie 若出现在上游请求、`Set-Cookie` 之外未经声明的响应头、日志、事件、审计或错误页，按缺陷处理并失败关闭 |
| 横站写入闸门 | `SameSite=Lax` 下，跨站的非顶层/非 GET 请求本就不会带 Cookie，网关不得为它们查找、创建或续期会话。只有签名适配器的兼容套件证明登录链路需要「跨站顶层 POST 回到代理宿主」（例如 IdP 的 SAML POST 绑定）时，manifest 才可声明 `session_cookie.cross_site_post=true` 与精确闭集 `cross_site_post_origins`，该活动会话 Cookie 随之使用 `SameSite=None; Secure`；此时网关强制：凡携带网关会话 Cookie 且方法不是 GET/HEAD 的请求，`Sec-Fetch-Site` 为 `cross-site` 时必须同时满足 `Sec-Fetch-Mode: navigate`、`Sec-Fetch-Dest: document`、唯一且精确命中 `cross_site_post_origins` 的 `Origin`、路径命中 manifest 声明的回调路由；缺 `Sec-Fetch-*`、`Origin: null`、多值 `Origin` 或不满足上述任一条件的跨站请求一律 403 中性拒绝，不消费会话、不转发上游、不产生状态变更。同源/同站写请求仍按 13.8 的来源校验处理 |

活跃会话数量必须有界：每个链接同时最多 8 个活跃会话，每个网关的活跃会话总数有硬上限（具体阈值进 16.2 压测后固化）。达到上限时先回收最久空闲的会话，仍无法腾出名额的新入口返回中性 503，不驱逐仍在其绝对有效期内的活跃会话，也不让会话表无限增长。会话表随 boot 结束整体丢弃，因此没有数据库清理任务，也不进入任何备份或导出。

### 13.5 会话证据与只读校验

- 默认 `proof_only`：密码、OTP、恢复码不落地，只保存 HMAC 证明、类别和长度分桶。证明 HMAC 使用活动级子密钥，不提供跨活动可关联的稳定指纹；只有适配器确认登录请求已送达上游并观察到响应时才记录。
- `session_evidence` 需要显式选择并单独批准，并要求可用的可销毁密钥服务：只接收适配器声明、issuer / audience / 租户与本次演练匹配的材料；网关生成一次性 AEAD 数据密钥，加密材料后用证据 worker ingress 公钥封装，连同绑定活动/会话/租约的签名元数据直接提交给 worker。面板、数据库和备份不得保存这份待导入信封。只有 `phishing-evidence-worker` 挂载 ingress 解包私钥；它验证租约和来源后只在内存解包，创建该条证据专用的 KMS key，并由 KMS 重新封装后才把 KMS 句柄和密文交给面板持久化。随后从内存丢弃一次性数据密钥；异步校验时 worker 凭单任务授权调用 KMS 解密，面板、网关、通用 worker 和日志进程均无长期解密入口。
- 只读校验固定为适配器清单中的 `GET` 端点；不允许任意方法、Header 目标或 Body；只保存 `valid / expired / wrong_realm / provider_error` 等结果，不保存原始响应。
- 不提供会话导出、浏览器导入、任意请求重放或交互式接管。

ingress 公钥按 `key_id` 预先发布到签名 Runtime Bundle，网关只能用当前包内允许的 key 加密，不能在运行时向 worker 临时索取公钥。worker 私钥只读挂载且一次只启用一组允许解包的 key_id；轮换时先让网关信任新公钥，保留旧公钥直到超过在途请求最大时限，再撤销旧 key_id 并销毁旧私钥。旧私钥不应长期留在卷里；若发生疑似泄漏，立即从签名包撤下该 key_id、补发网关配置并停用 worker 解包，已用旧 key 导入并重封装到 KMS 的证据不受影响，尚未送达的旧信封只能丢弃重试，不能为了恢复而继续接受泄露密钥。

内部密钥适配器只暴露五个窄操作：`CreateEvidenceKey(capture_id, binding_digest, expires_at)`、`Seal(key, plaintext)`、`Open(key, check_grant)`、`RevokeAndWait(key)`、`Status(key)`。创建以捕获 ID 幂等，但把首次 `binding_digest`（信封摘要、gateway/campaign/session/lease 绑定）写入 KMS 的受保护标签/元数据；同 ID 不同 digest 必须返回冲突而非复用 key，响应丢失可安全重试。`check_grant` 由 worker 对单个已领取任务的服务端签名验证，不含可复用的通用解密凭据。适配器不得提供“按前缀列出并导出明文”“恢复已吊销 key”或给面板调用的 `Open`；部署若找不到满足这些语义的 KMS/HSM，就关闭 `session_evidence`，不以本地文件 KEK 或 worker 临时文件冒充。

KMS 的每次变更调用都带独立 request id，持久化 provider operation id；网络超时或 5xx 是 `unknown`，先用相同幂等请求查询 `Status`，不能直接再建一把 key。`RevokeAndWait` 只有 provider 明确返回已不可解密（或等价的销毁确认及重试查询得到终态）才允许写 `destroy_confirmed_at`；`pending`、超时、认证错误和局部副本未完成都保持 `destroying`。如果部署的 KMS 不能给出可核验的不可解密状态和幂等语义，就按契约不允许启用 `session_evidence`，不要用“调用了撤销 API”冒充数据已销毁。

### 13.6 Worker 与清理

- `phishing-scheduler` 是 `suncrow` 内的 singleton role：扫描到期和状态转换意图，统一运行门禁，创建发送分片、启动/暂停/撤销 outbox。它不以“轮询到了”替代门禁，活动在多面板竞争时以条件 UPDATE/revision 只被一个扫描周期接收。
- `phishing-delivery` 按“活动—参与者—投递尝试”领取任务，发送前检查活动、授权、链接、抑制、限额、通道健康；每个参与者一次任务，结果区分 `delivered / bounce / send_failed / unknown`。发送本身不持有数据库长事务，领取任务使用数据库租约和心跳。
- 同一逻辑投递的明确临时 SMTP 4xx 重试只增加 attempt、复用同一链接和 Token，不调用链接签发函数，也不增加参与者当前入口；只有显式 `resend` 才在同一事务里令旧链接撤销/失效、签发新链接并形成可审计的新投递事实。`unknown` 不能被队列自动重试；操作者确认未收到后选择补发时也按 `resend` 处理，不能偷偷复用旧链接去消除不确定性。
- 意识页面和培训在面板请求路径中只做有界的校验、nonce 消费、答案写入和事件 outbox；静态资产发布与重建走 `phishing-reconciler`，不占公共请求线程。
- `phishing-reconciler` 处理域名挑战、证书状态、运行包签发/续租、适配器撤销传播、超时 `activating`、网关心跳和按保留策略的清理（含 `phishing_ai_generations` 90 天、过期/失效/已消费的 step-up grant 与 flow、到期或被替代的 `phishing_links`、过期的 `phishing_page_sessions` 与 `phishing_page_nonces`、过期的 `phishing_idempotency_keys`、到期窗口的 `phishing_rate_buckets`、终态满 24 小时的 `phishing_operations`、活动结束后 24 小时的 LinkSet 快照/增量、结束的导出引用、到期重放窗的 `phishing_aitm_gateway_boots`/`_batches`/`_acks` 与 `phishing_aitm_time_anchors`；证据销毁 job 的推进也由它驱动）。普通表按到期列以 `now()` 条件批量删除、分批提交，单批失败不阻塞其他表，也不删除关联的审计与任务事实；网关控制状态例外，必须按 13.1 的网关节点 → boot → 批次锁序在单网关事务内删除到期子行并同步扣减 boot 与网关两级计数，再删 boot，ack/锚点可各自独立清理，不能按四张表独立批删导致计数错误或父子乱序。reconciler 还要低频或在计数异常告警触发时按同一锁序重算：`open_boot_count` 取仍持有效租约或仍有未过期暂存批次的 boot 数，`pending_bytes` 及各 boot 的批次计数取实际未过期子行，修正差异并写不含载荷的审计；校正不是授权或限额放宽，不能拿修复任务在锁外先算数再覆盖并发写入。在线网关的停止用控制流推送；离线网关的新流量由短期租约到期失败关闭。续租请求必须证明网关身份、boot ID 和已应用 revision，旧网关不能“续用”已被 tombstone 的包。
- `phishing-webhook-dispatcher` 是 `suncrow` 内的新 singleton role：领取 `phishing_outbox` 到期的投递任务，逐次重读 endpoint（启用、已校验、未撤销）与事件可见性后签名发送，按退避重试并把超过上限的投递记为 `dead`。它不参与状态转换，失败不阻塞暂停/撤销；同一 `event_id` 对同一 endpoint 幂等，实例竞争用现有数据库租约/条件 UPDATE 解决。
- 独立 `phishing-evidence-worker` 先直接接收网关密封包：用 `capture_id` 幂等创建 KMS key，校验范围后提交 KMS 密文信封，失败不写任何普通存储。若 worker 在“KMS key 已建、面板未确认入库”之间崩溃，带到期标签的孤儿 key 由 KMS sweep 吊销并告警，不能等待以后误复用。只读校验时，面板只创建引用密文和固定 `check_id` 的任务；worker 领取后从 KMS 解包、只请求适配器声明的固定 GET，再回传闭集结果。worker 不访问数据库，不能改活动状态，也不能把原始响应或令牌回传。
- 证据导入幂等键不只取 `capture_id`：KMS 受保护元数据保存首次 `binding_digest`，面板保存首次落库的摘要、gateway 身份、campaign/session/lease 绑定；worker 不依赖本地数据库或临时文件推断重复。同一 `capture_id + 同摘要 + 同来源` 的重投只返回已有 `available/destroying` 等状态，不能重复建 key 或把销毁中的证据复活，相同 ID 但摘要、会话或来源不同的请求整次拒绝并告警。面板落库前以 worker 签名核对 KMS key 引用、capture 绑定和算法，`evidence/store` 的重复调用只做状态条件的幂等确认；worker 重启后领取同一 check 任务也按 `attempt/action_token` 只提交一个终态。
- 聚合报告导出复用 `export-job-worker` 的 `phishing_report` kind：查询只读取已聚合/伪名数据，生成在内存/临时工作区完成后写入现有任务结果；过期、取消和清理遵循现有 7 天策略，证据和秘密永不进入 `result`。明细导出不经过 `export_jobs`，按 14.4 在单次请求内流式生成，不产生服务端文件。
- 清理先写撤销/销毁意图并阻止新领取，再等在线网关回执或租约到期；随后调用 KMS 撤销该条证据的 key 并等不可用确认，再删除密文信封，最后删除元数据。KMS 不可达或密钥仍可解密时状态保持 `destroying`，不报告成功。每个任务有 `job_id + attempt` 幂等键，重启、主备切换和重试不得造成重复发送或第二次“销毁成功”。

### 13.7 加密与出站

- 普通秘密复用现有 `db.secretBox`，但本模块新列必须用其**行绑定扩展**：SMTP/Webhook 凭据、收件邮箱和可选姓名密文、`phishing_step_up_flows.pkce_verifier_enc`、非证据类 `phishing_data_keys.key_material` 都在 `db/secrets.go` 的 `secretColumns` 精确登记表名、列名和不可变行绑定；AAD 在当前 `表名.列名` 基础上加入域分隔与该行主键，例如 `phishing|<table>|<column>|<immutable-row-key>`，伪代码只是格式说明，实施由共享 helper 生成。加密前在同一事务取得/预分配行主键，解密与根密钥轮换都按同一行键重建 AAD；把 A 行密文换到 B 行必须认证失败，不能只因为两列同名就成功。根密钥仍是 `Suncrow SECRET_KEY`/`secret.key` 的 AES-256-GCM，并纳入现有轮换与完整性测试。只登记密文列本身：`state_hash`/`nonce_hash` 是不可逆摘要、`phishing_step_up_grants` 不含密文列，都不登记；不得把未注册的新表列发现式自动加密，也不得把该根密钥传给网关、证据 worker 或通用任务沙箱。
- 查找 HMAC、链接 HMAC、页面会话签名、Webhook 签名、限速桶键和活动级证明另用 `phishing_data_keys` 的有版本密钥材料；材料本身由 `secretBox` 封装，数据库只保存 `key_id`、用途、状态和封装值。派生子密钥必须绑定用途与公司/活动作用域，不能直接把用户邮箱当 key ID 或在不同用途间复用同一个 HMAC 结果。限速桶的 IP/会话键必须是这类带密钥的 HMAC：IPv4/IPv6 地址空间很小，无密钥的 SHA-256 等于把原始 IP 写进可穷举的伪匿名列；轮换该键时直接清空短期桶即可（桶本就按窗口过期），无需双键回填。收件对象保存当前查找键和过渡验证键；轮换以公司级锁、回填新 HMAC、验证无重复后再退役旧键，期间查询接受双键，不能要求同时保留明文邮箱。
- 链接键随活动创建、随所有链接过期/撤销后销毁；证明 HMAC 使用单独的不可复用活动子密钥。网关只拿到已签名运行包中执行必需的最小键材料/引用，不持有 `secret.key`。会话证据完全不使用上述密钥：它走 13.5 的 ingress 公钥、一次性 AEAD key 与逐条可销毁的 KMS key。
- Webhook 与上游连接均使用 HTTPS、DNS 解析后地址分类、最终拨号 pin、禁跳转、响应限额。
- SMTP 密码、Webhook 签名密钥等只在 `phishing-delivery` / `phishing-webhook-dispatcher` 成功领取并复核当前任务后，按该行主键解密到本进程短时内存，连接建立或签名完成即释放；不得写日志、指标、错误、核心转储或可复用缓存，也不能把明文塞回任务 payload。连接池必须按“公司 + 通道配置 + 凭据版本”隔离，轮换、撤销或公司授权失效时清掉该作用域的连接；v1 不跨公司复用已认证连接，无法证明连接作用域隔离时逐任务新建连接。一次性明文缓冲在释放前显式清零并减少复制，但文档不把 Go 运行时的 best-effort 清零当成防止内核交换/转储的唯一措施，部署侧仍需禁用敏感进程的 swap 与 core dump。
- 项目当前没有可复用的通用 SMTP 发信器；新增 `phishing/smtp` 必须自己实现并测试 TLS 1.2+、证书校验、禁止 STARTTLS 降级为明文、AUTH 仅经 TLS、信封收件人与头部分离、每活动并发/速率/字节上限。SMTP 250 只记“提交/已接收”，不能写成用户已收到或进入收件箱；即时 4xx 可重试，5xx/收件人拒绝记非敏感 bounce 类别，网络后结果未知不自动重发。
- 网关没有数据库、根密钥和通用互联网权限；只允许固定上游和内部 mTLS 同步。
- 上游连接池按网关进程、`control_generation`、精确上游 origin、TLS/客户端证书配置与适配器协议版本分区，禁止跨 origin 的 HTTP/2 连接合并，也不保存跨请求 Cookie Jar；连接复用不能把 A 活动的客户端证书、代理认证或 mTLS 会话带到 B 活动。租约撤销/过期或适配器降级时关闭对应空闲连接并取消在用 context；只有作用域完全相同的同步连接才可共享，无法证明时采用活动级池或逐请求新建。
- TLS 会话票据/恢复缓存与连接池使用同一隔离键，不能跨公司、活动、`control_generation`、客户端证书版本复用；配置客户端证书或代理认证的固定上游默认关闭 ticket resumption，避免轮换/吊销后新连接仍凭旧 PSK 恢复认证状态。清空连接池时必须同时清空对应 TLS session cache，必要时在客户端证书轮换事件后重启该池；服务端证书验证失败不能因“之前恢复过会话”跳过新的主机名/SAN 校验。
- 普通字段/活动键轮换保留有期限的验证窗口，过期密钥不能继续签发；收件对象唯一性在轮换期间靠事务串行与双键查找维持。证据 KMS 按捕获逐条轮换/销毁，不影响外部 ID 和历史摘要。
- 两类轮换不能混为一谈：`secretBox` 根密钥轮换只重封装 `phishing_data_keys.key_material` 密文，`key_id` 与派生输入不变，邮箱查找索引和 LinkSet 摘要因此不会失效；轮换某个数据密钥本身（如邮箱查找键）必须走双键回填。链接键与活动证明键在活动存续期内不轮换，活动过期或结束后销毁即意味着旧证明不可重算——报告和校验只读已存的闭集结果与摘要，不做事后重算，也不复用退役的 `key_id`。

### 13.8 协议兼容矩阵与失败方式

“Evilginx 等价”限定在清单能够声明并被自动测试覆盖的浏览器链路，不等价于任意 HTTP 流都能透明代理。适配器发布时必须保存一份兼容矩阵，试运行逐项覆盖；未声明能力不能以透传作为默认成功。

| 链路 | 支持边界 | 不支持或无法证明时的行为 |
| --- | --- | --- |
| 浏览器到网关 | TLS 1.2/1.3；HTTP/1.1、HTTP/2 over TLS；同源导航和静态资源 | 不承接 HTTP/3/QUIC；不做 TLS 降级，不替换证书以冒充上游域名 |
| 上游 | manifest 声明的固定 HTTPS origin；正常证书验证；有限重定向 | 不关闭证书验证；不跟随未声明跳转；不通过 IP 直连绕过主机名校验 |
| 上游传输协议 | 默认在 TLS 1.2+ 上使用 HTTP/1.1；只有 manifest 明示支持 `h2` 且实际 ALPN 协商为 `h2` 时才使用 HTTP/2 | 不得因浏览器侧使用 HTTP/2 就假定上游支持；禁止 `h2c`、HTTP/1.1 Upgrade 到 HTTP/2、QUIC 与未声明协议，协商失败即失败关闭 |
| 方法与正文 | GET/HEAD；manifest 声明的 POST；需要时逐路由声明 PUT/PATCH/DELETE 和闭集 content type | CONNECT、TRACE、WebSocket、任意升级、未声明方法、multipart 临时直传全部绑定失败 |
| 登录与 MFA | 标准表单、声明字段的 SPA；由适配器验证的 TOTP/OTP 提交 | 不能可靠取得 issuer/audience/租户的令牌不进入证据保险库；不为提高成功率放宽匹配 |
| 浏览器令牌 | 同源 Cookie、显式声明的 Web Storage/fragment；平台签名桥可注入时 | CSP/Trusted Types 阻止桥时只记录“不支持”，不绕过安全策略；桥不可用的适配器不能发布 |
| 网关会话 Cookie | 仅 `__Host-suncrow_aitm_<salt>`，`Path=/`、Secure、HttpOnly、无 Domain、默认 `SameSite=Lax`；只有签名适配器声明且套件证明需要跨站顶层 POST 时才用 `SameSite=None; Secure` 并启用 13.4.1 的横站写入闸门；网关写入、上游不可见、不可覆盖 | 上游 `Set-Cookie` 或改写规则触碰保留名、属性不全、跨 Host / 跨 boot / 旧 generation / 旧 lease 复用 Cookie、或无法证明跨站 POST 兼容时，一律不建立或延续会话，该适配器版本不得发布 |
| Passkey/WebAuthn、设备证书、DPoP、mTLS | 明确标记不支持；RP ID 或客户端密钥绑定不会因反代变成训练域 | 返回闭集中性错误并结束本次会话，不声称已覆盖或“验证成功” |
| SSE、流式上传下载、原生客户端、浏览器扩展、设备码流程 | v1 不承接；需要时另立带资源上限的适配器能力评审 | 直接拒绝，不起无限期 goroutine、不落盘临时正文、不打开任意隧道 |

每个适配器的自动化套件至少包括成功登录、重定向、Cookie/Storage、静态资源、跨域失败、租户不匹配、CSP/Trusted Types、未声明协议和上游 TLS 失败。兼容矩阵是签名版本的一部分；上游行为变化导致任一必测用例失败时版本进入 `degraded`，调度器暂停新 AITM 活动，不自动用更宽松规则重试。

运行时若登录 POST 已收到上游响应，但响应中缺少 manifest 声明的关键选择器、字段关系或登录完成标记，网关只记内部健康原因 `login_schema_mismatch`，立即销毁该短期浏览器会话并返回闭集中性错误，不能把页面原样透传后假装适配器仍正常，也不能为了“先走通”放宽 selector。该错误按适配器版本在一个有界滚动窗口内累计，达到阈值转 `degraded` 并阻止新租约；瞬时单次失败不自动变成全局停服，但所有失败都不记录响应正文或字段值，避免借诊断泄漏登录材料。

#### 13.8.1 首批平台签名适配器与准入门槛

`aitm` 不提供“通用透传”模式，没有可用适配器时 `/api/phishing/status` 给出原因、活动向导禁用 `aitm` 选项。M3 的首批范围为 **2 个主流身份提供商的标准网页登录链路**（优先 Microsoft Entra ID 网页登录与 Okta 经典登录；具体清单随平台签名目录版本发布，目录里没有的 IdP 不能创建 `aitm` 场景）。

适配器是声明式 manifest，不是代码插件；一个版本只有同时满足下列门槛才能进入平台签名目录：

| 门槛 | 要求 |
| --- | --- |
| 允许列表 | 只声明精确上游 origin 集合、固定 HTTP 方法/路径映射、闭集的 Header/Cookie/文本改写、登录字段类别、证明规则与固定只读校验 GET 端点；不携带脚本、任意正则替换或用户可编辑 URL |
| 兼容套件 | 13.8 的全部必测用例在合成 IdP 夹具上通过；夹具只存在于测试代码/CI，不进入运行包、数据库或生产镜像 |
| 摘要与签名 | manifest、兼容矩阵、夹具摘要一起进入签名版本；版本撤销后不能续租，历史活动只能查看或重建新版本 |
| 可观测性 | 目录展示支持/不支持的协议、上游 origin、最近一次套件运行摘要、`degraded` 状态与撤销原因 |
| 退出条件 | M3 至少 2 个适配器版本通过上述门槛并各完成一次合成租户 end-to-end 演练；每次上游行为变化导致必测用例失败时自动 `degraded`，不发布“更宽松”的补丁版本绕过套件 |

组织自建的二级适配器不在 v1 范围（见 6.4 的信任分级）；开放前需单独评审声明式 schema、组织信任根与审查流程，仍不接受代码或脚本。

### 13.9 通知与待办投递

文档里“通知演练负责人/身份管理员”“证书临期通知”等要求只走下面两种机制，v1 不新增第二套通知邮件，也不接入以 finding 为中心的现有 `notification_channels` / `notification_events` 发送管道（那套以 `finding_id` 和 finding 快照为键，硬接会把钓鱼事件伪装成 finding；如以后要接组织 IM/邮件网关，写一个从 `phishing_outbox` 到该通道的适配器，事件载荷不变）：

| 机制 | 适用 | 规则 |
| --- | --- | --- |
| 站内待办/告警 | 身份侧处置（`phishing_aitm_remediations`）、待审批、证书临期、导出就绪、证据销毁卡住 | 本身就是持久记录，前端/概览按公司 grant 与能力过滤展示；不依赖推送到达；“通知负责人和身份管理员”的落地就是创建待办并显示在对应人员视图中。待办指派对象只能是该公司活跃的 `operate`（身份侧处置还需 `aitm_allowed`）用户，未指派时进入该公司符合条件人员的公共待办池 |
| 模块 Webhook | 组织自己的 IM/工单/告警系统订阅 | 复用 `phishing_webhook_endpoints` / `phishing_webhook_deliveries` 与 `phishing_outbox`：事务 outbox 落事件，worker 签名投递，HMAC 头带时间戳与 `event_id`，SSRF 门禁见 13.7，投递重试口径见本节下文；载荷只有闭集事件类型、内部 ID、影响数量与时间，绝不含邮箱、姓名、Token、Cookie、证据或请求内容。事件如 `remediation.opened`、`campaign.paused`、`gateway.stop_delayed`、`domain.cert_expiring` |

签名使用带 `key_id` 的版本化 HMAC/SHA-256，输入固定为 `timestamp + "." + event_id + "." + 原始请求体字节`，并把签名版本、key_id 与时间戳放在 `X-Suncrow-*` 头中；接收方按自身时钟拒绝超过 5 分钟的时间戳，并在事件 ID 保留窗内去重。重试可更换时间戳但 `event_id` 与业务载荷不变，成功/永久失败后不再改变已签名正文；密钥轮换在原 key 仍有效的短窗内用新 key 签名并可并行带旧签名，过期 key 不能再验证新事件。轮换/撤销 endpoint 时清掉对应待发任务缓存，下一次重试重新读取端点与密钥版本；若 receiver 暂不可用超过签名窗口，retry 必须重签而不是发旧时间戳。

投递重试与结果分类固定如下，不引用未定义的外部口径：单次尝试连接超时 5 秒、总超时 10 秒，不跟随重定向（3xx 按失败计）；响应体最多读取 4 KiB 后丢弃且不进日志。2xx 记 `succeeded`；408、425、429、全部 5xx、连接失败、TLS/网络中断与超时记可重试；其余 4xx、3xx 与响应体超限记永久失败。每个 `event_id` 对每个 endpoint 最多 8 次尝试，退避从 30 秒起逐次翻倍、上限 2 小时并带 ±20% 抖动；重试只改 `attempts`、`next_attempt_at` 与最后结果码，不改已签名正文（超出 5 分钟签名窗时按上段重签）。达到尝试上限记 `dead` 并进入告警指标，不再自动重试；人工“重放”必须生成新的投递尝试行而不是复活旧行。endpoint 被停用/撤销、公司失去模块授权或法律授权失效时，未交付任务立即转 `cancelled`，不得在停用后继续回调，也不等待 Webhook 回执阻塞状态转换；投递结果码与端点响应正文都不进审计和普通日志。

Webhook 订阅的事件类型来自独立的控制面事件闭集枚举（权威清单定义为代码常量并随签名文档版本化），与 `phishing_events` 表里按模式约束的参与者事件是两个命名空间，不能混用或让订阅者自定义事件名；至少包括 `campaign.submitted/approved/paused/resumed/revoked`、`remediation.opened/closed`、`gateway.stop_delayed`、`domain.cert_expiring`、`export.ready`、`delivery.unknown`。新增事件类型是 Webhook 契约的版本变更，必须同步文档与契约测试。`export.ready` 由 `export-job-worker` 在 `phishing_report` 任务成功落库之后追加到 `phishing_outbox`（以 `export_job_id` 幂等，写入失败只重试事件、不回滚已成功的导出）；其余事件都在业务状态转换的同一事务里写 outbox。

两条通则：告警/待办的收件范围永远由服务端按当前 grant 计算，Webhook 只发往 `SystemAdmin` 配置并校验过归属的 endpoint，普通操作者不能填任意回调地址；任何通知文本都不含秘密或原始请求，也不含可自动登录的链接（只带面板相对路径）。通知失败不阻塞业务状态转换：outbox 写入与业务变更同事务，投递失败只进重试/dead 状态并计入 16 章指标，撤销/急停不等待 Webhook 回执。

Endpoint 归属验证：`POST /api/phishing/delivery/webhooks` 保存后先置 `pending`，系统用该端点的签名密钥发送一条固定的 `webhook.verify` 测试投递（只含验证标记、`event_id`、签发时间与 10 分钟内有效提示，不含任何业务数据或参与者信息），不跟随重定向、总超时 10 秒；只有收到 2xx 才转 `verified` 并开始接收订阅事件。`pending` 或超过 24 小时仍未通过的端点不接收任何业务投递，24 小时后转 `expired` 需重新发起；轮换签名密钥、修改 URL 或重新保存都必须重新验证并回到 `pending`。`webhook.verify` 是独立于业务事件闭集枚举的验证投递，不出现在订阅列表、不计入报告指标；验证投递与业务投递都重新经过 13.7 的 DNS 解析与地址分类，`verified` 不是网络白名单豁免。端点停用/撤销时未交付任务立即转 `cancelled` 并停止投递。

## 14. 报告口径

### 14.1 共用指标

| 指标 | 适用模式 | 分子 | 分母 | 说明 |
| --- | --- | --- | --- | --- |
| 投递成功率 | 共用 | SMTP 最终 2xx 接受的参与者 | 实际尝试发送者 | 不代表进入收件箱；`unknown` 不计入 |
| 明确参与率 | `awareness` | 有 `page_engaged` 的参与者 | 已送达者 | 预取与链接扫描不算；AITM 不计算此指标 |
| 培训开始率 | 共用 | 有 `training_started` 的参与者 | 已送达者 | 允许独立教育链接 |
| 培训完成率 | 共用 | 有 `training_completed` 的参与者 | 有 `training_started` 者 | 无样本显示 `—` |
| 主动上报率 | 共用 | 有 `reported` 的参与者 | 已送达者 | 来源必须可验证 |

“已送达”在本模块只表示 SMTP 对相应投递尝试返回了最终 2xx（通常 250）并被服务器接受，不等于进入收件箱或被员工打开；网络超时后的 `unknown` 不计入分子，之后明确分类的退信单列为 `bounce`，不回写“当时已接受”这一投递事实。所有报告先固定一个服务端生成的 `as_of` 业务时点与实际接收水位 `received_before`，只读取两者都不晚于切面的已存闭集事件；迟到上报既不回溯已冻结的聚合，也不为追平数字而重新扫描当前名单。参与者在活动提交时冻结，之后向共享 audience 增删成员不能改变该活动的分母；需要新参与者只能新修订并重新审批。

### 14.2 AITM 扩展指标

AITM 指标与 14.1 共用“固定切面、去重、最小 5 人分组”的规则，额外约定如下；分母为 0 显示 `—`，不把“没有发生”写成 0%：

| 指标 | 分子 | 分母 | 说明 |
| --- | --- | --- | --- |
| 代理访问率 | 有 `proxy_visit` 的参与者数 | 已送达者 | 仅 `aitm`；同一参与者多次会话只算一次 |
| 登录观察率 | 有 `login_observed` 的参与者数 | 有 `proxy_visit` 的参与者数 | 只统计是否观察到适配器声明的登录响应，不统计字段值或密码 |
| 凭据证明率 | 有 `credential_proof_recorded` 的参与者数 | 有 `login_observed` 的参与者数 | 证明只代表观察到上游响应，不代表账号凭据确实有效 |
| 会话证据覆盖率 | 有 `session_evidence_recorded` 的参与者数 | 有 `login_observed` 的参与者数 | 仅 `session_evidence` 活动；`proof_only` 活动显示 `—`，不能用 0 冒充未启用 |
| 只读校验结果分布 | 按 `valid / expired / wrong_realm / provider_error` 各自的终态校验任务数 | 已产生闭集结果的终态校验任务数 | 对应事件 `session_validated` / `session_expired` / `realm_mismatch` / `upstream_error`（6.7 与 13.5 是同一枚举的两个名字空间）；同一 `check_id` 的重试只计最终结果一次 |
| 身份侧处置待办 | 仍为 `open` 的 `phishing_aitm_remediations` 数 | 生成的待办总数 | 按 `(campaign_id, aitm_session_id)` 唯一；已关闭待办不抹去，只从 open 数中移除 |
| 网关/上游错误 | 按闭集 `result_category` 的事件计数 | 对应阶段的尝试数（代理请求数或校验任务数） | 只按类别与网关内部 ID 归因，不按参与者排行，不归咎个人 |

- “参与者去重”统一按活动内 `participant_id`：同一参与者多次会话、重发链接或重复校验只计一次；事件层按 6.7.1 的 `dedupe_key` 去重，两者不能互相替代。
- 参与者级比率一律是“人数 / 人数”，不是“事件数 / 事件数”；网关级错误率可按请求数计，但必须与参与者级比率分表显示并标注分母。
- 只读校验是**风险信号**而非培训成绩：`valid`（`session_validated`）表示代理登录取到的会话仍有效、需要身份侧处置，不是“演练成功”；`provider_error` 与 `wrong_realm` 不计入有效会话率。
- 表格、图表、tooltip、筛选、CSV 与对比报告使用同一 `as_of` 与分母；样本量不足 5 人时与 14.3 一样隐藏并做互补抑制。

### 14.3 联动分析与隐私

- 按计划、主题、场景、模式、部门和语言聚合；意识与会话对抗并列显示样本量、口径和可用字段，不拼个人画像。
- 同一参与者的同类型事件去重；报告固定 `as_of` 切面。
- 报告、导出和活动详情只读活动提交时冻结的场景/内容修订 ID + 摘要与已存闭集事件，不按“当前 `published`”回查，也不重算已销毁的证据；内容或场景修订之后转 `retired`、或修订原文按保留策略清理，都不改变已提交与历史活动的报告（只展示已存聚合与摘要）。
- 部门等维度默认最小 5 人；小样本不通过差值暴露个人。
- 实施互补抑制：主抑制单元格被隐藏后，如果总计、行/列余数或另一个筛选切片相减只剩 1–4 人，也必须选一个确定规则继续抑制，不能只把单个格显示 `—`。聚合表、分页总计、图表 tooltip、筛选结果和 CSV 使用同一最低分组规则与同一 `as_of`；允许的筛选维度、可组合粒度设白名单，低基数交叉表不得组合出接近个人记录。噪声或随机化只允许在不改变核心指标口径的风险评审后引入，不能以“四舍五入”掩盖仍可反复查询的精确差分。
- 不推断情绪、能力、性格、绩效或“易受骗性”，不做个人排行。
- 明细导出不产生持久的服务端文件（见 14.4）：单次请求内同步流式返回、不写 `export_jobs`，因此没有可被转发的下载链接；聚合报告导出在 `export_jobs` 中保留 7 天（可缩短），每次下载都重算访问权；导出永不包含秘密。

### 14.4 导出分级与下载时再授权

导出分两类，生命周期和访问校验不能共用一套：

| 类型 | 生成与存储 | 访问校验 | 保留 |
| --- | --- | --- | --- |
| 聚合报告导出（`phishing_report`） | 复用 `export_jobs` 队列与 `export-job-worker`，只含聚合/伪名数据和最小样本抑制；任务参数只有 `company_id`、`as_of`、`format` 等非敏感引用 | 只通过 `/api/phishing/reports/exports…` 系列访问（见 11.2）；每次列表、详情、下载、取消、重试都重算模块开关、调用者能力与该公司的当前 grant（AITM 报告还需公司 `aitm_allowed`），不依赖“创建时校验过” | 沿用 `CleanupFinished` 的 7 天，公司策略可缩短 |
| 明细导出（含姓名、邮箱或逐人状态） | 不写 `export_jobs`，不生成可转发的下载链接；在单次已认证请求内按筛选条件同步生成并流式返回，`Cache-Control: no-store`，行数/字节/时长有上限，超限要求缩小筛选 | 开始前消费一次性 `detail_export` step-up；要求 `PhishOperate` + 公司 `operate` grant；`aitm` 明细另需 `PhishAiTMOperate` + 公司 `aitm_allowed` | 无服务端副本；若将来必须异步大文件，要另建 TTL ≤30 分钟的专用短存与下载时再授权，不能放进 `export_jobs.result` |

聚合报告的明细行也不能重新长出直接标识：如需行级伪名，只能用该报表/活动作用域、独立用途密钥派生的 HMAC 或本次文件内顺序号（如 `P-001`），不得写邮箱、姓名、原参与者 ID、跨活动稳定的用户指纹或可反查的局部映射；同一自然人在不同活动默认不可自动串联。聚合文件仍经过最小分组抑制，响应固定 `Content-Type`、`Content-Disposition: attachment`、`Cache-Control: no-store` 与 `X-Content-Type-Options: nosniff`，文件名不含公司、活动或参与者名称。

明细导出只提供 CSV，响应必须带 `Content-Disposition: attachment`、`Cache-Control: no-store`、`X-Content-Type-Options: nosniff` 与明确 charset；字段按 RFC 4180 引用，单元格若以 `= + - @` 或制表/回车开头，写成纯文本前缀转义，防止姓名或邮箱在表格软件中被当公式执行。一次性 `detail_export` grant 在任何行查询或响应字节生成前消费，不能先发 200/表头再检查；重试同一请求需要重新 step-up。客户端断开时取消数据库游标/导出 context，不继续后台生成；响应超过行数、字节或时长上限时中止流并记一个闭集失败状态，不能把截断文件宣称为完整导出。

现有 `server/finding_export_jobs.go` 的通用 `GET /api/export-jobs`、`GET /api/export-jobs/{id}`、`GET /api/export-jobs/{id}/download` 以及 cancel/retry/delete/ack/cleanup 只按 `exportJobOwner`（创建者 `user_id`）过滤，不复查公司范围与模块开关；`retryExportJob` 还会用原参数重跑。如果 `phishing_report` 混入这些端点，调用者被撤销 grant、降级或模块被关闭后仍能在 7 天内读到旧文件。因此通用导出端点必须在列表查询中排除 `phishing_report`，对 `phishing_report` 的详情/下载/取消/重试/删除按 404 处理；钓鱼报告端点每次都重算访问权，失去公司访问或模块/AITM 被关闭时统一返回 410 `report_export_unavailable`（不泄露文件是否存在），后台再清掉任务结果。重试也按当前权限重新判定，不能沿用创建时的授权结论。排除必须做在 `db.ExportJobStore` 的查询里而不是只在前端隐藏：`ListForOwner` 目前只有包含式 kind 过滤，要加排除或显式 allowlist；`UnreadCount` 与不带 ids 的 `Acknowledge`（`POST /api/export-jobs/ack` 会一次确认全部未读）没有 kind 参数，必须同样加 `kind <> 'phishing_report'`；`DeleteFinishedForOwner`（`POST /api/export-jobs/cleanup`）也不能把 7 天内的钓鱼报告一起删掉，否则通用清理会绕过钓鱼报告的授权与审计。

## 15. 安全、隐私与滥用防护

| 风险 | 共同控制 | AITM 额外控制 |
| --- | --- | --- |
| 未授权对外演练 | 公司授权、计划窗口、专用发件人、训练域归属、审计 | 显式身份域/上游交集、签名适配器、双人审批、短时运行包 |
| 误发或撤不回 | 收件域白名单、抑制复查、限额、紧急停止明确已进通道不可追回 | 活动级/企业级/全局 AITM 停止 |
| 内部人员借模块攻击无关目标 | 公司隔离、不可关闭审计、操作权与审批分离 | 网关固定上游、无任意代理 URL、不允许伪装上游域名 |
| 窃取真实凭据 | `awareness` 无输入通道 | 密码/OTP 不落地；默认仅证明；会话证据需额外批准且加密 |
| 会话材料泄漏 | 不采集 | 双层封装、每条证据独立可销毁 KMS key、短保留、无导出 API、销毁审计 |
| SSRF / DNS rebinding / 重定向 | Webhook 出站门禁 | 适配器固定 origin、最终拨号 pin、不自动跟随、逐跳校验 |
| 请求走私 / 响应拆分 | 公共页面严格解析 | 拒绝冲突长度/传输头、去 hop-by-hop、体大小与超时 |
| 开放重定向 | 禁止任意 URL | 只允许训练域和清单内固定目的地 |
| 适配器供应链投毒 | 不接受原始 phishlet | Ed25519 签名、摘要锁定、不可变版本、审查与撤销 |
| 检测规避 | 禁止隐藏/换域名 | 同样禁止，不按爬虫、IP、地理或 UA 隐藏 |
| 日志与报告泄漏 | 闭集事件、伪名、无自由文本 | 不记录请求体、响应体、Cookie、Authorization、Token 或原始查询串 |
| 会话被用于接管 | 不采集 | 无导出/导入/回放；只读校验不执行账号动作 |
| 产物失控 | 保留与清理 | 运行包租约、网关无根密钥、证据短保留和销毁审计 |

补充：

- 高风险操作要求近期重新认证；创建、批准、切换会话证据模式、请求校验都走审计。
- 查看逐会话元数据、请求只读校验、关闭身份侧处置待办和立即销毁证据均写入管理员审计；读取不到秘密值也要可追溯。
- AITM 策略、身份域、适配器、域名、证书、网关绑定或训练域用途变化会使旧审批失效；活动提交时保存策略版本与摘要用于重验。
- 原始 IP、User-Agent 和请求头只允许在请求生命周期内用于限速、兼容性和上游转发，不写入事件、报告、审计或长期日志；限速桶不在进程内内存里计数，只把带密钥的不可逆摘要（见 12.1、13.7）与计数写入 `phishing_rate_buckets`，跨实例一致并按窗口过期，原始取值只留在请求内存中。
- `phishing-gateway` 与 `phishing-evidence-worker` 以非 root、只读根文件系统、只读证书/公钥卷和 `no-new-privileges` 运行，丢弃不需要的 Linux capabilities，启用最小 seccomp/网络策略；临时目录只允许有大小上限的 `noexec,nosuid,nodev` tmpfs，敏感进程禁用 core dump 与 swap。不得暴露 pprof、heap dump、调试端口或把 panic 栈连同请求内存写到普通日志。一次性证据与凭据缓冲尽量减少复制并在释放前清零；运行时无法保证所有副本立即归零，因此部署禁交换/转储、进程内存隔离与短生命周期仍是必要控制，不能只依赖 Go GC。
- AI 辅助只产出 6.3.1 的结构化草稿建议（文案，或从固定目录组合的页面布局/组件）：模型无工具、无写权限、不能发布；提示词不含名单、事件、证据或秘密；输出按不可信输入校验并净化，页面只用目录里的固定布局和组件渲染，不接受模型给出的 HTML/CSS/JS 或自由布局；主题限于组织已启用的 taxonomy，请求涉及适配器、代理页、凭据收集或真实品牌时直接拒绝并写审计。
- 任何紧急动作都以最快路径生效；撤销不需要二次审批，但必须记录原因。

## 16. 可观测性与运维

- 共用指标：任务队列、投递结果、门禁失败、公共事件、Webhook、调度延迟、清理延迟。
- AITM 指标：网关在线数、租约剩余、上游错误类别、Lure 校验结果、证明数、证据数、校验结果、租户不匹配率，以及乱序批次水位差、待补齐批次数/字节峰值、`resync_required` 次数、暂存到期数和网关宣告无法重发的数据丢失数；标签只取网关内部 ID，不带 boot 内的业务载荷。
- 新增后台任务指标：Webhook outbox 滞后、投递重试/dead 数、AI 辅助请求/拒绝/超时数、清理积压（含 90 天 AI 记录与 step-up 行）、限速桶命中/拒绝数与接近 Host 桶上限的租户数、终态超过保留期未清理的异步操作数；不把模型提示词或输出计入指标标签。
- 指标标签只用内部 ID、场景模式、适配器版本和闭集结果，不用邮箱、姓名、域名、Token 或 Cookie 名。
- 日志/trace 的关联 ID 由服务端为每请求生成，不接受客户端任意长字符串作为 ID 或 baggage；结构化日志只取白名单字段（内部对象 ID、闭集结果、耗时和已脱敏的请求类别），不记录原始 URL/query/头、请求体或上游响应。公开入口的 `/t/*`、`/e/*` 只记路径类别和摘要，不落原始不透明链接；关闭会输出请求头的调试模式，采样也不能绕过同一字段过滤器。异常栈只进受控运维通道并按对象 ID 关联，不能自动附请求、Cookie 或内存转储。
- 审计与管理日志只记对象 ID、动作、操作人、原因和摘要；不写邮件正文、模板 JSON、请求头或秘密。
- 运维场景：
  - 网关崩溃：租约到期后停止新会话，活动暂停；恢复时重验门禁、确认原审批快照仍有效并签发新租约，改范围才重新审批；
  - 主备切换：备用网关只能在旧租约过期或吊销后接管同一 `proxy` 主机；不迁移旧浏览器会话，旧节点的运行包和续租请求全部拒绝；
  - 证书临近到期：生成站内告警并按 13.9 推送 `domain.cert_expiring`；到期前阻止新活动，失效时暂停相关模式；
  - 计划绑定的 `company_authorizations` 到期：引用它的两种模式活动均转 `revoked`；若只是某个操作者 `phishing_company_grants` 到期，则先阻断该用户并评估 AITM 审批是否需要失效重开，不等同于法律授权撤销；
  - 误发后停止：停止剩余任务、撤销链接和运行包，报告明确已进入通道的邮件不可追回；
  - 证据清理积压：告警并暂停 `session_evidence` 新活动，不影响 `proof_only` 已有活动按策略结束。
  - 限速桶饱和：某 namespace 或 Host 的活跃桶达到上限时只回退到更严格的 Host 总桶并告警，不放宽阈值、不靠清表求快，也不把饱和误报成上游故障。
  - 网关乱序积压：某网关持续 30 秒无法前移水位、达到暂存行/字节限额或出现到期待重发时告警；只针对相关网关限制新事件，不跳过缺口、不淘汰较新的已认证批次，也不把活动标为健康已完成。水位恢复后自动清除积压状态；发生不可重发事件时必须保留数据丢失事实供报告降级。

### 16.1 升级、降级与卸载

1. 升级前记录当前活动、有效 host claim、网关 revision、证据待销毁数量和数据库备份/恢复点。迁移文件内嵌在二进制里、随启动由 `db.Open` 应用，不能拿旧二进制“先单独跑迁移”：先启动**包含 0179/0180 的新二进制**但保持 `SUNCROW_PHISHING_ENABLED=0`（迁移按 12.4 应用并校验，模块路由与单例后台角色因硬开关关闭而不生效），smoke test 通过后再把部署上限改为 `1` 并重启；不要在迁移未验证前打开模块开关。
2. 灰度打开顺序是“意识页面 → proof-only → 单个合成租户 session_evidence → 双人审批的试点活动”。每一步检查数据库迁移记录、租约应用/拒绝、暂停后新请求 410、旧 revision 被拒绝和证据无明文。
3. 降级功能时先撤销或暂停全部 AITM 活动并等待在线网关确认/租约到期，再把 AITM 部署上限设为 0，最后把模块上限设为 0；首选保持当前支持 0179/0180 的二进制并前向修复。不要只把镜像换成旧版本而保留有效签名运行包，也不要假定旧二进制会忽略新增迁移。
4. 必须回退业务代码时使用 12.4 定义的兼容回退镜像，原样携带已应用迁移、模块硬开关为 0；发布前在升级后的数据库副本上证明能启动且无模块路由。数据库不执行破坏性 down migration。只有确认所有网关已离线、没有有效租约且证据销毁完成后，才允许运维用经过审批的维护脚本归档/删除本模块表；此操作不属于版本回滚，必须单独备份和审计。
5. 卸载顺序是：撤销所有 Lure/租约 → 确认无活动 host claim → 停止全部 `phishing-gateway` 并从 DNS/负载均衡摘除训练域 → **保持面板、`phishing-reconciler` 和证据 worker 运行**，由 worker 调用 KMS 处理所有到期/立即销毁任务，直至每条证据确认 `destroyed`/`discarded` 且密文清空 → 确认无待销毁任务后停止证据 worker → 最后移除面板路由、菜单和设置入口。KMS 不可达或仍有 `destroying` 时卸载必须停在这一步并告警，不能先停 worker 再指望它完成密钥销毁，也不能用删除数据库行冒充已销毁。域名归属、KMS 引用和停止路径同样不得先删；全部网关离线、租约失效、证据确认销毁后，才可按单独审批的维护步骤归档/删除数据库记录。

数据库回档必须使用独立的恢复围栏，不能假设回档后的活动 revision 仍高于网关见过的值：面板在签发运行包前记录并校验由部署环境/密钥托管侧配置的 `control_generation`，签名包、租约、LinkSet 与 ack 都携带它；网关只接受本机显式受信配置中的当前 generation 与签名根，并拒绝更小 generation、跨 generation 的 revision 比较或来自数据库字段的“自我升级”。恢复时先切断网关控制与公网入口，由运维在 KMS/HSM 生成新的控制签名密钥并以更高 generation 重新登记网关和更新本机信任配置；全部 old-generation 租约在 90 秒上限内失效后才重新开放。面板若发现数据库 generation 低于外部恢复配置、签名根不匹配或历史缓存证据印章回退，必须保持 AITM `blocked`，不能带着恢复出来的高权限运行包自动接上旧网关。该步骤与数据库时间点恢复同属演练项，平时不轮换 generation。

运维看板至少显示：延迟应用停止的网关数量、超过 30 秒未被确认的 running/revoked 状态、未过期租约的最长剩余时间、处于 `destroying` 超过 5 分钟的证据任务、适配器 `degraded` 版本和任何旧 revision 拒绝。报警值只使用内部 ID/闭集代码，不把域名、邮箱或令牌带入告警。

### 16.2 容量与性能口径

不预先写死未经实测的承诺值；P5 必须在固定机型与数据集上测出并记录下列基线，再把默认限额和告警阈值固化进发布说明与配置校验：

| 项目 | 固定测试口径 | 必须记录的指标 |
| --- | --- | --- |
| 面板 API | 单实例 + PostgreSQL；10,000 收件对象的公司；不含导出 | 列表/详情/提交 p50/p95、事件批量写入延迟、审批与门禁事务耗时 |
| 网关单节点 | 合成 IdP 与静态资源；到达 100 并发浏览器会话的阶梯 | 每会话内存与 goroutine 上限、代理附加 p50/p95 延迟、上游错误率、租约续期 RTT |
| 撤销与急停 | 在线网关，多活动并发 | 控制面确认到本地拒新请求的时间、终止本地连接的时间；目标维持 10 秒内，离线以 90 秒租约兜底 |
| 投递与导出 | 10,000 收件人单活动；聚合报告导出 | 分片领取与发送吞吐、SMTP 限速下预计完成时间、导出任务耗时与内存峰值 |
| 事件保留 | 默认保留策略下的日增量 | 日写入量、清理任务耗时、索引与表膨胀 |
| 网关乱序暂存 | 单网关分别灌入恰好缺口、持续乱序、重复重试和达到 64 批/4 MiB/10 分钟上限的批次；另测 8 个打开 boot 与每网关 8 MiB 总限额 | `resync_required` 延迟、每批持久化/补洞耗时、计数与实际表行/字节一致、达到上限后的最坏内存/数据库占用、清理后安全重收与告警触发；据此复核初始硬限额，不能以超时代替限额 |
| 限速桶与幂等表 | 双实例 + 合成伪造源地址/会话键的入口压测，使用 13.3.1 的默认桶与 `phishing_rate_buckets` 行数上限 | 桶 UPSERT 争用 p95、Host 总桶触发时间、单 Host 活跃桶峰值、幂等表写入与清理延迟；据此固化桶行数上限与限速阈值 |

网关必须为每个活动与全局配置并发连接数、请求速率、请求/响应体大小和超时上限；默认值取自上述实测结果而不是代码常量拍脑袋，超限请求返回闭集中性错误且不计为上游失败。未完成 16.2 实测前，AITM 只允许在试点开关下运行，不进入默认开启的发布口径。

## 17. 测试与验收

### 17.1 共用测试

- 授权、计划、收件域、投递和训练域交集；
- 意识演练可在记录原因后使用 `single_admin`；会话对抗在任何配置下都不能单人创建并批准；
- 状态机全部转换、快照失效、AITM 双人职责分离（一名非创建人批准且公司仍有两名合格候选，不是两张票）、模式不可 PATCH；
- 发送、重发、撤销、暂停、恢复、并发领取；HTTP `Idempotency-Key` 按“会话 + 方法 + 路由”隔离：同键同请求重放首个响应、同键不同请求 409、跨会话同键互不影响、过期 24 小时后视为新键；急停/暂停/结束/撤销/取消和单链接暂停/撤销绕过通用幂等表，缺少该头或复用同键但摘要不同都只能由授权、状态与停止代次收敛，不得被 `idempotency_conflict` 阻挡；
- 幂等规范化回归：同一 `Idempotency-Key` 用于同模板但不同资源 ID 不得碰撞；语义相同、对象键顺序不同的 JSON 命中同一摘要，数组顺序变化必须视为不同；5xx/断连不写终态缓存；响应体超过 64 KiB 时只把 `response_body` 存为 NULL，终态行仍在，同键重放返回同状态码与 `replay_body_omitted` 且副作用只发生一次；重放仍重新校验当前能力与公司范围；首次请求得到 `403 step_up_required` 或 `429 rate_limited` 不写终态行，完成 step-up 或退避后用同一键重试可正常成功，而 `invalid_request` 这类终态 400 会按摘要重放；
- 报告去重、固定切面、零分母、最小分组和独立培训路径；历史报告只读活动冻结的修订 ID + 摘要与已存闭集事件，内容/场景修订转 `retired` 或草稿清理不改变既有报告；
- 多公司隔离与 404 防枚举：全局公司列表存在不产生任何钓鱼权限；只有 grant、对象归属和全局能力交集可访问，grant 过期/撤销立即生效；
- 公司删除入口在存在钓鱼对象、待销毁证据或仍存 `phishing_aitm_gateway_batches` 批次时返回 409 `company_has_phishing_data` 且事务不删除资产；单公司批次在租约停止后仍保留到 10 分钟窗口到期并按锁序清理，清理到允许状态后才可删除，外键、检查与并发插入不能出现孤儿批次；
- step-up 只能由当前会话的本地密码或新鲜 Microsoft OIDC `auth_time` 创建；action grant 并发只消费一次，退出/撤销会话/改密/禁用后立即失效（读时联接校验 `revoked_at IS NULL`、`expires_at > now()`、`disabled_at IS NULL`，写时在 `db/users.go` 同一事务置 `invalidated_at`），紧急停止不依赖它；
- step-up 边界回归：普通登录 IP 限速桶不会阻塞或清空 step-up 桶，一个会话猜密码不阻断同用户其他会话，纯 SSO 账号的 local 请求不进入密码校验；OIDC Cookie 名/Path/Max-Age/HttpOnly/Secure/SameSite 全部匹配，双回调并发只能一个创建 grant，回调失败清 Cookie 且不回跳用户输入 URL，第二回调 Host 不一致时启动门禁禁用 OIDC；`SetUserPassword`/`SetUserRole`/`ChangeUserPassword` 后 grant 与未消费 flow 都失效且重新授予角色不复活；5 分钟只读 grant 自然过期后同一 `(session_id, purpose)` 再次 step-up 能把旧未消费行条件失效并签发新 grant，不因部分唯一索引报 500；并发两次有效签发只留一行，输家回滚重读后复用赢家的有效 grant，双方都得到中性成功且赢家行没有被输家第二次失效，随后只能消费一次；
- 每个公司的合格审批人数独立计算；少两人时禁止 AITM 新激活，不能用其他公司的成员补足；
- 现有 `secret.key` 轮换能重封装普通秘密与密钥材料（含 `phishing_step_up_flows.pkce_verifier_enc` 与 `phishing_data_keys.key_material`）；`secretColumns` 白名单只登记密文列，不含 `state_hash`/`nonce_hash`；邮箱查找键轮换期间双键无重复、退役后旧键不能新建引用；会话证据不经过 `secretBox`，卸载 worker/普通根密钥无法解包；
- 行绑定密文回归：把同一表同一列的行 A 密文换到行 B，解密和根密钥轮换都必须认证失败；缺少行键不得退回静态表列 AAD；正常轮换保持行键、解密原值和邮箱查找索引不变；
- 通知与待办：`session_validated` 生成的身份侧处置待办只对该公司的合格用户可见；Webhook 事件载荷无邮箱、姓名、Token、Cookie 或证据；outbox 写入与业务状态同事务，Webhook 超时/失败只进重试或 dead 状态、不阻塞暂停/撤销；普通操作者不能配置或修改 endpoint；按 `event_id` 幂等去重；
- 内容修订生命周期：`draft` 不出现在场景可选列表；`published` 后内容列的 UPDATE/DELETE 被触发器拒绝，只允许转 `retired`；`retired` 不影响已提交活动的快照；仍被场景修订或活动快照引用的内容对象不能删除；AI 采纳生成的修订与人工修订走同一发布校验；
- 场景修订生命周期：活动向导只能选 `published` 修订；发布时引用未发布内容或未签名/已撤销适配器被拒；`awareness` 修订带代理字段、`proof_only` 带只读校验均被拒；克隆产生新场景与新草稿且源不变；`retired` 不影响已提交快照；
- 错误契约：11.6 表中的 `code` 与 HTTP 状态一致，钓鱼 handler 的错误体只有 `error` 与 `code` 且不含上游响应、SQL、Token 或内部地址；前端按 `code` 分支而不是解析文案；文档中出现的每个业务码（含 `aitm_disabled`、`adapter_revoked`、`invalid_request`、`invalid_state`、`not_found`）都在该表内、不存在表外码，`/status.reasons` 与错误 `code` 分属两个命名空间；进入 handler 之前的 `requireAuth`/`requirePerm` 401/403（无 `code`）与既有 `password_change_required` 走全局处理，不套用本表；
- 状态与能力：模块关闭时 `/api/phishing/status` 仍返回 200 且 `companies` 只列调用者有 grant 的公司、不含任何秘密；`/api/phishing/company-grants` 对非管理员是 403；`/api/phishing/*` 其余路由在模块关闭时返回 `phishing_disabled`；
- step-up 映射：每个一次性 purpose 并发只消费一次、失败回滚不消耗；`session_metadata_read` 五分钟内可重复查询；暂停/恢复/结束/撤销/紧急停止不被 step-up 阻塞；`awareness` 审批不要求 step-up，但仍需 `ApprovePolicy`，仅在冻结的 `single_admin` 下允许创建人自批；
- 审批时效回归：批准后审批人降权/grant 到期/被禁用或公司合格人数下降，旧票保留但不计入；检测事务把 `scheduled` 原子封到 `blocked` 并加入 `approval_invalidated`，并发第二次检测只追加同一原因不重复加轮；只有 `blocked/paused` 上的 `reopen-approval` 进入新的 `approval_round`，补票通过后未启动过的回 `scheduled` 并重验其余门禁，运行过的仍为 `paused` 等待显式 `resume`，绝不自动发送/激活；AITM 的 `two_person` 只需一条非创建人 `approve` 且公司此刻仍有两名合格候选，第二名合格审批人并发或迟到的 `approve` 不追加第二张票也不二次递增 revision，一名当前合格非创建人的 `reject` 立即不可逆；`single_admin` 只允许同一 awareness 创建人按固定确认自批，不能用于 AITM 或复用为账号豁免；
- 暂停/恢复/结束回归：恢复由服务端 `pause_reasons` 活跃集合决定，多个原因并存时只移除各自成立条件对应的原因，清掉一个不能放行仍有其他阻断的活动；`scope_changed` 不能移除也不能恢复，只能停止旧活动后克隆新草稿；审批失效必须补票，范围变化必须回草稿；暂停期间过期或已撤销链接永不复活，恢复不修改 `expires_at`；`finish` 先停止新领取/新会话并保持排空状态，在线网关确认或租约到期后才 `completed`，迟到 SMTP 结果不能产生新链接或回退状态；
- 窗口过期收敛回归：`pending_approval` 到绝对窗口结束仍未批准时转不可逆 `cancelled` 并记 `window_expired_before_approval`，同一时刻并发到达的 `approve` 只有一个合法结果且过期后不能批准、启动或复活；`scheduled/blocked` 到绝对窗口结束仍未启动时撤销未领取任务、记 `window_expired_before_start` 并转 `completed`；`activating` 到点先撤回启动意图与运行包、等 claim/租约收尾，不得先转 `running`；自动到期任务同样递增 revision、写审计与唯一 outbox，`start-now`/`resume` 对终态返回 `invalid_state` 而不是 `revision_conflict`；
- 授权与 step-up 失效回归：计划绑定的 `company_authorizations` 到期或被撤销时，引用它的所有模式活动进入 `revoked` 并同事务失效相关公司范围未消费的 step-up grant/flow；普通操作者 `phishing_company_grants` 撤销或到期只阻断该用户，不撤销同公司其他成员的活动，除非该用户是 AITM 当前批准人且公司不再有两名合格候选，此时进入 `approval_invalidated` 流程；grant 授予、续期、降权、撤销或收回 `aitm_allowed` 后，旧 step-up grant/flow 立即永久失效，重新授予或重新授权都不复活旧凭证；
- 错误分流回归：非安全动作在公司可见、对象存在且 `expected_revision` 已匹配但状态不允许转换时返回 409 `invalid_state` 并附当前状态，不改写对象、不留部分副作用；只有 revision 不匹配才返回 `revision_conflict`；安全动作的重复请求按当前状态收敛，不返回 `invalid_state`；
- 输入与抑制回归：Unicode/IDNA 规范化不把小写、plus tag、点号或显示名误合并；导入预检失败/任一坏行整个事务回滚，重复提交不重复建对象；`all` 与 `training_only` 独立生效，不同来源并存，释放只追加事实且需要 `suppression_release`，平台/法务来源不可解除；
- 并发与来源回归：两管理员并发保存内容/场景只能一个前进草稿指针；同时发布时引用已退役或适配器已降级必须失败；AI 生成记录被两个创建请求并发采纳只能挂到一个修订；任务失去 `claim_token/action_token` 后不能记录成功或重试；数据库回档后旧 `control_generation` 的运行包/续租/ack 全部被拒；
- 安全动作并发回归：活动被另一管理员改成更高 revision 后，调用者仍用旧 `expected_revision` 提交 `pause`、`finish`、`revoke`、`cancel` 都必须成功并返回最新 revision，不能退化成 `revision_conflict`；相同状态下重复 `revoke`/`finish` 且不带幂等键只收敛到同一结果，不重复递增修订或追加 outbox。安全端点即使复用同一个 `Idempotency-Key` 搭配不同原因，也必须绕过通用幂等表并执行/收敛到当前状态，不能得到 `idempotency_conflict` 或被该键的旧终态挡住。活动已进入 `finishing` 后调用 `revoke` 必须立即升级到不可逆撤销并写新的撤销事实，旧排空任务不能把终态改回 `completed`；撤销后的重复暂停/结束只返回已撤销状态。相反，对并发修改后的链接携带旧 revision 调用 `restore` 必须返回 409 `revision_conflict`；严格匹配 revision 但审批已失效、链接已过期/撤销或网关租约不再有效时，恢复仍必须被门禁拒绝且不改变绝对到期时间；
- 契约与摘要回归：打乱数据库行/对象键顺序不改变 `snapshot_digest`，改变收件人/策略/窗口/场景/凭证版本则改变摘要，仅轮换同语义凭证值不改变业务快照；页大小超过 100、超过 1 MiB 的普通 JSON、错误媒体类型、同键不同摘要分别得到稳定 4xx/`payload_too_large`/`unsupported_media_type`/`idempotency_conflict`；`operation_id` 仅当前授权对象可读并有终态 24 小时清理；双实例并发对同一限速键各扣一次时计数准确为 2（不丢计数、不重复计价），达到上限后的下一次请求被拒，伪造大量新键触发 Host 总桶而不会无限建桶。
- 限速取址回归：`SUNCROW_TRUSTED_PROXIES` 为空时，伪造 `X-Forwarded-For`/`Forwarded` 不改变 `stepup_ip` 与 `page_link_ip` 的桶键；对端在受信 CIDR 内时只取右起第一个非受信跳点，客户端在其左侧塞入的地址无效；桶中只出现带密钥的 HMAC 摘要，同一 IP 在不同部署密钥下摘要不同，数据库、日志与审计里搜不到原始地址。
- 清理回归：`phishing-reconciler` 按到期列分批删除过期 step-up 行、页面会话/nonce、链接、限速桶、幂等键、终态操作投影与网关控制状态（boot 水位、乱序批次、ack、时间锚点）时，不触碰审计、事件与任务事实；普通表只处理本表记录，网关批次则必须在同一事务更新 boot/网关计数并在无子行且无有效租约时收尾 boot，不能因为把清理理解成仅删本表而留下计数错误。重复执行幂等，单表失败不回滚已提交批次，但一个网关控制事务内的父子删除与计数必须原子；清理后的 `operation_id` 再查为 404 而不是复用旧行，已清理的 boot/ack 重放只能得到中性拒绝，租户批次清理后公司删除检查不得再命中它。
- 时间窗与夏令时回归：提交时把本地时间解析为 UTC 并写入快照摘要，UTC 相同而时区名不同也换摘要；夏令时前跳的不存在时刻被 400 拒绝，回拨的重复时刻未显式选择偏移也被拒绝；切换日的本地日配额按 23/25 小时计，限速/租约/幂等/会话窗口仍按绝对时长；`start-now`/`resume` 早于 `start_at` 或晚于 `end_at` 返回 409 `invalid_state` 且 `start_at/end_at` 不变；`activating` 跨过 `end_at` 时撤回启动包并按 7.1 转 `completed` 而非 `running`。
- 审批唯一性并发回归：两名不同合格非创建人并发 `approve` 只落一条 `decision='approve'`（部分唯一索引兜底）、只推进一次 revision 与状态，输家得到 `invalid_state` 或幂等重放；`approve` 不递增 `approval_round`，只有 `submit`/`reopen-approval` 递增；`approve` 与 `reject` 并发只有一个终态，输家不追加第二条决定；`withdraw → submit` 进入新轮次后才允许新的批准。
- Webhook 投递回归：2xx 成功；3xx 不跟随并永久失败；408/425/429 与 5xx/超时可重试且退避逐次翻倍、上限 2 小时；其余 4xx 永不重试；第 8 次失败后进入 `dead`，人工重放生成新投递行而不是复活旧行；endpoint 停用或授权失效后未交付任务转 `cancelled`；重试超过签名窗时重签而 `event_id` 与正文不变；响应正文与结果码不进日志。
- 培训邀请生命周期回归：`after_proof`/`after_session_check` 只在 `running` 期间创建并发送，`paused` 不领取、恢复后在 `send_until` 内可继续，`finish`/`revoked`/授权失效立即取消未发送任务；`campaign_end` 只在正常进入 `completed` 的同一事务为未完成培训且未抑制者创建一次，24 小时补发窗、授权结束或培训链接到期后未发任务转 `cancelled`，`window_expired_before_start` 与 `activating` 超时不产生；`manual` 只在对应触发模式与 `running/paused/completed` 有效，重复调用幂等，`resend=true` 只新增发送尝试并轮换培训链接、不新增邀请事实或培训实例，`none` 及其他状态返回 `invalid_state`；`training_only`/`all` 抑制与已 `training_completed` 者永不发送；同一参与者的多条会话、重复打开与 SMTP 重试不产生第二个邀请事实；培训修订 `retired` 后本活动已冻结快照仍可继续邀请与完成。
- 处置与销毁并发回归：同一 `AITMSession` 的并发或重复 `session_validated` 只产生一条 `phishing_aitm_remediations` 与一条 `remediation.opened` outbox，待办关闭后新校验事实不自动重开；立即销毁活动证据时，同事务把未终态 `phishing_aitm_checks` 置 `cancelled`，在途 worker 回传只记取消、不写结果，此后对 `destroying/destroyed/discarded` 证据的校验请求返回 409 `invalid_state` 且不产生新任务。
- 事件信封回归：每类事件只接受 6.7.1 表内 `payload` 键，注入自由文本、URL、请求头、Cookie、Token、HMAC 等额外键一律拒绝；`(campaign_id, dedupe_key)` 唯一使重复入口、重试与重复校验不产生第二行；`mode` 与活动不一致或写入仅他模式事件被 CHECK/触发器拒绝；`time_source=anchor|server` 按 11.7 写入，锚点缺失只降级精度且不改写旧事件；`link_opened` 按链接去重、`proxy_visit` 按 `aitm_session` 去重、`page_engaged`/`reported`/`training_completed` 按参与者去重。
- 训练域归属回归：`Example.com.` 与 `example.com` 规范化为同一主机，非 ASCII 域名按 IDNA 转 A-label；通配符、IP 字面量、端口、路径、空标签与超长标签全部拒绝；TXT 只在 `_suncrow-challenge.<host>` 精确整串匹配时通过，多条 TXT 不拼接、前缀/子串不算、CNAME 指向未登记目标不算；挑战一次性且 30 分钟过期；`verified_until` 到期或 DNS/证书变化后转 `degraded` 并停止新活动与新入口，复验成功才恢复；域名解绑或改属后重新登记必须重新挑战且不继承旧验证状态。
- 语言口径回归：一个活动只渲染冻结场景 `locale` 的内容，不按参与者 `Recipient.language` 切换模板或机器翻译；提交前语言不一致只提示数量不阻断；多语言活动各自冻结匹配的 `locale` 场景并可报告按语言聚合；报告不把不同 `locale` 的活动结果混为同一口径。
- 计划生命周期回归：`draft/active/archived` 转换按 6.1 生效，`archived` 不能新建活动或提交，恢复必须重新通过权限与授权门禁；只有 `draft` 且未被任何活动或场景引用才能删除；归档或删除计划不抹去活动、审批、审计与证据，也不取消进行中的停止与销毁任务；修改计划限制时未终态活动按交集重算，不满足者写 `scope_changed`（授权撤销写 `revoked`），仍满足者保留原审批票。
- 内容指针回归：发布后 `current_draft_revision_id` 仍指向刚发布的修订且不存在 draft；以它为 `expected_revision_id` 保存生成新 draft 而不报冲突；对历史非指针修订发布被拒且不改变任何状态；保存与发布并发时按指针与摘要条件更新只能一个成功，另一个得到 `revision_conflict` 或 `snapshot_stale`；场景修订沿用同一规则。
- 培训系统模板与提醒上限回归：培训邀请与提醒只渲染平台固定系统模板，按活动冻结 `locale` 渲染、缺该 locale 回退 `en`；正文只含显示名、培训标题、`/e/` 绝对链接、有效期与退订说明，不含 lure 文案、模板变量或作者 HTML；同一邀请事实 `resend=true` 最多 3 次，第 4 次返回 429 `rate_limited` 且不轮换链接，SMTP 自动重试不占额度。
- Webhook 归属验证回归：新 endpoint 为 `pending` 时不投递任何业务事件；只有 `webhook.verify` 收到 2xx 才转 `verified`；验证超过 24 小时转 `expired`；改 URL、轮换密钥或重新保存回到 `pending`；验证与业务投递都不跟随重定向、总超时 10 秒、目标解析为私网/回环/链路本地/元数据地址即拒绝，且 `verified` 不豁免 SSRF 分类；停用或撤销后未交付投递转 `cancelled`。
- 敏感字段扫描：密码、OTP、Cookie、Token、邮箱、姓名、密钥不进入日志、事件和导出。

### 17.2 意识模式测试

- 内容编辑器拒绝脚本、事件处理器、`javascript:`、iframe、表单、密码框、任意 CSS 和模板表达式；
- AI 辅助默认关闭；请求 `aitm` 适配器、代理页、凭据收集或真实品牌时被直接拒绝；模型返回的 HTML、URL、未知变量和超长字段被 schema 拒绝或净化；`page_draft` 中不在目录里的 `layout_id`／`component_id`／`theme_id`／`asset_id` 或越界槽位整份拒绝；`CompletionRequest.Tools` 为空，prompt 与日志中不出现名单、邮箱、事件、证据或哨兵秘密；
- AI 建议不落业务表也不自动保存、提交或批准；采纳时 `ai_generation_id` 必须属于当前用户和公司、未过期且未被采用，生成的修订带 `ai_assisted_draft` 来源，超配额、超时和 provider 失败返回稳定错误且不影响人工编辑；
- 邮件边界回归：邮件修订不接受附件、外链图片、`data:` URI、追踪像素或自定义 HTML；编译产物不含像素/回执路由，也不存在 `email_opened` 事件；图片只引用同公司或平台内置的 `approved` 素材并输出同源内容寻址路径；
- 素材库回归：上传 SVG、GIF、动画、多帧、超 1 MiB、超 8192×8192 或超 1600 万像素、畸形图片及尾部夹带载荷的文件全部拒绝且不保留原字节；重编码剥离 EXIF/GPS 并生成稳定 `content_hash`；跨公司 `asset_id` 返回 404 且不可引用；被任意修订引用的素材只能 `retired` 不能删除；`content_hash` 不匹配的 `/t/assets/...` 请求返回 404，响应带 `nosniff` 与不可变缓存；AI 建议里不在本公司 `approved` 集合内的 `asset_id`、`data:` URI 或图片 URL 使整份建议被拒绝；
- 页面运行时回归：内容修订含脚本、内联样式、事件属性或表单时编译失败；平台固定运行时只从同源内容寻址文件加载，CSP 无 `unsafe-inline`/`unsafe-eval`/远程源，`connect-src` 仅允许同源事件；内容作者或 AI 输出无法替换该脚本；
- 公共页面无输入控件、无外部资源、严格 CSP；
- 公共事件来源回归：缺 `Origin` 与 `Sec-Fetch-Site`、`Origin: null`、跨站 Origin、`same-site`/`none`、非 JSON Content-Type、`text/plain` 与表单编码全部在任何 nonce 消费前拒绝；合法同源 JSON 只消费一次；
- 公共事件接口拒绝未知字段和凭证样式字段；
- 页面入口与 `POST /t/events` 超过默认限速时返回 429 + `Retry-After`，桶键不落原始 IP，内容寻址静态资产不占公共限速桶；
- 链接枚举、目录穿越、非登记域、旧 nonce 和撤销链接全部安全失败。
- 公共页面/培训会话回归：`/t/` 只下发 `__Host-suncrow_page_<salt>`、`/e/` 只下发 `__Host-suncrow_edu_<salt>`，均为 `Path=/; Secure; HttpOnly; SameSite=Lax` 且无 `Domain`；同一 `page` 主机两个活动因盐值不同互不命中；`purpose` 不可互换，与 AITM 及管理 Cookie 不互通；会话绝对 60 分钟、空闲 20 分钟且不超过链接到期，`POST /t/events` 不创建也不延长会话；过期、撤销、授权失效后 Cookie 被 `Max-Age=0` 清除且中性失败。
- 链接域分离回归：lure 令牌访问 `/e/`、培训令牌访问 `/t/` 或 `proxy` 网关一律未命中；同一参与者可同时保有一个有效 lure 与多个不同触发或修订的有效培训链接而不撞唯一索引，同一触发的培训链接至多一个有效；SMTP 重试复用同一培训令牌而不新增链接；培训链接到期取 `min(授权结束, 活动结束+7 天, 签发+30 天)` 且暂停/恢复/完成都不延长；`revoked` 或授权失效立即作废两类链接，`completed`/`paused` 不打断已签发的培训链接，`retired` 培训修订仍可答题至链接到期。
- 培训答题与完成判定回归：客户端只能提交 `page_engaged`/`reported`/`training_answer`/`unsubscribe_from_training`，提交 `training_started`/`training_completed`/投递类事件名一律 400；`page_engaged` 只能由 `awareness` 的 `page` 会话提交；`training_answer` 只接受冻结修订里的 `question_id`/`option_id`，客户端 `correct` 字段被拒，答错可换新 nonce 重试，答对不重复计完成；`training_completed` 只在全部必答题各有一次正确作答后写一次，缺答一题不完成，重放或并发提交不产生第二个完成事件或第二条培训邀请事实；每实例 50 次尝试后返回 429 且不再写答案行；无必答题的培训修订发布失败。
- 上报与退订回归：`reported` 只能由本人 `page`/`training` 会话提交，同一参与者在多次会话、多个链接、重发邮件下只产生一次 `reported`，不能代他人或匿名提交；`unsubscribe_from_training` 只追加本人 `training_only` 抑制（来源 `participant_optout`），幂等，不能释放 `all`、不能影响同公司其他参与者，也不能用来退订其他活动。

### 17.3 AITM 测试

- 合成身份租户完成登录、MFA、重定向、Cookie、资源加载和培训联动；
- 未在平台签名目录中的 IdP/适配器版本不能创建或激活 `aitm` 场景；适配器必测用例任一失败即 `degraded` 并暂停新 AITM 活动，目录与活动向导显示原因；
- 上游 TLS 校验失败、DNS rebinding、未授权重定向、未知主机/路径全部失败关闭；
- 网关消息边界回归：同时带长度与传输编码、重复冲突长度、超 100 个头/32 KiB、非法字段名和未声明 Upgrade 均不连上游；客户端转发头与伪造 Host 不改变固定上游，HTTP/2 入站默认只在 TLS 上按声明转为 HTTP/1.1，`h2c` 和未声明上游 `h2` 失败；缺关键 selector 的响应结束会话并计 `login_schema_mismatch`；
- AITM 会话 Cookie 回归：入口响应只下发 `__Host-suncrow_aitm_<salt>`，属性为 `Path=/; Secure; HttpOnly; SameSite=Lax` 且无 `Domain`，名称不含邮箱、链接或租户；同一宿主上两个活动因盐值不同互不命中，旧活动 Cookie 不建立会话；上游 `Set-Cookie` 不能覆盖、删除或改名保留名，转发到上游的 `Cookie` 中该条目被整条剥离而其他上游 Cookie 原样保留，改写规则触碰保留名即拒绝发布；网关重启、主备接管、`control_generation` 变化、租约吊销或运行包安全字段变化后旧 Cookie 一律无效且不迁移；同一 `lease_id` 正常续租且安全字段未变时会话不被误杀，链接到期或超过 30 分钟绝对上限即失效；跨站顶层 POST 只有声明 `cross_site_post=true` 的适配器才用 `SameSite=None; Secure`，且缺 `Sec-Fetch-*`、`Sec-Fetch-Mode`/`Dest` 不符、`Origin: null` 或不在闭集的请求被 403 拒绝且不消费会话；默认 `Lax` 适配器收到跨站 POST 时不得建立会话或写上游；
- 运行包过期、签名错误、适配器撤销、网关离线时停止新会话；
- 同一 `proxy` 主机只能有一个有效网关租约；主备接管后旧节点无法续租或重放旧 revision；
- 多上游 origin 仅按声明的精确 Host / 路径映射，未声明跨域跳转与关闭的安全策略不被绕过；
- 10 秒级急停目标覆盖多网关、新会话建立、在途连接与续租竞争，并记录实测耗时；
- 用哨兵密码、验证码和令牌证明数据库、日志、事件、审计、错误页、导出和指标无明文；
- 其他租户令牌丢弃且不写保险库；
- 会话校验只能命中固定只读端点；注入主机、方法、Header 或 Body 被拒绝；
- 出现 `session_validated` 即按身份会话唯一生成身份侧处置待办（重复校验只更新最后验证时间、不重复生成）并阻止活动显示“全部完成”；系统不自动撤销会话，关闭待办需要人工确认与审计；
- 传输与恢复回归：心跳一次失败只降级、连续失败不早于租约到期才判离线，网关在墙钟回拨/控制面失联时仍按单调 TTL 拒新会话；压缩/解压超限、倍率炸弹、未支持编码和改写后保留旧 ETag/Length 全部失败；跨 origin/跨 generation/不同 TLS 配置不得共用上游连接；旧 generation 或吊销缓存超过 30 秒的 mTLS 身份不能建立新控制流；同一 `capture_id` 换信封/来源被拒，`destroying` 证据不能因重投回到 `available`；
- 上游与同步回归：DNS TTL 变化后重连必须重新分类，缓存旧 IP 不能绕过私网/元数据拒绝；客户端证书上游关闭 ticket resumption，清池后旧 TLS PSK 不能复用；`ack` 重试只回原状态、旧 boot/旧 revision 不能回退新状态，事件序号出现缺口时水位不前移且要求补发；服务端时间锚点缺失时只标精度降级，不能把网关墙钟当精确发生时间。乱序水位另测 64 批、4 MiB 与 10 分钟边界：恰达上限仍可被条件写入，任一超限返回 `resync_required` 且不确认、不推进水位、不删除较早未连续批次，重复发送也不延长到期；超过 8 个打开 boot 或每网关 8 MiB 时同样失败关闭，补齐缺口后从最后确认水位重发可收敛，网关明确无法重发的事件只增加丢失计数而不能被声称为完整。
- 网关控制状态并发回归：同一网关只剩一个打开 boot 名额时两个 boot 并发注册只能一个成功，同一 boot/网关只剩部分字节额度时两个批次并发条件插入不能让任一计数超过 8 MiB；插入或更新失败必须连 boot/网关两级计数一起回滚，不能留下“行已删但计数未减”或相反状态。有效租约为零、control generation 过期或租约绑定另一 boot 时，即使 mTLS 身份已登记也必须拒绝新 boot、缺口补发批和新事件，只允许继续消化已收且连续的暂存批次并收敛水位；有效租约但零暂存批次的 boot 仍占打开名额。批次范围必须有准确 `last_seq/event_count` 且载荷序号连续无洞，完全相同的范围与摘要重试不占额度，同首序号或与已存范围部分重叠但内容不同必须整批拒绝。批次必须绑定单公司，同一批次混入另一公司活动、链接或伪造公司声明时整批拒绝且不增加计数/占到期窗口；公司删除与该租户批次并发时，若批次已提交则删除必须得到 409，若删除先提交则外键必须拒绝批次插入且不留下计数或孤儿载荷，两种合法结果都不能先删公司再静默丢数据。接收与清理并发时清理任务先锁网关行和 boot 行、复核到期后再删子行和扣减计数；等待中的新批次在锁释放后按新状态重收或被要求重发，不能基于过期的计数放行；崩溃恢复后的校正也只在该锁序内按实际仍持有效租约或未过期子行的打开 boot、以及实际未过期批次修复计数。补洞每次只提交一个连续批次，在事件插入后人为中止事务不得删批或前移水位；提交成功但 ack 丢失后重发只能命中事件幂等键一次，已到期的高序号批即使前序补齐也不得被带入水位。
- 证据到期、活动删除、备份恢复和清理任务幂等，销毁有审计。
- 会话证据状态按 7.4 推进（`available → expired → destroying → destroyed`，范围不符为 `discarded`），`destroying` 期间证据不可读且不报告成功；密文、KMS 句柄与状态只落在 `phishing_aitm_evidence`，`phishing_aitm_tokens` 只存引用与元数据、不含密文列；
- 撤销只停止流量；立即销毁证据与按策略到期销毁都可核验，任何路径都不返回秘密值。
- KMS 不可用、错误 key 句柄、旧密文备份与已销毁 KMS key 的组合都不能恢复材料；销毁确认前任务保持未完成并告警。

### 17.4 联动与浏览器测试

- 同一计划下同时创建意识活动和会话对抗活动，共用名单、邮件和培训，活动列表/报告正确区分模式；
- 从意识场景克隆会话对抗变体后，源场景和已运行活动不变；
- 重叠参与者或重叠时间窗的对比报告显示受污染；互斥快照或非重叠窗口才允许因果比较；
- 聚合隐私回归：任意总计减去可见互补格不能还原 1–4 人；分页总计、tooltip、筛选结果与 CSV 使用同一最低分组；同一 `as_of` 上重复筛选/导出不能靠差分得到个人。
- 会话对抗完成证明或校验后可触发同一活动的培训跟进，培训链接走 `page` 主机并进入同一培训实例与完成口径；
- 同一参与者多次证明、重复校验或重发邮件只产生一个培训邀请事实；`training_only` 退订后不再发培训，但 `all` 之外的活动邮件按自身作用域处理；活动撤销/授权失效后不补发 `campaign_end` 培训；
- 意识活动改为会话对抗必须新建场景/活动并通过高阶审批；
- 修改 AITMPolicy、身份域、上游、适配器、证书或训练域用途后，旧审批与旧运行包均不能继续激活或续租；
- 多个意识活动可共享 `page` 主机而 Cookie/路径不串；`proxy` 主机不能混放第二个活动或页面；
- 活动详情按模式显示 Tab；无 `PhishAiTMOperate` 的用户看不到适配器、会话证据和网关入口；
- 键盘完成向导、审批、停止；屏幕阅读器读出状态、错误和数据表；200% 缩放与 375px 宽度不丢关键操作。

- AITM 指标口径回归：`proof_only` 活动的“会话证据覆盖率”显示 `—` 而非 0；`wrong_realm`/`provider_error` 不计入 `valid` 率；同一参与者多次会话只计一次参与者级比率；同一 `check_id` 重试只计最终校验结果一次；`session_validated` 在报告/图表/CSV 中被标为需要身份侧处置的风险信号而非成功；分母为 0 显示 `—`，且所有视图使用同一 `as_of` 与分母。

### 17.5 发布闸门

- 默认关闭；开启后 `awareness` 仅需基础能力，`aitm` 仍必须额外能力、双人审批和 AITM 子开关；
- 意识页面无任何输入通道；AITM 有独立隔离网关和加密保险库；
- 没有任何 API 返回或允许导出秘密材料；
- AITM 流量不进入通用抓包、HAR、回放或搜索索引；
- 域名归属、适配器签名、授权交集、最终拨号门禁和急停均在隔离环境验收通过；
- 卸载演练必须先停网关、保持证据 worker 与 reconciler 运行并确认 KMS 销毁，再停 worker、移除面板入口；在 `destroying`/KMS 不可用时尝试停止 worker 或删数据库行必须被运维门禁阻止；
- 生产镜像不得包含合成 IdP 夹具、测试账号/口令、测试证据私钥、平台目录签名私钥或调试后端；镜像只携带固定摘要的平台验签公钥和测试中使用的公开夹具摘要。发布物附 SBOM、源码/构建溯源并用不可变 digest 固定基础镜像、Go 依赖镜像和部署引用，不能以 `latest` 或“同一 tag 重新构建”替代摘要；CI 产出后扫描镜像中的哨兵值和私钥形状，命中即阻断发布。
- 安全、隐私、法务、产品和滥用评审共同签字后解除实验性开关。

## 18. 分阶段交付

### M0：共用骨架

- 权限能力、功能开关、迁移、数据访问层；
- 公司授权、计划、收件域、训练域验证；
- 场景 `mode`、状态机、审批、门禁、统一事件与报告纯逻辑；
- 不进行真实发送或真实代理。

### M1：共享内容与对象

- 收件对象、名单、抑制、导入；
- 邮件、意识页面、培训、场景编辑器；
- 内容修订生命周期（6.3.2：草稿/发布/退役、不可变发布版）；
- 场景克隆/会话对抗变体血缘；
- 训练域用途、发件人、SMTP、Webhook 与 `phishing-webhook-dispatcher`。

### M2：意识演练闭环

- 统一活动向导、审批、调度、发送、独立公共页面监听（13.3.1）、培训、事件和报告；
- 通知/待办（13.9）与默认关闭的 AI 辅助草稿（6.3.1，随全局 LLM 可用性启用）；
- 试点公司完成一次无输入页面的完整演练；
- 安全断言证明无输入、无脚本、无代理字段。

### M3：会话对抗仅证明模式

- 独立 `phishing-gateway`、签名适配器、代理固定上游、运行包租约；
- 首批适配器满足 13.8.1 门槛（至少 2 个 IdP 通过兼容套件）；
- 仅 `proof_only` 捕获模式与最小事件；
- 同一活动向导、链接、暂停、撤销、报告；合成租户验收。

### M4：会话证据、只读校验与联动运营

- 可选加密会话证据、公钥封装、固定只读校验；
- 多网关、租约、撤销、租约失败关闭；
- 报告中的意识/会话对抗对比、适配器目录、网关健康、保留与清理。

### M5：生产加固

- 高可用、容量、故障注入、备份恢复、升级回滚；
- 外部安全、隐私、滥用评审；
- 未通过闸门时 AITM 保持关闭，不得绕过双人审批和独立开关。

### 18.1 可合并的交付批次与退出条件

上节的 M0–M5 是里程碑视角，本节 P0–P5 是可独立合并、可单独回滚的 PR 批次：`P0 + P1` 对应 M0–M1，P2 对应 M2，P3 对应 M3，P4 对应 M4，P5 对应 M5；每一批合并后 `main` 都必须可构建可发布且模块默认开关保持关闭。

| 批次 | 可以独立合并的内容 | 自动化与人工退出条件 |
| --- | --- | --- |
| P0 权限/开关 | 两个能力位、`All` 映射、路由单能力测试、环境硬上限、状态 API 与配置表；默认全关 | `perm`/`routes_test` 更新并通过；单有 `PhishAiTMOperate` 无写入/激活权限；`AITM=1 && PHISHING=0` 启动失败；旧角色行为回归通过；没有 grant 的全局 `View/PhishOperate` 仍不能访问任何钓鱼公司 |
| P1 共享模型 | 0179（含公司 grant、step-up grant 表）、对象/内容/场景修订与门禁纯函数、统一活动状态机、事件/审批/outbox；通用认证层的本地密码与 Microsoft OIDC step-up | 全新库/0178 升级/失败事务测试；非法模式转换全部拒绝；克隆只生新草稿和血缘；公司隔离与 404 测试通过；action grant 并发单消费、OIDC 无新鲜 auth_time 失败、公司删除 409 |
| P2 共享运营 | 导航/内容/对象/活动 UI、SMTP 发送、公共无输入页面、培训与报告、`export_jobs` 聚合导出、默认关闭的 AI 辅助草稿（6.3.1） | 合成公司完成无输入演练；页面扫描无输入控件/脚本/外链；发送幂等/取消/重发/暂停/撤销和备份恢复测试通过；模块关闭时菜单与 API 均不可绕过；AI 建议仅为草稿、schema 拒绝 HTML/URL/未知变量、prompt 无名单/秘密、无自动发布 |
| P3 AITM proof-only | 0180、`phishing-gateway`、签名适配器、固定上游、90 秒租约/控制流、`proof_only` 证明与统一状态机接入 | 合成 IdP 登录/MFA/重定向/资源用例通过；哨兵秘密不进入数据库/日志/事件/导出；断网 90 秒后停止新会话；旧 revision/跨主机/未声明跳转失败；急停在线上目标的实测时间有记录 |
| P4 证据与校验 | 独立 evidence worker、公钥封装/解封、每条证据可销毁 KMS key、固定只读 GET、销毁 job、remediation 待办、完整报告对比 | 私钥不出现在面板/网关/日志；错误租户材料不落库；固定端点注入测试全部失败；销毁/取消/备份恢复幂等且旧备份不能绕过 KMS 销毁；任一有效会话产生阻断“全部完成”的待办；重叠样本只显示受污染提示 |
| P5 发布硬化 | 主备接管、按 16.2 完成容量/急停基线并固化限额、故障注入、审计/保留演练、安装升级和降级演练、24 小时试点观察 | 同一主机只有一个有效网关租约；主节点失联时旧会话不迁移且新会话只在合法租约下建立；回滚不遗留有效运行包；16.2 各项指标已记录且默认限额来自实测；安全、隐私、法务、产品、运营签字后解除实验性开关 |

每一批都同时带 migration/store 单测、领域表驱动测试、至少一个真实 PostgreSQL 集成测试和一个浏览器/公共入口安全测试。没有把握证明的 AITM 协议保持“不支持”并在矩阵中明示，不能用后续批次的 TODO 掩盖，也不能先以宽松回退上线再补安全断言。

## 19. 关键取舍与最终定义

### 19.1 关键取舍

1. **一个模块、两种模式。** 共享对象、内容、投递、活动、链接、审批、事件和报告，避免数据重复和运营割裂；模式仍冻结在场景和活动上，不能原地切换。
2. **AITM 数据面隔离，但产品不拆分。** 隔离防止代理流量和秘密进入通用抓包、HAR、导出与管理会话；共享控制面保证联动和审计一致。
3. **不内嵌 Evilginx，不兼容原始 phishlet。** 自研签名适配器支持授权交集、固定上游、有限改写和撤销；代价是初始适配器数量有限。
4. **密码不落地。** 不提供查看真实密码；用不可逆证明和只读校验证明控制失效，避免把平台变成凭据库。
5. **会话证据可选、不可导出。** 既保留 Evilginx 的核心观察与校验能力，也不把 Suncrow 变成账号接管工具。
6. **不做检测规避。** 结果更可解释，也避免把演练变成规避安全控制的工具。

### 19.2 最终产品定义

完成后，Suncrow 的「钓鱼演练」是一个统一产品：

1. 管理员在一个菜单组里配置计划、收件对象、邮件、页面、培训、场景、投递和可选会话对抗网关。
2. 场景可以是意识演练，也可以是会话对抗；两者共享邮件、培训、名单和计划，并可建立变体血缘。
3. 活动向导根据场景模式显示不同检查项，但活动列表、状态机、链接、审批、通知、撤销和报告是一套。
4. 意识活动在受控页面完成识别与教育；会话对抗活动经隔离网关完成真实代理、最小证明、可选加密证据和固定只读校验。
5. 同一计划下可以并排比较两种场景的结果，并复用培训建议；不能把个人跨活动拼接成画像。
6. 任何模式切换都必须新建场景版本和活动并重新审批；任何紧急动作都能立即撤销链接和运行包。
7. 系统没有明文密码、导出令牌、任意回放、检测规避或绕过审批的路径。

这样，Evilginx 的能力不是外挂模块，也不是另一个产品，而是钓鱼演练模块中与意识演练互补、共享业务主线、只在执行面和风险分级上不同的高阶场景。
