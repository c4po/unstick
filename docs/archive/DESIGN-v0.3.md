# Approval Hub — 设计与执行计划（待审核）

> 状态：**草案 v0.3，等待你的审核，审核通过前不进入开发。**
> 日期：2026-12-22
> 标记：⚠️待验证 = 依赖 Apple/agent 的行为，我没有在你的设备上实测过，M0 会逐条验证，不要当作已确认的事实。
> 关联：[RESEARCH.md](RESEARCH.md)（同类项目调研与对比）

## 0. 变更记录

**v0.3（2026-12-22）**：合入调研得出的 20 条变更，并新增第 6 节"接入架构：Web 服务 vs MCP"。edge case 由 55 条增至 66 条：新增 11 条（A13–A18、B15、B16、C11、C12、D13），修订 11 条（A6、A7、A8、A12、B1、B9、C1、C2、C5、C7、C8），文中以 ★ 标注。

| 调研变更 # | 内容 | 落点 |
|---|---|---|
| 1 | `decline`（明确拒绝）与 `defer`（先不答）分开 | 3.3、3.4、C11 |
| 2 | `choice`/`text` 对齐 MCP elicitation 的 JSON Schema 子集 | 3.6、C12 |
| 3 | 重新评估 `text.secret` | A12 |
| 4–5 | `allowed_decisions`；`deny+comment` ≠ `respond`；稳定 ID、写入前校验、人类标记 | 3.5、C2、C5、C7 |
| 6 | 拒绝原因预设 | B15 |
| 7 | "再给 5 分钟" | B16 |
| 8–9 | 撤销即取消排队；待办上限 50 | A6、A7、A8 |
| 10 | 短绑定码 | A13 |
| 11–12 | 单一等待者 + `interval/slow_down`；ID ≥128 位 | 4、A14 |
| 13 | 显式 `status`、`mode: async` | A15 |
| 14、17 | 授权键用哈希、取最严、显示确切规则、不静默写规则 | C1 |
| 15–16 | `seq` 游标 + `expected_version`；推送只是提示（P8） | 2、4、D13 |
| 18 | 多通道先答者胜、回复绑定 Ask ID、5 秒去重 | B9、C8 |
| 19 | `PreToolUse` 做硬规则，`PermissionRequest` 只管中间地带 | 6.4 |
| 20 | Apple 平台约束写入设计 | 5.1–5.4、B1 |
| 新 | Web vs MCP 分析、MCP 适配器设计、递归审批等 | 第 6 节、A16–A18 |

---

## 1. 目标与非目标

**目标**

1. 一个**通用**的"人在回路"接口：任何 agent（Claude Code、Codex、脚本、CI、自研 agent）都能向你**提问**并**拿到结构化答案**。问题不止批准/拒绝，还包括单选/多选、自由文本、单向通知。
2. 提问送达你最近的设备：iPhone → Apple Watch，AirPods 做语音提示与语音回答；答案在秒级回到 agent。
3. **安全第一**：答案不可伪造、不可重放、绑定到具体动作；任何故障下 agent 都得到明确结果，不会卡死，也不会"默认放行"。
4. 部署在云端，对 agent 是私有接口。

**非目标（v1 不做）**：多用户/团队审批流、多级审批、替代 agent 自带的沙箱与权限系统、通用聊天、会话遥控与 diff 浏览（那是 Happy/Omnara 的方向，见调研）。

## 2. 设计原则

| # | 原则 | 含义 |
|---|---|---|
| P1 | 提问通用，来源可信度分级 | 同一个 Ask 模型，但标注来源：`hook`（harness 生成，可信）/ `mcp`、`api`（agent 自述，不可信，界面明显标记） |
| P2 | 失败时往安全方向 | 超时、hub 不可达、答案不明 → 绝不等同于"批准" |
| P3 | 所见即所签 | 你看到的内容、你签名的内容、agent 实际执行的内容，必须是同一份（哈希绑定） |
| P4 | 风险决定交互强度 | 低风险一键；高风险必须进 App、看全文、生物识别、长按确认 |
| P5 | hub 是"不可信中继"（目标形态） | 手机用设备密钥签名，agent 端验签；hub 被攻破也只能拒绝，不能伪造批准 |
| P6 | 每个请求单次有效 | 不复用旧批准；"以后都允许"只能走显式、有限期、可撤销的授权（grant） |
| P7 | 可观测、可审计、可一键冻结 | 有 lockdown 开关 |
| P8 | **推送只是提示，不是事实** | App 启动、回前台、定时都向服务端对账；以服务端状态为准（Happy/Omnara 的经验） |
| P9 | **适配器保持很薄** | 所有能力先存在于 HTTP API；CLI、MCP、SDK 只是它的薄封装，不放业务逻辑 |

---

## 3. 核心模型：Ask 与 Answer

### 3.1 Ask 类型

| type | 用途 | 默认选项 | 答案 |
|---|---|---|---|
| `approval` | 对**一个具体动作**授权（绑定 `action` 与哈希） | `allow` / `deny` | `action` + `option_id` + 可选 `comment/reason` |
| `choice` | 从 N 个选项中选（单选/多选） | agent 提供（2–10 个） | `option_ids[]` + 可选 `comment` |
| `text` | 自由文本（听写/键盘），可带校验 | 无 | `text` |
| `notify` | 单向通知，可要求"已读" | `ack`（可选） | 可选 ack |
| `form`（v2 预留） | 多字段结构化表单 | | |

### 3.2 Option 字段

```
id          机器可读，agent 用
label       ≤ 12 字（Watch 友好）
description ≤ 120 字，可选
effect      仅 approval：allow | deny
scope       仅 allow：once（默认）| session   （session = "本次会话不再询问"）
stop        仅 deny：true = 要求 agent 停止当前任务（Claude Code 映射为 interrupt）
style       primary | neutral | destructive
auth        none | unlock | biometric | app_only   ← hub 按风险给出下限，agent 只能调高不能调低
```

**系统内置的回答方式**（所有 Ask 都有，不占 agent 的选项名额）：`defer`（稍后）、拒绝原因预设（`scope` 范围不对 / `args` 参数可疑 / `env` 环境错误）、`extend`（再给 5 分钟，见 B16）。

### 3.3 状态机与答案动作

```
                 ┌─ answered      人回答了（含 late 标记）
   pending ──────┼─ expired       TTL 到期（系统）
                 ├─ cancelled     agent 撤回 / agent 失联(lease 超时) / 令牌或设备被吊销
                 ├─ superseded    agent 用新问题替换了它
                 └─ undeliverable 创建时没有任何可达设备（仅当 require_delivery=true）
```

