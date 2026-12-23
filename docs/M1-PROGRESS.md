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
| 14 | 独立代码评审（另起 agent，不带我的结论）并处理发现 | ✅ 见下方"评审"（2 个阻断项、其余重要项均已修复并有回归测试） |
| 15 | **真机验收（你）** | ⬜ 等你 |

## 我做的实现决定（DESIGN 没写死的地方，供你复核）

1. **开户开关**：M1 没有 App Attest，所以 `POST /v1/register` 默认开放但受按 IP 限速；服务端可设 `HUB_REGISTRATION=closed` 关闭，或设 `HUB_REGISTER_TOKEN`（请求头 `x-register-token` 必须匹配）作为 M2 之前防路人开户的门。
2. **暂停与离开**：`approve off/on` 是**本机标志文件**（零网络、立即生效，agent 密钥无权管理账号，P11）；服务端的 `POST /v1/pause`、`PUT /v1/presence` 只认设备凭证（presence 另允许 `ask` 范围的发送密钥，因为它只影响推送宽限期，不授予任何权限）。
3. **PostToolUse 要"极快"**：它在**每次**工具调用后都会触发，所以 CLI 不能每次都联网。PermissionRequest hook 在**创建请求之前**就把 `(session, 关联键)` 写进本机待办目录（创建成功后补上 `ask_id`）；PostToolUse / Stop / SessionEnd 先查本地目录，没有待办就**零网络、立即退出**（有测试断言 `fetch` 调用数为 0）；若 PostToolUse 抢在创建响应之前到达，会留下 `.done` 标记，由 hook 自己撤销。服务端另有 lease 与过期兜底。
4. **关联键** = `sha256(session_id + tool_name + canonical(tool_input))` 前 32 位；歧义取最新的 pending（A19）。已用 M0 抓到的**真实** PermissionRequest / PostToolUse 载荷验证两者键相同。
5. **lease**：等待型 Ask 创建时给 60 s lease，每次读取（含长轮询）续期；断线超过 lease → `cancelled(agent_gone)`。`mode=async` 不带 lease。
6. **暂停的发送密钥 / 吊销**：吊销取消其排队中的 Ask（A7）；暂停 = 取消排队中 + 拒绝新建（`403 key_paused`），CLI 一律回落本地。
7. **ntfy 过渡通道**沿用原型的"一次性签名链接"，但每个用户各自配置主题（`users.ntfy_topic`，由设备凭证或服务端 admin 命令设置；主题等同密码，所以 ≥ 24 位、全库唯一，并可让 hub 生成 128 位随机主题：`PUT /v1/channels/ntfy {generate:true}` / `admin set-ntfy <hub_id> new`），签名绑定 `(ask, option, nonce)`；高于 `HUB_LINK_MAX_RISK` 的只发文字提醒。**链接 GET 只显示确认页，不做任何决定**（邮件/聊天的链接预览、扫描器都会 GET）；确认页上的按钮 POST 同一 URL 才生效。DESIGN C8 已说明 ntfy iOS 按钮是否可用**未证实**，所以真机验收时它只保证"文字提醒 + 链接"。
8. **事件流**：每个 Ask 的每次状态/答案变化都使 `version` +1，并取该用户的下一个 `seq`；设备用 `after_seq` 增量同步。
9. **答案形状**严格按 DESIGN 3.4；`defer`/`expired` 对 hook 一律不输出决定。
10. **设备可见性**：Ask 只有在**已推送**（宽限期过后，或离开模式立即）后设备才看得见/答得了；宽限期内本地答掉的 Ask 对手机永远不存在，也不会推送（B18）。已推出去的 Ask 被撤销时，发一条同 collapse-id 的"已处理"替换通知。
11. **hook 每次调用一把新的幂等键**：重试创建请求安全，但两个**同时发生的相同调用**不会被合并——每个本地弹框各有一条手机问题；本地答了其中一个，`PostToolUse` 撤销**最新**的那条（A19 的"取最新"）。
12. **hook 带 `require_delivery`**：账号下没有任何可达通道时，hub 立刻回 424，hook 直接回落本地（不会白等 TTL，也不在 hub 上留 pending）。
13. **hook 永远退出 0**，连用法错误和配置文件损坏也是；只有显式的人类 accept/decline 才会产生 stdout。映射函数还额外拒绝：非 `approval` 类型、`answer.human === false`（系统自动完成的通知）。
14. **`approve ask` 与 hook 不同**：脚本明确发问就需要知道失败，所以 `ask` 出错退出码 3 并说明原因，不静默回落。
15. **认证限速只数失败**：先验证凭证（256 位，验证本身无害），**失败**才计入来源地址与 `hub_id` 两个窗口；正确的凭证永远不会因为同一出口地址上别人乱试而被拒（评审发现：之前共享出口/反向代理会让陌生人锁死所有人）。反向代理后面必须设 `HUB_TRUST_PROXY=1`（`fly.toml` 已设；取 `fly-client-ip`，否则取 `X-Forwarded-For` 的**最后一项**）。
16. **notify 型 Ask 送达即完成**（status=`answered`，`answer.human=false`），不挂 lease。
17. **文本处理按线性时间设计**：脱敏/分类的正则全部有界（关键字锚定、`{0,N}`），先截断再处理；agent 提供的 `text.pattern`（文本型问题的校验正则）创建时用 `node:vm` 超时 + 对抗输入探测，答案校验同样有超时（超时视为不匹配）。最坏的 60 KB 对抗输入 ≈ 11 ms（修复前 3 s）。另外剥离更多不可见字符（零宽、填充符、变体选择符、tag 字符），补充更多令牌形态（glpat、npm、stripe、`curl -u`、`sshpass -p`、`mysql -p`）。
18. **重启后给等待中的 Ask 续 lease**：hub 停机期间 agent 无法续期，若不处理，启动补扫会把仍在等待的 Ask 当作 `agent_gone` 取消；所以 `listen()` 在第一次补扫前先对带 lease 的 pending 续期一个 lease 周期。
19. **`approve register` 不在 agent 环境里运行**：需要终端（TTY）且检测不到 agent 环境变量（`CLAUDECODE`、`CLAUDE_CODE_*`、`CODEX_*`），否则拒绝（`APPROVAL_HUB_ALLOW_REGISTER=1` 可覆盖）；能"回答"的设备凭证默认不打印（`--show-device-credential`）。账号本应在 App 里创建，这个命令只为测试和自托管。
20. **hub 自己的 MCP 工具豁免**：hook 对 `mcp__unstick__*` / `mcp__approval-hub__*` 什么都不做（A16），前缀必须是精确的，相似名字不豁免。
21. **`HTTP requestTimeout` = 30 s**（防慢速请求体；不影响长轮询的响应时长），畸形请求目标返回 400 而不是 500。
22. **没做到、也没假装做到的**：ntfy 通道**无法撤回**已发出的文字（APNs 通道会替换）；自动"离开"判定（键鼠空闲/锁屏，B18/M4）——M1 只有手动 `approve away` 与无头机器的 `APPROVAL_HUB_GRACE_SEC=0`；Codex 没有 PostToolUse 撤销，只靠 SIGTERM、lease 与 TTL；`AskUserQuestion` 的镜像（D4，M2/M3）；A6 里的"折叠摘要/熔断"（通知展示层，M2）；F1 里"N 天清理未绑定推送 token 的账号"与 App Attest（M2）；E4 里的 `challenge`/时间戳（L2，M4）。

