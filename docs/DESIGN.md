# Unstick（工作名 Approval Hub）— 设计与执行计划（v0.5，已批准）

> 状态：**v0.5：在 v0.4（M0 结论 + "辅助而非闸门"定位）之上，新增你提出的"多用户服务"要求（第 3.7 节、第 8 节 F 组）。你已于 2026-12-22 审核并批准，M1 已开发完成自动化部分，进度见第 13 节。** v0.3/v0.4 原文存于 `docs/archive/`。
> 日期：2026-12-22
> 标记：✅(F#) = M0 已在你的设备/版本上实测（证据见 FINDINGS.md 与 `m0/evidence/`）；⚠️待验证 = 仍未实测，不要当作已确认的事实。
> 关联：[RESEARCH.md](RESEARCH.md)（同类项目调研与对比）· [FINDINGS.md](FINDINGS.md)（M0 实测结果与证据）

## 0. 变更记录

**v0.5 补充（2026-12-22）— 品牌已定**：**产品名定为 Unstick**（你从候选中选定）。Bundle ID `com.bonesoul.unstick`，官方服务域名 `unstick.bonesoul.com`（用你已有的 `bonesoul.com` 建子域，不另买域名）。改动：① 标题与第 1 节加命名说明；② 第 9 节"域名与 TLS"改为具体方案；③ 第 12 节 #9、#28 标记为已决定；④ M2/M5 的前置条件更新。**尚未做**：在你的 Apple 账号里注册 App ID / 在 App Store Connect 预留名称（要先经你批准）、商标检索、在 `bonesoul.com` 创建 DNS 记录。正文里的"Approval Hub / Hub"沿用为**服务端的描述性称呼**，代码目录 `approval-hub/` 与原型保持不变，不做全文替换。

**v0.5（2026-12-22）**：新增要求——**这个 App 和服务不止为你一个人服务**：用户安装 App 后获得一个**唯一标识码**和一个**密钥**，把这一对交给自己的 AI agent，agent 就能向该用户发送指定的通知/提问（你的原话）。据此：① 新增 3.7 节"身份、凭证与多用户"；② 数据模型从一开始就是**多租户**；③ 新增 8 节 F 组 17 条 edge case（共 91 条）；④ M1/M2/M5 范围与估时调整；⑤ 第 12 节新增 #22–#29；⑥ **运营模式已定：先官方托管，同时支持自托管**（Q22），由此新增自托管的推送中继设计与 F16–F17。**你已经明确的**：每个用户安装后得到唯一标识码 + 密钥，交给自己的 agent 用于发送通知。**我提议、待你确认的**：凭证形态（`hub_id` + `ahk_` 密钥、Basic 认证）、发送密钥与设备凭证分权、匿名设备账号与恢复方式、App Attest 防批量注册、默认最小载荷、发布路径、是否支持自托管（均见第 12 节 #22–#29）。


**v0.4（2026-12-22）**：**产品定位明确为"可选的辅助通知服务，不是闸门"**（D0，见第 1 节），并合入 M0 的 28 条实测结论。你确认的三个默认值：① 超时/未答/不可达一律**回落本地提示**，Hub 绝不替你拒绝；② 手机上的批准**只做 allow once**；③ **宽限期推送（默认 30 s）+ 离开模式**。edge case 由 66 条增至 74 条：新增 8 条（A19–A21、B17、B18、C13、D14、D15），修订 A3、A9、A16–A18、B1、B2、B5–B7、B10–B12、B14、C1、C4、C8、C11、D12，文中以 ★ 标注。

| FINDINGS 变更 | 内容 | 落点 |
|---|---|---|
| D0 | 辅助而非闸门：只镜像 harness 本来就会问的确认；回落本地；砍掉 PreToolUse 兜底门/硬规则、服务端放行策略、grant | 1、2（P0/P2/P4/P6/P7）、6.1、6.4、6.5、7.2 |
| D1 | Claude 集成 = `PermissionRequest` + `PostToolUse` 撤销 + `Stop/SessionEnd` 兜底；宽限期推送与离开模式 | 5.6、6.4、A19、B12、B18 |
| D2 | Auto mode：不做兜底门；分类器放行的调用无需镜像 | 6.4、A20 |
| D3–D4、D6、D7 | MCP 适配器规格（`server/discover`、`notifications/cancelled`、Codex 配置片段）；`choice` 经 `AskUserQuestion`；Codex hook 信任自检；Channels 降级 | 6.3、6.4、A16–A18、A21、C13 |
| D5 | ntfy 不再作"带 Watch 按钮"的通道 | C8、第 12 节 #10 |
| D9–D10 | Watch 动作排布；重发/升级（目的：让你更可能及时看到） | 5.1–5.5、B14 |
| D11–D12、D15 | 答案回传：持久队列 + 后台 URLSession + 看门狗；设备端 Diagnostics 页 | B7、D15、M2 |
| D13–D14 | 动态 category 生命周期；"动作静默丢失"防护 | 5.2、B17、D14 |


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
| 19 | ~~`PreToolUse` 做硬规则，`PermissionRequest` 只管中间地带~~（**v0.4 撤销**：Hub 不做硬规则/兜底门，见 D0） | 6.4 |
| 20 | Apple 平台约束写入设计 | 5.1–5.4、B1 |
| 新 | Web vs MCP 分析、MCP 适配器设计、递归审批等 | 第 6 节、A16–A18 |

---

## 1. 目标与非目标

> **定位（你于 2026-12-22 明确，贯穿全文）**：Approval Hub 是**可选的辅助通知服务**，不是 Claude Code / Codex 里新增的阻塞或闸门。**agent 本来就要问你时**，如果你不在电脑旁，同一个问题会送到 iPhone / Apple Watch / AirPods，你在那里决定，agent 继续工作。
> 推论：① 只镜像 harness 本来就会问的确认，**不新增任何"必须经过人"的调用**；② 超时/未答/Hub 不可达 → **回落到本地提示**，Hub 从不替人拒绝；③ 本地与手机并行，先答者胜；④ 手机上的批准只相当于本地点一次"允许"；⑤ 不配置就零影响，随时一键关闭。
> **命名（你于 2026-12-22 决定）**：产品名 **Unstick**——agent 卡在要人拍板的地方时，你在手机/手表上点一下，让它继续。Bundle ID `com.bonesoul.unstick`；派生标识 `com.bonesoul.unstick.nse`、`com.bonesoul.unstick.watchkitapp`、`group.com.bonesoul.unstick`；官方服务 `https://unstick.bonesoul.com`。下文的"Approval Hub / Hub"是服务端的工作名/描述性称呼，不代表产品名。
> **范围（v0.5）**：服务**面向多个用户**——每位用户在安装 App 后自助获得唯一标识码与密钥，用户之间严格隔离；"辅助而非闸门"的语义对每位用户相同（每位用户自己的 agent 在本来要问人时，把问题送到该用户的手机）。

**目标**

1. 一个**通用**的"人在回路"接口：任何 agent（Claude Code、Codex、脚本、CI、自研 agent）都能向你**提问**并**拿到结构化答案**。问题不止批准/拒绝，还包括单选/多选、自由文本、单向通知。
2. 提问送达你最近的设备：iPhone → Apple Watch，AirPods 做语音提示与语音回答；答案在秒级回到 agent。
3. **安全第一，且不添乱**：答案不可伪造、不可重放、绑定到具体动作；**任何故障下 agent 的表现都和没装 Hub 时一样**（回落到 harness 自己的本地提示）——Hub 既不会"默认放行"，也不会替你拒绝，更不会让 agent 卡住。
4. 部署在云端；**面向多个用户**：安装 App 即自助获得**唯一标识码 + 密钥**（3.7），交给自己的 AI agent 就能向自己发通知/提问；用户之间严格隔离；agent 侧所有故障都回落本地。

**非目标（v1 不做）**：**新增任何阻塞或闸门**（含 PreToolUse 兜底门/硬规则）、服务端放行策略引擎、持久授权 `grant`（"以后都允许"交给 harness 自己的 allow 规则）、团队/组织/多级审批流（账号主体只有"个人"一种；**多用户 = 多个互相隔离的个人账户，是目标**）、替代 agent 自带的沙箱与权限系统、通用聊天、会话遥控与 diff 浏览（那是 Happy/Omnara 的方向，见调研）。

## 2. 设计原则

| # | 原则 | 含义 |
|---|---|---|
| P0 | **辅助而非闸门**（v0.4） | 只镜像 harness 本来就会问的确认；失败/超时/未答 → 回落本地提示（agent 行为 = 没装 Hub）；Hub 从不代为拒绝或放行；不配置即零影响 |
| P1 | 提问通用，来源可信度分级 | 同一个 Ask 模型，但标注来源：`hook`（harness 生成，可信）/ `mcp`、`api`（agent 自述，不可信，界面明显标记） |
| P2 | 失败时回落本地，绝不放行 | 超时、hub 不可达、答案不明 → 绝不等同于"批准"，**也不等同于"拒绝"**：hook 不输出决定，harness 的本地提示照常 |
| P3 | 所见即所签 | 你看到的内容、你签名的内容、agent 实际执行的内容，必须是同一份（哈希绑定） |
| P4 | 风险决定**手机端**交互强度 | 低风险一键；高风险必须进 App、看全文、生物识别、长按确认。风险**不决定放行与否** |
| P5 | hub 是"不可信中继"（目标形态） | 手机用设备密钥签名，agent 端验签；hub 被攻破也只能拒绝，不能伪造批准 |
| P6 | 每个请求单次有效 | 不复用旧批准；手机批准 = 本地点一次"允许"（allow once）；"以后都允许"v1 不做，交给 harness 自己的 allow 规则（将来如做，走显式、有限期、可撤销的 grant，见 C1） |
| P7 | 可观测、可审计、一键关闭 | `approve off` 立即让所有 hook 回落本地；设备吊销；审计日志（原"lockdown"简化为此） |
| P8 | **推送只是提示，不是事实** | App 启动、回前台、定时都向服务端对账；以服务端状态为准（Happy/Omnara 的经验） |
| P9 | **适配器保持很薄** | 所有能力先存在于 HTTP API；CLI、MCP、SDK 只是它的薄封装，不放业务逻辑 |
| P10 | **租户隔离**（v0.5） | 每个对象都归属一个用户；所有读写强制带 `user_id`；越权一律 404；跨租户契约测试进 CI |
| P11 | **凭证分权**（v0.5） | 给 agent 的**发送密钥**只能创建/读取/撤回**自己的**请求，**不能回答、不能管理账号**；回答与管理只认 App 上的设备凭证——否则被注入的 agent 可以"自己批准自己" |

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
scope       仅 allow：once（v1 唯一取值；session = "本次会话不再询问"，v1 不做，见 C1）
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
| `defer` | 先不答，稍后处理（人没做出选择） | cancel | 不要当作拒绝；API/MCP agent 可稍后重问；**hook 场景：不输出决定，回落本地提示** |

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

`title` `body`（纯文本）、`risk`（agent/CLI 申报；hub 按一份小型规则表只**上调**不下调，**仅影响手机端交互强度**，见 7.2）、`ttl_sec`、`max_total_sec`、`push_after_sec`（推送宽限期：默认 30，离开模式下 0，见 5.6）、`allowed_decisions`（本次允许的回答方式，界面只显示合法按钮）、`thread`（分组）、`replaces`（顶替旧 Ask）、`idempotency_key`、`require_delivery`、`challenge`、`mode`（`wait` 默认 | `async`，见 A15）、`meta`（不透明，原样回传，不展示）。**没有 `on_timeout`**：到期一律 `expired`，hook/CLI 侧回落本地提示，Hub 不替人决定（D0）。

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

### 3.7 身份、凭证与多用户（v0.5）

> 你的要求：App 和服务不止为你服务；手机安装 App 后，用户获得**唯一标识码和密钥**，用于提供给 AI agent 发送指定的通知。下面的**凭证形态、分权、生命周期、恢复是我的提议**，待你审核（第 12 节 #22–#29）。

**主体与关系**：`user`（一个 App 账户：匿名、设备绑定，没有邮箱/密码）1—N `device`（iPhone / iPad / Watch App，E5 配对）；`user` 1—N `agent key`（发送密钥）；`user` 1—N `ask`。

**三种凭证，权限严格分开（P11）**

| 凭证 | 谁持有 | 能做什么 | 不能做什么 |
|---|---|---|---|
| **用户标识码 `hub_id`** | 公开程度≈电话号码，用户自愿填进 agent 配置 | **路由**：指明"发给哪位用户"；显示在 App 与配置里 | 本身不授予任何权限 |
| **发送密钥**（agent key，`ahk_…`） | 用户的各个 AI agent / CI / 脚本 | 创建、读取、撤回**自己这把 key 创建的** Ask 与通知；`GET /v1/capabilities` | **不能回答 Ask、不能管理密钥/设备/账号、不能读别的 key 的数据** |
| **设备凭证** | 仅 App（Keychain，`ThisDeviceOnly`；L2 阶段另有 Secure Enclave 签名密钥） | 回答 Ask、管理 key 与设备、删除账号 | 永远不交给 agent |

**形态（提议）**
- `hub_id`：10 位 Crockford base32 + 1 位校验，显示成 `K7M2-9QXR-4T3`（去掉易混字符，输入时校验）；随机生成（约 50 位熵），**只用于路由，不当秘密**。
- 密钥：`ahk_` + 256 位随机（base64url）；**服务端只存哈希**；明文在创建时给出，并保存在 App 的 Keychain 里（Face ID 后可再次查看/复制）；固定前缀便于各类 secret scanner 识别（是否加入 GitHub 等的合作扫描计划 ⚠️待核对）。
- 使用：`Authorization: Basic base64(hub_id:key)`（Twilio 式，`curl -u ID:KEY` 直接可用）；配置项 `APPROVAL_HUB_URL` / `APPROVAL_HUB_ID` / `APPROVAL_HUB_KEY`。**密钥永不进 URL/查询串**（不提供 Bark 式 GET 推送，避免进访问日志）。
- 所有认证失败（id 不存在 / 密钥错 / 已吊销 / 账号已删除）对外**同一种 `401`、同样耗时**，不泄露账号是否存在（F2）。

**开户流程（自助，无人工审批）**
1. 安装 App → 首次启动请求通知权限 → `POST /v1/register`（附 App Attest 证明 ⚠️待验证，F1）→ 服务端建 user + device，返回 `hub_id`、**主发送密钥**、设备凭证；APNs token 随后经 `PUT /v1/devices` 登记。
2. App 首页显示 `hub_id` 与"**复制给 agent 的配置**"：一键生成 Claude / Codex 的 hook 与 MCP 配置片段、`.env` 片段、二维码（不修改你机器上的任何配置，片段由你自己放进去）。
3. 用户把标识码和密钥填进 agent；agent 第一次发消息时，App 里出现"**新来源**"标记，用户可给这把 key 命名。
4. 之后可在 App 里创建**更多 key**（每个 agent/机器一把：命名、范围 `notify_only` | `ask`、速率与日配额、可选最高风险），随时轮换、暂停、吊销；**吊销即取消该 key 排队中的 Ask**（A7）。

**生命周期与恢复（提议）**
- 轮换：新旧并存宽限期 24 h（D11）；暂停：停止该 key 的推送但保留审计；账号删除：应用内入口（F10）。
- 恢复：身份 = 设备绑定的匿名账号；设备凭证与密钥明文存 Keychain，开启 iCloud Keychain 同步时随新手机恢复；另提供 128 位**恢复码**（用户自行保存）；都没有则视为**新用户**——旧 `hub_id` 的所有 key 失效，agent 得到明确的 `401`，**按 D0 回落本地提示**，所以丢身份的代价只是"重新配一遍 agent"，不会让 agent 卡住（F8）。

**D0 在多用户下的推论**：服务端的任何失败——`401/403/404/410/429/5xx`、网络错误、配额耗尽、密钥被吊销、账号被删、Hub 停机——**CLI/hook 一律不输出决定，agent 回落本地提示**。这些情况对 agent 的影响完全一致且无害。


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
| `POST /v1/register` | App（首次启动） | **自助开户**（附 App Attest 证明）：返回 `hub_id`、主发送密钥（明文仅此一次）、设备凭证（3.7） |
| `GET /v1/me` | 设备 | 账户信息、配额与用量、各 key 最近使用时间/来源 |
| `POST /v1/keys`、`GET /v1/keys`、`POST /v1/keys/:id/rotate`、`POST /v1/keys/:id/pause`、`DELETE /v1/keys/:id` | 设备 | 发送密钥管理（命名、范围、配额）；**吊销即取消其排队中的 Ask** |
| `DELETE /v1/me` | 设备 | 删除账号与数据（应用内入口，F10） |
| `POST /v1/notify` | agent | 一次性通知的最简入口（= `type:notify` 的 Ask）；**只收 POST**，密钥不进 URL |
| `POST /v1/pause` | 设备/管理 | 暂停/恢复 Hub（= `approve off/on`）：暂停期间所有 hook 立即回落本地（M1）。`/v1/grants`（授权管理）属 v2，**不在 v1** |
| `PUT /v1/presence` | 设备/CLI | 设置"离开/在场"（`away: true\|false`）：M1 手动；M4 加 Mac 空闲/锁屏自动判定。影响新 Ask 的推送宽限期（5.6） |
| `GET /healthz` | 公开 | 仅 `{ok:true}` |
| `POST /mcp`（可选，M3 之后） | agent | 远程 MCP 入口，见 6.3 |

**ID**：`ask_` + 至少 128 位随机数（base32），不使用时间戳（CIBA 要求 `auth_req_id` ≥128 位熵）。
**版本策略**：`/v1` 只增不改；未知字段忽略；未知 `effect` 一律按 deny 处理。

---

## 5. 通知与交互设计

### 5.1 交互矩阵（type × 风险）

| 场景 | 锁屏/Watch 通知 | 通知上能直接答吗 | 完整流程 |
|---|---|---|---|
| approval · low | 普通通知 + 声音 | ✅ 批准/拒绝一键 | — |
| approval · medium | 普通通知 + 声音 | ✅ 拒绝一键；**批准带 `authenticationRequired`**（Watch 佩戴并解锁即满足，**≠ Face ID**，✅F21） | — |
| approval · high | **time-sensitive** + 声音 + 定时重提醒（✅F22：仅 iPhone 能穿透勿扰，Watch 不能） | ❌ 只有"打开"（`.foreground` 动作） | App 内看全文 → Face ID → **长按确认** |
| choice ≤ 4 项 | 按钮（见 5.2） | ✅ | — |
| choice > 4 项 / 多选 | "打开回答" | ❌ | App / Watch App |
| text | 文本输入型 action（✅F21：Watch 听写可用、不需解锁 iPhone；听写会自动大写，**不能当精确值**） | ✅ | — |
| notify | "知道了"或无按钮 | — | — |

所有交互都可以选择 **"稍后"（defer）**、**拒绝原因预设**，临近过期时可 **"再给 5 分钟"**。**time-sensitive 只给 high 或你标记 urgent 的 ask**（避免滥用，需要付费账号的显式 App ID 能力，✅ 已验证可建）。

### 5.2 平台约束（✅ = M0 真机实测：iPhone Air iOS 27.3.1 + Apple Watch + AirPods Pro，2026-12-22）

- ✅ **动作送达（F20）**：锁屏、App 在后台、甚至被强制退出，在 Watch 或 iPhone 上点通知动作，App 都会被唤起并收到 `didReceive`（`appState=background`），**无需打开 App**。
- ✅ **iPhone 横幅不直接露按钮，下拉展开才出现（F19）；Watch 上前 2 个动作直接可见，更多需滑动（F21）**。→ 规则：主要选项排前两位（批准、拒绝在前）；选项 > 4 或多选引导进 App。iPhone 与 Watch 的动作集合相同。
- ✅ **动态按钮标签（F25）**：服务端推送带 `mutable-content` 与选项列表，**NSE 注册 `dyn.<选项集哈希>` category 并改写通知**，按钮即真实标签（Yes/No/Later、Approve/Deny 均实测可点）；预注册槽位类别（`CHOICE_2/3/4`）降级为 NSE 失败时的兜底。
- ⚠️→✅ **category 生命周期（F26）**：App 启动时**必须合并**（`getNotificationCategories` ∪ 自己的）再 `setNotificationCategories`；整体覆盖会抹掉 NSE 注册的动态 category，之后点按钮会**静默丢失**（通知消失、App 无回调，2/2 复现，修复后验证）。动态 category 设上限并清理最旧的（上限 M2 实测）。
- ✅ **`authenticationRequired` 在 Watch 佩戴解锁时不要求 iPhone 解锁（F21）→ ≠ Face ID**；高风险一律走"打开 App + Face ID"。
- ✅ **文本输入动作**：Watch 听写可用，不要求解锁 iPhone，文字在后台送达（自动大写/标点）。
- ✅ **勿扰**：time-sensitive 可穿透到 **iPhone**；**Watch 在勿扰下一条都没收到（F22）**→ 需要把 Hub App 加入 Focus 允许列表（`approve doctor`/Diagnostics 提示）。
- ✅ **Watch 镜像是尽力而为（F22）**：第 1 轮 6 条丢 2 条（iPhone 日志证明按时投递）→ 不能当必达通道，见 5.3。
- ✅ **锁屏时动作触发的网络请求可能先等 8 s+（F27）**，解锁时 <0.5 s；**系统托管的后台 URLSession 机制可用（F28）**但对个别主机曾卡死 → 答案回传见 B7。
- ✅ **APNs**：token 鉴权（`.p8`）sandbox 已通；production 环境待测（D12 行）。
- 仍未知：watchOS 通知动作数量上限（Apple 未公布）；AirPods 点头/摇头对第三方 App 是否可用。


### 5.3 Watch

- v1 依赖 iPhone **镜像**通知（iPhone 锁屏时才镜像到手腕）；iPhone 不在连接范围内则无法镜像，也无法执行按钮动作。**镜像不保证（✅F22）**：对 high 或 urgent 的 ask，N 秒内无 `delivered/seen` 回执 → 服务端**重发**并升级（提醒音/第二设备/可选 ntfy 纯文本）；因为超时只会回落到本地提示，重发的目的是**让你更可能及时看到**，而不是防止 agent 误执行。
- **独立 Watch App**（有自己的 APNs 注册，iPhone 不可达也能收到并回答）从 M6 **提前到 M2 验收后评估**：如果你经常把手机放在别处，就提前做。

### 5.4 AirPods / Siri

- **朗读（✅F23）**：开启「播报通知」后，**普通（无按钮）通知也会被 Siri 读出**；Apple 支持页写的是"佩戴耳机且锁屏时朗读时间敏感通知"，实测范围更宽（原因未查）。
- **语音回复**：Apple 称回复仅限支持回复的 App（如信息）；**语音回复/点头回应未测（F23）** → **AirPods 定位为提醒通道，答复走 Watch/手机**；Siri 快捷指令（App Intents："嘿 Siri，批准"/"拒绝"）**2026-12-23 真机试过，无效，已取消**。多条待办时先逐条朗读标题再确认；**只有 1 条且非 high 才直接执行**。
- 头部手势（点头/摇头）适用于 AirPods Pro 2 及更新机型、AirPods 4 等，用于接听与回复通知，是否能作用于第三方 App ⚠️待验证。
- 朗读内容只用**摘要**（"Claude Code 请求运行命令，中风险"），不念命令全文；**high 风险不允许语音批准**，只说"请查看手机"。

### 5.5 提醒与升级阶梯

`t₀` = **推送时刻** = Ask 创建 + 宽限期（默认 30 s；离开模式为 0；你在宽限期内本地答了则**永不推送**，见 5.6）。`t₀` 推送 → `t₀+45s` 同 collapse-id 重推（有声）→ `t₀+2min` 第二通道（可选；**多通道同时有效，先答者胜**）→ `TTL−60s` 最后提醒并给出"再给 5 分钟" → 到期 `expired`：hook/CLI **回落本地提示**，Hub 不替你拒绝。**已读（seen）后停止重提醒。** 重推/升级默认只对 high 或 urgent 开启。

### 5.6 何时推送到手机：宽限期与离开模式（D0 的推论）

目的：你坐在电脑前时不该每个提示都震一下手腕；你离开时又要立刻收到。

- **宽限期（默认 30 s，可配）**：hook 提交 Ask 后先等 `push_after_sec`；期间你在本地答了（`PostToolUse`，见 6.4）→ **永远不推**；到点未答才推。本地对话框全程并存（✅F2），**不增加你在电脑前的任何等待**。
- **离开模式**：手动开关（M1：`approve away on/off`），宽限期为 0、立即推。M4 加**自动判定**（macOS 的 HID 空闲时间 / 屏幕锁定状态，⚠️待验证）。**无头/远程机器上的 agent（没有"本地用户"）直接视为离开。**
- **判定不确定时宁可多推**：自动判定失败 → 按离开处理（多一次通知的代价远小于漏掉）。
- **一键关闭**：`approve off` → 所有 hook 立即回落本地（P7）。


---

## 6. 接入架构：Web 服务 vs MCP

> **结论：这不是二选一。Web 服务（HTTP API）是核心，MCP 是它的一个适配器。** "只做 MCP"不成立，下面说明原因，并给出各自适合的角色。

### 6.1 三种角色

| 角色 | 谁来触发 | 强度 | 适合什么 | 对应接入方式 |
|---|---|---|---|---|
| **① 镜像本地确认** | harness（确定性，模型无法绕过） | **镜像**：harness 问了才会出现，不新增阻塞 | "你不在电脑旁时，把 harness 本来就要问你的确认送到手机" | **hook → CLI → HTTP**（`PermissionRequest` + `PostToolUse` 撤销 + `Stop/SessionEnd` 兜底） |
| **② 主动提问** | 模型自己决定调用工具 | **自愿**（取决于模型是否照做） | 选择题、文本输入、"做完了/卡住了"、**agent 本来要停下来问你时改问手机**（协作式） | **MCP 工具**（或 CLI/SDK） |
| **③ 网关代理**（未来） | 流量必经的代理 | 强制（仅限经过代理的 MCP 流量） | 给第三方 MCP 服务器的工具加审批 | hub 作为 MCP 代理（TrueFoundry/Permit 的做法），v2 评估 |

**关键事实**：MCP 工具是**模型自愿调用**的，Hub 也**不试图拦住别的工具**——**Hub 不是安全边界**（D0）。一个被提示注入的 agent 不调用 `ask_human` 就去执行危险命令，由 harness 自己的权限系统（本地提示 / allow·deny 规则 / auto 分类器）负责；Hub 只在 harness **本来就要问你**时提供一条手机通道。hook 负责"镜像 harness 的提示"，MCP 负责"agent 主动问你"。

### 6.2 对比

| 维度 | 仅 Web 服务（HTTP + CLI） | 仅 MCP | **Web 核心 + MCP 适配器（推荐）** |
|---|---|---|---|
| 手机/设备端接口 | ✅ | ❌ **仍然需要 HTTP API**（手机不说 MCP；APNs 回调、配对、同步都是 HTTP）。所以"仅 MCP"在工程上不成立 | ✅ |
| 镜像 harness 的确认提示 | ✅ hook | ❌ MCP 看不到 harness 的权限提示 | ✅ |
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
| `ask_human` | `type: approval\|choice\|text`、`title`、`body`、`options[]`、`multi`、`text{…}`、`risk`、`ttl_sec`、`wait_sec`（默认阻塞到 TTL；`0` = 立即返回 pending） | `{id, status, binding_code, answer?}` |
| `await_human` | `id`、`wait_sec` | 同上 |
| `notify_human` | `title`、`body`、`level` | `{id}` |
| `cancel_human_ask` | `id` | `{status}` |

**不暴露**：回答接口、列出别人的 Ask、管理接口——这些只给设备令牌。

**长等待（✅F10/F13 实测）**：Claude Code 与 Codex 0.172 对**阻塞 150 s / 190 s 的 MCP 调用都正常返回**；Claude 的超时由 `MCP_TOOL_TIMEOUT` 控制，超时时模型看到 `timed out after Ns` 且客户端会发 `notifications/cancelled`；Codex 的 `tool_timeout_sec` 生效，且**文档写的默认 60 s 与 0.172 实测不符**（仍显式写出，不依赖默认值）；**progress 通知不会延长超时**。所以：`ask_human` **默认阻塞等待到 TTL 或客户端取消**；适配器必须处理 `notifications/cancelled` → 取消对应 Ask；仍保留 `wait_sec=0` + `await_human` 分段等待，作为超过客户端超时的兜底。MCP 的 Tasks 扩展（`input_required`）客户端支持不一，不作依赖。

**适配器协议要点（✅M0）**：
- Claude Code 2.1.355 连接时先发 `server/discover`（MCP 2026-07-28 修订）探测，失败后回落 `initialize`（F11）→ 适配器对**未知方法回 JSON-RPC 错误**，不能崩/挂。
- 每次 `tools/call` 带 `claudecode/toolUseId`（Claude）或 `callId/threadId/turn_id/model/sandbox_mode`（Codex，F14）→ 记为溯源字段 `provenance=harness-meta`（harness 提供，比 agent 自述可信）。
- **配置片段**：Codex 必须带 `mcp_servers.<name>.default_tools_approval_mode="approve"`（否则 `approval_policy="never"` 下直接失败，F12）与显式 `tool_timeout_sec`；Claude 在 allow 规则里加 `mcp__approval-hub__*`（F9：命中 allow 规则的 MCP 工具**不触发** PermissionRequest，不会递归；`mcp_server:{name,source}` 字段可用于识别）。
- Claude 的 Channels 权限中继在你的 Enterprise 账号上被组织策略封死（F8）→ 降为"个人账号可选适配器"，不进关键路径。

**安全规则（MCP 来源）**

1. `source=mcp`，界面显示"**agent 自述**"徽标；风险取 agent 申报值，hub 按小型规则表只**上调**不下调（仅影响手机端交互强度），脱敏照常生效。
2. **MCP 来源的答案绝不转换为 harness 的权限授予**（不产生 `allow`/`updatedPermissions`）。它只是"返回给模型的信息"；真正的放行仍由 harness 的权限系统决定。所以 MCP 的 `approval` 是"协作式确认"，不是闸门。
3. 返回文本必须明确且不可误读：`pending` 时写"**尚未获批，不要执行该操作；请调用 await_human**"；`declined/expired/deferred` 同理；人类写的 `comment` 标注为"用户说：…"。
4. 工具说明里给出**何时使用**的指引，并提供一段**可选的** `CLAUDE.md` / `AGENTS.md` 模板（"当你本来要停下来问我时，用 `ask_human` 问，这样我不在电脑旁也能回答"）——这是协作式约定，不是强制。

### 6.4 hook 接入（M1，镜像本地确认）

| 来源 | 映射为 | 备注 |
|---|---|---|
| Claude Code `PermissionRequest` hook | `approval`（source=hook） | 只在"本来要弹窗"时触发（✅F1/F7）；**本地对话框并存，先答者胜（✅F2）**：hook 先给出决定 → 对话框自动消失并按决定执行；**不输出 = 回落本地**（无输出 / `ask` / exit 2 / 非法 JSON / 超时 均如此）。`permission_suggestions` v1 不转成"批准并记住" |
| Claude Code `PostToolUse` hook（新增，极快、非阻塞） | **不产生 Ask**：撤销对应未决 Ask | ✅F3：本地先点"允许"时 PermissionRequest hook **不会被终止**（成孤儿，到会话退出才 SIGTERM）。用 `(session_id, tool_name, hash(tool_input))` 关联（✅F4：PostToolUse 与 PermissionRequest 的 `tool_input` 完全一致；PermissionRequest 自身没有 `tool_use_id`），标记 `cancelled(answered_locally)` 并撤回手机通知；PostToolUse 先于 hook 返回的竞态 → Ask 已 answered 时忽略 |
| Claude Code `Stop` / `SessionEnd` hook（新增，兜底） | 撤销该 `session_id` 下所有未决 Ask | `cancelled(session_ended)`。本地点"拒绝"或 hook 超时时 hook 会收到 SIGTERM → CLI 主动 cancel（✅F3） |
| Claude Code `PreToolUse` hook，matcher=`AskUserQuestion` | `choice`（source=hook） | ✅F6：`permissionDecision:"allow"` + `updatedInput.answers` 可代答，**无本地对话框**。⚠️ PreToolUse 先于工具执行，**hook 阻塞期间本地问题可能不会出现**（推断，未实测）→ 为遵守 D0：**只在离开模式下等手机，且有等待上限**；上限到 → 不输出决定，本地问题正常出现；在场时立即返回、不阻塞。多选/"Other"/`-p` 待 M1 测 |
| Claude Code `Notification` hook | `notify`（M3） | "Claude 在等你"——纯提醒，无答复 |
| Codex `PermissionRequest` hook | `approval`（source=hook） | 只支持 allow / deny + message。**用户级 hook 首次必须在 `/hooks` 里人工信任；未信任时在 `exec` 中静默跳过且无任何警告（✅F15）→ `approve doctor` 检测"已声明未信任"**；我不会用 `--dangerously-bypass-hook-trust` |
| Codex 的 `notify` 配置（回合结束） | `notify` | ⚠️待核对 0.172 的事件格式 |
| 脚本 / CI | CLI `approve ask` / HTTP / SDK | CI 后续可用 OIDC 身份代替静态 token |

**不做（D0）**：PreToolUse 硬规则 / 兜底门、服务端放行策略。**Auto mode（✅F7）**下分类器放行的调用 harness 不会问你，所以也没有东西镜像到手机；`approve doctor` 仅提示这一点（A20）。**无头运行**（`claude -p`、`codex exec`）里本来会提示的调用会被 harness 自动拒绝（✅F1），Hub 是唯一能把它救回来的人工通道（A21）。

### 6.5 答案 → harness 输出（已按官方文档核对，并经 M0 实测）

| 答案 | Claude Code | Codex |
|---|---|---|
| accept·allow（once） | `decision.behavior=allow` | 同左 |
| accept·allow + scope=session | **v1 不提供**（手机批准只做 allow once）。将来如做：`allow` + `updatedPermissions`（addRules，destination=session） | 将来如做：降级为 allow once（Codex 禁止 `updatedPermissions`，会 fail closed） |
| decline | `behavior=deny` + `message`（含原因预设与说明；✅F5：`message` 原样送达模型） | 同左 |
| decline + stop（人明确选择"停止"） | `deny` + `interrupt:true`（✅F5：`-p` 下终止本轮） | **不带 interrupt**（Codex 禁止），靠 message 说服停止 |
| defer / expired | **不输出决定**——回落本地提示，agent 与没装 Hub 时一致 | 同左 |
| hub 不可达 / 出错 / 已 `approve off` | **不输出**→ 回落本地终端提示（Hub **不提供**"替人拒绝"的开关）。**不要使用 `ask` 这个值**：它同样回落本地，但官方文档只列了 allow/deny | 同左 |

要点：Claude 的 `PermissionRequest` 只在"本来要弹窗"时才触发，已有 allow 规则的工具不会进 hub，deny 规则优先于 hook；hook 的 `timeout` 必须 ≥ Ask 的 `max_total_sec`（超时同样 SIGTERM，✅F3）。


### 6.6 SDK 与其他

Node/Python 薄 SDK（同样只封装 HTTP）；webhook 回调（v2，需处理 SSRF）；OIDC 工作负载身份（v2，供云端/CI agent 免静态令牌）。

---

## 7. 安全模型

### 7.1 信任边界

`agent（半可信，可能被提示注入）` ─ `hub（云）` ─ `Apple APNs` ─ `你的设备` ─ `你`

### 7.2 威胁与对策

| 威胁 | 对策 | 里程碑 |
|---|---|---|
| agent 被注入后说谎（标题写"跑测试"，实际删库） | hook 来源的内容由 harness 生成；hub 按一份小型规则表对命令**上调**风险（仅影响手机端交互强度）；MCP/API 来源明确标记自述 | M1 |
| agent 想自己批准自己 | agent 令牌只能创建/读取/撤回**自己的**请求，无法回答 | M1 |
| **agent 干脆不问**（MCP 是自愿的） | **不属于 Hub 的职责（D0）**：Hub 不是闸门，安全边界是 harness 自己的权限系统；Hub 只镜像 harness 本来就会问的确认 | — |
| 偷/猜令牌 | 256 位随机令牌，库里只存哈希；每 agent 独立；可即时吊销（**吊销即取消其排队中的 Ask**）；新来源 IP 告警 | M1/M4 |
| **租户隔离缺陷**（用户 A 读/答用户 B 的 Ask）（v0.5） | P10：所有查询强制 `user_id`；对象 ID ≥128 位；越权一律 404；**跨租户契约测试进 CI**（F7） | M1 |
| **发送密钥泄漏后被用来刷屏或钓鱼**（伪造"批准付款"）（v0.5） | 发送密钥无权回答/管理（P11）；所有 key 来源的内容一律标"由『key 名称』自述"；新来源标记；速率与日配额；`notify_only` key 不能创建 approval；一键暂停/轮换（F3/F4） | M1/M2 |
| **批量脚本注册 / 账号枚举**（v0.5） | App Attest 证明 + 限速 + 同一种 `401`（F1/F2） | M1/M2 |
| **运营者或被攻破的 hub 读到所有用户的内容**（v0.5） | 最小载荷默认开；日志脱敏；正文短保留；E2E 内容加密作 M4+ 选项（F12，第 12 节 #26） | M2/M4 |
| 答案重放 / 串单 | 请求级 nonce + agent 生成的 `challenge` + 单次有效 | M1/M4 |
| **hub 被攻破** | **L2：设备密钥（Secure Enclave）签名答案；agent 端用配对时固定的公钥验签**；签名内容 = `{ask_id, challenge, payload_hash, option_id, ts}`；手机端用**自己对所展示内容算出的哈希**签名（所见即所签） | M4 |
| 手机被盗 / 手表未锁 | App Face ID 锁、设备密钥 `ThisDeviceOnly`、一键吊销设备（**吊销即撤销其待办，agent 侧回落本地提示**）、`approve off` | M4 |
| 内容经过 Apple 服务器 | **最小载荷模式**：推送只带 id+通用标题，NSE 向 hub 取回全文；锁屏隐藏预览 | M4 |
| 命令里带密钥 | 服务端对常见密钥格式脱敏后再展示/落日志；哈希基于原文 | M1 |
| 欺骗性文本（零宽/双向控制符/同形字符/超长） | 纯文本渲染；剥离控制与双向字符；截断并明示"还有 N 字符"；非 ASCII 同形字符告警；不渲染可点击链接 | M1 |
| 误触 | 风险分级（见 5.1）；可选"撤销窗口" | M2/M4 |
| **一键写入永久规则**（社区工具的"Always"） | **v1 不提供**（手机批准只做 allow once）；将来的 grant 必须显示将要写入的**确切规则**，high 永不允许，仅限精确哈希或收窄模式 | 后续 |
| 审批疲劳 | 分级交互；**宽限期 + 离开模式**减少不必要的推送（5.6）；批量只允许 low；待办上限；连续被拒熔断 | M1–M4 |

### 7.3 信任等级

- **L1（M1–M3）**：Bearer 令牌 + nonce，hub 可信。足够个人使用，但 hub 被攻破 = 能伪造批准。
- **L2（M4）**：设备签名 + agent 验签，hub 不可信。**Schema 从 M1 就预留 `challenge`/`signature` 字段**，避免后期破坏性迁移。

---

## 8. Edge Case 清单

> 共 **91 条**（v0.5 新增 17 条：F 组；v0.4 新增 8 条、修订 19 条；★ = v0.3/v0.4 新增或修订过，v0.3 的 66 条见第 0 节）。每条标了处理方式与对应里程碑（M0–M6，见第 11 节）。M0 已完成，原标 M0 的条目已按实测结论改写。

### A. Agent 侧

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| A1 | agent 被终止/崩溃 | SIGTERM → CLI 主动 cancel；SIGKILL → 长轮询断开，**lease 超时**后 hub 标记 `cancelled(agent_gone)`，手机端置灰 | M1 |
| A2 | harness 重试/重复请求 | 有 `idempotency_key` 则幂等；无则仅在 pending 内按 `payload_hash+thread` 去重；**已回答的永不复用** | M1 |
| A3 ★ | hub 不可达/超时 | 客户端 `fail_mode` 只有 `ask-local`：**回落 harness 的本地提示**（hook 不输出决定）；Hub **不提供**"替人拒绝"的开关；**禁止 fail-open**（绝不输出 allow）；`require_delivery` 让"无处可推"立刻返回并回落 | M1 |
| A4 | 展示内容与实际执行不一致 | hook 来源可信；MCP/API 来源标"自述"；`payload_hash`；L2 的所见即所签 | M1/M4 |
| A5 | 注入式/欺骗性文本 | 见 7.2（纯文本、剥离、截断、同形字告警） | M1 |
| A6 ★ | 洪水/死循环 | 每令牌限流 + **每 agent 待办上限 50**；超限折叠为"agent X 有 N 个待办"摘要；连续被拒 N 次熔断 | M1/M4 |
| A7 ★ | 令牌泄漏 | 每 agent 独立令牌；范围限制；即时吊销，**吊销时自动取消其所有排队中的 Ask** | M1/M4 |
| A8 ★ | 并行子 agent / 同会话多请求 | `thread` 分组；"全部批准/全部拒绝"**仅限 low**，且批准必须逐项可见 | M2 |
| A9 ★ | 超长等待（你在睡觉） | TTL 上限 24h；客户端自动重连长轮询；**harness hook 超时必须 ≥ `max_total_sec`**；到期 `expired` → 回落本地提示（agent 停在本地提示上等你，与没装 Hub 时一样） | M1 |
| A10 | agent 改主意 | `cancel` / `replaces`（旧通知被替换） | M1 |
| A11 | agent 重启后恢复等待 | 按 `thread` 查询自己未决的 Ask | M1 |
| A12 ★ | 敏感文本（OTP/密码/令牌） | **默认不支持经由模型可见路径索取**（MCP 规范明确禁止经表单索取密码/密钥/令牌，我们的答案同样会进入 agent 上下文）。仅允许"由 harness/工具层消费、不进入模型上下文"的场景，或改走带外/URL 模式；允许时：不进审计/日志，agent `ack` 后销毁 | M3 |
| A13 ★ | **并发请求时分不清是哪个** | 每个 Ask 生成**短绑定码**（2 位，去掉易混字符，pending 内唯一，如 `K7`），**同时显示在手机通知和 agent 侧**（Codex `statusMessage`、hook 的 stderr 等，能显示就显示）；同时抵御"推送疲劳式误批" | M1/M2 |
| A14 ★ | 轮询纪律 | 同一 Ask **同时只允许一个等待者**；非长轮询客户端遵循 `interval`/`slow_down`；Ask ID ≥128 位 | M1 |
| A15 ★ | agent 把"pending"当成"批准" | 每个响应都带显式 `status`；MCP 返回文本明写"尚未获批，不要执行"；`mode: async`：立即返回 pending，稍后用同一 ID 取回 | M1/M3 |
| A16 ★ | **hub 自己的 MCP 工具触发 `PermissionRequest` → 递归审批** | ✅F9 实测**不会发生**：命中 allow 规则的 MCP 工具 0 次触发 PermissionRequest；配置片段仍把 `mcp__approval-hub__*` 加入 allow 列表，hook 对该前缀豁免作保险 | M1/M3 |
| A17 ★ | 模型无视 pending 继续执行，或根本不调用 `ask_human` | Hub 本来就不是闸门（D0）：MCP 路径是协作式；返回文本与工具描述尽量不可误读；安全边界在 harness 自己的权限系统 | M3 |
| A18 ★ | MCP 客户端的工具超时短于 TTL | ✅F10/F13：Claude 与 Codex 对 150–190 s 阻塞调用均正常；**默认阻塞**，客户端超时/取消时处理 `notifications/cancelled`；`wait_sec=0` + `await_human` 作兜底；Codex 片段显式写 `tool_timeout_sec` | M3 |
| A19 ★ | 本地先点"允许"后手机上的请求还挂着；PostToolUse 先于 hook 返回；同一调用重复出现导致关联键歧义 | ✅F3/F4：`PostToolUse` 按 `(session_id, tool_name, hash(tool_input))` 撤销对应 Ask 并撤回手机通知；`Stop/SessionEnd` 撤销该会话全部未决 Ask；Ask 已 answered 时忽略迟到的 PostToolUse；关联键歧义 → 取**最新**的 pending | M1 |
| A20 ★ | auto mode 下 `PermissionRequest` 静默（分类器已放行，0 次触发，即使 hook 设为 deny） | ✅F7：不是 bug——harness 没问你，就没有东西需要镜像。`approve doctor` 仅提示"你当前在 auto mode，只有被询问的调用会出现在手机上"；不做兜底门（D0）。待补：分类器**拦下**调用时是否触发 PermissionRequest（M0b） | M1 |
| A21 ★ | 无头运行（`claude -p`、`codex exec`）；Codex hook 未被信任 | `-p` 下"本来会提示"的调用被 harness 自动拒绝（✅F1）→ Hub 是唯一人工通道，hook 在这些模式下同样生效；Codex 未信任的 hook **静默跳过无警告**（✅F15）→ `approve doctor` 检测"已声明未信任"并指引你在 `/hooks` 里信任（需你手动，我不会绕过） | M1 |

### B. 人与设备

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| B1 ★ | 手机离线/飞行模式/Watch 离开 iPhone | APNs 存储转发（`apns-expiration`=TTL）；`last_seen` 心跳；第二通道升级；无可达设备时 `undeliverable`（hook 侧即回落本地）；**镜像按钮的动作实际在 iPhone 上执行（✅F20）**，iPhone 不可达时 Watch 无法答题 → 评估独立 Watch App | M2/M4 |
| B2 ★ | 通知权限被关 / Focus 勿扰 | time-sensitive 仅给 high/urgent；✅F22：勿扰下 time-sensitive 只穿透 iPhone，**Watch 一条都没收到** → 引导把 App 加入 Focus 白名单；Diagnostics 页自检；**不依赖 Critical Alerts**（需 Apple 特批） | M2/M5 |
| B3 | 手机和手表同时回答 | 原子"首答胜出"；后者 409，界面显示"已由 iPhone 处理"；collapse-id 替换其他设备上的通知 | M1/M2 |
| B4 | 误触 | 风险分级 + 可选撤销窗口 | M2/M4 |
| B5 ★ | 手机被盗 | App 锁、设备密钥不出设备、吊销设备（**其待办自动撤销，agent 侧回落本地提示**）、`approve off` 冻结 | M4 |
| B6 ★ | 过期后才回答（late） | 不生效；界面明示"已过期，agent 已回落本地提示"；记入审计 | M1/M2 |
| B7 ★ | 通知上点了按钮但当时没网 / 锁屏时网络慢 | **入本地持久队列**（`ask_id` + `idempotency_key`）→ 后台 URLSession（系统托管）+ 进程内快速路径（`beginBackgroundTask`，超时 ≥45 s）→ 失败退避重试；**看门狗**：任务长时间 `running` 且 0 字节 → 取消重发。✅F27：锁屏时首个请求可能先等 8.5 s（早先 3 次在 25 s 上限处失败）；✅F28：后台 session 机制可用，但对个别主机曾卡死；"App 被挂起/杀死后系统回调"⚠️待验证（M1 用真实 Hub 域名测）。**hub 的"已批准 ✓"替换推送就是送达确认**；20 秒收不到确认 → 本地通知"⚠️ 未确认送达" | M2 |
| B8 | 通知堆积 | `thread-id` 分组、同 id 折叠、App 内按风险/时间排序 | M2 |
| B9 ★ | 提醒与升级 | 见 5.5；已读停止提醒；**多通道同时投递，先答者胜**；回复绑定 Ask ID，**歧义的文本回复拒绝**；相同推送 5 秒内去重 | M2/M4 |
| B10 ★ | AirPods | ✅F23：开「播报通知」后普通通知会被读出；**AirPods 只做提醒通道**；语音批准（App Intents）**已取消（2026-12-23 真机无效）**；high 一律"请看手机" | M6 |
| B11 ★ | 睡眠/静音时段 | `quiet hours` 策略（按 agent）：`defer`（默认，不打扰，请求保持 pending 到 TTL，随后回落本地）/ `deliver`；high 可单独例外。**无"自动拒绝"选项**（D0） | M4 |
| B12 ★ | 你正坐在键盘前，却被手机打扰；或终端被 hook 阻塞 | ✅F2：hook 阻塞期间**本地对话框照常显示**（不阻塞你）；打扰问题由 **宽限期推送 + 离开模式**（5.6）解决；`approve off` 一键关闭 | M1/M4 |
| B13 | 无障碍与语言 | 中文为主；Dynamic Type、VoiceOver | M2 |
| B14 ★ | Watch 屏幕小 | 选项标签 ≤12 字、摘要 ≤2 行、全文在 App；**主要选项固定排前两位**（✅F21：不滑动只能看到 2 个动作） | M2 |
| B15 ★ | 在 Watch 上不方便打字就想拒绝 | **拒绝原因预设**：范围不对 / 参数可疑 / 环境错误，一键回传给 agent（Permit 的做法） | M2 |
| B16 ★ | 来不及看完就要过期 | 最后 60 秒通知上提供"**再给 5 分钟**"，累计上限 1 小时，且**不得超过客户端声明的 `max_total_sec`**（否则 harness 先超时） | M2 |
| B17 ★ | **点了按钮却没人收到**（动态 category 被 App 启动时覆盖；Watch 镜像丢失）——通知消失，用户以为已答复 | ✅F26：App 启动**合并** category；ask 的状态**只由服务端收到的答案决定**——投递回执、通知消失都不算；Hub App 内有"待处理列表"兜底，未答 Ask 按 5.5 重发 | M2 |
| B18 ★ | 推送时机：宽限期内你回到电脑本地答了；离开模式误判 | 宽限期内本地答 → 永不推（`PostToolUse`）；已推出后本地才答 → 撤回通知并显示"已在电脑上处理"；离开模式判定失败 → 按离开处理（宁可多推）；`approve off` 立即生效 | M1/M4 |

### C. 决策语义

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| C1 ★ | "以后都允许"（授权范围） | **v1 不做**：手机批准只做 allow once（你已确认）；"以后都允许"交给 harness 自己的 allow 规则。将来的 grant（v2）：键用**参数哈希**或受限模式、**不适用 high**、≤1h、多规则重叠取**最严**、**写入前显示确切规则**、可一键撤销、全程审计 | 后续 |
| C2 ★ | 带说明的拒绝/批准 | `comment` 字段；通知上的文本输入 action；回传给 agent 时标为"用户说：…"。**`decline+comment`（反馈）≠ `respond`（替换工具结果）**：对有副作用的动作不提供 respond | M3 |
| C3 | 改参数后批准（`updatedInput`） | 仅 Claude 支持，Codex 明确禁止；放入 v2 | 后续 |
| C4 ★ | 超时默认值 | 无 `on_timeout` 选项：到期一律 `expired`，hook/CLI 回落本地提示；不存在"超时默认批准/拒绝" | M1 |
| C5 ★ | 重复提交答案 / 看到的是旧视图 | 客户端幂等键；同设备同答案 → 200；冲突 → 409；`expected_version` 不符 → 409 并返回最新；多决策按**稳定 ID**对应，不按位置 | M1 |
| C6 | 多选与数量约束 | `multi/min/max` 服务端校验 | M3 |
| C7 ★ | 文本校验 | 按第 3.6 节的 schema 子集在**写入前**校验；不合法时 App 内提示重输；人类答案带 `human:true` 标记 | M3 |
| C8 ★ | 链接式回答（ntfy/邮件） | 一次性签名、仅 POST、受 `HUB_LINK_MAX_RISK` 限制、日志脱敏；操作按钮只带**只发布**权限；**ntfy iOS 操作按钮是否可用仍未证实（F16，官方 issue 互相矛盾）→ 不再把 ntfy 当"带 Watch 按钮"的通道，只保留为纯文字提醒 + 链接的降级通道**；过渡方案 Pushcut 或直接 M2 自有 App | M1 |
| C9 | 批量问题（一次问 5 件事） | `ask_many`/摘要卡片（v2） | 后续 |
| C10 | 答案词汇升级后旧 agent 不认识 | `capabilities` 协商；未知 effect 一律视为 deny | M1 |
| C11 ★ | 人想"先放一放"，既不是同意也不是拒绝 | `answer.action=defer`；hook 场景**不输出决定、回落本地提示**，API/MCP agent 收到独立状态，可稍后重问 | M1 |
| C12 ★ | 提问的字段与校验各写各的 | `choice`/`text` 采用 MCP elicitation 的 JSON Schema 子集（3.6）；将来 hub 可作为 elicitation 接收端 | M3 |
| C13 ★ | `AskUserQuestion`（`choice`）经 PreToolUse 代答会**阻塞本地问题** | 只在离开模式下等手机并设上限；上限到 → 不输出决定，本地问题照常出现；在场时立即返回（6.4）；⚠️ 本地问题在 hook 阻塞期间是否可见需实测 | M3 |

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
| D12 ★ | 开发与生产推送环境 | sandbox/production 分设备记录；TestFlight 与 Xcode 安装用不同环境；✅F25 sandbox 已通，production（`aps-environment: production` + `api.push.apple.com`）待测 | M2 |
| D13 ★ | App 丢了推送 / 离线期间状态变化 | **推送只是提示**：App 保存 `seq` 游标，启动/回前台/定时调用 `GET /v1/asks?after_seq=` 对账；每个 Ask 有 `version`，答案带 `expected_version` | M2 |
| D14 ★ | 动态 category 越积越多 | 选项集哈希复用同一 ID；设上限并在 NSE/App 启动时清理最旧的（系统对 category 数量的限制 M2 实测）；启动时合并而非覆盖（B17） | M2 |
| D15 ★ | 设备/网络环境差异（国行"无线数据"权限、Focus 白名单、个别主机在某些 Wi-Fi 下卡死） | ✅F24/F28：App 内 **Diagnostics 页**（通知授权、时间敏感授权、无线数据、Focus 提示、Hub 可达性：Wi-Fi 与蜂窝各测一次）；M2 部署后用真实 Hub 域名复核 | M2 |

### E. 隐私与安全（补充）

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| E1 ★ | 内容经过 Apple 服务器 | 最小载荷模式（见 7.2）：推送只带 id + 通用标题，NSE 向 hub 取回全文；**多用户后默认开**（原"默认值待你决定"，见 F12、第 12 节 #5/#26） | M2/M4 |
| E2 | 命令含密钥 | 服务端脱敏 | M1 |
| E3 | hub 被攻破 | L2 签名 | M4 |
| E4 | 重放 | nonce + challenge + 单次有效 + 时间戳 | M1/M4 |
| E5 | 设备配对 | `approve pair` 生成一次性配对码/二维码；App 登记设备公钥；可见设备列表与吊销 | M2/M4 |
| E6 | 日志泄露 | 不记令牌、签名链接、secret 文本 | M1 |
| E7 | 审计防篡改 | 哈希链（可选） | M5 |

### F. 多用户与身份（v0.5）

| ID | 场景 | 处理 | 里程碑 |
|---|---|---|---|
| F1 ★ | 注册洪水 / 没有真实 App 的脚本批量开户 | 开户必须带 **App Attest** 证明（⚠️待验证）；按 IP/设备限速；未绑定推送 token 的账号 N 天后清理；全局"暂停开户"开关 | M1/M2 |
| F2 ★ | 标识码被猜/枚举 | `hub_id` 只用于路由、不授权；所有认证失败**同一种 `401`、同样耗时**，不泄露账号是否存在；按 IP 与按 `hub_id` 双重限速 | M1 |
| F3 ★ | 密钥泄漏（贴进日志、仓库、聊天、截图） | 固定前缀 `ahk_`；只存哈希；每 key 独立；App 显示"最近使用时间/来源"；异常来源提醒；一键暂停/轮换；⚠️是否加入 GitHub 等的 secret scanning 合作计划待核对 | M1/M2 |
| F4 ★ | 泄漏后被用来刷屏或**钓鱼**（伪造"批准付款"） | 所有 key 来源的内容一律标**"由『key 名称』自述"**，系统消息与 agent 消息视觉区分；新 key 的前 N 条标"新来源"；approval 必须显示 key 名称 + 绑定码；每 key 速率与日配额；`notify_only` key 不能创建 approval；通知上可直接"暂停此 key" | M1/M2 |
| F5 ★ | 一个用户多个 agent / 多台机器 | 每个 agent 一把 key（命名、范围、配额）；通知按 key 分组（`thread-id`），可按 key 静音 | M2 |
| F6 ★ | 发送密钥越权（试图回答 Ask / 管理 key / 读别人的数据） | 发送密钥只能创建、读取、撤回**自己这把 key 创建的**对象；其余一律 403/404；回答与管理只认设备凭证（P11） | M1 |
| F7 ★ | 租户隔离缺陷（A 读到 B 的 Ask） | 所有查询强制带 `user_id`；对象 ID ≥128 位；越权一律 **404**（不用 403，防枚举）；**跨租户契约测试进 CI**（A 的 key/设备访问 B 的每一种资源）；推送按设备 token 路由，不接受客户端指定目标 | M1 |
| F8 ★ | 换手机 / 重装 / 丢手机 | 见 3.7"恢复"：iCloud Keychain 同步或 128 位恢复码；否则视为新用户，旧 key 全部失效、agent 得到 `401` 并回落本地；丢手机 → 其他已配对设备或恢复码可吊销旧设备 | M2/M4 |
| F9 ★ | 卸载 App / 关闭通知 / APNs token 失效 | APNs 410 → 设备标记不可达；`require_delivery` 立即返回 `undeliverable`；账号长期不可达（N 天）→ 冻结推送并停止长轮询，agent 回落本地 | M2 |
| F10 ★ | 删除账号 | **应用内**"删除账号与数据"（App Store 要求支持账号创建的 App 提供应用内删除入口，审核指南 5.1.1(v)，⚠️待核对）：立即吊销全部 key 与设备、清除 Ask 正文与元数据，仅保留法律/滥用处理所需的最小记录并写明期限；此后 agent 得到 `401` → 回落本地 | M2/M5 |
| F11 ★ | 资源公平（噪声邻居、长轮询占连接） | 每用户并发等待者上限、待办上限 50（A6）、存储与请求量配额；全局熔断；超额 `429 + Retry-After`，CLI 视为错误并回落本地；按用户限速，防止单个用户拖垮共用的 APNs 通道 | M1/M5 |
| F12 ★ | 运营者能看到所有用户的内容 | **最小载荷默认开**（E1）；日志脱敏；运营者访问需审计；请求正文短保留（D8）；**内容端到端加密作为 M4+ 选项，Q11 重新评估**（代价：服务端无法对命令做风险上调，只剩 CLI 本地规则表）；隐私政策与数据说明 | M4/M5 |
| F13 ★ | 共用同一个 APNs key / Bundle ID 的集中风险 | 单一 Team 的 `.p8` 服务所有用户：密钥泄露 = 全体受影响 → 平台 secrets、轮换手册（D11）、失效告警；production 环境与 App Review 要求（通知内容、隐私标签）单列检查表 | M2/M5 |
| F14 ★ | 版本演进与多种客户端 | `/v1` 只增不改；`GET /v1/capabilities` 返回配额与支持的 type；App 最小版本门槛（D9） | M1 |
| F15 ★ | 运营者停服 / 改版 / 封号 | 回落本地使 agent 不受影响；服务状态页；停服公告期；**自托管是退路**（Q22 已定：App 可配置服务器地址，服务端同一份代码可自行部署，见 9 节） | M5 |
| F16 ★ | **自托管服务器无法直接给官方 App 推送**：APNs 只接受 App 所属 Team 的 `.p8`，topic 必须是该 App 的 Bundle ID | 两条路都支持：**(a) 官方推送中继**——自托管服务器只把"不透明唤醒载荷"（`ask_id` + 自己的服务器地址，**不含任何内容**）发给官方中继，由中继转 APNs；App 的 NSE 再从**自己的服务器**取回内容，官方中继看不到内容；**(b) 自行编译 App**（自己的 Team / Bundle ID / `.p8`），完全不依赖官方。默认 (a)；中继只接受登记过的自托管实例，并按实例限速；中继不落内容 | M2/M5 |
| F17 ★ | App 连接多个服务器 / 被诱导填入恶意服务器地址（二维码钓鱼） | 账户 = `(server_url, hub_id)`，App 可同时连官方与自托管；添加服务器时**显示完整主机名并要求确认**，首次连接标"新服务器"；一律按"agent 自述"展示内容（F4）；官方中继对未登记实例拒绝转发 | M2 |


---

## 9. 部署与运维概要

- **推荐**：Fly.io 单机 + 持久卷 + Litestream 备份到对象存储。SQLite 与进程内长轮询等待者要求**单实例**；扩容留到 Postgres 之后。
- 备选：GCP Cloud Run 需要改成无状态（长轮询靠数据库轮询），复杂度更高，不推荐 v1 采用。
- 域名与 TLS（**你于 2026-12-22 决定：用已有的 `bonesoul.com` 建子域，不另买域名**）：官方服务用 **`unstick.bonesoul.com`**——官网（隐私政策、支持页）与 API（`/v1/*`）同一主机，Universal Link 的关联域也用它；**提议**：自托管用户的官方推送中继用 `unstick-relay.bonesoul.com`（单层子域，平台签发的单主机证书即可，不需要通配符）。DNS 记录由你在自己的 `bonesoul.com` 面板创建（先确认这两个子域未被占用）；我不查询、也不改动该域名的 DNS，创建记录前会先问你。M1 的本地开发与测试不依赖这个域名；M2 部署后用它复核 F28（个别主机卡死）与 B7。agent 与手机都只走 HTTPS。**注意**：`bonesoul` 会永久留在 Bundle ID 里（用户看不到）；服务器地址在 App 里可配置（F17），以后换域名只需迁移服务器，不必换 App。
- 秘密：APNs `.p8`、`HUB_SECRET` 放平台 secrets，不进镜像、不进仓库。（M0 期间 sandbox 的 `.p8` 只在本机项目目录：权限 600、已 `.gitignore`、从未被读取或打印；上云前移出项目目录。）
- **不依赖任何第三方托管服务**（HumanLayer 托管关停的教训）。
- **多租户容量（v0.5）**：v1 仍是单实例 + SQLite，足以服务早期用户，但每个用户都有配额（F11）；规模上来后迁 Postgres（D3）。**一个 Team 一个 `.p8` 服务全部用户**（F13）。
- **运营模式（你于 2026-12-22 决定）**：**先官方托管，同时支持自托管**。同一份服务端代码可自行部署（v1：单实例 + SQLite，一个容器）；App 内可配置服务器地址（默认官方）。**自托管的推送**走 F16 的两条路：官方推送中继（只转发不含内容的唤醒载荷）或自行编译 App。因此 **"最小载荷 + NSE 取数"不再是 M4 选项，而是 M2 必需**。
- **发布与合规清单（v0.5，需你决定首批用户范围，我只列检查项，不是法律意见）**：隐私政策与数据保留说明、应用内账号删除（F10）、App 隐私标签、production 推送环境（D12 行）、目标用户所在地区的隐私与数据出境要求（⚠️待核对）。

## 10. 测试策略

| 层 | 内容 |
|---|---|
| 单元 | 状态机（属性测试：任意事件序列下"最多一个终态"）、分类器、脱敏、校验、schema 子集 |
| 集成 | 假手机（自动答题）+ 真 hub + 真 CLI 子进程；假 APNs（本地 HTTP/2） |
| MCP | 用真实 MCP 客户端（Claude Code、Codex）做端到端；超时、pending 分段等待、递归审批豁免 |
| 混沌 | 等待期间重启 hub；APNs 全部失败；网络抖动；时钟跳变 |
| 契约 | 用官方文档的输入样例回放 Claude/Codex hook；版本升级时回归 |
| 真机清单（手工） | 锁屏/Watch 镜像/Focus/飞行模式/AirPods/多设备竞态，每个里程碑验收一遍；**M0 暴露的回归项**：App 冷启动后点动态按钮不丢（F26）、锁屏点按钮的送达延迟（F27）、后台 URLSession 在 App 被挂起/杀死后的回调（F28）、宽限期内本地先答则永不推送（B18） |

---

## 11. 执行计划

> 估时为**粗略工作日**，假设一人开发 + 你按里程碑验收。**每个里程碑结束 → 你验收 → 再开下一个。**

```
M0 验证实验 ──► M1 核心 hub ──► M2 iOS+Watch ──► M3 丰富决策+MCP ──► M4 加固 ──► M6 Siri/AirPods/Watch App
                     └──────────► M5 部署与运维（M1 完成后即可并行起步）
```

| 里程碑 | 目标 | 交付物 | 覆盖 | 验收标准 | 估时 | 需要你 |
|---|---|---|---|---|---|---|
| **M0 验证实验 ✅ 已完成（2026-12-22）** | 把所有"⚠️待验证"变成事实 | `docs/FINDINGS.md`（F1–F28）+ `m0/evidence/` 原始日志：Claude/Codex hook 与 MCP 行为、auto mode、Channels、真机 4 轮 + APNs/NSE/锁屏网络/后台 URLSession | A18 B10 B12 B1 C8 5.2–5.4 6.3–6.4 | 结论见 FINDINGS §0。**仍待（可选）**：R-C1（Codex `/hooks` 信任）、R-RC1（Remote Control）、R-N1（ntfy）由你做；M0b 由我做（auto 分类器拦下调用时是否触发 PermissionRequest、`AskUserQuestion` 多选/Other、PreToolUse 阻塞时本地问题是否可见、交互模式 MCP >2 分钟） | 已完成 | — |
| **M1 核心 hub（通用模型）** | 在 Ask/Answer 模型上重做领域层 | 服务（**多租户数据模型 user/device/key、`/v1/register`、发送密钥管理、跨租户隔离测试**）+ CLI + Claude/Codex hook（**`PermissionRequest` + `PostToolUse` 撤销 + `Stop/SessionEnd` 兜底**）；**回落本地**语义；**宽限期推送 + 手动离开模式 + `approve off`**；全套单元/集成/混沌测试；`seq`/`version`/显式 `status`/≥128 位 ID/绑定码/单一等待者/defer；**不含** PreToolUse 硬规则、grant、服务端放行策略 | A1–A3 A5–A7 A9–A11 A13–A16 **A19–A21 B18** **F1 F2 F6 F7 F11 F14** B3 B6 C4 C5 C8 C10 C11 D1 D5 D6 D9 E2 E4 E6 | 全部自动化测试通过（含**跨租户隔离测试**）；真机跑通"Claude 发起 → 过渡通道 → 手机回答 → 回到 agent"；**本地先答 → 手机请求被撤销；Hub 关停/不可达 → 与没装 Hub 时行为一致**；hub 重启中途不丢请求 | **6–7 天**（D0 缩小了范围，但新增 PostToolUse 关联、宽限期与多租户；粗估） | 审核 API；选云厂商 |
| **M2 iOS + Watch** | 正式的手机端 | iOS App（**服务器地址可配置（默认官方）、NSE 取数（最小载荷）、开户引导（标识码/密钥展示、复制 agent 配置片段与二维码、新来源标记）、key 管理、账号删除与恢复**、配对、待办列表、详情、Face ID、通知按钮、**NSE 动态 category（合并式注册 + 上限清理）**、**本地持久队列 + 后台 URLSession + 进程内快速路径 + 看门狗**、回执、**seq 增量同步、拒绝原因预设、再给 5 分钟**、**Diagnostics 页**）、APNs 通道、TestFlight | A8 B1 B3 B4 B6–B9 B13–B17 D4 D12 D13 **D14 D15** E1 E5 **F1 F3–F5 F8–F10 F13 F16 F17** | 真机清单全绿：锁屏一键、Watch 镜像一键、两端抢答、飞行模式恢复、过期后点击、通知回执；**冷启动后点动态按钮不丢（F26）、锁屏点按钮能送达（F27）**；**M2 验收后决定是否提前做独立 Watch App** | 9–12 天（+ 开户引导、key 管理、App Attest、账号删除/恢复；粗估） | Bundle ID 与 App 名称**已定**（`com.bonesoul.unstick` / Unstick，第 12 节 #28），但 Apple 后台注册 App ID 与创建 App 记录**需你批准后再做**；`.p8`（M0 的 sandbox key 可沿用，production 待测）；TestFlight 安装 |
| **M3 丰富决策 + MCP** | 不止批准/拒绝；让只会 MCP 的 agent 也能用 | `choice`/`text`/`notify`、`comment`、**`approve mcp` 本地 stdio 适配器（4 个工具，默认阻塞 + `notifications/cancelled`）**、**`AskUserQuestion` 代答（`choice`，仅离开模式等待）**、Claude `Notification` 通知、**与 MCP elicitation 对齐的 schema** | A12 A15 A17 A18 C2 C6 C7 C12 C13 | 3 种新类型各有端到端用例；MCP 工具在 Claude Code 与 Codex 中都可用；**客户端取消能取消 Ask**；递归审批已豁免 | **6 天** | 审核交互稿与工具描述 |
| **M4 加固** | hub 不可信 + 防护 | L2 设备签名与 agent 验签、最小载荷（NSE）、**在场感知自动判定**、quiet hours、熔断、第二通道升级、设备吊销与 `approve off` 演练 | A4 A6 A7 B2 B4 B5 B9 B11 B12 B18 E1 E3 E5 | 红队清单：伪造 hub 响应 → agent 拒收；偷令牌 → 无法回答；**`approve off` 立即生效**；重放全部被拒 | 6–7 天（去掉 grant 与 lockdown 后的粗估） | 决定隐私默认值与安静时段策略 |
| **M5 部署与运维 + 公开发布准备** | 能放心依赖，并能面向其他用户发布 | 生产部署、Litestream 备份与恢复演练、监控告警、每日自检、保留策略、密钥轮换手册、**每用户配额与滥用处理、隐私政策与数据保留说明、账号删除后端、App Store 提交准备（隐私标签、审核说明、支持页）、官方推送中继与自托管部署指南（F16）** | B2 D2 D7 D8 D10 D11 E7 **F10–F13 F15 F16** | 恢复演练通过；杀掉实例 60 秒内自愈；告警能打到你手机；**配额与熔断生效；账号删除后数据确实清除** | 5–7 天（可与 M2 并行；粗估） | 云账号；域名**已定**为 `unstick.bonesoul.com`（DNS 记录由你创建）；**发布路径与首批用户范围的决定（第 12 节 #27/#29；#22 已定）** |
| **M6 Siri/AirPods/Watch App** | 语音与手腕体验 | ~~App Intents（批准/拒绝/查看待办）~~（已取消，真机无效）、独立 Watch App、complication | B10 B14 | ~~戴着 AirPods 不看手机完成一次 low 风险批准~~（取消）；Watch App 的验收照旧 | 4–5 天 | 真机配合 |
| *（候选）M7 MCP 代理* | 给第三方 MCP 服务器加审批 | hub 作为 MCP 代理 | 6.1 角色③ | 仅在确有需求时评估 | — | — |

**总体**：到 M2 末可日常使用（约 4–4.5 周（v0.5 多用户后的粗估），含 Apple 审批等待的不确定性——**付费账号与签名链路已在 M0 打通，这部分风险已消除**）；M3–M6 完成后全功能（约 7–8 周）。M1 完成时，借助过渡通道（Pushcut 或纯文字 ntfy 提醒）即可用 low/medium 风险审批，不必等 App。v0.4 的范围调整（D0）使 M1/M4 略小，估时为粗估，开工前再核。

### 每个里程碑的"完成"定义

1. 自动化测试全绿并在 CI 里可复现；2. 对应的真机清单逐条打勾；3. 文档（API、运维手册、已知限制）同步更新；4. 你验收签字后才开始下一个里程碑。

---

## 12. 需要你审核/决定的问题

| # | 问题 | 我的建议 |
|---|---|---|
| 1 | 云厂商 | Fly.io 单机 + 持久卷 + Litestream |
| 2 | 信任等级 | schema 现在就预留 L2 字段，M4 实现；L1 先用 |
| 3 | high 风险策略 | 必须进 App + Face ID + 长按确认；通知与 Siri 上都**不允许**直接批准 |
| 4 | 超时默认 | **已决定（你 2026-12-22 确认）**：回落本地提示，Hub 绝不替人拒绝。（v0.3 建议的"拒绝 + interrupt"作废：在 D0 定位下 agent 本来就停在本地提示上等你，不会"卡死"） |
| 5 | 隐私默认 | 默认最小载荷（命令全文不经 Apple），代价是需要 NSE 且多一次取数；**多用户后改为必须默认开**（F12，见 #26） |
| 6 | "本会话不再询问" | **v1 不提供**（你已确认手机批准只做 allow once）；交给 harness 自己的 allow 规则；v2 再议 |
| 7 | 安静时段 | 默认 `defer`（不打扰，请求保持 pending 到 TTL），high 例外送达 |
| 8 | 现有原型的处理 | 保留基础设施层（鉴权、原子状态转移、APNs 客户端、CLI 外壳、测试框架），**领域层按 Ask/Answer 重写**；并修正 ID 熵与 D0 要求的行为（见第 13 节） |
| 9 | App 语言与名称/Bundle ID | **名称与 Bundle ID 已定**：Unstick / `com.bonesoul.unstick`（见 #28）；界面语言先中文 |
| 10 | 第二通道 | M4 先做 ntfy（**仅纯文字提醒 + 链接**，不再当"带 Watch 按钮"的通道，F16）；Slack/邮件按需 |
| 11 | **内容是否对服务端也保密（E2E）** | 原结论"v1 不做"基于单用户自运营。**多用户后重新评估（见 #26）**：运营者不应读得到别人的命令明文；M4 用"最小载荷 + 设备签名"覆盖主要风险，E2E 内容加密作为 M4+ 选项 |
| 12 | **MCP 的部署形态** | **先本地 stdio（`approve mcp`，M3）**；远程 `/mcp` 等确有云端托管 agent 的需求再做；是否把 hub 做成 elicitation 接收端，取决于 Claude/Codex 是否把 elicitation 暴露给 hook，M3 之后评估 |
| 13 | **范围：完整路线，还是缩小为 M0–M2** | 见 RESEARCH.md 第 6 节。D0 的辅助定位让"缩小到 M0–M2（Claude/Codex 镜像 + iOS/Watch）"更合理；也可以同时装 Happy 作为"出门批准 Claude/Codex"的保险，两者不冲突 |
| 14 | **绑定码是否强制显示在终端** | 能显示就显示（Codex `statusMessage` 可行，Claude 不确定，M0 验证），不能就只在手机上显示 |
| 15 | **是否允许 MCP 来源创建 `approval` 类型** | 允许，但只作"协作式确认"：显示"agent 自述"，答案**不转换为任何 harness 权限授予**；Hub 本来就不是闸门（D0） |
| 16 | **Auto mode 策略（D2）** | **已采纳（随 v0.4 合并）**：不做 PreToolUse 兜底门；auto 分类器放行的调用无需镜像；`approve doctor` 仅提示。如有异议再改 |
| 17 | Remote Control 是否与 Claude 专用部分重叠（F17） | 未证实：R-RC1 需你在个人账号上实测；结果决定"Claude 专用部分是否仍自研"，**不影响通用中枢** |
| 18 | 企业账号 vs 个人账号：你的 agent 跑在哪个登录下？ | 影响 Channels（F8，Enterprise 被封）与 Remote Control 可用性；不影响 hook/MCP 路径 |
| 19 | **推送时机默认值（D1）** | **已确认**：宽限期 30 s + 离开模式（M1 手动，M4 自动判定）；`approve off` 一键关 |
| 20 | **手机批准的授权范围** | **已确认**：只做 allow once；"以后都允许"交给 harness 自己的 allow 规则 |
| 21 | **超时/未答/不可达的行为** | **已确认**：回落本地提示，Hub 绝不替人拒绝 |
| 22 | **运营模式** | **已决定（你 2026-12-22）：先官方托管，同时支持自托管。** 设计后果：App 可配置服务器地址；服务端可自行部署；自托管的推送需要官方**推送中继**（只转发无内容的唤醒载荷）或自行编译 App（F16）；账户 = `(server_url, hub_id)`（F17）；最小载荷 + NSE 取数提前到 M2 |
| 23 | **账号与恢复** | 提议：匿名设备账号 + iCloud Keychain 同步 + 128 位恢复码；暂不做邮箱 / Sign in with Apple；丢身份 = 新用户，agent 回落本地（3.7、F8） |
| 24 | **密钥模型** | **你已确定**：开户得到唯一标识码 + 密钥，交给 agent 发通知。**提议细节**：开户时给一对（`hub_id` + 主发送密钥）；可再建多把子密钥（命名/范围/配额/可吊销）；发送密钥永远不能回答 Ask 或管理账号（P11）；Basic 认证、密钥不进 URL |
| 25 | **防滥用与配额** | 提议：App Attest + 限速 + 每用户配额；具体数值（每日 Ask 数、并发等待者、存储）待定；**是否计费 / 免费额度**由你定 |
| 26 | **内容隐私** | 提议：最小载荷默认开；**E2E 内容加密提前到 M4 评估**（代价见 F12） |
| 27 | **发布路径** | 提议：先 TestFlight 外部测试（邀请制，外测人数有上限 ⚠️待核对），再上 App Store；需要隐私政策页、支持 URL、审核说明、应用内账号删除 |
| 28 | **品牌与 Bundle ID** | **已决定（你 2026-12-22）：产品名 Unstick；Bundle ID `com.bonesoul.unstick`（派生 `.nse`、`.watchkitapp`、`group.com.bonesoul.unstick`）；官方服务 `unstick.bonesoul.com`。** 筛选记录：网页/App Store 搜索未发现同名应用（不是商标检索）；已排除 Waitless、Greenlit/Greenlight（同赛道已有 Greenlight AI）、Unstuck / UnstuckAI（App Store 已有多个同名应用）；同赛道已有 Agent Approve、Preloop、AgentLock、OpenLeash、Leash、Greenlight AI、Permission Slip、Agent Tick、Pushary，起名与文案避开 leash / greenlight / approve / permission / lock 等词。**已完成（你批准后，2026-12-23）**：① 已通过 Xcode 自动签名在你的开发者账号下创建显式 App ID `com.bonesoul.unstick`（推送、时间敏感通知、App Group）、`.nse`（App Group）、`.watchkitapp`（App Group）及 App Group `group.com.bonesoul.unstick`，并生成对应开发描述文件（`ios/` 工程骨架构建通过，三个目标均签名并正确嵌入）；Watch 目标加了 App Group 是因为没有任何能力时 Xcode 只会用通配符描述文件，不会创建显式 App ID。**仍待办（都需先经你批准）**：② 在 App Store Connect 创建 App 记录以确认"Unstick"名称可用（名称唯一性只能在这里确认；若被占用则用"Unstick: …"带限定词，Bundle ID 不受影响）；③ 商标检索；④ 创建 DNS 记录（见第 9 节）。当前 `lab.approvalhub.m0lab` 仅为实验用，M0 的 sandbox `.p8` 是按 Team 签发的，只要创建时没有限制 Topic，就可沿用到新 Bundle ID（⚠️待验证；production 待测）。**换 Bundle ID = 新 App**，推送 token 与 App Attest 都要重来，所以 M2 开始前这些必须落地 |
| 29 | **首批用户范围与合规** | 隐私政策、数据保留、数据出境等随用户所在地区不同；请你确认首批用户范围（我只列检查项，不给法律结论） |

## 13. M1 实现状态（2026-12-22；自动化部分完成，等你真机验收）

> 本节取代原先的"现有原型"说明。原型（单租户、approve/deny 二选一）已备份为 `archive/prototype-v0/`（仅本机，不入库）；M1 在其基础设施层之上按本设计重写了领域层。

**位置**：`approval-hub/server`（hub）、`approval-hub/cli`（`approve` 命令与 hook 适配器）、`approval-hub/integrations`（Claude Code / Codex 配置片段）。仓库：`c4po/unstick`（公开，分支 `initial-import`）。零依赖，Node ≥ 22.13（服务端用 `node:sqlite`）。**未部署、未构建镜像、没有修改你真实的 `~/.claude` 与 `~/.codex` 配置、没有向 Apple 后台注册任何东西。**

**已实现（M1 范围）**

- 多租户数据模型：`user / device / key / ask / audit`，每用户 `seq`、每 Ask `version`；`hub_id` + `ahk_` 发送密钥（Basic）+ `dvc_` 设备凭证（Bearer）；发送密钥永远不能回答或管理账号（P11）；统一 401（F2）；跨租户 404（F7）；开户 `POST /v1/register`（限速、可关闭、可要邀请码）。
- Ask 模型：`approval / choice / text / notify`；状态机 `pending → answered | expired | cancelled | superseded | undeliverable`；`accept / decline / defer`；≥128 位 ID、2 位绑定码、单一等待者、幂等键、`replaces`、`thread`、长轮询、lease（`agent_gone`）、重启恢复。
- D0 语义：hook 在任何失败下**什么都不输出**并以 0 退出，只有人类显式的 accept/decline 才会输出 allow/deny；超时/不可达/未答/defer 一律回落本地提示。`PostToolUse`、`Stop`、`SessionEnd`、`SIGTERM` 撤销已发出的手机提问；本机待办文件使这些事件在没有待办时**零网络**；宽限期（30 s）+ 手动离开模式 + `approve off`。
- 安全：文本脱敏与清洗（线性时间）、风险分级与上调、payload hash、nonce、一次性签名链接（GET 只出确认页，POST 才决定；high 风险拒绝链接）、配额与限速、反向代理后的来源地址处理。
- 通道：APNs（多租户路由、替换式撤回、410 标记不可达）、ntfy 过渡通道（纯文字 + 链接，主题为 ≥ 24 位全库唯一的秘密）。
- 文档：[API.md](API.md)（线上格式）、[M1-PROGRESS.md](M1-PROGRESS.md)（决定、覆盖矩阵、评审）、[RUNBOOK-M1.md](RUNBOOK-M1.md)（真机验收）。
- 测试：服务端 216（单元、集成、混沌、状态机属性、跨租户契约、评审回归）；CLI 65（含真实载荷、真实子进程与信号）。独立评审的发现见 M1-PROGRESS"评审"。

**原型的三个问题**：① 请求 ID 64 位 → **已改为 128 位**；② ntfy 在 iOS 上是否可用 → **仍未证实（F16）**，所以每条消息都带文字链接，并以确认页兜底，待你真机验收；③ 违背 D0 的 deny-on-timeout/error → **选项已删除**，"绝不输出 deny，除非人类拒绝"有测试断言。

**M1 有意没做的**：App / NSE / Watch（M2）；PreToolUse 硬规则、grant、服务端放行策略；App Attest 与旧账号清理（M2）；`extend`（B16，M2）；MCP 适配器与 `AskUserQuestion` 代答（M3）；L2 设备签名、自动"离开"判定、熔断与折叠摘要（M4）；Ask/审计保留期与清理（M5，**公开开放注册前必须完成**）；设备凭证轮换/吊销流程（M2）。ntfy 通道无法撤回已发出的文字（APNs 通道会替换）。

**已知限制**：能改写自己 hook 配置文件的 agent 可以把 hook 指向别处；hook 是给人用的便利，不是约束 agent 的沙箱。

**M2 进行中（2026-12-23 起）**：第一轮 ntfy 真机验证（按钮可用，但手机/手表不弹通知）之后改为直接做正式 App；进度与验收见 [M2-PROGRESS.md](M2-PROGRESS.md)、[RUNBOOK-M2.md](RUNBOOK-M2.md)。已完成三块：开户/推送/按钮回答；账号管理（密钥、开关、设备、删除账号）；**最小载荷 + 通知扩展取内容**（F12/E1/F16 的 M2 部分：推送默认只带 ask id 和一句通用话，真实文字由手机上的通知扩展向用户自己的 hub 取回；取不到就只显示「点开查看」、不给批准按钮）。之后又加了两块（真机验收中）：第四块 **手表上回答 text/choice**（`ASK_TEXT` 文字输入动作、2–3 个选项的 choice 变成动态按钮）；第五块 **AirPods 朗读**（账号偏好 `announce` 让可回答的请求变成时效性通知供 Siri 朗读；通知文字按「先听后看」重排）。**Siri 语音命令（App Intents）已在真机试过，无效，取消**——AirPods 在本设计里只做朗读通道，回答走手表/手机（5.4、B10、M6 里关于语音批准的部分作废）。