状态描述**生命周期**；答案内容单独放在 `answer`，其 **`action` 采用 MCP elicitation 的三态**：

| `answer.action` | 含义 | 对应 MCP | agent 该怎么理解 |
|---|---|---|---|
| `accept` | 明确同意并提交（选择了某个选项/提交了文本/批准） | accept | 按答案执行 |
| `decline` | 明确拒绝（可带原因预设与说明） | decline | 不要重试，可换方案或询问 |
| `defer` | 先不答，稍后处理（人没做出选择） | cancel | 不要当作拒绝；API/MCP agent 可稍后重问；hook 场景按"用户暂不可用"处理 |

旁路标志：`delivered_at`、`seen_at`、`agent_online`、`escalation_level`、`late_answers[]`（过期后到达的答案只入审计，不生效）、`version`、`seq`。

### 3.4 Ask 与 Answer 示例

```jsonc
// ① 审批（hook 生成）
POST /v1/asks
{ "type":"approval", "source":"hook",
  "title":"Bash: npm test",
  "action":{"kind":"bash","command":"npm test","cwd":"/work/app"},
  "options":[
    {"id":"allow","label":"批准","effect":"allow"},
    {"id":"allow_session","label":"本会话都允许","effect":"allow","scope":"session"},
    {"id":"deny","label":"拒绝","effect":"deny"} ],
  "ttl_sec":300, "max_total_sec":330,        // max_total_sec = 客户端最长能等多久（≤ harness 超时），延长不得超过它
  "challenge":"<agent 生成的随机串>", "require_delivery":true }

// ② 选择题
{ "type":"choice", "title":"部署到哪个环境？", "body":"测试 142/142 通过。",
  "options":[{"id":"staging","label":"Staging"},
             {"id":"canary","label":"Canary 5%"},
             {"id":"hold","label":"先别部署","style":"destructive"}],
  "allow_comment":true, "ttl_sec":900, "thread":"deploy-1234" }

// ③ 文本（见 A12：默认不允许 secret 文本经由模型可见路径）
{ "type":"text", "title":"这次发布的版本号？", "text":{"max_len":16,"pattern":"^v\\d+\\.\\d+\\.\\d+$"}, "ttl_sec":300 }

// 创建响应（绑定码见 A13）
{ "id":"ask_<≥128位随机>", "status":"pending", "binding_code":"K7", "version":1, "ttl_remaining_sec":300, "delivery":{...} }

// 答案（统一形状；"pending" 永远是显式 status，绝不会被当成结果）
{ "id":"ask_…", "status":"answered", "version":2,
  "answer":{ "action":"accept", "option_ids":["canary"], "text":null,
             "comment":"先观察 30 分钟", "reason":null,
             "by":"iphone", "via":"notification|app|siri|link", "at":"…",
             "human":true, "late":false, "signature":"<L2 设备签名>" } }
```

### 3.5 通用字段

`title` `body`（纯文本）、`risk`（agent 申报；hub 取 `max(申报, 令牌下限, 内容分类)`）、`ttl_sec`、`max_total_sec`、`on_timeout`（`expire` 默认 | `default`，`default` 需指定 `default_option`，且 **approval 类的默认项不得是 allow**）、`allowed_decisions`（本次允许的回答方式，界面只显示合法按钮）、`thread`（分组）、`replaces`（顶替旧 Ask）、`idempotency_key`、`require_delivery`、`challenge`、`mode`（`wait` 默认 | `async`，见 A15）、`meta`（不透明，原样回传，不展示）。

### 3.6 与 MCP elicitation 对齐

`choice`/`text` 的校验规则**直接采用 MCP elicitation 的 JSON Schema 子集**，这样：① 两边概念一致，不发明新词汇；② hub 将来可作为 elicitation 的接收端（见第 12 节问题 12）。

| 我们的字段 | 对应的 JSON Schema（MCP 子集） |
|---|---|
| `options`（单选） | `enum` 或 `oneOf:[{const,title}]`，`default` |
| `options` + `multi` + `min/max` | `type:"array"`，`minItems/maxItems`，`items:{anyOf:[{const,title}]}` |
| `text.max_len / min_len / pattern / format` | `string` 的 `maxLength / minLength / pattern / format`，`default` |
| 数值输入（v2） | `number/integer` 的 `minimum/maximum` |
| 布尔（v2） | `boolean` |

约束沿用 MCP：只支持**扁平对象 + 基本类型**，不嵌套。

---

## 4. API 草案（v1）

| 方法与路径 | 调用方 | 说明 |
|---|---|---|
| `POST /v1/asks` | agent | 创建；返回 `{id,status,risk,binding_code,payload_hash,expires_at,ttl_remaining_sec,version,delivery}`；`require_delivery` 且无可达设备 → `424 undeliverable` |
| `GET /v1/asks/:id?wait=N&waiter=ID` | agent | 长轮询（≤50s）；同时是**存活租约**。**同一个 Ask 同一时刻只允许一个等待者**：同一 `waiter` 的新连接顶替旧连接；不同 `waiter` → `409 waiter_conflict`（CIBA：不得重叠轮询） |
| `GET /v1/asks/:id`（`wait=0`） | agent | 普通轮询；响应带 `interval`（默认 5s），过快 → `429 slow_down`，建议间隔 +5s |
| `GET /v1/asks?thread=&status=` | agent | agent 重启后找回自己未决的问题 |
| `POST /v1/asks/:id/cancel` | agent | 幂等 |
| `POST /v1/asks/:id/ack` | agent | 确认已读取答案 |
| `GET /v1/capabilities` | 任意 | 支持的 type/effect/限制/最小 App 版本，用于版本协商 |
| `GET /v1/asks?after_seq=N` | 设备 | **增量同步**：返回 `seq > N` 的变更（含待办），App 保存游标，断线/离线后追赶 |
| `GET /v1/asks?status=pending` | 设备 | 待办列表 |
| `POST /v1/asks/:id/answer` | 设备 | 提交答案：带 `nonce`、客户端幂等键、`expected_version`（乐观并发，过期视图 → 409 并返回最新状态）、L2 签名 |
| `POST /v1/asks/:id/extend` | 设备 | 延长 5 分钟，受 `max_total_sec` 与累计上限（默认 1h）约束 |
| `POST /v1/asks/:id/receipts` | 设备 | 回执：`delivered` / `seen` |
| `POST /v1/pair`、`/v1/devices`、`DELETE /v1/devices/:id` | 设备 | 配对、注册 APNs token、吊销 |
| `POST /v1/lockdown`、`/v1/grants` … | 设备/管理 | 冻结、授权管理（M4） |
| `GET /healthz` | 公开 | 仅 `{ok:true}` |
| `POST /mcp`（可选，M3 之后） | agent | 远程 MCP 入口，见 6.3 |