## 测试与 edge case 对应（M1 行所列的 ID）

测试：`cd server && npm test`（216）；`cd cli && npm test`（65，约 30 s，含一个真实等 10 s 的过期用例）。

| edge case | 覆盖 |
|---|---|
| A1 agent 被杀 | CLI：SIGTERM/SIGINT → cancel 的原因；SIGKILL 后问题仍 pending 不丢；服务端：lease 过期 → `agent_gone` |
| A2 / C5 重复请求、重复答案、旧视图 | 服务端：幂等键、pending 去重、答案幂等重放、`expected_version` 409 |
| A3 / C4 hub 不可达、超时 | CLI：未配置 / 连接被拒 / 401 / 403 / 409 / 424 / 429 / 5xx / hub 中途被杀 / 过期，全部静默回落（<5 s），源码里没有 deny-on-timeout/error 选项（测试断言） |
| A5 / E2 / E6 注入、密钥、日志 | 脱敏与清洗单测（含零宽字符拆分的密钥、更多令牌形态）；对抗输入线性时间测试；日志泄露扫描；CLI 全部输出不含任何凭证 |
| A6 / F11 洪水与公平 | 每 key 速率/日配额/待办上限、每账号待办与等待者上限（429+Retry-After）；**熔断与折叠摘要未做** |
| A7 令牌泄漏 | 吊销/暂停取消排队 Ask；轮换 24 h 重叠 |
| A9 超长等待 | TTL 上限；CLI 重连长轮询；hook `timeout` 330 ≥ `max_total_sec` |
| A10 / A11 | `cancel`/`replaces`；按 `thread` 列出自己未决的 Ask |
| A13 / A14 / A15 | 2 位绑定码（hook 在 stderr 打印）；单一等待者 409；每个响应显式 `status`；`slow_down` |
| A16 递归审批 | M1 无 MCP；F9 已证实不会发生；CLI 已对 hub 自身 MCP 前缀（`mcp__unstick__*`、`mcp__approval-hub__*`）豁免并有测试，MCP 服务本身随 M3 |
| A19 / B18 本地先答 | 真实载荷对的关联键；PostToolUse 撤销、孤儿 hook 自行退出、竞态标记、歧义取最新、Stop/SessionEnd 撤销本会话全部、宽限期内本地答 → 永不推送、宽限期后才答 → 推送 |
| A20 / A21 auto mode、无头、Codex 未信任 | `doctor` 提示；Codex 未信任的 hook 无法被检测，只能提示去 `/hooks`（F15） |
| F1 注册 | 限速、`HUB_REGISTRATION=closed`、`HUB_REGISTER_TOKEN`；**App Attest 与旧账号清理 → M2** |
| F2 / F6 / F7 | 统一 401（未知 hub / 错 key / 吊销 / 已删除账号）；凭证类型不符 → 403 `forbidden`；发送密钥不能答/管；跨租户契约测试逐资源 404；代理后限速不误伤 |
| F14 / D9 / C10 | `capabilities`；未知 effect → 400（比"视为 deny"更严） |
| B3 / B6 | 并发首答胜出；过期后答 → 409 并记入迟到审计 |
| C8 | GET 只出确认页（不改状态、不写审计、严格 CSP、转义）、POST 才生效且重放 409；风险上限；签名绑定 `(ask, option, nonce)`；未推送的 Ask 链接无效；按钮是否可用待真机（F16） |
| C11 | `defer` → hook 无输出 |
| D1 / D5 / D6 | 重启恢复与启动补扫；`ttl_remaining_sec`；条件 UPDATE + 6 个种子 × 250 步的状态机属性测试 |
| E4 | nonce + 一次性；`challenge`/时间戳随 L2（M4） |

