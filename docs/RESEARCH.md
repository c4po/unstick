# 同类项目调研与对比（待审核）

> 日期：2026-12-22　　关联文档：[DESIGN.md](DESIGN.md)（草案 v0.2）
> 方法：并行阅读各项目的官方 README / 文档 / 规范页面，由我汇总。**星标、版本、状态均为调研当天页面所示；各页面内容我没有逐条二次核实。** 报告里区分了"页面事实"与"推断"，本文沿用：未写明的都属于页面事实，**（推断）** 是我的判断，**（未证实）** 是找不到文档支持。

---

## 0. 结论速览

1. **有相似项目，但没有一个同时满足你的全部诉求。** 最接近的是 Happy（手机端控制 Claude Code/Codex）、Omnara（通用 `ask_question` + 审批 API）、agentbell（CLI 通用 `ask`）。没有一个支持 Apple Watch / AirPods，没有一个做"答案由设备签名、agent 端验签"，也没有一个以"通用的多类型决策接口 + 动作哈希绑定"为核心。
2. **这个赛道很不稳定，值得警惕。** HumanLayer 的托管服务已于 2026-12-04 关闭（被 Factory 收购）；LangGraph Agent Inbox 仓库于 2026-09-20 归档；Omnara 与 Happy 都在往"团队/托管工作区平台"转向。**教训：不要依赖第三方托管服务，自建、自托管、零外部依赖的方向是对的；同时要保持范围小，避免做成又一个"平台"。**
3. **设计整体方向被印证**（hook 优先、超时拒绝、先到先得、一次性回答、动作绑定、可撤销授权），**但调研推翻或修正了 4 个假设**，其中 2 个会影响里程碑：
   - **ntfy 在 iOS 上是否支持操作按钮，我找不到官方依据**（原型的过渡通道押在这上面）；Pushcut 明确支持从 Watch 执行 Web 请求，更可靠。
   - **Watch 上点击镜像通知的按钮，动作实际在 iPhone 上执行**（Apple 文档）→ iPhone 不在身边就失效，独立 Watch App 不该推到最后。
   - **MCP 规范禁止通过表单索取密码/密钥/令牌**，我设计里的 `text.secret`（OTP）要重新评估。
   - **Siri 朗读时间敏感通知有官方依据；但语音回复仅限支持回复的 App**（如信息），第三方审批 App 的语音回复多半不可用 → 以 App Intents 为主路径。
4. **从调研得到 20 条可借鉴改动**（第 5 节），多数是小改动；最值得采纳的 5 条：
   ① `declined`（明确拒绝）与 `dismissed`（先不答）分开（MCP）；② 把 `choice`/`text` 的 schema 对齐 MCP elicitation 的 JSON Schema 子集（可顺带把 hub 变成"elicitation 接收端"）；③ 短绑定码（CIBA `binding_message`）；④ 用 `seq` 游标增量同步 + "推送只是提示，以服务端为准"（Happy/Omnara）；⑤ 通知上的"再给 5 分钟"和一键拒绝原因预设（Permit）。
5. **自建 vs 采用：建议继续自建，但要对"只想在手机上批准 Claude/Codex"这一子需求诚实**——Happy 今天就能满足，成本更低（第 6 节）。

---

## 1. 调研对象总览