**ID**：`ask_` + 至少 128 位随机数（base32），不使用时间戳（CIBA 要求 `auth_req_id` ≥128 位熵）。
**版本策略**：`/v1` 只增不改；未知字段忽略；未知 `effect` 一律按 deny 处理。

---

## 5. 通知与交互设计

### 5.1 交互矩阵（type × 风险）

| 场景 | 锁屏/Watch 通知 | 通知上能直接答吗 | 完整流程 |
|---|---|---|---|
| approval · low | time-sensitive | ✅ 批准/拒绝一键 | — |
| approval · medium | time-sensitive + 声音 | ✅ 拒绝一键；**批准需设备已解锁** | — |
| approval · high | time-sensitive + 声音 + 定时重提醒 | ❌ 只有"查看" | App 内看全文 → Face ID → **长按确认** |
| choice ≤ 4 项 | 按钮（见 5.2） | ✅ | — |
| choice > 4 项 / 多选 | "打开回答" | ❌ | App / Watch App |
| text | 文本输入型 action（Watch 可听写）⚠️待验证 | ✅ | — |
| notify | "知道了"或无按钮 | — | — |

所有交互都可以选择 **"稍后"（defer）**、**拒绝原因预设**，临近过期时可 **"再给 5 分钟"**。

### 5.2 平台约束（已写入设计）

- **iOS 通知按钮来自预先注册的 category，标题固定**，不能随单个推送变化。
- **横幅只显示前两个操作**，其余在长按展开后才可见（Apple 文档）；**iPhone 与 Watch 的操作集合必须相同**（论坛回复）。→ 规则：按钮顺序固定为"批准、拒绝"在前；选项多时引导进 App。
- **Watch 上点击镜像通知的按钮，后台动作实际在 iPhone 上执行**（Apple 文档）→ iPhone 不可达时无法完成（见 B1、5.3）。
- 动态选项标签：**M3 初版**用预注册的 `CHOICE_2/3/4` 槽位类别，按钮显示 `A / B / C / D`，通知正文列出对应关系；**增强版**用 Notification Service Extension 动态注册带真实标签的 category ⚠️待验证（论坛只有提问，没有确认答案）。
- Apple 没有公布 watchOS 通知操作数量上限，我没找到来源 ⚠️待验证。

### 5.3 Watch

- v1 依赖 iPhone **镜像**通知（iPhone 锁屏时才镜像到手腕）；iPhone 不在连接范围内则无法镜像，也无法执行按钮动作，靠重提醒与第二通道兜底。
- **独立 Watch App**（有自己的 APNs 注册，iPhone 不可达也能收到并回答）从 M6 **提前到 M2 验收后评估**：如果你经常把手机放在别处，就提前做。

### 5.4 AirPods / Siri

- **朗读**：Apple 支持页称，Siri 会在"佩戴耳机且设备锁屏"时自动朗读**时间敏感**通知（先有提示音），可按 App 开关。
- **语音回复**：Apple 称回复仅限支持回复的 App（如信息）；第三方审批 App 的语音回复多半**不可用** → 主路径改为 **App Intents 的 Siri 快捷指令**（"嘿 Siri，批准"/"拒绝"）。多条待办时先逐条朗读标题再确认；**只有 1 条且非 high 才直接执行**。
- 头部手势（点头/摇头）适用于 AirPods Pro 2 及更新机型、AirPods 4 等，用于接听与回复通知，是否能作用于第三方 App ⚠️待验证。
- 朗读内容只用**摘要**（"Claude Code 请求运行命令，中风险"），不念命令全文；**high 风险不允许语音批准**，只说"请查看手机"。

### 5.5 提醒与升级阶梯

`t+0` 推送 → `t+45s` 同 collapse-id 重推（有声）→ `t+2min` 第二通道（ntfy/Slack/邮件，可选；**多通道同时有效，先答者胜**）→ `TTL−60s` 最后提醒并给出"再给 5 分钟" → 到期按 `on_timeout`。**已读（seen）后停止重提醒。**

---

## 6. 接入架构：Web 服务 vs MCP

> **结论：这不是二选一。Web 服务（HTTP API）是核心，MCP 是它的一个适配器。** "只做 MCP"不成立，下面说明原因，并给出各自适合的角色。

### 6.1 三种角色，三种强度

| 角色 | 谁来触发 | 强度 | 适合什么 | 对应接入方式 |
|---|---|---|---|---|
| **① 强制闸门** | harness（确定性，模型无法绕过） | **强制** | "这个工具调用必须经过人" | **hook → CLI → HTTP**（`PermissionRequest`；硬规则放 `PreToolUse`） |
| **② 主动提问** | 模型自己决定调用工具 | **自愿**（取决于模型是否照做） | 选择题、文本输入、"做完了/卡住了"、协作式的"关键动作前先问我" | **MCP 工具**（或 CLI/SDK） |
| **③ 网关代理**（未来） | 流量必经的代理 | 强制（仅限经过代理的 MCP 流量） | 给第三方 MCP 服务器的工具加审批 | hub 作为 MCP 代理（TrueFoundry/Permit 的做法），v2 评估 |

**关键事实**：MCP 工具是**模型自愿调用**的，**拦不住别的工具**。一个被提示注入的 agent 完全可以不调用 `ask_human` 就去执行危险命令。所以"强制审批"必须由 hook（harness 生成、模型无法绕过）来做，MCP 只能提供"主动提问"这个能力。

### 6.2 对比