## 评审

另起一个 reviewer agent（只给代码，不给我的结论）通读服务端、CLI、测试。**没有发现**以下任何一类问题：hook 在没有人类答案时输出 allow、跨租户越权、状态机破坏、调度并发错误、SQL 注入。发现与处理：

| # | 发现 | 级别 | 处理 |
|---|---|---|---|
| 1 | 脱敏/分类正则在对抗输入上二次/三次方（7 KB → 1.8 s，60 KB → 3 s），可被一个 Ask 卡住整个事件循环 | 阻断 | ✅ 正则全部线性有界，先截断；60 KB 最坏 ≈ 11 ms；HTTP 层有"事件循环不被卡住"的测试 |
| 2 | 文本型问题的 `text.pattern` 可用 `(a\|aa)+` 绕过检查造成 ReDoS（36 位输入 1.7 s） | 阻断 | ✅ 创建时在 `node:vm` 里带超时并用对抗输入探测，答案校验同样带超时 |
| 3 | `fly.toml` 部署在代理后：所有人共享一个来源地址 → 一个乱试的人锁死全局 | 重要 | ✅ `HUB_TRUST_PROXY`、先验证后只数失败、每 hub 单独预算 |
| 4 | 长时间重启后，补扫把仍在等待的 agent 当作掉线全部取消 | 重要 | ✅ 启动时续 lease |
| 5 | `approve register` 会在 agent 机器上铸造并打印设备凭证（agent 将拥有"回答"权） | 重要 | ✅ 需要 TTY、拒绝 agent 环境、凭证默认不打印 |
| 6 | ntfy 主题可以很短、可被多个账号共用 | 重要 | ✅ ≥ 24 位、全库唯一、可生成 128 位 |
| 7 | 脱敏漏洞：零宽字符拆开的密钥、更多令牌形态、不可见字符 | 重要 | ✅ |
| 8 | `requestTimeout = 0`（慢速请求体） | 次要 | ✅ 30 s |
| 9 | 畸形请求目标 → 500 | 次要 | ✅ 400 |
| 10 | stdin 多字节字符在块边界被截断 | 次要 | ✅ 流式 UTF-8 解码 |
| 11 | 人类答案检查在缺字段时"失败即放行" | 次要 | ✅ 必须是 `answer.human === true` 且 `type === approval` |
| 12 | ask 范围的发送密钥可设置"离开"状态 | 已接受 | 需要它来支持 `approve away`；只影响推送宽限期，不产生放行/拒绝 |
| 13 | APNs token 在租户间"先到先得" | 已接受 | 需要先知道 token 才能抢占；M2 加 App Attest 与设备绑定时一并处理 |
| 14 | Ask/审计没有保留期与清理 | **推迟 M5** | **公开开放注册之前必须做完**（现在是私用） |
| 15 | 唯一的设备凭证没有轮换/吊销流程；发送密钥轮换有 24 h 重叠 | 推迟 M2 | 随 App 的"设备管理"一起做 |
| 16 | `docs/API.md` 与实现不一致（cancel 未知原因、凭证类型不符的状态码） | 次要 | ✅ 文档已改 |

