# M1 进度与实现决定（Unstick 核心 hub）

> 范围依据：DESIGN v0.5 第 11 节 M1 行（你于 2026-12-22 批准 v0.5 并要求开始 M1）。**不含**：App/NSE/Watch（M2）、PreToolUse 硬规则、grant、服务端放行策略、App Attest（M2）、`extend`（B16，M2）、独立 Watch App、MCP（M3）、L2 签名（M4）。
> 约束沿用：不部署云、不改真实 `~/.claude` / `~/.codex` 配置、不向 Apple 后台注册任何东西、不读/不打印 `.p8`。原型已备份在 `archive/prototype-v0/`（不是 git 仓库）。

## 状态：自动化部分完成，**等你真机验收**（步骤见 [RUNBOOK-M1.md](RUNBOOK-M1.md)）

| # | 项 | 状态 |
|---|---|---|
| 1 | 备份原型；基线测试（29 + 18）全绿 | ✅ |
| 2 | 新数据模型：user / device / key / ask / audit；每用户 `seq` | ✅ |
| 3 | 凭证：`hub_id`、`ahk_` 发送密钥、`dvc_` 设备凭证；Basic / Bearer 认证；统一 401（F2） | ✅ |
| 4 | `POST /v1/register`（开户）与开户开关；按 IP 限速 | ✅ |
| 5 | Ask 状态机与全部 API（`/v1/asks…`、`/v1/notify`、`/v1/capabilities`、`/v1/me`、keys、devices、pause、presence） | ✅ |
| 6 | 文本安全：脱敏（E2）、控制/双向字符剥离、截断、风险上调（A5） | ✅ |
| 7 | 调度：过期、lease（agent_gone）、宽限期推送、撤回通知、重启恢复（D1） | ✅ |
| 8 | 通知通道：APNs 适配多租户；ntfy 过渡通道（纯文字 + 一次性链接） | ✅ |
| 9 | 配额与公平（A6/F11）；越权与跨租户隔离（F6/F7） | ✅ |
| 10 | CLI 重写：`ask` / `notify` / `hook claude|codex` / `hook claude-post` / `hook claude-stop` / `off` `on` / `away` / `status` / `doctor` / `register`；**回落本地是唯一行为** | ✅ |
| 11 | 集成片段（Claude：PermissionRequest + PostToolUse + Stop/SessionEnd；Codex：PermissionRequest）与示例配置 | ✅ |
| 12 | 测试：单元、集成、混沌（重启、断线、并发）、状态机属性测试、跨租户契约测试 | ✅ |
| 13 | 文档：`docs/API.md`、RUNBOOK-M1、DESIGN §13 | ✅ |
| 14 | 独立代码评审（另起 agent，不带我的结论）并处理发现 | 见下方"评审" |
| 15 | **真机验收（你）** | ⬜ 等你 |

## 我做的实现决定（DESIGN 没写死的地方，供你复核）

1. **开户开关**：M1 没有 App Attest，所以 `POST /v1/register` 默认开放但受按 IP 限速；服务端可设 `HUB_REGISTRATION=closed` 关闭，或设 `HUB_REGISTER_TOKEN`（请求头 `x-register-token` 必须匹配）作为 M2 之前防路人开户的门。
2. **暂停与离开**：`approve off/on` 是**本机标志文件**（零网络、立即生效，agent 密钥无权管理账号，P11）；服务端的 `POST /v1/pause`、`PUT /v1/presence` 只认设备凭证（presence 另允许 `ask` 范围的发送密钥，因为它只影响推送宽限期，不授予任何权限）。
3. **PostToolUse 要"极快"**：它在**每次**工具调用后都会触发，所以 CLI 不能每次都联网。PermissionRequest hook 在**创建请求之前**就把 `(session, 关联键)` 写进本机待办目录（创建成功后补上 `ask_id`）；PostToolUse / Stop / SessionEnd 先查本地目录，没有待办就**零网络、立即退出**（有测试断言 `fetch` 调用数为 0）；若 PostToolUse 抢在创建响应之前到达，会留下 `.done` 标记，由 hook 自己撤销。服务端另有 lease 与过期兜底。
4. **关联键** = `sha256(session_id + tool_name + canonical(tool_input))` 前 32 位；歧义取最新的 pending（A19）。已用 M0 抓到的**真实** PermissionRequest / PostToolUse 载荷验证两者键相同。
5. **lease**：等待型 Ask 创建时给 60 s lease，每次读取（含长轮询）续期；断线超过 lease → `cancelled(agent_gone)`。`mode=async` 不带 lease。
6. **暂停的发送密钥 / 吊销**：吊销取消其排队中的 Ask（A7）；暂停 = 取消排队中 + 拒绝新建（`403 key_paused`），CLI 一律回落本地。
7. **ntfy 过渡通道**沿用原型的"一次性签名链接"，但每个用户各自配置主题（`users.ntfy_topic`，由设备凭证或服务端 admin 命令设置），签名绑定 `(ask, option, nonce)`；高于 `HUB_LINK_MAX_RISK` 的只发文字提醒。DESIGN C8 已说明 ntfy iOS 按钮是否可用**未证实**，所以真机验收时它只保证"文字提醒 + 链接"。
8. **事件流**：每个 Ask 的每次状态/答案变化都使 `version` +1，并取该用户的下一个 `seq`；设备用 `after_seq` 增量同步。
9. **答案形状**严格按 DESIGN 3.4；`defer`/`expired` 对 hook 一律不输出决定。
10. **设备可见性**：Ask 只有在**已推送**（宽限期过后，或离开模式立即）后设备才看得见/答得了；宽限期内本地答掉的 Ask 对手机永远不存在，也不会推送（B18）。已推出去的 Ask 被撤销时，发一条同 collapse-id 的"已处理"替换通知。
11. **hook 每次调用一把新的幂等键**：重试创建请求安全，但两个**同时发生的相同调用**不会被合并——每个本地弹框各有一条手机问题；本地答了其中一个，`PostToolUse` 撤销**最新**的那条（A19 的"取最新"）。
12. **hook 带 `require_delivery`**：账号下没有任何可达通道时，hub 立刻回 424，hook 直接回落本地（不会白等 TTL，也不在 hub 上留 pending）。
13. **hook 永远退出 0**，连用法错误和配置文件损坏也是；只有显式的人类 accept/decline 才会产生 stdout。映射函数还额外拒绝：非 `approval` 类型、`answer.human === false`（系统自动完成的通知）。
14. **`approve ask` 与 hook 不同**：脚本明确发问就需要知道失败，所以 `ask` 出错退出码 3 并说明原因，不静默回落。
15. **认证限速两层**：按来源 IP 在验证**之前**限速；按 `hub_id` 在验证**之后**限速（所以乱试的人锁不了真用户）。
16. **notify 型 Ask 送达即完成**（status=`answered`，`answer.human=false`），不挂 lease。
17. **没做到、也没假装做到的**：ntfy 通道**无法撤回**已发出的文字（APNs 通道会替换）；自动"离开"判定（键鼠空闲/锁屏，B18/M4）——M1 只有手动 `approve away` 与无头机器的 `APPROVAL_HUB_GRACE_SEC=0`；Codex 没有 PostToolUse 撤销，只靠 SIGTERM、lease 与 TTL；`AskUserQuestion` 的镜像（D4，M2/M3）；A6 里的"折叠摘要/熔断"（通知展示层，M2）；F1 里"N 天清理未绑定推送 token 的账号"与 App Attest（M2）；E4 里的 `challenge`/时间戳（L2，M4）。