| 维度 | 仅 Web 服务（HTTP + CLI） | 仅 MCP | **Web 核心 + MCP 适配器（推荐）** |
|---|---|---|---|
| 手机/设备端接口 | ✅ | ❌ **仍然需要 HTTP API**（手机不说 MCP；APNs 回调、配对、同步都是 HTTP）。所以"仅 MCP"在工程上不成立 | ✅ |
| 强制审批闸门 | ✅ hook | ❌ 模型自愿，无法拦截其他工具 | ✅ |
| 非 LLM 调用方（CI、脚本、webhook） | ✅ | ❌ | ✅ |
| 只会 MCP 的 agent（Cursor、自研框架等）零成本接入 | ❌ 要写 HTTP 调用/脚本 | ✅ | ✅ |
| 模型主动发起选择题/文本题 | ◐ 需要 agent 自己写 curl 或 skill | ✅ 天然 | ✅ |
| 来源可信度 | hook=可信；API=自述 | 自述 | 分级标注 |
| 长时间等待 | ✅ hook 超时由我们配置（如 330s） | ⚠️ 工具调用有超时（见 6.3），需分段等待 | 各用所长 |
| 暴露面 | 小 | 工具描述进入模型上下文（注入面）；远程 MCP 需处理认证 | 可控（工具只有 4 个） |
| 额外开发量 | 基线 | 基线之上还要做 MCP | **在基线之上 +约 2 天（并入 M3）** |

### 6.3 MCP 适配器设计（M3）

**形态**：先做**本地 stdio 适配器**——就是已有 CLI 的一个子命令 `approve mcp`，读同一份配置与令牌，转调 HTTP API。好处：兼容所有 MCP 客户端；令牌留在本机；超时自己处理；一台机器只装一个东西（hook 和 MCP 共用）。**远程 `POST /mcp`（流式 HTTP）**留到确有"云端托管 agent 装不了本地命令"的需求时再做，认证沿用 Bearer（⚠️待验证 Claude Code 与 Codex 对静态 Bearer 头的支持方式）。

**工具集（刻意只有 4 个，控制上下文占用）**

| 工具 | 入参要点 | 返回 |
|---|---|---|
| `ask_human` | `type: approval\|choice\|text`、`title`、`body`、`options[]`、`multi`、`text{…}`、`risk`、`ttl_sec`、`wait_sec`（≤25） | `{id, status, binding_code, answer?}` |
| `await_human` | `id`、`wait_sec`（≤25） | 同上 |
| `notify_human` | `title`、`body`、`level` | `{id}` |
| `cancel_human_ask` | `id` | `{status}` |

**不暴露**：回答接口、列出别人的 Ask、管理接口——这些只给设备令牌。

**长等待**：MCP 客户端对工具调用都有超时 ⚠️待验证（我记得 Codex 的 MCP 工具超时默认约 60 秒，Claude Code 可通过环境变量调整；**M0 实测两者**）。所以工具**不做长时间阻塞**：`ask_human` 最多等 `wait_sec`（≤25s），未答则返回 `status:"pending"`，由模型调用 `await_human` 继续等。MCP 规范新增的 Tasks 扩展（`input_required` 状态、`pollIntervalMs`）正是为此设计，但客户端支持程度不一，不作为依赖。这与 TrueFoundry 的"返回 pending + 稍后重试同一调用"的做法一致。

**安全规则（MCP 来源）**

1. `source=mcp`，界面显示"**agent 自述**"徽标；风险取 `max(申报, 令牌下限, 内容分类)`，hub 的分类与脱敏照常生效。
2. **MCP 来源的答案绝不转换为 harness 的权限授予**（不产生 `allow`/`updatedPermissions`）。它只是"返回给模型的信息"；真正的放行仍由 harness 的权限系统决定。所以 MCP 的 `approval` 是"协作式确认"，不是闸门。
3. 返回文本必须明确且不可误读：`pending` 时写"**尚未获批，不要执行该操作；请调用 await_human**"；`declined/expired/deferred` 同理；人类写的 `comment` 标注为"用户说：…"。
4. 工具说明里给出**何时使用**的指引，并提供一段 `CLAUDE.md` / `AGENTS.md` 模板（"执行不可逆操作前先调用 ask_human"）。

### 6.4 hook 接入（M1，强制闸门）

| 来源 | 映射为 | 备注 |
|---|---|---|
| Claude Code `PermissionRequest` hook | `approval`（source=hook） | 只在"本来要弹窗"时触发；`permission_suggestions` 可转成"批准并记住"选项 |
| Claude Code `PreToolUse` hook | **硬规则**（不经人） | 确定性的 allow/deny：`rm -rf /`、读取 `~/.ssh` 等直接拒绝；hub 也维护一份最小硬拒绝规则。**只有"中间地带"才打扰你**，减少审批疲劳 |
| Claude Code `Notification` / `Stop` hook | `notify` | "Claude 在等你" / "任务完成" |
| Claude Code `AskUserQuestion` 工具 | `choice` | ⚠️待验证：能否被 hook 拦截并回填答案 |
| Codex `PermissionRequest` hook | `approval`（source=hook） | 只支持 allow / deny + message |
| Codex 的 `notify` 配置（回合结束） | `notify` | ⚠️待核对 0.172 的事件格式 |
| 脚本 / CI | CLI `approve ask` / HTTP / SDK | CI 后续可用 OIDC 身份代替静态 token |

### 6.5 答案 → harness 输出（已按官方文档核对）

| 答案 | Claude Code | Codex |
|---|---|---|
| accept·allow（once） | `decision.behavior=allow` | 同左 |
| accept·allow + scope=session | `allow` + `updatedPermissions`（addRules，destination=session） | **降级为 allow once**（Codex 禁止 `updatedPermissions`，会 fail closed） |
| decline | `behavior=deny` + `message`（含原因预设与说明） | 同左 |
| decline + stop | `deny` + `interrupt:true` | **不带 interrupt**（Codex 禁止），靠 message 说服停止 |
| defer / expired（默认） | `deny` + `interrupt:true`（"用户暂不可用，停止并等待指示"） | `deny` + message |
| hub 不可达/出错 | 默认**不输出**→ 回退本地终端提示（可配置为 deny）。社区工具的做法也是"不输出"，**不要使用 `ask` 这个值**，官方文档只列了 allow/deny | 同左 |

要点：Claude 的 `PermissionRequest` 只在"本来要弹窗"时才触发，已有 allow 规则的工具不会进 hub，deny 规则优先于 hook；Codex 的用户级 hook 首次必须在 `/hooks` 里**人工审核信任**，我不会用 `--dangerously-bypass-hook-trust` 绕过。

### 6.6 SDK 与其他

Node/Python 薄 SDK（同样只封装 HTTP）；webhook 回调（v2，需处理 SSRF）；OIDC 工作负载身份（v2，供云端/CI agent 免静态令牌）。

---

## 7. 安全模型

### 7.1 信任边界