| 类别 | 项目 | 许可 / 规模 | 当前状态（调研时） | 与你的需求重合 |
|---|---|---|---|---|
| **手机端 agent 客户端** | [Happy](https://github.com/slopus/happy) | MIT，约 25.2k★ | 活跃（App 版本 2026.12.6，要求 iOS 26）；转向团队工作区 | 手机审批 Claude/Codex、E2E 加密、可自托管 |
| | [Omnara](https://github.com/omnara-ai/omnara) | Apache-2.0，约 3.5k★ | 已从"Claude Code 包装器"转向"托管 agent 平台" | 通用 `ask_question` / 审批 API、可自托管 |
| **通用 HITL SDK/API** | [HumanLayer](https://github.com/humanlayer/humanlayer) | Apache-2.0，约 13.1k★ | **托管服务 2026-12-04 关闭**；仓库转为编码 agent 工作区，原审批 SDK 基本无人维护 | 原始概念最接近（通用 agent→人），已死 |
| | [agentbell](https://pypi.org/project/agentbell/) | PyPI 包（v1.8.0） | 活跃的小项目 | CLI `ask`（退出码 0/1/2/3）、ntfy+Telegram 先答先得 |
| **hook + ntfy 小工具** | [claude-remote-approver](https://github.com/yuuichieguchi/claude-remote-approver)、[claude-push](https://github.com/coa00/claude-push)、[claude-ntfy-hook](https://adrian-gomez.github.io/claude-ntfy-hook/) | 个人项目 | 各自零散 | 与我的原型思路一致：PermissionRequest hook + ntfy |
| **框架内 HITL** | LangChain [Human-in-the-loop](https://docs.langchain.com/oss/python/langchain/human-in-the-loop)、LangGraph [Agent Inbox](https://github.com/langchain-ai/agent-inbox) | 开源 | Agent Inbox **已归档（2026-09-20）** | 决策词汇表很成熟；无推送、无过期 |
| **协议 / 标准** | MCP [elicitation](https://modelcontextprotocol.io/specification/latest/client/elicitation) | 开放规范 | 演进中（最新版已改为 `InputRequiredResult` 重试模型，并有 Tasks 扩展） | 表单式提问、accept/decline/cancel |
| | [CIBA](https://openid.net/specs/openid-client-initiated-backchannel-authentication-core-1_0.html) + [RAR](https://datatracker.ietf.org/doc/html/draft-ietf-oauth-rar)（[Auth0 异步授权](https://auth0.com/ai/docs/intro/asynchronous-authorization)） | OpenID 标准 / IETF | 稳定 | "agent 请求 → 人在另一台设备上批准"的标准流程 |
| **企业网关** | [TrueFoundry](https://www.truefoundry.com/docs/ai-gateway/mcp/mcp-tool-approval)、[Permit.io](https://docs.permit.io/permit-mcp-gateway/human-in-the-loop)、[WorkOS Airlock](https://workos.com/blog/ai-agent-approval-policies-airlock)（早期访问） | 商业产品 | 在售 | 策略、授权窗口、超时、审计 |
| **传输层** | ntfy、[Pushcut](https://pushcut.io/help/json)、商业的 [Pushary](https://pushary.com/ar/claude-code-notifications)（双向审批约 $9.99/月） | — | — | 只做推送，不管决策语义 |

> 另有 Anthropic 官方的 Remote Control 等手机端能力：第二手资料称其权限提示仍只能在本地处理，且来源可能过时（**未证实**），M0 需要在你的版本上实测，因为这直接决定官方功能会不会吃掉这个需求。

## 2. 能力对比（只列与你最相关的 4 个项目 + 本设计）

图例：✅ 文档明确支持　◐ 部分/有限　— 我没找到文档依据（不等于不支持）　计划 = 设计中、未实现

| 能力 | Happy | Omnara | agentbell | hook+ntfy 小工具 | **Approval Hub（设计）** |
|---|---|---|---|---|---|
| 面向任意 agent 的通用接口 | ❌ 包装 Claude/Codex/Grok 的 CLI | ✅ MCP + REST API | ✅ CLI / MCP / webhook | ❌ 只服务 Claude hook | 计划 ✅（hook/MCP/CLI/HTTP） |
| 审批之外的决策（选择/文本） | ◐ 有"回答 agent 提问"，细节未证实 | ✅ `ask_question`：选项 + 多选 + 自动"其他"自由文本 | ◐ 文本回复（有新鲜度与歧义检查） | ◐ 个别工具把选项拆成多条通知 | 计划 ✅ |
| 决策绑定到具体动作（哈希）、单次有效 | — | ◐ 先到先得 + 409，无哈希 | ◐ 回复绑定问题 ID | ❌ 请求 ID 为时间戳-PID，可被伪造 | 计划 ✅ |
| hub 不可信（设备签名 + agent 验签） | ◐ 内容 E2E 加密，设备密钥对认证；非"签答案" | — 未见 E2E | — | ❌ 主题名即凭据 | 计划 ✅（M4） |
| 内容对服务端保密 | ✅ E2E（元数据明文：会话 ID、时间戳、推送令牌等） | ❌ 数据存平台，文档称 E2E 尚未提供 | — | ❌ 公共 ntfy 能看到命令与路径 | 计划：最小载荷（推送侧）；服务端明文（见第 7 节问题） |
| Apple Watch | ❌ App Store 兼容性无 watchOS | — | — | —（依赖 ntfy App） | 计划 ✅（镜像；M6 独立 App） |
| AirPods / Siri | ❌（语音走 ElevenLabs，且会把待批准的工具名与参数发给第三方） | — | — | — | 计划 ✅（App Intents） |
| 授权范围（本会话不再问等） | ✅ `approved_for_session` | ◐ 工具级 `always_ask` | — | ◐ "Always"直接写入 settings 规则 | 计划 ✅（受限、可撤销） |
| 超时 / 提醒 / 升级 | — 未记录超时 | — 未记录超时 | ◐ 超时 + 多通道 | ◐ 超时后回退本地提示 | 计划 ✅ |
| 自托管 | ✅ 单个 Docker 容器 | ✅ docker compose（较重） | ✅（自建 ntfy） | ✅ | ✅ |
| 一句话定位 | 手机遥控 Claude/Codex 会话 | 托管 agent 平台 | 个人"叫我一声"工具 | 一个脚本 | 通用决策接口 + 手腕优先 |

---

## 3. 各项目的要点（事实 / 推断）

### 3.1 Happy — 最成熟的"手机端 Claude/Codex"
- **事实**：MIT，单容器可自托管（PGlite，Postgres/Redis/S3 可选）；组成：CLI（`happy claude` / `happy codex` 包装官方工具）、server（加密同步中继）、iOS/Android 原生 App、`happy-push-server`（Cloudflare Worker，经 APNs/FCM 推送，取代 Expo 推送）。传输：Socket.IO（`/v1/updates`），握手区分 `user-scoped` / `session-scoped` / `machine-scoped`。加密：旧版 `tweetnacl.secretbox`，新版会话密钥 AES-256-GCM（密钥用 `tweetnacl.box` 封装）；加密字段含 metadata、agentState、消息、daemonState；明文字段含消息/会话/设备 ID、时间戳、推送令牌。QR 码配对。权限状态存于 agentState：`requests{id: tool, arguments, createdAt}` 与 `completedRequests`，决策值 `approved | approved_for_session | denied | abort`。
- **局限**：无 watchOS；没有找到超时语义的文档；README 与隐私文档对推送通道的描述互相矛盾（自家 push-server vs Expo）；评论提到频繁破坏性变更、Codex 权限按钮曾无响应；语音功能会把待批准请求（含工具名和参数）送到 ElevenLabs，在 E2E 之外。
- **可借鉴**：`expectedVersion` 乐观并发、每用户 `seq` 单调序号 + 断线重放；`approved_for_session`；QR 配对；一个轻量 push worker。
- **需避免**：元数据明文泄露工具与会话活动；语音通道绕过加密。
- **（推断）** 它用 Agent SDK 驱动 Claude，而不是 hook；因此**只覆盖通过 `happy` 启动的会话**，与"任意 agent / 任意启动方式"的目标不同。

### 3.2 Omnara — 最接近的"通用提问 API"
- **事实**：Apache-2.0；README 称"开源托管 agent 平台"，`omnarad` 守护进程**主动外连**（无需入站端口）；MCP 服务器 + OAuth；`ask_question` 工具：`questions[]`，每项含 `prompt`、`options[{label}]`、可选 `multiple`；自由文本是自动追加的 **Other** 选项；`always_ask` 工具产生 `permission` 交互（Allow=0，Deny=1，Deny 可带理由）；回答接口 `POST …/interactions/{id}/resolve`，体为 `{"answers":[{"option_indices":[0],"text":"..."}]}`；**先写入者胜出，冲突返回 409**；工作被取代时交互自动取消；文档建议每隔几分钟**对账**，因为事件流提示不足以保证不丢。
- **局限**：重（Postgres/Redis/worker）；开源文档里没有推送/APNs 说明，也没有 Watch/AirPods；Compose 开发配置使用内置加密密钥；未见 E2E。
- **可借鉴**：`ask_question` 的形状（选项 + 多选 + 自由文本兜底）；Deny 附理由；`context` 键值对展示；先答先得 + 409；supersede 即取消；**事件流只是提示，必须对账**。
- **需避免**：把产品做成平台；把"消费级推送"作为卖点却没有文档支撑。

### 3.3 HumanLayer — 原始概念，已停摆
- **事实**：站点声明托管服务因被 Factory 收购已关闭（2026-12-04），数据年底前删除；维护者"不再全职开发"；仓库 README 现在是"多人协作编码 agent 工作区"，不再提 `require_approval` / `human_as_tool`。我没能读到旧 SDK 的数据模型与字段。
- **可借鉴**：装饰器/工具包装式接入；多通道（Slack/SMS/邮件）+ 审批队列/升级的产品框架。
- **教训**：别依赖托管服务；自托管参考实现依赖 AWS/Pulumi，"不是受支持的安装方式"。

### 3.4 hook + ntfy 小工具与 agentbell — 实战坑的宝库
- **事实**：
  - 都用 `PermissionRequest` hook；出错或超时**不输出** → 回退本地终端提示（claude-push 90s、claude-ntfy-hook 30s、claude-remote-approver 120s）。其中一个工具输出 `{"behavior":"ask"}`，而我读到的官方文档只列了 `allow`/`deny`，**不要照抄 `ask`**。
  - **安全**：ntfy 主题名就是唯一凭据；公共 ntfy.sh 能看到命令与路径；claude-remote-approver 的 Basic Auth 凭据会随操作按钮回调暴露给所有订阅者；claude-push 用时间戳-PID 做请求 ID，可被猜测伪造；没有签名/nonce/过期（agentbell 对文本回复有 30 秒新鲜度规则除外）。
  - **"Always"一键**会把规则写进 `permissions.allow`（如 `Bash(git push *)`）→ 一次误触变成永久放行。
  - hook 超时必须大于内部等待时间；等待会阻塞会话；会话必须在安装后重启才带上 hook；Claude Code 官方 Channels 据一篇文章称**不能**从手机批准权限（**日期较早，可能过时**）。
  - agentbell：`agentbell ask` 退出码 0 批准 / 1 拒绝 / 2 超时 / 3 错误（**与我原型的退出码完全一致**）；ntfy 与 Telegram **同时发，先答者胜**；回复绑定问题 ID，**歧义回复拒绝**；5 秒内相同推送去重；**安静时段不挂起审批**；操作按钮使用**只发布**令牌。
- **（推断）** 用 `PreToolUse` 做确定性的允许/拒绝策略，只把"中间地带"交给 `PermissionRequest` 与人，可大幅减少打扰。

### 3.4b Pushcut / ntfy — 传输层
- Pushcut 官方帮助页称：Apple Watch 上不支持打开 Safari/快捷指令/其他 App，但**服务器操作、Web 请求、HomeKit 场景可在手腕上直接执行**；免费版有限制（据 App Store 页：每条通知 1 个操作等）。
- ntfy 的 iOS App 是否支持 `http` 操作按钮：**我没有找到官方文档依据**（只有一篇非官方文章、且它自己也说文档没有 iOS 说明）。→ 我原型里 ntfy 过渡通道的 iOS 可用性**未证实**。

### 3.5 LangChain HITL / Agent Inbox — 决策词汇表
- **事实**：LangChain 四种决策 `approve | edit | reject | respond`；`reject` 带消息、工具不执行、模型收到错误；`respond` 把人的文本当作工具的成功返回，**文档警告不要用 respond 来拒绝有副作用的工具**；`edit` 返回 `{type:"edit", edited_action:{name,args}}`。每个工具配置 `allowed_decisions`、`description`、`when`（按参数决定是否拦截；谓词在恢复时会重算，必须确定性）。批量模式按顺序对应决策，另有 per-call 模式按 interrupt ID 对应。回答在写入前用 `response_schema` 校验。Agent Inbox：`HumanInterrupt{action_request, config{allow_ignore,allow_respond,allow_edit,allow_accept}, description}`，响应 `{type: accept|edit|response|ignore, args}`；**仓库已归档**；待办状态存在 LangGraph 部署里，没有推送、没有过期。
- **可借鉴**：每个请求携带 `allowed_decisions`（界面只显示合法按钮）；`reject`（带反馈）与 `respond`（替换工具结果）严格分开；多决策按**稳定 ID** 而不是位置对应；**写入前校验**；给人的回答打标记，界面能区分；`when` 谓词必须确定性。

### 3.6 MCP elicitation — 提问的"形状"
- **事实**：最新版（2026-07-28）elicitation 不再是独立的服务器请求，而是放进 `InputRequiredResult.inputRequests`，客户端处理后**重试原调用**并带 `inputResponses`（官方称这是破坏性变更）；另有 Tasks 扩展（状态 `working | input_required | completed | failed | cancelled`，含 `taskId`、`ttlMs`、`pollIntervalMs`）。表单 schema 只允许**扁平对象 + 基本类型**：string（`minLength/maxLength/format/default`；2025-11-25 版另有 `pattern`）、number/integer（`minimum/maximum`）、boolean、单选枚举（`enum` 或 `oneOf[{const,title}]`）、多选数组（`minItems/maxItems`、`anyOf[{const,title}]`）。响应 `{action: accept|decline|cancel, content?}`：accept = 明确同意并提交；**decline = 明确拒绝；cancel = 未做选择就关闭**。**服务器不得通过表单索取密码、API 密钥、令牌、支付凭据**，这类须走 URL 模式；客户端必须显示是谁在问、提供明确的 decline/cancel、让用户提交前可审阅修改；`requestState` 要当作"攻击者可控"，需完整性保护，建议含主体、短 TTL、请求摘要，并可强制单次使用。
- **它没规定的（正是我们要补的）**：动作摘要绑定与签名、设备外推送/提醒/升级/送达保证、过期与 SLA、审批人身份、审计与不可否认、单次使用与幂等、富载荷。

### 3.7 CIBA + RAR（Auth0 异步授权）— 成熟的标准流程
- **事实**：请求参数含 `binding_message`（应简短、纯文本，Auth0 限 64 字符、字符集受限，"让用户能可靠分辨两台设备上是同一件事"）、`user_code`（用户知道的秘密，防止对已知用户的骚扰请求）、`requested_expiry`；响应 `auth_req_id`（不透明、至少 128 位熵）、`expires_in`、`interval`；轮询错误 `authorization_pending` / `slow_down`（间隔至少 +5 秒）/ `access_denied` / `expired_token`；**同一 `auth_req_id` 不得重叠轮询**；三种投递：poll / ping / push。RAR `authorization_details`：对象数组，必填 `type`，常见 `actions`、`locations`、`identifier`…；**用户可以只授权子集**。Auth0：仅当 `requested_expiry ≤ 300` 才用推送；每用户每分钟最多 5 个请求；明确警告**审批疲劳**（"每个小动作都推送，用户会不看就批"）。**只有批准/拒绝/过期，没有多选决策。**
- **可借鉴**：`binding_message` 的思路（见第 5 节 A13）、`interval`/`slow_down`、不重叠轮询、≥128 位的请求 ID、`user_code` 式的 PIN。

### 3.8 企业网关（TrueFoundry / Permit.io / WorkOS Airlock）— 策略与授权语义
- **事实**：TrueFoundry：按 MCP 服务器 + 工具名匹配（**不看参数**），`approval_scope`：`named | destructive | all`，授权窗口 `validity_mode`：次数制（`count: 1`）或时间制（`duration_in_minutes`），多策略重叠取**最严**；重复的 pending 请求复用同一个，不再发通知；**非阻塞**：返回成功结果但带 `_meta.approval_status: "pending"` 与 `approval_request_id`，客户端稍后重试同一调用。Permit：固定顺序（权限 → 规则 → Guardian → 至多一个审批请求）；**超时一律拒绝，绝不批准**，默认 5 分钟，最后 60 秒可"+5 分钟"，总计上限 1 小时；每个宿主待办上限 50；个人决策要求**近期登录（默认 15 分钟）**，已登记 passkey 则每次决策都要；拒绝预设理由（"范围不对 / 参数可疑 / 环境错误"）会回传给 agent；撤销审批人对某 agent 的批准会取消其排队中的调用；其"本人可批准自己 agent 写操作"的模式没有看到自批防护——**是缺口**。WorkOS Airlock（早期访问、无公开 schema）：批准必须匹配同一用户 + 意图 + 具体请求，且"仍有效、未被使用"。
- **可借鉴**：见第 5 节 C1、A14、A15、B15、B16。

---

## 4. 调研印证了设计的哪些部分

| 设计点 | 印证来源 |
|---|---|
| hook 优先（可信来源）、MCP/API 标"自述" | ntfy 类工具都用 `PermissionRequest`；Happy 用包装器只覆盖自己启动的会话 |
| 超时一律拒绝、绝不批准 | Permit："A timeout always rejects"；CIBA `expired_token` |
| 先到先得 + 409 | Omnara、agentbell |
| 退出码约定 0/1/2/3 | agentbell 完全一致 |
| 请求单次有效、动作绑定 | Airlock "valid and unused"；CIBA `auth_req_id` + RAR |
| 授权要有范围与时限，不能"Always" | TrueFoundry 次数/时间窗；ntfy 类"Always"写规则被视为风险 |
| 重复 pending 去重 | TrueFoundry |
| 不要信任推送通道本身 | ntfy 主题即凭据的教训；Happy 的 E2E |
| agent 出站连接（不开入站端口） | Omnara 的 `omnarad` |
| 签名链接代替"主题名即密钥" | 小工具们的安全短板 |

## 5. 建议的设计变更（待你审核，批准后合入 DESIGN v0.3）

编号沿用 DESIGN 的 A–E 分类；"新"表示新增条目。

| # | 来源 | 变更 | 影响 |
|---|---|---|---|
| 1 | MCP | 区分 **`declined`（明确拒绝）** 与 **`dismissed`/`deferred`（先不答、稍后）**。通知与 App 提供"稍后"；agent 收到后可改期重问或回退本地提示 | 新 C11；状态/答案模型；hook 映射 |
| 2 | MCP | `choice`/`text` 的 schema 对齐 MCP elicitation 的 JSON Schema 子集（`enum`/`oneOf{const,title}`、多选 `minItems/maxItems`、字符串 `min/maxLength/format/pattern/default`）；**hub 可作为 elicitation 接收端**，把 MCP 服务器的表单请求转发给手机 | 新 C12；M3 |
| 3 | MCP | **重新评估 A12 `text.secret`**：MCP 规定表单不得索取密码/密钥/令牌。我们的答案会进入 agent（可能进模型上下文），风险同类。建议：默认不支持经由模型可见路径的 secret 文本；仅允许"由 harness/工具层消费、不进入模型上下文"的场景，或改走 URL/带外模式 | 修改 A12；M3 |
| 4 | LangChain | 每个 Ask 带 **`allowed_decisions`**（已由 options 表达，明确写成规则）；**`deny+comment`（反馈）≠ `respond`（替换工具结果）**：对有副作用的动作不提供 respond | C2 补充 |
| 5 | LangChain | 多决策按**稳定 ID**对应；**写入前按 schema 校验**；人类答案带 `human` 标记 | C5/C7 补充 |
| 6 | Permit | 通知与 App 提供**拒绝原因预设**（范围不对 / 参数可疑 / 环境错误 / 稍后再说），Watch 上一键、回传给 agent | 新 B15；M2 |
| 7 | Permit | 最后 60 秒提供**"再给 5 分钟"**，累计上限 1 小时 | 新 B16；M2 |
| 8 | Permit | **撤销 agent 令牌或设备 → 自动取消其排队中的 Ask**；lockdown 时批量拒绝 | A7/B5 补充 |
| 9 | Permit | 每 agent **待办上限 50**，并给出明确数字；"全部批准/全部拒绝"仅限 low | A6/A8 补充 |
| 10 | CIBA | **短绑定码**（如 `K7`）：同时显示在 agent 终端（Codex `statusMessage`、hook 的 stderr）与手机通知，便于并发请求时确认"我批的是这一个"；也能抵抗"推送疲劳"式的误批 | 新 A13；M1/M2 |
| 11 | CIBA | 长轮询 **一个 Ask 同时只允许一个等待者**（再来的取代旧的或返回 409）；非长轮询客户端用 `interval` + `slow_down` | 新 A14；M1 |
| 12 | CIBA | **Ask ID 熵至少 128 位**（我的原型是 64 位随机数，需修正） | M1 |
| 13 | TrueFoundry/Airlock | 每个响应都带明确 `status`，**"pending"永远不会被误读为结果**；MCP 工具提供 `mode: async`（返回 pending + 稍后用同一 ID 取回） | 新 A15；M3 |
| 14 | TrueFoundry | 授权（grant）的键用**参数哈希**而非仅工具名；多规则重叠取**最严**；"拒绝本次"与"禁用该工具"分开 | C1 补充 |
| 15 | Happy | App 同步用**单调 `seq` 游标** + 乐观并发 `expected_version`，断线/离线后增量追赶 | 新 D13；M2 |
| 16 | Omnara | 原则 **P8：推送只是提示，不是事实**——App 启动/回前台/定时都向服务端对账 | 新 P8；B7/D1 |
| 17 | ntfy 类工具 | **Always/本会话允许**不得静默写入 harness 规则：必须显示将要写入的确切规则；高风险永不允许；中风险需生物识别；范围仅限精确哈希或收窄模式 | C1 加固 |
| 18 | agentbell | **多通道同时投递，先答者胜**，回复绑定 Ask ID，歧义文本回复拒绝；5 秒窗口去重 | B9/C8 补充 |
| 19 | ntfy 类 + Happy | 用 **`PreToolUse` 做确定性的硬拒绝/硬允许**，只有"中间地带"才打扰人；hub 侧也维护最小硬拒绝规则 | 6.1 补充；减少疲劳 |
| 20 | Apple 文档 | 平台约束写入设计：①镜像到 Watch 的通知，按钮动作**在 iPhone 上执行** ②横幅只显示**前两个**操作，其余在长按展开 ③iPhone 与 Watch 的操作集合必须相同 ④Siri 朗读时间敏感通知有官方依据，但语音回复仅限支持回复的 App | B1/5.1/5.2/5.4；M0 |

### 5.1 被调研推翻或需重新验证的假设

| 假设 | 调研结果 | 处理 |
|---|---|---|
| ntfy 的 iOS App 能显示并执行 `http` 操作按钮 | 没找到官方依据（**未证实**） | M0 先在真机验证；**备选 Pushcut**（有官方说明可从 Watch 执行 Web 请求）；M1 的"过渡通道"验收以验证结果为准 |
| Watch 上点按钮就能独立完成决策 | 镜像通知的后台动作在 iPhone 上执行；Watch 单独在线而 iPhone 不可达就失效 | 独立 Watch App（含自己的 APNs 注册）从 M6 **提前评估**；设计里补"iPhone 不可达"的专门降级 |
| `text.secret` 可用来传 OTP | MCP 规范明确反对经表单索取凭据 | 见变更 #3 |
| Siri 可语音回复第三方审批通知 | Apple 支持页：回复仅限支持回复的 App；朗读时间敏感通知是有的（需佩戴耳机且设备锁屏） | 以 App Intents 为主路径；头部手势回复仍待 M0 |
| 通知可带 4 个按钮 | 横幅只显示前两个；Watch 长看显示全部；Apple 未公布 watchOS 的操作数上限 | 按钮顺序规则：批准/拒绝在前；选项多时引导到 App |
| 动态选项标签靠 NSE 改 category | 论坛只有提问、无确认答案 | 保持 M0 验证项 |

---

## 6. 自建 vs 采用

| 方案 | 能满足 | 缺口 | 成本 / 风险 |
|---|---|---|---|
| **直接用 Happy** | 手机批准 Claude/Codex、E2E、可自托管、能看会话/diff | 无 Watch/AirPods；只覆盖 `happy` 启动的会话；只服务这两类 agent；要求 iOS 26；项目转向团队工作区，变动频繁 | 最低成本，**今天就能用** |
| **hook + ntfy 小工具** | 最小可用的手机批准 | 安全弱（主题即凭据）、仅二元决策、iOS 按钮支持未证实 | 低 |
| **Omnara 自托管** | 通用 `ask_question`、审批、事件流 | 重；推送与移动端开源部分没有文档；无 Watch | 中，且平台范围远大于需求 |
| **Pushary 等商业服务** | 双向审批、省事 | 付费、闭源、内容经第三方 | 低成本，隐私与可控性弱 |
| **自建 Approval Hub（本设计）** | 通用多类型决策、手腕/语音优先、动作绑定、设备签名、完全自控 | 开发与维护成本（约 5–6 周全量） | 最高，但差异化明确 |

**建议**：继续自建，因为你要的"任意 agent + Watch/AirPods + 多类型决策 + 可审计的签名答案"没有现成方案。**但有两个务实的收缩选项请你考虑**：
- **选项 A（最小范围）**：只做 M0 + M1 + M2（审批 + 选择，Claude/Codex hook，iPhone/Watch 镜像），把 E2E、L2、Siri、Watch App 推迟。
- **选项 B（保险）**：先装 Happy 满足"出门在外批准 Claude/Codex"的刚需，同时推进本项目；等 Hub 的 Watch 体验上线再切换。两者不冲突。

---

## 7. 新增待决问题

| # | 问题 | 背景 | 我的建议 |
|---|---|---|---|
| 11 | **内容是否对服务端也保密（E2E）？** | Happy 做了 E2E，但元数据仍明文；我们的服务端目前要读内容来做风险分类与脱敏 | 先不做 E2E 内容加密（保留服务端风险下限，这对防注入更重要）；M4 用"最小载荷 + 设备签名"覆盖主要风险；将来可改为"客户端分类 + 密文中继" |
| 12 | **是否纳入 MCP elicitation 接收端？** | 能把任意 MCP 服务器的表单提问转到手机 | M3 之后评估，取决于 Claude Code/Codex 是否把 elicitation 暴露给 hook |
| 13 | **采用选项 A 还是完整路线？是否同时装 Happy 作保险（选项 B）？** | 见第 6 节 | 你定 |
| 14 | **绑定码是否强制显示在终端？** | 需要 agent 侧有可见位置（Codex `statusMessage` 可行，Claude 不确定） | 能显示就显示，不能就只在手机上显示 |

---

## 8. 主要来源

- Happy：[仓库](https://github.com/slopus/happy)、[encryption.md](https://github.com/slopus/happy/blob/main/docs/encryption.md)、[protocol.md](https://github.com/slopus/happy/blob/main/docs/protocol.md)、[permission-resolution.md](https://github.com/slopus/happy/blob/main/docs/permission-resolution.md)、[PRIVACY.md](https://github.com/slopus/happy/blob/main/PRIVACY.md)、[App Store](https://apps.apple.com/app/id6748571505)
- Omnara：[仓库](https://github.com/omnara-ai/omnara)、[内置工具](https://docs.omnara.com/tools/built-in)、[权限](https://docs.omnara.com/tools/permissions)
- HumanLayer：[仓库](https://github.com/humanlayer/humanlayer)、[关停公告](https://humanlayer.dev/shutdown)、[加入 Factory](https://humanlayer.dev/blog/humanlayer-joins-factory)
- hook 工具：[claude-remote-approver](https://github.com/yuuichieguchi/claude-remote-approver)、[claude-push](https://github.com/coa00/claude-push)、[claude-ntfy-hook](https://adrian-gomez.github.io/claude-ntfy-hook/)、[agentbell](https://pypi.org/project/agentbell/)、[Channels 文章](https://dev.to/yurukusa/claude-code-channels-cant-approve-permissions-from-your-phone-heres-what-can-5gb3)
- 框架：[LangChain HITL](https://docs.langchain.com/oss/python/langchain/human-in-the-loop)、[Agent Inbox](https://github.com/langchain-ai/agent-inbox)
- 规范：[MCP elicitation](https://modelcontextprotocol.io/specification/latest/client/elicitation)、[CIBA Core 1.0](https://openid.net/specs/openid-client-initiated-backchannel-authentication-core-1_0.html)、[OAuth RAR](https://datatracker.ietf.org/doc/html/draft-ietf-oauth-rar)、[Auth0 异步授权](https://auth0.com/ai/docs/intro/asynchronous-authorization)、[Auth0：安全的 HITL](https://auth0.com/blog/secure-human-in-the-loop-interactions-for-ai-agents)
- 网关：[TrueFoundry](https://www.truefoundry.com/docs/ai-gateway/mcp/mcp-tool-approval)、[Permit.io](https://docs.permit.io/permit-mcp-gateway/human-in-the-loop)、[WorkOS Airlock](https://workos.com/blog/ai-agent-approval-policies-airlock)
- Apple：[Announce Notifications](https://support.apple.com/102536)、[watchOS 通知操作](https://developer.apple.com/documentation/watchos-apps/adding-actions-to-notifications-on-watchos)、[声明可操作通知类型](https://developer.apple.com/documentation/usernotifications/declaring-your-actionable-notification-types)、[动态操作论坛帖](https://developer.apple.com/forums/thread/777246)；[Pushcut](https://pushcut.io/help/json)、[Pushary](https://pushary.com/ar/claude-code-notifications)

**可信度说明**：调研由并行子任务读取页面后汇总，我没有独立重新打开每个页面；Happy 隐私文档与 README 在推送通道上互相矛盾、Omnara 的 OpenAPI 只读了开头部分、HumanLayer 旧 SDK 的字段没读到、Apple 的若干行为只有论坛提问而无确认，均已在文中标注。**上述任何一条在进入 M0 前都应当视为待验证。**