## 测试与 edge case 对应（M1 行所列的 ID）

测试：`cd server && npm test`（173）；`cd cli && npm test`（60，约 30 s，含一个真实等 10 s 的过期用例）。

| edge case | 覆盖 |
|---|---|
| A1 agent 被杀 | CLI：SIGTERM/SIGINT → cancel 的原因；SIGKILL 后问题仍 pending 不丢；服务端：lease 过期 → `agent_gone` |
| A2 / C5 重复请求、重复答案、旧视图 | 服务端：幂等键、pending 去重、答案幂等重放、`expected_version` 409 |
| A3 / C4 hub 不可达、超时 | CLI：未配置 / 连接被拒 / 401 / 403 / 409 / 424 / 429 / 5xx / hub 中途被杀 / 过期，全部静默回落（<5 s），源码里没有 deny-on-timeout/error 选项（测试断言） |
| A5 / E2 / E6 注入、密钥、日志 | 脱敏与清洗单测；日志泄露扫描；CLI 全部输出不含任何凭证 |
| A6 / F11 洪水与公平 | 每 key 速率/日配额/待办上限、每账号待办与等待者上限（429+Retry-After）；**熔断与折叠摘要未做** |
| A7 令牌泄漏 | 吊销/暂停取消排队 Ask；轮换 24 h 重叠 |
| A9 超长等待 | TTL 上限；CLI 重连长轮询；hook `timeout` 330 ≥ `max_total_sec` |
| A10 / A11 | `cancel`/`replaces`；按 `thread` 列出自己未决的 Ask |
| A13 / A14 / A15 | 2 位绑定码（hook 在 stderr 打印）；单一等待者 409；每个响应显式 `status`；`slow_down` |
| A16 递归审批 | M1 无 MCP；F9 已证实不会发生；（CLI 对 hub 自身 MCP 前缀的豁免随 M3） |
| A19 / B18 本地先答 | 真实载荷对的关联键；PostToolUse 撤销、孤儿 hook 自行退出、竞态标记、歧义取最新、Stop/SessionEnd 撤销本会话全部、宽限期内本地答 → 永不推送、宽限期后才答 → 推送 |
| A20 / A21 auto mode、无头、Codex 未信任 | `doctor` 提示；Codex 未信任的 hook 无法被检测，只能提示去 `/hooks`（F15） |
| F1 注册 | 限速、`HUB_REGISTRATION=closed`、`HUB_REGISTER_TOKEN`；**App Attest 与旧账号清理 → M2** |
| F2 / F6 / F7 | 统一 401（未知 hub / 错 key / 吊销 / 凭证类型不符）；发送密钥不能答/管；跨租户契约测试逐资源 404 |
| F14 / D9 / C10 | `capabilities`；未知 effect → 400（比"视为 deny"更严） |
| B3 / B6 | 并发首答胜出；过期后答 → 409 并记入迟到审计 |
| C8 | 仅 POST 的签名链接、风险上限、签名绑定 `(ask, option, nonce)`；按钮是否可用待真机（F16） |
| C11 | `defer` → hook 无输出 |
| D1 / D5 / D6 | 重启恢复与启动补扫；`ttl_remaining_sec`；条件 UPDATE + 6 个种子 × 250 步的状态机属性测试 |
| E4 | nonce + 一次性；`challenge`/时间戳随 L2（M4） |

## 评审

（独立评审结果与处理见下方变更日志。）

## 变更日志
- 2026-12-22：开工；备份原型；基线绿。
- 2026-12-22：服务端重写完成（173 通过）。
- 2026-12-22：CLI 重写完成（60 通过）；集成片段、`docs/API.md`、`docs/RUNBOOK-M1.md` 写好。