`agent（半可信，可能被提示注入）` ─ `hub（云）` ─ `Apple APNs` ─ `你的设备` ─ `你`

### 7.2 威胁与对策

| 威胁 | 对策 | 里程碑 |
|---|---|---|
| agent 被注入后说谎（标题写"跑测试"，实际删库） | hook 来源的内容由 harness 生成；hub 对命令做风险分类并**上调**风险；MCP/API 来源明确标记自述 | M1 |
| agent 想自己批准自己 | agent 令牌只能创建/读取/撤回**自己的**请求，无法回答 | M1 |
| **agent 干脆不问**（MCP 是自愿的） | 强制闸门只能用 hook；MCP 只做主动提问（6.1） | M1/M3 |
| 偷/猜令牌 | 256 位随机令牌，库里只存哈希；每 agent 独立；可即时吊销（**吊销即取消其排队中的 Ask**）；新来源 IP 告警 | M1/M4 |
| 答案重放 / 串单 | 请求级 nonce + agent 生成的 `challenge` + 单次有效 | M1/M4 |
| **hub 被攻破** | **L2：设备密钥（Secure Enclave）签名答案；agent 端用配对时固定的公钥验签**；签名内容 = `{ask_id, challenge, payload_hash, option_id, ts}`；手机端用**自己对所展示内容算出的哈希**签名（所见即所签） | M4 |
| 手机被盗 / 手表未锁 | App Face ID 锁、设备密钥 `ThisDeviceOnly`、一键吊销设备（**吊销即拒绝其待办**）、lockdown | M4 |
| 内容经过 Apple 服务器 | **最小载荷模式**：推送只带 id+通用标题，NSE 向 hub 取回全文；锁屏隐藏预览 | M4 |
| 命令里带密钥 | 服务端对常见密钥格式脱敏后再展示/落日志；哈希基于原文 | M1 |
| 欺骗性文本（零宽/双向控制符/同形字符/超长） | 纯文本渲染；剥离控制与双向字符；截断并明示"还有 N 字符"；非 ASCII 同形字符告警；不渲染可点击链接 | M1 |
| 误触 | 风险分级（见 5.1）；可选"撤销窗口" | M2/M4 |
| **一键写入永久规则**（社区工具的"Always"） | 授权必须显示将要写入的**确切规则**；high 永不允许；medium 需生物识别；仅限精确哈希或收窄模式 | M3/M4 |
| 审批疲劳 | 分级交互；`PreToolUse` 硬规则减少打扰；批量只允许 low；待办上限；连续被拒熔断 | M1–M4 |

### 7.3 信任等级

- **L1（M1–M3）**：Bearer 令牌 + nonce，hub 可信。足够个人使用，但 hub 被攻破 = 能伪造批准。
- **L2（M4）**：设备签名 + agent 验签，hub 不可信。**Schema 从 M1 就预留 `challenge`/`signature` 字段**，避免后期破坏性迁移。

---

## 8. Edge Case 清单

> 共 **66 条**。每条标了处理方式与对应里程碑（M0–M6，见第 11 节）。**新增/修订的标 ★。**

### A. Agent 侧

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| A1 | agent 被终止/崩溃 | SIGTERM → CLI 主动 cancel；SIGKILL → 长轮询断开，**lease 超时**后 hub 标记 `cancelled(agent_gone)`，手机端置灰 | M1 |
| A2 | harness 重试/重复请求 | 有 `idempotency_key` 则幂等；无则仅在 pending 内按 `payload_hash+thread` 去重；**已回答的永不复用** | M1 |
| A3 | hub 不可达/超时 | 客户端 `fail_mode`：`ask-local`（默认，回退终端提示）/ `deny`；**禁止 fail-open**；`require_delivery` 让"无处可推"立刻返回 | M1 |
| A4 | 展示内容与实际执行不一致 | hook 来源可信；MCP/API 来源标"自述"；`payload_hash`；L2 的所见即所签 | M1/M4 |
| A5 | 注入式/欺骗性文本 | 见 7.2（纯文本、剥离、截断、同形字告警） | M1 |
| A6 ★ | 洪水/死循环 | 每令牌限流 + **每 agent 待办上限 50**；超限折叠为"agent X 有 N 个待办"摘要；连续被拒 N 次熔断 | M1/M4 |
| A7 ★ | 令牌泄漏 | 每 agent 独立令牌；范围限制；即时吊销，**吊销时自动取消其所有排队中的 Ask** | M1/M4 |
| A8 ★ | 并行子 agent / 同会话多请求 | `thread` 分组；"全部批准/全部拒绝"**仅限 low**，且批准必须逐项可见 | M2 |
| A9 | 超长等待（你在睡觉） | TTL 上限 24h；客户端自动重连长轮询；**harness hook 超时必须 ≥ `max_total_sec`** | M1 |
| A10 | agent 改主意 | `cancel` / `replaces`（旧通知被替换） | M1 |
| A11 | agent 重启后恢复等待 | 按 `thread` 查询自己未决的 Ask | M1 |
| A12 ★ | 敏感文本（OTP/密码/令牌） | **默认不支持经由模型可见路径索取**（MCP 规范明确禁止经表单索取密码/密钥/令牌，我们的答案同样会进入 agent 上下文）。仅允许"由 harness/工具层消费、不进入模型上下文"的场景，或改走带外/URL 模式；允许时：不进审计/日志，agent `ack` 后销毁 | M3 |
| A13 ★ | **并发请求时分不清是哪个** | 每个 Ask 生成**短绑定码**（2 位，去掉易混字符，pending 内唯一，如 `K7`），**同时显示在手机通知和 agent 侧**（Codex `statusMessage`、hook 的 stderr 等，能显示就显示）；同时抵御"推送疲劳式误批" | M1/M2 |
| A14 ★ | 轮询纪律 | 同一 Ask **同时只允许一个等待者**；非长轮询客户端遵循 `interval`/`slow_down`；Ask ID ≥128 位 | M1 |
| A15 ★ | agent 把"pending"当成"批准" | 每个响应都带显式 `status`；MCP 返回文本明写"尚未获批，不要执行"；`mode: async`：立即返回 pending，稍后用同一 ID 取回 | M1/M3 |
| A16 ★ | **hub 自己的 MCP 工具触发 `PermissionRequest` → 递归审批**（审批"问你要不要批准询问你"） | hook 对 `mcp__approval-hub__*` 豁免；配置片段里同时把这些工具加入 allow 列表 | M1/M3 |
| A17 ★ | 模型无视 pending 继续执行，或根本不调用 `ask_human` | 这是 MCP 路径的固有限制：不把它当闸门；闸门只用 hook；返回文本与工具描述尽量不可误读 | M3 |
| A18 ★ | MCP 客户端的工具超时短于 TTL | 工具内部最多等 25 秒就返回 pending，由模型分段 `await_human`；M0 实测 Claude Code 与 Codex 的超时 | M0/M3 |