**仍然存在的限制（已写入 API.md）**：能改写自己 hook 配置文件的 agent 可以把 hook 指向别处——hook 是给人用的便利，不是约束 agent 的沙箱。

## 真机验收结果（部分，2026-12-23，你做的第一轮）

- ntfy 通道：消息和**操作按钮**都出现在 ntfy App 里，按钮可点，点了真的会回答 Ask（hub 日志里是 `POST /d/:id/allow` 200，没有 `GET /d`，即按钮直接生效、没经过确认页）→ **F16 的"按钮是否可用"：可用**。
- 但 iPhone 和 Apple Watch **都没有弹出通知**，要打开 ntfy App 才看到消息；三次提问从发出到回答分别约 120 s（已过期，之后点链接得 409）、约 62 s、约 117 s，几乎都花在"没发现有通知"上。体感**不如 M0 的 APNs 实验 App**。
- 结论：ntfy 只能当兜底，**不能当主通道**（它的 iOS 推送依赖静默唤醒 + 后台拉取，系统会节流；已知问题见 ntfy 文档 known-issues）。是否另有设置层面的原因（专注模式、后台 App 刷新、低电量模式、通知权限）**尚未排查**。
- V1–V9 其余用例（宽限期、hub 停机、本地先答、`off`、重启）尚未记录结果。

## 变更日志
- 2026-12-22：开工；备份原型；基线绿。
- 2026-12-22：服务端重写完成（173 通过）。
- 2026-12-22：CLI 重写完成（60 通过）；集成片段、`docs/API.md`、`docs/RUNBOOK-M1.md` 写好。
- 2026-12-22：独立评审 → 16 条发现，2 个阻断项与全部重要项已修复（服务端 204 通过，CLI 64 通过）。
- 2026-12-22：ntfy 链接改为"GET 确认页 + POST 决定"，hook 豁免 hub 自身 MCP 工具；服务端 215、CLI 65 通过；仓库推送到 `c4po/unstick`（分支 `initial-import`）。
- 2026-12-23：真机第一轮（ntfy）：按钮可用，但手机/手表不弹通知，见上。