### B. 人与设备

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| B1 ★ | 手机离线/飞行模式/Watch 离开 iPhone | APNs 存储转发（`apns-expiration`=TTL）；`last_seen` 心跳；第二通道升级；无可达设备时 `undeliverable`；**镜像按钮在 iPhone 上执行**，iPhone 不可达时 Watch 无法答题 → 评估独立 Watch App | M2/M4 |
| B2 | 通知权限被关 / Focus 勿扰 | time-sensitive 级别；引导把 App 加入 Focus 白名单；**每日自检**；**不依赖 Critical Alerts**（需 Apple 特批） | M2/M5 |
| B3 | 手机和手表同时回答 | 原子"首答胜出"；后者 409，界面显示"已由 iPhone 处理"；collapse-id 替换其他设备上的通知 | M1/M2 |
| B4 | 误触 | 风险分级 + 可选撤销窗口 | M2/M4 |
| B5 | 手机被盗 | App 锁、设备密钥不出设备、吊销设备（**其待办自动拒绝**）、**lockdown**：全部待办拒绝并冻结审批 | M4 |
| B6 | 过期后才回答（late） | 不生效；界面明示"已过期，agent 已按超时处理"；记入审计 | M1/M2 |
| B7 | 通知上点了按钮但当时没网 | App 本地持久化队列 + 后台 URLSession 重试；**hub 的"已批准 ✓"替换推送就是送达确认**；20 秒收不到确认 → 本地通知"⚠️ 未确认送达" | M2 |
| B8 | 通知堆积 | `thread-id` 分组、同 id 折叠、App 内按风险/时间排序 | M2 |
| B9 ★ | 提醒与升级 | 见 5.5；已读停止提醒；**多通道同时投递，先答者胜**；回复绑定 Ask ID，**歧义的文本回复拒绝**；相同推送 5 秒内去重 | M2/M4 |
| B10 | AirPods | 朗读摘要；语音批准仅 low/medium，走 App Intents；high 一律"请看手机" | M0/M6 |
| B11 | 睡眠/静音时段 | `quiet hours` 策略（按 agent）：`defer` / `deny` / `deliver`；high 可单独例外 | M4 |
| B12 | 你正坐在键盘前，却被手机打扰；或终端被 hook 阻塞 | `approve pause`；**在场感知路由**：macOS 读取 `HIDIdleTime`；先验证 Claude 是否在 hook 运行时同时显示本地弹窗 | M0/M4 |
| B13 | 无障碍与语言 | 中文为主；Dynamic Type、VoiceOver | M2 |
| B14 | Watch 屏幕小 | 选项标签 ≤12 字、摘要 ≤2 行、全文在 App；**前两个按钮固定为批准/拒绝** | M2 |
| B15 ★ | 在 Watch 上不方便打字就想拒绝 | **拒绝原因预设**：范围不对 / 参数可疑 / 环境错误，一键回传给 agent（Permit 的做法） | M2 |
| B16 ★ | 来不及看完就要过期 | 最后 60 秒通知上提供"**再给 5 分钟**"，累计上限 1 小时，且**不得超过客户端声明的 `max_total_sec`**（否则 harness 先超时） | M2 |

### C. 决策语义

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| C1 ★ | "以后都允许"（授权范围） | `scope=session` 映射 Claude 的 `updatedPermissions`；Codex 降级为一次性；hub 侧 **grant**（v2）：键用**参数哈希**或受限模式（不只工具名）、**不适用 high**、≤1h、多规则重叠取**最严**、**写入前显示确切规则**、"拒绝本次"与"禁用该模式"分开、可一键撤销、全程审计 | M3/M4 |
| C2 ★ | 带说明的拒绝/批准 | `comment` 字段；通知上的文本输入 action；回传给 agent 时标为"用户说：…"。**`decline+comment`（反馈）≠ `respond`（替换工具结果）**：对有副作用的动作不提供 respond | M3 |
| C3 | 改参数后批准（`updatedInput`） | 仅 Claude 支持，Codex 明确禁止；放入 v2 | 后续 |
| C4 | 超时默认值 | `on_timeout=expire`（默认）；`default` 的默认项不得为 allow | M1 |
| C5 ★ | 重复提交答案 / 看到的是旧视图 | 客户端幂等键；同设备同答案 → 200；冲突 → 409；`expected_version` 不符 → 409 并返回最新；多决策按**稳定 ID**对应，不按位置 | M1 |
| C6 | 多选与数量约束 | `multi/min/max` 服务端校验 | M3 |
| C7 ★ | 文本校验 | 按第 3.6 节的 schema 子集在**写入前**校验；不合法时 App 内提示重输；人类答案带 `human:true` 标记 | M3 |
| C8 ★ | 链接式回答（ntfy/邮件） | 一次性签名、仅 POST、受 `HUB_LINK_MAX_RISK` 限制、日志脱敏；操作按钮只带**只发布**权限；**iOS 上 ntfy 操作按钮是否可用未证实 ⚠️，备选 Pushcut** | M0/M1 |
| C9 | 批量问题（一次问 5 件事） | `ask_many`/摘要卡片（v2） | 后续 |
| C10 | 答案词汇升级后旧 agent 不认识 | `capabilities` 协商；未知 effect 一律视为 deny | M1 |
| C11 ★ | 人想"先放一放"，既不是同意也不是拒绝 | `answer.action=defer`；hook 场景按"用户暂不可用"处理，API/MCP agent 收到独立状态，可稍后重问 | M1 |
| C12 ★ | 提问的字段与校验各写各的 | `choice`/`text` 采用 MCP elicitation 的 JSON Schema 子集（3.6）；将来 hub 可作为 elicitation 接收端 | M3 |

### D. 系统与运维

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| D1 | hub 重启/发布 | 状态全在库里；定时器从库恢复；客户端指数退避重连；启动时补扫过期 | M1/M5 |
| D2 | hub 单点故障 | 客户端回退本地提示；监控告警；SQLite 用 Litestream 流式备份 | M5 |
| D3 | 将来多实例 | 换 Postgres + LISTEN/NOTIFY；v1 明确"单实例 + 持久卷" | 后续 |
| D4 | APNs 故障/限流/密钥失效 | 429/503 有界退避重试；JWT 20–60 分钟轮换；`.p8` 失效立即告警；载荷 ≤4KB 截断；collapse-id ≤64B | M2 |
| D5 | 时钟偏差 | 一切以 hub 时间为准；响应里给 `ttl_remaining_sec` | M1 |
| D6 | 并发竞态 | 条件 UPDATE 实现原子状态转移；状态机属性测试 | M1 |
| D7 | 可观测性 | 结构化日志（不含令牌/签名链接/secret 文本）；指标；告警 | M5 |
| D8 | 数据保留 | 请求正文 N 天后清除只留哈希；审计保留 90 天；可导出 | M5 |
| D9 | API 演进 | `/v1` 只增不改；App 最小版本门槛 | M1 |
| D10 | 库损坏/丢失 | 备份恢复演练；恢复后丢失的 pending → agent 读到 404 → 走 `fail_mode` | M5 |
| D11 | 凭证轮换 | APNs `.p8`、agent 令牌（新旧并存的过渡期） | M5 |
| D12 | 开发与生产推送环境 | sandbox/production 分设备记录；TestFlight 与 Xcode 安装用不同环境 | M2 |
| D13 ★ | App 丢了推送 / 离线期间状态变化 | **推送只是提示**：App 保存 `seq` 游标，启动/回前台/定时调用 `GET /v1/asks?after_seq=` 对账；每个 Ask 有 `version`，答案带 `expected_version` | M2 |

### E. 隐私与安全（补充）

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| E1 | 内容经过 Apple 服务器 | 最小载荷模式（见 7.2），默认值待你决定 | M4 |
| E2 | 命令含密钥 | 服务端脱敏 | M1 |
| E3 | hub 被攻破 | L2 签名 | M4 |
| E4 | 重放 | nonce + challenge + 单次有效 + 时间戳 | M1/M4 |
| E5 | 设备配对 | `approve pair` 生成一次性配对码/二维码；App 登记设备公钥；可见设备列表与吊销 | M2/M4 |
| E6 | 日志泄露 | 不记令牌、签名链接、secret 文本 | M1 |
| E7 | 审计防篡改 | 哈希链（可选） | M5 |

---

## 9. 部署与运维概要

- **推荐**：Fly.io 单机 + 持久卷 + Litestream 备份到对象存储。SQLite 与进程内长轮询等待者要求**单实例**；扩容留到 Postgres 之后。
- 备选：GCP Cloud Run 需要改成无状态（长轮询靠数据库轮询），复杂度更高，不推荐 v1 采用。
- 域名与 TLS：先用平台域名；agent 与手机都只走 HTTPS。
- 秘密：APNs `.p8`、`HUB_SECRET` 放平台 secrets，不进镜像、不进仓库。
- **不依赖任何第三方托管服务**（HumanLayer 托管关停的教训）。

## 10. 测试策略

| 层 | 内容 |
|---|---|
| 单元 | 状态机（属性测试：任意事件序列下"最多一个终态"）、分类器、脱敏、校验、schema 子集 |
| 集成 | 假手机（自动答题）+ 真 hub + 真 CLI 子进程；假 APNs（本地 HTTP/2） |
| MCP | 用真实 MCP 客户端（Claude Code、Codex）做端到端；超时、pending 分段等待、递归审批豁免 |
| 混沌 | 等待期间重启 hub；APNs 全部失败；网络抖动；时钟跳变 |
| 契约 | 用官方文档的输入样例回放 Claude/Codex hook；版本升级时回归 |
| 真机清单（手工） | 锁屏/Watch 镜像/Focus/飞行模式/AirPods/多设备竞态，每个里程碑验收一遍 |

---

## 11. 执行计划

> 估时为**粗略工作日**，假设一人开发 + 你按里程碑验收。**每个里程碑结束 → 你验收 → 再开下一个。**

```
M0 验证实验 ──► M1 核心 hub ──► M2 iOS+Watch ──► M3 丰富决策+MCP ──► M4 加固 ──► M6 Siri/AirPods/Watch App
                     └──────────► M5 部署与运维（M1 完成后即可并行起步）
```

| 里程碑 | 目标 | 交付物 | 覆盖 | 验收标准 | 估时 | 需要你 |
|---|---|---|---|---|---|---|
| **M0 验证实验** | 把所有"⚠️待验证"变成事实 | `docs/FINDINGS.md`：① Claude `PermissionRequest` 在你的版本上的行为（hook 运行时本地弹窗是否并存、`-p` 模式）② Codex 0.172 hook 信任与行为 ③ **ntfy iOS 操作按钮 vs Pushcut**（决定过渡通道）④ 最小测试 App：Watch 镜像按钮、**按钮动作在 iPhone 执行的实际表现**、文本输入 action、动态 category ⑤ AirPods 朗读/头部手势 ⑥ `AskUserQuestion` 能否被 hook ⑦ **Claude Code 与 Codex 的 MCP 工具超时、对静态 Bearer 头的支持、Codex 的 MCP 超时默认值** ⑧ 终端能否显示绑定码 | A18 B10 B12 B1 C8 5.2–5.4 6.3–6.4 | 每个待验证项都有"是/否 + 截图或日志"；据此修订本设计 | **2 天** | **Apple Developer 账号已激活**、iPhone/Watch/AirPods 配合；账号审批常需 1–2 天，建议**现在就注册** |
| **M1 核心 hub（通用模型）** | 在 Ask/Answer 模型上重做领域层 | 服务 + CLI + Claude/Codex hook（含 `PreToolUse` 硬规则示例）；全套单元/集成/混沌测试；**`seq`/`version`/显式 `status`/≥128 位 ID/绑定码/单一等待者/defer** | A1–A3 A5–A7 A9–A11 **A13 A14 A15 A16** B3 B6 C4 C5 C8 C10 **C11** D1 D5 D6 D9 E2 E4 E6 | 全部自动化测试通过；真机跑通"Claude 发起 → 过渡通道 → 手机回答 → 回到 agent"；hub 重启中途不丢请求 | **5 天** | 审核 API；选云厂商 |
| **M2 iOS + Watch** | 正式的手机端 | iOS App（配对、待办列表、详情、Face ID、通知按钮、本地重试队列、回执、**seq 增量同步、拒绝原因预设、再给 5 分钟**）、APNs 通道、TestFlight | A8 B1 B3 B4 B6–B9 B13–**B16** D4 **D13** D12 E5 | 真机清单全绿：锁屏一键、Watch 镜像一键、两端抢答、飞行模式恢复、过期后点击、通知回执；**M2 验收后决定是否提前做独立 Watch App** | 7–10 天 | 提供 Bundle ID、Team ID、`.p8` 密钥；TestFlight 安装 |
| **M3 丰富决策 + MCP** | 不止批准/拒绝；让只会 MCP 的 agent 也能用 | `choice`/`text`/`notify`、`comment`、`scope=session`、**`approve mcp` 本地 stdio 适配器（4 个工具）**、Claude `Notification/Stop` 通知、槽位按钮、**与 MCP elicitation 对齐的 schema** | A12 **A15 A17 A18** C1 C2 C6 C7 **C12** | 3 种新类型各有端到端用例；MCP 工具在 Claude Code 与 Codex 中都可用；pending 分段等待不超时；递归审批已豁免 | **6 天** | 审核交互稿与工具描述 |
| **M4 加固** | hub 不可信 + 防护 | L2 设备签名与 agent 验签、最小载荷（NSE）、在场感知、quiet hours、lockdown、grants、熔断、第二通道升级 | A4 A6 A7 B2 B4 B5 B9 B11 B12 C1 E1 E3 E5 | 红队清单：伪造 hub 响应 → agent 拒收；偷令牌 → 无法回答；lockdown 生效；重放全部被拒 | 7–8 天 | 决定隐私默认值与安静时段策略 |
| **M5 部署与运维** | 能放心依赖 | 生产部署、Litestream 备份与恢复演练、监控告警、每日自检、保留策略、密钥轮换手册 | B2 D2 D7 D8 D10 D11 E7 | 恢复演练通过；杀掉实例 60 秒内自愈；告警能打到你手机 | 3–4 天（可与 M2 并行） | 云账号与域名 |
| **M6 Siri/AirPods/Watch App** | 语音与手腕体验 | App Intents（批准/拒绝/查看待办）、独立 Watch App、complication | B10 B14 | 戴着 AirPods 不看手机完成一次 low 风险批准；high 风险被正确拒绝语音路径 | 4–5 天 | 真机配合 |
| *（候选）M7 MCP 代理* | 给第三方 MCP 服务器加审批 | hub 作为 MCP 代理 | 6.1 角色③ | 仅在确有需求时评估 | — | — |

**总体**：到 M2 末可日常使用（约 3–3.5 周，含 Apple 审批等待的不确定性）；M3–M6 完成后全功能（约 5.5–6.5 周）。M1 完成时，借助过渡通道（视 M0 结果选 ntfy 或 Pushcut）即可用 low/medium 风险审批，不必等 App。

### 每个里程碑的"完成"定义

1. 自动化测试全绿并在 CI 里可复现；2. 对应的真机清单逐条打勾；3. 文档（API、运维手册、已知限制）同步更新；4. 你验收签字后才开始下一个里程碑。

---

## 12. 需要你审核/决定的问题

| # | 问题 | 我的建议 |
|---|---|---|
| 1 | 云厂商 | Fly.io 单机 + 持久卷 + Litestream |
| 2 | 信任等级 | schema 现在就预留 L2 字段，M4 实现；L1 先用 |
| 3 | high 风险策略 | 必须进 App + Face ID + 长按确认；通知与 Siri 上都**不允许**直接批准 |
| 4 | 超时默认 | 拒绝（Claude 同时 interrupt）；而不是回退本地弹窗，因为你不在时本地弹窗等于卡死 |
| 5 | 隐私默认 | 默认最小载荷（命令全文不经 Apple），代价是需要 NSE 且多一次取数 |
| 6 | "本会话不再询问" | M3 提供，仅 low/medium；high 永远逐次确认 |
| 7 | 安静时段 | 默认 `defer`（不打扰，请求保持 pending 到 TTL），high 例外送达 |
| 8 | 现有原型的处理 | 保留基础设施层（鉴权、原子状态转移、APNs 客户端、CLI 外壳、测试框架），**领域层按 Ask/Answer 重写**；并修正 ID 熵 |
| 9 | App 语言与名称/Bundle ID | 先中文；名称与 Bundle ID 你定 |
| 10 | 第二通道 | M4 先做 ntfy；Slack/邮件按需 |
| 11 | **内容是否对服务端也保密（E2E）** | v1 不做（保留服务端风险下限，这对防注入更重要）；M4 用"最小载荷 + 设备签名"覆盖主要风险 |
| 12 | **MCP 的部署形态** | **先本地 stdio（`approve mcp`，M3）**；远程 `/mcp` 等确有云端托管 agent 的需求再做；是否把 hub 做成 elicitation 接收端，取决于 Claude/Codex 是否把 elicitation 暴露给 hook，M3 之后评估 |
| 13 | **范围：完整路线，还是缩小为 M0–M2** | 见 RESEARCH.md 第 6 节。可以先缩小，也可以同时装 Happy 作为"出门批准 Claude/Codex"的保险，两者不冲突 |
| 14 | **绑定码是否强制显示在终端** | 能显示就显示（Codex `statusMessage` 可行，Claude 不确定，M0 验证），不能就只在手机上显示 |
| 15 | **是否允许 MCP 来源创建 `approval` 类型** | 允许，但只作"协作式确认"：显示"agent 自述"，答案**不转换为任何 harness 权限授予**；强制闸门仍只靠 hook |

## 13. 现有原型（仅供参考，不代表已批准的实现）

位置：`approval-hub/server`、`approval-hub/cli`、`approval-hub/integrations`。内容：仅 approve/deny 的 hub、CLI 与 Claude/Codex hook 适配器、ntfy 过渡通道、APNs 客户端、29 个服务端测试 + 18 个 CLI 测试（本机通过）。**未部署、未构建镜像、没有修改你真实的 `~/.claude` 与 `~/.codex` 配置。**

调研后发现原型里有两处需要在 M1 修正：**① 请求 ID 只有 64 位随机数**（应 ≥128 位）；**② ntfy 过渡通道在 iOS 上是否可用未证实**（见 C8 与 M0）。原型还缺 lease、回执、签名、choice/text、绑定码、`seq`/`version`、`defer`、MCP 适配器、最小载荷等本设计中的大部分能力，所以第 8 题的建议是保留壳、重写领域层。
