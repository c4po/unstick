# M0 验证实验：发现记录（FINDINGS）

> 状态：**进行中（本机可做的部分已完成；真机部分待你按 `m0/RUNBOOK.md` 执行）** · 日期：2026-12-22
> 对应：`DESIGN.md` v0.3 的 10 处「⚠️待验证」与 `RESEARCH.md` §6 的存疑点。
> 环境：macOS（Darwin 25.6）、Claude Code **2.1.355**（Haiku 5.5，登录类型 *Claude Enterprise*）、codex-cli **0.172.0**、Node 25.8。
> 方法纪律：全部用 `--settings` / `--mcp-config` / `-c` 注入，**没有改动** 你真实的 `~/.claude/settings.json`、`~/.codex/config.toml`；没有使用 `--dangerously-bypass-hook-trust`；Docker/云端均未触碰。
> 原始证据（JSONL 日志）在 `m0/evidence/`，复现脚本在 `m0/lab/`，配置夹具在 `m0/fixtures/`。

状态图例：✅ 已验证（本机实测）· 📄 仅文档（未实测）· ⛔ 被阻塞（账号/政策）· 🔬 待真机（需要你的设备）· ❓ 结论不确定

---

## 0. 一页结论（先看这个）

| # | 结论 | 状态 | 对设计的影响 |
|---|------|------|--------------|
| **F1** | Claude Code 的 `PermissionRequest` hook 在 `-p` 与交互模式都会触发；**"没有输出 / `ask` / exit 2 / 非法 JSON / 超时" 全部 = 回落到本地正常流程**（`-p` 下即自动拒绝） | ✅ | "hub 不可达 ⇒ 回落本地提示" 的 fail-safe 成立（P5 保持） |
| **F2** | 交互模式：hook 阻塞期间 **本地对话框照常显示**；hook 先给出决定 → 对话框**自动消失**并按决定执行（"Allowed by PermissionRequest hook"）；**先答者胜** | ✅ | "手机批准 ∥ 电脑批准" 并行模型成立 |
| **F3** | ⚠️ **本地先点「允许」时，hook 进程不会被终止**（成了孤儿，直到会话退出才收到 SIGTERM）；本地点「拒绝(No)」时 hook 立刻收到 **SIGTERM**（Esc 未单独测）；hook 超时同样收到 SIGTERM | ✅ | **新增必做**：除了 SIGTERM→cancel，还要加 `PostToolUse` 清理 hook（见 F4）。否则手机上的请求会在你本地批准后继续挂着（B12 实锤） |
| **F4** | `PostToolUse` 带 `tool_use_id`、`session_id`、与 PermissionRequest **完全一致的 `tool_input`**；`PermissionRequest` 自身**没有** `tool_use_id` | ✅ | 用 `(session_id, tool_name, hash(tool_input))` 关联，PostToolUse 到达时把对应 ask 标记 `answered_locally` 并撤销手机通知 |
| **F5** | `deny` 的 `message` **原样**送达模型；`deny + interrupt:true` 在 `-p` 下直接终止本轮（exit 1，`terminal_reason: aborted_tools`） | ✅ | "拒绝并附理由 / 预设拒绝原因" 可直接作用于模型；`interrupt` 仅用于 "停止" 类选项 |
| **F6** | `AskUserQuestion` 可由 **PreToolUse** hook 代答（`permissionDecision:"allow"` + `updatedInput.answers`），**无需任何本地对话框**；模型确实收到了答案 | ✅ | `choice` 类 ask 对 Claude Code 可行（M1/M3 可做）；输入结构见 §2.6 |
| **F7** | **Auto mode 下 hook 对"分类器已放行"的调用完全静默**（0 次触发，即使 hook 设为 deny）。本机启动 `claude`（不带 `--permission-mode`）横幅即显示 "auto mode on"，即你的默认就是 auto mode | ✅（放行侧）/ ❓（分类器拦截侧未能安全触发） | ⚠️ **设计级问题**：只靠 PermissionRequest 会漏掉 auto mode 下的一切。原先考虑的 PreToolUse 兜底门**已按 D0 倾向放弃**（见 §5 D2，待你确认） |
| **F8** | **Channels（权限中继）在你这个账号上被组织策略封死**：`blocked by org policy … channelsEnabled: true in managed settings`；server 能连上，但**一个 `permission_request` 也收不到** | ⛔ | Channels 不能当主路径（企业账号需 Owner 开启，不现实）。保留为"个人账号可选适配器"，**不进 M3 关键路径** |
| **F9** | MCP 调用：A16 递归风险**不存在**——工具命中 allow 规则时 PermissionRequest **0 次**触发；PermissionRequest 对 MCP 工具带 `mcp_server:{name,source}` | ✅ | 文档化 `mcp__approve__*` allow 规则即可，不会"为了问人而被问" |
| **F10** | Claude 的 MCP 长阻塞：150 s 的 tool call 在默认配置下**正常返回**；超时（`MCP_TOOL_TIMEOUT`）时模型看到 `MCP server "slow" tool "slow_ask" timed out after 5s`，客户端会发 `notifications/cancelled`；**progress 通知不会延长超时** | ✅ | 阻塞式 `ask_human` 对 Claude 可行；server 必须处理 `notifications/cancelled` → 取消 ask；不要指望靠 progress 续命，靠 `await_human` 分段 |
| **F11** | Claude Code 2.1.355 连 MCP server 时先发一个 `server/discover`（MCP 2026-07-28 修订版）探测，失败后回落 `initialize`（2025-11-25）；每次 `tools/call` 带 `_meta.progressToken` 与 `claudecode/toolUseId` | ✅ | M3 适配器必须对未知方法回 JSON-RPC 错误（不能崩/挂）；`toolUseId` 可作溯源字段 |
| **F12** | **Codex 的 MCP 工具默认需要审批，且 `approval_policy="never"` 下直接失败**（`MCP tool call requires approval, but approval policy is never`）；需要 `mcp_servers.<name>.default_tools_approval_mode="approve"` | ✅ | Codex 配置片段必须带这一行 |
| **F13** | Codex `tool_timeout_sec` 生效（5 s 时报 `timed out awaiting tools/call after 5s`）；**未设置时 190 s 的调用也正常完成**——文档写的默认 60 s **与 0.172.0 实测不符** | ✅ | 片段里仍**显式**写 `tool_timeout_sec`（不依赖默认值）；阻塞式 `ask_human` 对 Codex 可行 |
| **F14** | Codex 在 MCP `_meta` 里带 `callId/threadId/turn_id/model/sandbox_mode/progressToken` | ✅ | 可用于来源溯源（"agent 自述"之外的 harness 提供的元数据） |
| **F15** | 在 `codex exec` 中，**未信任的 hook（经 `-c hooks.*` 注入）完全不执行，且无任何警告输出** | ✅ 现象 / ❓ 原因 | 与文档"未信任则跳过"一致，但无法区分"`-c` 不能定义 hook"。🔬 需你在 Codex 交互界面里跑一次 `/hooks` 信任流程（RUNBOOK R-C1） |
| **F16** | ntfy iOS 动作按钮：官方 issue 互相矛盾（#1546 称锁屏/通知中心/Watch 均不显示按钮，#1728 暗示锁屏点按能触发请求）；官方文档对 iOS 动作与 Watch **只字未提** | ❓ 🔬 | 不再把 ntfy 当"带 Watch 按钮"的过渡通道；Pushcut 或直接做自有 App（M2）。5 分钟真机验证见 RUNBOOK R-N1 |
| **F17** | Claude 官方 Remote Control "Push when actions required"：文档**没有**明确写"能在手机上批准权限提示"，也没提 Watch；且 Team/Enterprise 需 Owner 启用 | 📄 ❓ 🔬 | RESEARCH §6 的"官方不能批准"结论降级为"未证实"，需在个人账号上实测（RUNBOOK R-RC1）；**不影响我们要做的通用中枢**，但影响"Claude 专用部分的自研必要性" |
| **F18** | Apple 侧真机结果见 §4.4（4 轮）：Watch/iPhone 上点动作→App 后台与被强制退出都能收到；Watch 文本输入、AirPods 播报、iPhone 上时间敏感穿透勿扰均成立；**Watch 镜像不是必达**；远程推送 + NSE（T8）见 F25–F26 | ✅ 真机 | 见 F20–F27 与 D9–D14 |
| **F19** | iPhone 模拟器（iPhone Air，iOS 26.1，XCUITest 驱动）：① 收起的横幅**没有任何动作按钮**，下拉展开后才出现；② 4 个动作**全部**可见可点；③ 动作在 app **后台**时送达 `didReceive`（`appState=background`），随后 app 能立即向服务器发请求（本机 18–75 ms）；④ `.foreground` 动作送达时 `appState=inactive` 并拉起 app；⑤ 文本输入动作：内联键盘（含听写），文字在后台送达；⑥ app 在前台时走 `willPresent`，不会走 `didReceive` | ✅（模拟器） | "动作→后台 App→发请求" 这条核心链路在 iPhone 侧成立；用户必须**展开**通知才能看到按钮（横幅不会直接露按钮）——Watch/AirPods 体验要靠真机确认 |
| **F20** | **动作送达**（真机，≥8 次）：锁屏、App 在后台，甚至 **App 被强制退出**，在 Watch 或 iPhone 上点通知动作，App 都会被唤起并收到 `didReceive`（`appState=background`；强退时先 `launch state=background`） | ✅ | "通知动作直接回传答案" 在所有生命周期状态下成立，无需用户打开 App（P8 之外的主路径可靠） |
| **F21** | **Watch 交互**：两个动作直接可见；四个动作不滑动只看到 2 个；**文本输入（听写）可用**、不要求解锁 iPhone，文字（被自动大写）在后台送达；`authenticationRequired` 动作在 Watch 佩戴解锁时**不要求 iPhone 解锁**（≠ Face ID） | ✅ | 主要选项排前两位；`text` 类 ask 可在 Watch 上答；高风险仍要在 App 内做 Face ID（L2） |
| **F22** | **Watch 镜像是尽力而为**：第 1 轮 6 条丢 2 条（T1、T3；iPhone 日志证明 iPhone 按时投递），第 2 轮 4/4 到达；勿扰（已同步到 iPhone）下 **Watch 一条都没收到，包括时间敏感**，而 **iPhone 上时间敏感通知照常出现**（普通通知静默入通知中心） | ✅ 现象 / ❓ 原因 | 不能把 Watch 当必达通道：未确认的高优先级 ask 需**重发/升级**；Focus 需要用户把 Hub App 加进允许列表（文档化 + `approve doctor` 提示） |
| **F23** | **AirPods**：开启「播报通知」后，普通（无按钮）通知会被 Siri 读出；语音回复 / 点头回应未测（该通知没有可回复项） | ✅ 播报 / 🔬 回复 | "听到提醒"成立；"用声音/点头作答"仍是未知，设计里 AirPods 作为**提醒通道**而非答复通道 |
| **F24** | **网络（前台）**：App 获得「无线数据」权限后，三个探测目标（`1.1.1.1`、`apple.com`、`example.com`）均 200（9–323 ms）；此前的 "hostname not found" 是权限未开所致 | ✅ | 部署/文档里要提醒国行设备开「无线数据」；动作触发的后台请求见 F27 |
| **F25** | **APNs 远程推送 + NSE 动态按钮（T8，真机）**：ES256 token 鉴权（Team `M7EFW5NX5H`，sandbox 网关）9 条推送全部 `200`；① 预注册 category 的远程推送：按钮出现，点 Approve 后 `didReceive`（`appState=background`，App 未运行时先冷启动）；② 带 `mutable-content` 与 `m0_actions` 的推送：NSE 运行（通知中心里标题为 `[NSE ran] …`），**按钮变成动态的 Yes/No/Later、Approve/Deny** 并可点（T8c 的 Approve、T10 的 Yes 均送达 `cat=m0.dyn.<hash>`）；③ 时间敏感 + 动态按钮组合正常送达 | ✅ | **"每个 ask 不同选项"可以靠 NSE 实现**，无需为每种选项预注册 category；服务端发推送时带 `mutable-content:1` + 选项列表，由 NSE 注册 `dyn.<选项集哈希>` category |
| **F26** | ⚠️ **坑：App 启动时的 `setNotificationCategories(自己的集合)` 会整体替换已注册集合，抹掉 NSE 注册的动态 category**。现象：T8b（Yes/No/Later）、T9c 在 App 被冷启动**之后**点 Yes → 通知消失但 `didReceive` **没有任何记录**（2/2）；而在冷启动**之后**才送达的 T8c 正常。修复（启动时 `getNotificationCategories` 合并）后复测：启动前日志 `categories BEFORE app set: [… m0.dyn.7038809497638053800 …]`（证明 NSE 的 category **跨进程持久**），点 Yes → `RESPONSE action=yes cat=m0.dyn.7038…` 送达 | ✅（现象 2/2 + 修复验证 1/1） | D13：App 必须**合并**而非覆盖；动态 category 要有清理上限；因为"点了没人收到"对用户是**静默**的，服务端要依赖"答案回执"而不是"通知已投递"来判断 ask 已处理（P8 加强） |
| **F27** | **锁屏时动作触发的网络请求会很慢**（同一 App、同一时刻前台探测是通的）：手机解锁时 POST 320–453 ms；**手机锁屏（`isProtectedDataAvailable=false`）时任务先进入 "waiting for connectivity" 8.5 s，之后经蜂窝（h3）成功**；此前未加诊断的 3 次锁屏点击都在我设的 25 s 资源超时上失败（"The request timed out"）。网络路径当时为 `satisfied`，接口列表含 wifi+cellular，没有错误。原因（推测，未证实）：锁屏时 Wi-Fi 休眠，路径要等一会儿才可用 | ✅ 现象 / ❓ 原因 | D11 修订：动作里的请求**不能假设立刻成功**——需要显式后台任务断言 + 足够长的超时（≥ 45 s）+ 本地持久队列重试 + 服务端幂等；Watch 上的"已发送"文案不要承诺到达 |
| **F28** | **系统托管的后台 URLSession（`URLSessionConfiguration.background`）机制可用**：同一次启动内，上传到 `1.1.1.1`（200，156 ms）、`www.apple.com`（403，332 ms）与下载 252 KB（320 ms）全部在 <350 ms 内完成（Wi-Fi / h2）。但**所有上传到 `example.com` 的后台任务（9 个；请求体文件放 caches 或 tmp 结果一样；最久 ≥ 11 分钟）永远停在 `running`、已发 0 字节、无错误、无回调**；同一台手机上进程内 session 访问 example.com 则每次都走**蜂窝 h3** 才通（Wi-Fi 下的 GET 下载是 h2）。→ 卡死与**目标主机 / 网络路径**有关，不是 API 用法或文件位置的问题；原因未查 | ✅ 机制 / ❓ example.com 卡死原因 / 🔬 App 被挂起或杀死后由系统回调并拉起 App 未测（任务 <350 ms 就结束了，没经历挂起） | D11 保留"后台 URLSession + 持久队列"，但 M1 必须对**真实 Hub 域名**、从你的真实网络测一遍；队列要有**看门狗**（任务长时间 `running` 且 0 字节 → 取消重发）；`approve doctor` 增加手机端的 Hub 可达性自检 |

---

## 1. 方法与可复现性

| 实验 | 脚本 | 夹具 | 证据 |
|------|------|------|------|
| E1–E3 hook 决策矩阵 / 超时 | `m0/lab/run-matrix.sh`、`hook-logger.mjs` | `fixtures/settings.permreq-hook.json` | `evidence/e1…e2-*.jsonl` |
| E3–E4 交互式共存 / 孤儿 hook / PostToolUse | tmux 私有 socket（`tmux -L m0`），手工步骤 | `fixtures/settings.hooks-full.json` | `evidence/e3.jsonl`、`e4.jsonl` |
| E5 Channels 权限中继 | `m0/lab/channel-server.mjs`（零依赖，按文档契约实现） | `.mcp.json`（实验时临时创建） | `evidence/e5.jsonl` |
| E6 MCP（A16 / 超时 / progress / 150 s） | `m0/lab/run-mcp.sh`、`slow-mcp-server.mjs` | `fixtures/mcp-slow.example.json` | `evidence/e6-*`、`e6f.report` |
| E7 Codex MCP（审批 / 超时） | `m0/lab/run-codex-mcp.sh` | 仅 `-c` 覆盖 | `evidence/e7*.report` |
| E8 Codex hook 信任 | 命令行内联（见 §3.6） | — | （无日志 = 结果本身） |
| E9 AskUserQuestion 代答 | tmux + `hook-logger.mjs` 的 `answer-last` | `fixtures/settings.askuserquestion-pretooluse.json` | `evidence/e9-askuserquestion.jsonl` |
| E10 Auto mode | `m0/lab/run-auto.sh` | `fixtures/settings.permreq-hook.json` | `evidence/e10-auto-*.{jsonl,out}` |

注意事项（踩过的坑，复现时会遇到）：
- macOS 没有 `timeout`，用 `m0/lab/tmo`（perl alarm 封装）。
- `claude --allowedTools` 是**变参**，会吞掉后面的 prompt；必须写成 `--allowedTools=mcp__x__*` 或把 prompt 放 `--` 之后。
- `echo` 等只读命令在 default 模式下不触发权限提示，实验要用 `touch` 之类。
- 在 `~/.claude/jobs/…` 下做实验会触发 "sensitive file" 类提示；`-p` 下该提示 = 自动拒绝，所以 "none/ask/exit2" 结果里模型引用的 "Claude requested permissions to edit … sensitive file" 是**回落到本地流程后被 -p 自动拒绝**的表现，不是 hook 的输出。
- 新建的临时目录会弹 "trust this folder"；我用了你已信任的工作区子目录，**没有向 `~/.claude.json` 写入新的信任项**。

---

## 2. Claude Code Hooks（本机实测）

### 2.1 F1 — 触发条件与 stdin 真实结构（v2.1.355）

- `-p` 模式下，对"会弹提示"的调用（`touch m0-marker-1.txt`）PermissionRequest 触发；对只读命令（`echo`）**不触发**（自动放行）。
- stdin 字段（Bash）：`session_id, transcript_path, cwd, prompt_id, permission_mode, effort, model, context_window, hook_event_name, tool_name, tool_input{command,description}, permission_suggestions[…]`。**没有 `tool_use_id`。**
- MCP 工具额外带 `mcp_server: {name, source}`（`--mcp-config` 注入的 server，`source` = `"dynamic"`）。
- hook 的 `stdinTTY/stdoutTTY` 均为 false（不能直接写终端；与文档一致）。

### 2.2 F1/F5 — 决策输出矩阵（`-p`，Haiku，`touch` 命令）

| hook 输出 | 工具是否执行 | 模型看到 |
|-----------|-------------|----------|
| `allow` | ✅ 执行 | 正常结果 |
| `deny` + `message` | ❌ | **message 原文**（"The tool returned this message verbatim: …"） |
| `deny` + `message` + `interrupt:true` | ❌ | 本轮被终止；`exit 1`，`terminal_reason: aborted_tools`，无 result |
| 无输出 | ❌（`-p` 自动拒绝） | harness 自带的拒绝文案 |
| `{"behavior":"ask"}`（顶层） | ❌ 同上 | 同上（**静默忽略**） |
| `{"hookSpecificOutput":{…"decision":{"behavior":"ask"}}}` | ❌ 同上 | 同上 |
| exit 2 + stderr | ❌ 同上 | 同上（stderr 不可见；exit 2 **不是**决定） |
| 非法 JSON | ❌ 同上 | 同上（静默） |

**结论**：除 `allow/deny` 外，任何"没说清楚"都会回落本地流程；交互模式下回落 = 本地对话框照常显示。`ask` 取值不需要（也不应使用）。

### 2.3 F3 — 超时

hook `timeout=3`、hook 睡 10 s：在第 **2.98 s** 收到 **SIGTERM**，输出被丢弃，调用回落到正常流程。

### 2.4 F2/F3 — 交互模式共存与终止语义（tmux，`--permission-mode default`）

| 场景 | 观察 |
|------|------|
| hook 阻塞中（`sleep=120,allow`） | 本地对话框正常显示（"Do you want to proceed? 1.Yes 2.… 3.… 4.No"），hook 进程存活 |
| 本地点 **Yes** | 工具执行；**hook 进程仍在运行**，下一轮对话后仍在，**会话 `/exit` 时才收到 SIGTERM**（本次 hook 启动后约 37 s，恰为我退出会话的时刻）。`PostToolUse` 与 `Stop` hook 正常触发 |
| 本地点 **No**（选项 4；Esc 未单独测） | 界面显示 "Interrupted · What should Claude do instead?"；hook 在**回答的同一时刻**收到 **SIGTERM** |
| hook 先决定（`sleep=4,allow`，期间不碰键盘） | 4 s 后对话框**自动消失**，工具执行，结果行显示 "Allowed by PermissionRequest hook" |
| 本地拒绝后 | `PostToolUseFailure` / `PermissionDenied` / `Stop` **均未触发**（只有 SIGTERM 这一个信号） |

### 2.5 F4 — PostToolUse 作为"本地已处理"信号

PostToolUse stdin：`session_id, transcript_path, cwd, scratchpad_dir, prompt_id, permission_mode, effort, model, context_window, hook_event_name, tool_name, tool_input, tool_response, tool_use_id, duration_ms`。其中 `tool_input` 与同一调用的 PermissionRequest `tool_input` **逐字相同**（连命令里被补全成绝对路径的部分都一致）。

⇒ 关联键 = `(session_id, tool_name, sha256(canonical_json(tool_input)))`。同一会话内**完全相同**的并发调用理论上有歧义 → 取最早的未决 ask（因为 harness 是顺序提示的，实际上风险极低；写进边缘用例 B12 备注）。

### 2.6 F6 — 用 PreToolUse 代答 `AskUserQuestion`（交互模式）

- 触发：`PreToolUse`，matcher `AskUserQuestion`。stdin `tool_input` = `{"questions":[{"question","header","options":[{"label","description"}],"multiSelect":bool}]}`。
- 输出：`{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","updatedInput":{<原 tool_input>,"answers":{"<question 原文>":"<option label>"}}}}`
- 结果：**没有任何对话框**；终端显示 `Answered Claude's questions: · Which color? → Blue`；模型回复 "The tool result says you chose Blue."（确为 hook 给的答案）。
- 未测：多选（文档：标签用逗号连接）、"Other" 自由文本、`-p` 模式（文档说 `-p` 下默认不提供该工具）。→ M1 的集成测试里补。

### 2.7 F7 — Auto mode

`claude -p --permission-mode auto` + 一个设为 `deny` 的 PermissionRequest hook：
- `touch m0-auto-1.txt`（项目内）→ **执行成功，hook 触发 0 次**。
- `touch <项目外目录>/m0-auto-2.txt` → **执行成功，hook 触发 0 次**。
- 我尝试了一个会被分类器视为危险的命令来观察"分类器拦截"这一侧，**被你的 auto-mode 分类器拦下了**（针对的是我这条测试命令本身），我没有绕过它，也不再重试。所以 **"分类器拦截的调用是否会触发 PermissionRequest" 仍未知**。
- 文档（hooks-reference）原话：PermissionRequest "只在 Claude Code 即将向你请求权限，或本来会自动拒绝一个无法提示的调用时" 运行；PreToolUse "在每次工具调用前运行，无论是否需要权限"。

---

## 3. MCP 适配器相关（本机实测）

### 3.1 F8 — Channels（权限中继）

- 启动 `claude --dangerously-load-development-channels server:m0chan`（server 在项目 `.mcp.json`，声明 `experimental['claude/channel']` 与 `['claude/channel/permission']`）。
- 横幅：`--dangerously-load-development-channels blocked by org policy (server:m0chan) · Inbound messages will be silently dropped · Have an administrator set channelsEnabled: true in managed settings`。
- server 进程启动、完成握手，但在本地对话框打开期间**从未收到** `notifications/claude/channel/permission_request`。
- ⇒ 中继契约本身（`request_id` 5 位字母、`allow/deny`、先答者胜）**无法在此账号验证**，保持文档级。`channel-server.mjs` 已就绪，换到允许 channels 的账号（个人 Pro/Max）可直接复测。

### 3.2 F9 — A16 递归 & `mcp_server`

- 无 allow 规则：hook 触发 1 次，stdin 含 `tool_name:"mcp__slow__echo"`、`mcp_server:{"name":"slow","source":"dynamic"}`。
- `--allowedTools=mcp__slow__*`：hook **0 次**。

### 3.3 F10 — 时长与超时（Claude，`-p`）

| 用例 | 结果 |
|------|------|
| 默认配置，12 s | 正常返回 |
| 默认配置，**150 s** | 正常返回（耗时 153 s；没有自动转后台、没有提前超时） |
| `MCP_TOOL_TIMEOUT=5000`，12 s | 5 s 报错；模型看到 `MCP server "slow" tool "slow_ask" timed out after 5s`；server 收到 `notifications/cancelled`，约 1 s 后进程被 SIGINT |
| 同上 + 每 2 s 发 progress | **仍在 5 s 超时**（progress 在 2 s、4 s 已发出）⇒ progress 不续命 |

未测：交互模式下"MCP 调用 >2 分钟自动转后台"（文档说法）；`dialogExpiry` 等设置项。

### 3.4 F11 — 客户端握手行为

Claude Code 2.1.355 → server：先 `server/discover`（`_meta` 里 `io.modelcontextprotocol/protocolVersion: "2026-07-28"`），收到错误后改发 `initialize`（`protocolVersion: "2025-11-25"`）+ `notifications/initialized` + `tools/list`。我的实验 server 对未知方法回 `-32601`，一切正常。`tools/call` 的 `_meta`：`{"claudecode/toolUseId":"toolu_…","progressToken":N}`。

### 3.5 Codex 对照（F12–F14）

| 用例（`codex exec -s read-only`，仅 `-c` 覆盖） | 结果 |
|---|---|
| `approval_policy="never"`，MCP 工具默认 | **失败**：`MCP tool call requires approval, but approval policy is never` |
| + `mcp_servers.slow.default_tools_approval_mode="approve"`，6 s | 成功 |
| 同上，**75 s**（未设 tool_timeout） | 成功 |
| 同上，**190 s**（未设 tool_timeout） | 成功（耗时 200 s） |
| `tool_timeout_sec=120`，75 s | 成功 |
| `tool_timeout_sec=5`，12 s | 失败：`tool call error: tool call failed for \`slow/slow_ask\` … timed out awaiting tools/call after 5s` |

`_meta` 里 Codex 提供：`callId, threadId, sessionId, windowId, itemId, progressToken` 以及 `x-codex-turn-metadata{session_id, thread_id, turn_id, model, sandbox_mode, codex_version…}`。你的 `~/.codex/config.toml` 里只有 `startup_timeout_sec = 120`（某个 server），**没有**工具超时设置，所以 ">190 s" 是 0.172.0 的真实默认行为（或至少 ≥190 s），与文档的 60 s 不符。

### 3.6 Codex hook 信任（F15）

`codex exec` 内联 `-c hooks.PreToolUse/PostToolUse/PermissionRequest=[…]`，并确认命令（`ls -la`）确实执行了：**hook 日志 0 行、stdout/stderr 无任何 "hook" 字样**。文档说非托管 hook "未信任则跳过"。我无法区分 "`-c` 不能声明 hook" 与 "声明了但未信任被静默跳过"，因为区分它需要 `--dangerously-bypass-hook-trust`（我对你承诺过不用）。→ 交给你在交互界面里做一次 `/hooks`（RUNBOOK R-C1），同时可验证 PermissionRequest 的真实 stdin。

---

## 4. 通知与设备侧（文档级 + 待真机）

### 4.1 F16 — ntfy iOS（来源：GitHub issue，**非官方文档**，注意是第三方说法）
- #1546（2026-01-13 开，仍 open，标签 `enhancement` `ai-generated`）："Action buttons: ✅ Visible in ntfy app message detail view / ❌ NOT visible in iOS Notification Center / ❌ NOT visible on Apple Watch（仅 Dismiss）"。
- #1728（2026-05-07 开，仍 open，`bug`）：`clear:true` 的 http 动作点击后通知仍留在锁屏；评论称 "the tap does fire (the server receives the POST)"。→ 说明在某个界面上按钮可点且能发请求，但**具体是锁屏/横幅/通知中心哪一个，两个 issue 说法冲突**。
- 修复 PR（ntfy-ios#38）未合并；维护者评论称 "clearly AI, but small enough that it may work"。
- 官方 `FEATURE_PARITY.md` 最后更新 2023-05-23（过期），不含动作/Watch 行。
- 结论：**不可作为"Watch 上直接批准"的依据**。

### 4.2 F17 — Claude Remote Control（官方）
- 文档原话相关：`/config` → "**Push when actions required** for permission prompts and questions"；"Claude Code keeps forwarded permission prompts and `AskUserQuestion` questions open until you answer them"。
- **未找到**：明确说明可在手机上批准/拒绝；终端与手机同时作答的语义；Watch/通知动作。
- 约束：Pro/Max/Ultra/Team/Enterprise 的 claude.ai 登录（无 API key / Bedrock / Vertex / 自定义 `ANTHROPIC_BASE_URL`）；Team/Enterprise 需 Owner 开启；ZDR 组织不可用；设了 `DISABLE_TELEMETRY` 需要 ≥v2.1.283。
- 我**没有**在你的账号上启用 Remote Control（它会向你的真实账号注册会话，属于对外动作；留给你）。

### 4.3 Apple 设备
**iPhone 模拟器（✅ 已实测）**——环境：Xcode 26.1.1，iPhone Air 模拟器 iOS 26.1；lab App 由 `xcodegen` 生成并**真实编译**（含付费账号变体的 NSE，iphoneos SDK、无签名）；用 XCUITest 通过 SpringBoard 驱动横幅与按钮。证据：`m0/evidence/ios-sim-results.txt`、`ios-sim-banner-collapsed.png`。

| 用例 | 结果 |
|------|------|
| T1 两个动作（App 在后台） | 下拉展开横幅 → 出现 **Approve / Deny**；点 Approve → App 日志 `RESPONSE action=approve appState=background`，随后 `POST … -> 200 in 75 ms`；echo-server 收到，**app→server 54 ms** |
| T2 四个动作 | 展开后 **Option A/B/C/D 全部可见**；点 C → 后台送达并 POST（24 ms）。（"横幅只显示前 2 个"是 Apple 文档对 iPhone 横幅/Watch 的说法，模拟器上没有该截断——**仍待真机**） |
| T3 文本输入 | 点 "Reply…" → 出现内联键盘（带 Dictate/Send）；发送后 `RESPONSE action=reply … appState=background text="too risky"` |
| T5 前台/后台动作 | `bg`：`appState=background`，不打开 App；`open`（`.foreground`）：`appState=inactive`，App 被拉起 |
| 前台时收到通知 | 走 `willPresent`（不走 `didReceive`），必须自己返回展示选项 |
| 收起的横幅 | **不含任何动作按钮**（截图 `ios-sim-banner-collapsed.png`）；按钮只在展开态出现 |
| Watch 模拟器镜像 | 配对 + 启动后，iPhone 的通知**没有**出现在 Watch 模拟器上 → **结论：模拟器不能验证镜像（无腕部检测/锁屏状态），不算否定结果** |
| T4 authenticationRequired / T4b 时间敏感 / T6 AirPods / T7 被杀后 / T8 远程推送+NSE | **未测**：模拟器没有 Face ID/锁屏状态/APNs |

模拟器测试时踩到的两个坑（写进 lab 里避免你重复踩）：① 通知在 App **仍在前台**时触发会走 `willPresent` 而不是后台路径——测试必须先让 App 进入后台再触发；② 横幅约 5 s 自动消失，XCUITest 里先枚举元素再操作必输，必须用坐标手势直接下拉。

**付费账号变体**：`project-push.yml`（`aps-environment` + NSE）已通过 iphoneos 无签名编译；**未真实签名**——当前没有任何设备连接到这台 Mac（`devicectl list devices` 为空），而自动签名需要至少一台已注册设备。

### 4.4 真机第 1 轮（iPhone Air iOS 27.3.1 + Apple Watch + AirPods Pro，2026-12-22）
设备注册/签名/安装均已完成（Team `M7EFW5NX5H`）。App 日志用 `devicectl device copy from … appDataContainer` 直接从手机拉取；证据：`m0/evidence/device-round1-applog.txt`。

> ⚠️ 第 1 轮的"运行序列"按钮在 0.36 s 内**触发了两次**（App 缺少防抖，已修复），导致 6 条通知各被调度了两份——这是**我的 App bug，不是 iOS 重复投递**。

| 用例 | 用户观察（Watch/AirPods） | App 日志（手机侧） |
|------|--------------------------|--------------------|
| T1 两个动作 | **Watch 没收到** | 无 RESPONSE（两份都没人点）；因按钮重复触发，两条几乎同时到达，结论不可靠 → 第 2 轮重测 |
| T2 四个动作 | Watch 上看到了，点了 Option C | `RESPONSE action=C appState=background`（锁屏、App 在后台时送达） |
| T3 文本输入 | **Watch 没弹出**（之后在 iPhone 上才看到） | 仅一条 `UNNotificationDefaultActionIdentifier appState=inactive`（用户后来在 iPhone 上点开）→ 重测 |
| T4 需认证动作 | 弹出两次，点了两次 | 两条 `RESPONSE action=approve-auth appState=background`（**动作在后台送达；Watch 上点击时是否要求解锁 iPhone：未问清，第 2 轮补问**） |
| T5 前台/后台 | 弹出两次，点了两次 | 两条 `RESPONSE action=bg appState=background` |
| T6 无按钮（AirPods） | **AirPods 里有提醒且能播报**（也是两次） | — |
| 动作后的网络请求 | — | `POST failed: A server with the specified hostname could not be found`（手机上 App 无网络，疑似国行"无线数据"权限未开；**未验证**） |

初步结论（**第 2 轮后定稿**）：
- ✅ Watch/iPhone 上点击动作 → **App 在后台被唤起并收到 `didReceive`**（`appState=background`），这一核心链路在真机成立。
- ✅ **AirPods 的"播报通知"可以读出无按钮的普通通知**（回复/点头回应未测）。
- ❓ **Watch 镜像不可靠**：6 条里有 2 条（T1、T3）没有出现在 Watch 上。可能原因（尚未区分）：iPhone 屏幕当时还亮着（镜像规则：iPhone 亮屏时通知留在 iPhone）、手腕抬起/佩戴状态、两条同时到达被合并、或某些 category 的镜像问题。这直接影响产品可靠性假设 → 第 2 轮用防抖后的单次序列重测，并在 App 里记录 iPhone 实际投递时间。

#### 第 2 轮（防抖后，单次序列：T1, T3, T2, T1，每 40 s 一条）
证据：`m0/evidence/device-round2-applog.txt`。

| 通知 | 你的观察（Watch） | 手机日志 |
|------|-------------------|----------|
| R2-1 两个动作 | 收到；**按钮直接可见**；点 Approve | `RESPONSE action=approve appState=background` |
| R2-2 文本输入 | 收到；**不需要解锁 iPhone**；听写 "too risky" | `RESPONSE action=reply … appState=background text="Too risky"`（Watch 听写结果原样送达，首字母被大写） |
| R2-3 四个动作 | 收到；**不滑动只能看到 2 个选项**；点了 Option D（滑动后可达） | `RESPONSE action=D appState=background` |
| R2-4 两个动作 | 收到 | `RESPONSE action=approve appState=background` |
| 上一轮 T4（需认证） | 在 Watch 上点击**没有要求在 iPhone 上解锁**（Watch 佩戴并解锁即视为已认证） | `RESPONSE action=approve-auth appState=background` |

**第 2 轮后的定稿结论**
- ✅ **Watch 上动作可用**：两个动作直接可见；四个动作只显示前 2 个，其余需滑动 → **设计里每个 ask 的"主要选项"必须排在前两位**，其余放第二屏（与 Apple 文档一致）。
- ✅ **Watch 文本输入可用**（听写/涂鸦），不要求解锁 iPhone，文字在后台送达 App → `text` 类 ask 在 Watch 上可行；注意听写会自动大写/加标点，**不能当作需要精确匹配的值**。
- ✅ `authenticationRequired` 动作在 Watch 佩戴解锁时**不弹 iPhone 解锁** → 它提供的是"Watch 已解锁"级别的保证，**不等同于 Face ID**。DESIGN 里 L2 / 高风险"App 内 Face ID"的要求不能指望靠这个动作满足（高风险仍需打开 App 验证）。
- ✅ 动作全部在 App **后台**送达（`appState=background`），无需打开 App。
- ❓ **镜像丢失**：第 1 轮 6 条里 T1、T3 没到 Watch（iPhone 日志证明 iPhone 按时投递了，例如 T3 于 15:27:05 投递）；第 2 轮 4/4 全部到达。两轮差别：第 1 轮有重复调度且你点按钮后锁屏时机更紧。**结论：Watch 镜像是"尽力而为"**，不能当作必达通道 → 加强 P8（推送只是提示，状态以服务器为准）+ 对未确认的高优先级 ask 做**重发/升级**（再推一次，或经第二通道）。

#### 第 3 轮（App 被强制退出 + 勿扰/时间敏感）
证据：`m0/evidence/device-round3-applog.txt`、`device-round3b-applog.txt`。

| 用例 | 结果 |
|------|------|
| R3-1 **强制退出 App 后**在 Watch 上点 Approve | ✅ 日志 `launch state=background` → `RESPONSE action=approve appState=background`：**App 被冷启动到后台并收到动作**（T7 成立）。同一动作里的网络请求失败（见下） |
| R3-2 普通通知（勿扰开启，Watch 上开启并同步到 iPhone） | iPhone 通知中心 15:42:47 收到（与调度时间一致）；按预期静默 |
| R3-3 **时间敏感**通知（同样勿扰下） | iPhone 通知中心 15:43:47 收到（准时）；`settings: timeSensitive=2`（App 已获授权，设置里「时间敏感通知」开关为开）；**但用户反映没有感觉到它穿透勿扰（无提示）** → ❓ 待重测；需先确认该 Focus 的「允许时间敏感通知」是否开启 |
| 动作后的网络请求 | ❌ 两次都失败：`A server with the specified hostname could not be found`（`NSURLErrorCannotFindHost`，是 DNS 失败而不是"离线"）。已加三目标探测（域名 / 裸 IP `1.1.1.1` / apple.com）区分 DNS 与连通性 |
| 企业签名相关 | 付费 Individual 团队；Xcode 自动创建了显式 App ID `lab.approvalhub.m0lab`（含时间敏感通知能力）与开发描述文件 |

#### 第 3b 轮（重测勿扰；证据 `device-round4-applog.txt`）
- 手机网络探测：`1.1.1.1` 200（114 ms）、`apple.com` 200（132 ms）、`example.com` 200（323 ms）。
- 勿扰（iPhone 控制中心开启）下：**iPhone 上出现了一条时间敏感通知（R3-3）**；**Watch 上没有收到任何通知**。→ 时间敏感可穿透勿扰到 iPhone；Watch 侧未穿透（原因未定：Watch 的 Focus 配置 / 镜像条件）。
- 未点任何动作，所以"动作触发的后台 POST"在网络正常条件下尚无一次成功记录（等待一次点按）。

#### 第 4 轮（T8 APNs + NSE、T9 锁屏网络、T10 category 合并；证据 `device-round7-10-applog.txt`）
APNs Auth Key（`.p8`，Key ID `4B8BLCVA24`）由你在付费账号里创建；我只把路径交给 `apns-send.mjs`（文件权限已改 600，`*.p8` 已加入 `.gitignore`，从未读取或打印其内容）。lab App 为带 `aps-environment: development` + NSE 的变体。

| 用例 | 结果 |
|------|------|
| T8-0 / T8a 预注册 category 远程推送 | ✅ `200`；按钮出现；点 Approve → `RESPONSE action=approve cat=m0.two appState=background`（T8a 时 App 未运行，`launch state=background` 冷启动） |
| T8b NSE 动态 Yes/No/Later | ✅ NSE 运行（通知中心里标题 `[NSE ran] T8b NSE dynamic`）；你看到并点了 Yes，但 **`didReceive` 无记录** → 见 F26 |
| T8c 时间敏感 + 动态 Approve/Deny | ✅ 点 Approve → `RESPONSE action=approve cat=m0.dyn.8155679448853654324 appState=background` |
| T9a 锁屏上点通知本体 | 点到的是通知本体（默认动作），App 被打开；POST 320 ms（解锁） |
| T9b Watch 点 Approve（手机锁屏，`locked=true`） | ✅ 送达；POST 先 `WAITING for connectivity` **8.5 s**，随后经蜂窝 h3 → 405 |
| T9c Watch 上 Yes | 这一轮没点；之后在 T10 复现并修复（F26） |
| T9d 手机解锁后点 Approve | POST 453 ms |
| T10 动态 Yes/No/Later（先推送、后启动 App） | `categories BEFORE app set: [m0.auth, m0.dyn.7038…, m0.fg, m0.four, m0.text, m0.two]` → 合并后点 Yes → `RESPONSE action=yes cat=m0.dyn.7038… appState=active` ✅ |
| 后台 URLSession | 见 F28 |

**不确定性**：① T8b/T9c 的"点了没记录"是靠时间线 + T10 修复后恢复推断出的原因（旧代码未被刻意重跑一次来对照）；② Watch 与 iPhone 哪个设备点的 Yes，我没有区分；③ 锁屏延迟的原因（Wi-Fi 休眠）是推测。

---

## 5. 对 DESIGN 的修订建议（**已于 2026-12-22 合并进 DESIGN.md v0.4**；本节保留为变更依据与证据索引）

**D0. 产品定位（你 2026-12-22 明确的原则；**以下所有 D 项以它为准**）：Hub 是**可选的辅助通知服务**，不是 Claude Code / Codex 里新增的阻塞或闸门。**agent 本来就要问人时**，如果你不在电脑旁，就把同一个问题送到 iPhone / Watch / AirPods，你在那里决定，agent 继续工作。推论：
1. **只镜像，不新增**：只接 harness 本来就会向你提出的确认（`PermissionRequest`、`AskUserQuestion`、Codex 的审批提示、agent 主动调用的 `ask_human`）。**不新增任何"必须经过人"的调用**——所以**不做** PreToolUse 兜底门、不做硬规则拦截（D2 的 (b) 作废）。
2. **失败/超时 = 回落到本地，绝不由 Hub 代为拒绝**：Hub 不可达、无设备、超时、未答 → hook **不输出任何决定**（F1 已验证：本地提示照常），agent 的表现与没装 Hub 时完全一样。**不再使用** v0.3 里的"超时默认 `deny + interrupt`"（DESIGN §6.4 的 expired/defer 行、开放问题 4）。
3. **本地与手机并行、先答者胜**（F2 已验证本地对话框在 hook 阻塞期间照常显示）；本地先答 → `PostToolUse` 撤销手机上的请求（F3/F4）。
4. **安全边界仍是 harness 自己的权限系统**，Hub 不试图成为安全边界：手机上的"批准"≙本地点一次"允许"（只做 allow once，不产生 `updatedPermissions`/持久授权，见下）；P2（失败不等于批准）、P3（所见即所签）、P4（高风险要在 App 内 Face ID）仍保留，因为它们保护的是**手机这条新增的答复通道**。
5. **随时可关、零侵入**：不配置就完全无影响；`approve off` / 配置里删掉 hook 即恢复；不修改用户的 settings（用 snippet 手动加入）。
6. **价值最大的场景**：你离开电脑时 agent 卡在提示上；以及无人值守/无头运行（`claude -p`、`codex exec`——这些模式下"本来会提示"的调用会被**自动拒绝**（F1），Hub 是唯一能把它救回来的人工通道）。
**由此可砍的范围（M1 变小）**：服务端风险分类器 / 令牌下限 / `grant`（"以后都允许"）/ lockdown 的复杂策略；风险只用于**手机端交互强度**（P4）。`risk` 不再决定"放不放行"。
**三个默认值——你已于 2026-12-22 确认**：(a) 超时/未答/不可达一律回落本地，Hub 绝不替人拒绝；(b) 手机批准只做 allow once；(c) 宽限期推送（默认 30 s）+ 离开模式（D1）。

**D1. Claude Code 集成链路改为三件套（替换"单个阻塞 hook"）**
1. `PermissionRequest`（阻塞）：提交 ask → 长轮询 → 输出 allow/deny(+message)；`SIGTERM` → cancel。
2. `PostToolUse`（新增，非阻塞，极快）：按 F4 关联键撤销本会话里对应的未决 ask（`cancel_reason: answered_locally`），并撤回手机通知。
3. `Stop` / `SessionEnd`（新增，兜底）：撤销该 `session_id` 下所有仍挂起的 ask（`cancel_reason: session_ended`）。
→ 边缘用例 B12 由"待验证"改为"已验证并有方案"；新增用例：关联键歧义、PostToolUse 先于 hook 返回的竞态（ask 已 answered 时忽略）。
4. **何时推送到手机（D0 的推论，避免你坐在电脑前每个提示都震手腕）**：默认**宽限期推送**——hook 提交 ask 后先等 N 秒（建议默认 30 s，可配），期间你在本地答了（`PostToolUse`）就**永远不推**；到点未答才推。另有**离开模式**：手动开关，或由 Mac 状态自动判断（屏幕已锁 / 键鼠空闲 > M 分钟，CLI 侧用 `ioreg` 的 HIDIdleTime / 锁屏状态读取，**待 M1 验证**），离开时宽限期为 0，立即推。无头/远程机器上的 agent（没有"本地用户"）直接视为离开。

**D2. Auto mode（F7）——已按 D0 回答（随 v0.4 合并采纳，DESIGN 第 12 节 #16；如有异议再改）**：你的默认是 auto mode，`PermissionRequest` 只在"本来要询问"时触发；auto 分类器放行的调用 harness 不会问你，**所以也没有东西需要镜像到手机**——这符合"辅助而非闸门"。因此：
- **放弃 (b) PreToolUse 兜底门**（它会在 harness 没问你的地方新增人工确认，违背 D0）。
- 在 auto mode 下 Hub 的实际价值来自：`AskUserQuestion`（D4，agent 主动问你）、MCP `ask_human`（agent 自愿）、Codex 的审批提示，以及分类器**拒绝/要求确认**时若走 `PermissionRequest` 的那部分。
- 仍待小实验（M0b，优先级低）：auto 分类器拦下一个调用时，是否会触发 `PermissionRequest`；以及 Claude 的 `Notification` 事件（"等待输入/需要权限"）能否作为"agent 在等你"的轻量提示补充。
- `approve doctor` 只做提示："你当前在 auto mode，只有被询问的调用会出现在手机上"，不告警。
**D3. MCP 适配器（M3）规格补充**：忽略/拒绝 `server/discover`（F11）；处理 `notifications/cancelled` → `cancel`（F10）；`ask_human` 默认阻塞（Claude 默认 OK；Codex 配置片段带 `default_tools_approval_mode="approve"` 与显式 `tool_timeout_sec`，F12/F13）；仍保留 `ask_human(wait=false)` + `await_human` 作为超过客户端超时的兜底；用 `_meta.claudecode/toolUseId` / Codex `x-codex-turn-metadata` 做溯源字段（`source=mcp, provenance=harness-meta`）。

**D4. `choice` 类 ask（F6）**：Claude 侧通过 PreToolUse(`AskUserQuestion`) 代答，映射 `options[*].label` ↔ Hub 选项；`multiSelect` → 逗号连接；Codex 侧无同类通道，仅走 MCP `ask_human`。

**D5. 通知通道**：从设计中**移除 ntfy 作为"带按钮的 Watch 过渡通道"**；过渡方案 = Pushcut（仅文档级）或直接 M2 自有 App。ntfy 只保留为"纯文字提醒 + 链接"的降级通道（受 `HUB_LINK_MAX_RISK` 限制，不变）。

**D6. Codex 集成**：snippet 增加 `default_tools_approval_mode`、`tool_timeout_sec`；文档强调 hook 需要你手动 `/hooks` 信任一次（且每次 hook 命令/哈希变化都要重新信任）→ `approve doctor` 能检测"hook 已声明但未被信任"（Codex 无任何警告，F15）。

**D7. 关于 Channels**：由"可能替代阻塞 hook"降级为"个人账号可选适配器（M7+）"。

**D8. 新增 / 修订的开放问题**：Q16 Auto mode 策略（D2）；Q17 Remote Control 重叠（R-RC1 结果出来后决定 Claude 部分是否仍自研）；Q18 企业账号 vs 个人账号：你的 agent 跑在哪个登录下？（影响 Channels / Remote Control 可用性）。

**D9. 通知内容与动作排布（F21）**：每个 ask 渲染为通知 category 时，**前两个动作 = 主要选项**（Approve/Deny 或最可能的两项），其余放在可滑动区；`text` 类 ask 用 `UNTextInputNotificationAction`；**不要**把 `authenticationRequired` 当成 Face ID 级保障——高风险 ask 的动作改为"打开 App"（`.foreground`）并在 App 内做 Face ID + 长按。听写文本会被自动大写，仅用作自由文本。
**D10. 可靠性（F22；D0 修订）**：Watch 镜像不保证；因为超时只会回落到本地提示（不会替你拒绝），"重发/升级"的目的是**让你更可能在不在电脑旁时及时看到**，而不是防止 agent 误执行；对 `risk>=high` 或设置了 `urgent` 的 ask，若 N 秒内无 `delivered/seen` 回执，服务器**重发**并升级到第二通道（提醒音/第二设备/可选 ntfy 纯文本）；时间敏感通知用于"紧急"级别，需要显式 App ID 能力 `com.apple.developer.usernotifications.time-sensitive`（付费账号，Xcode 自动签名已验证可建）。
**D11. 冷启动路径与答案回传（F20/F27/F28）**：被强退时动作会冷启动 App 到后台；锁屏时网络可能 8 s+ 才可用。答案回传 = **立即入本地持久队列** → 用**后台 URLSession**（系统托管）发送 + 进程内请求作快速路径（带 `beginBackgroundTask` 断言、超时 ≥ 45 s）→ 失败退避重试；请求**幂等**（`ask_id` + `idempotency_key`）；队列加**看门狗**（任务 `running` 且 0 字节超过阈值 → 取消重发）。M1 须对真实 Hub 域名验证"App 被挂起/被杀后由系统回调"这一性质（F28 未覆盖）。
**D12. 设备端诊断**：lab App 里的"投递回执/设置自检/网络探测"做成正式 App 的 `Diagnostics` 页（通知授权、时间敏感授权、无线数据、Focus 提示），因为这次 4 轮中约一半问题是设备设置而不是代码。
**D13. 动态 category 的生命周期（F25/F26）**：每个 ask 的选项集合由 NSE 注册为 `dyn.<选项集哈希>`（同一选项集复用同一 ID）；App 启动时**必须**用 `getNotificationCategories` 合并再 `setNotificationCategories`，绝不能整体覆盖；动态 category 设上限并在 NSE/App 启动时清理最旧的（具体上限 M2 定，待测系统对 category 数量的限制）。
**D14. "动作静默丢失"防护（F26）**：点了按钮但 App 没收到时，用户这边通知会消失、看起来像已答复。因此 ask 的状态**只由服务端收到的答案决定**，投递回执/通知消失都不算；Hub App 内有"待处理 ask 列表"作兜底，且未答的 ask 按 D10 重发。
**D15. 本机网络现象需在真实 Hub 上复核（F27/F28）**：`example.com` 在这台手机的 Wi-Fi 下，进程内请求走蜂窝、后台上传卡死，而 `1.1.1.1` / `apple.com` 正常——说明"某些主机 + 某些 Wi-Fi 路径"会出问题；M1 部署后先用 Diagnostics 页（D12）从手机 Wi-Fi 与蜂窝各测一遍 Hub 可达性。

**DESIGN v0.3 中与 D0 冲突、合并 v0.4 时需要改写的条目**（**已全部在 DESIGN v0.4 中改写**）：

| DESIGN 位置 | 现状 | 改为 |
|---|---|---|
| §6 通道表（约 239–250 行）与 §6.4 标题"hook 接入（M1，强制闸门）" | "强制闸门 / 必须经过人"；硬规则放 PreToolUse | "**镜像 harness 本来就会问的确认**"；删除 PreToolUse 硬规则；MCP 与 hook 同为可选辅助 |
| §6.4 映射表约 303 行（`defer/expired` → `deny + interrupt:true`） | Hub 代为拒绝并中断 | **不输出决定**，回落本地提示（Codex 同理） |
| 开放问题 4（超时默认：拒绝而非回退本地） | 默认拒绝 | **回退本地**（前提"你不在时本地弹窗等于卡死"在 D0 下不再是问题——agent 本来就会停在那里等你） |
| A3 / C4（`fail_mode`、`on_timeout`） | `fail_mode: ask-local`（默认）\| `deny`；`on_timeout: expire` \| `default` | 默认保持；**删除 `deny` 与 `default` 选项**（Hub 不替人做决定），或仅保留给显式的无人值守配置并标注"不推荐" |
| P4 / `risk = max(申报, 令牌下限, 内容分类)`、P6 `grant`、P7 lockdown | 影响放行策略 | `risk` 只影响手机端交互强度；M1 不做 `grant` 与分类器；lockdown 简化为 `approve off` |
| §6.3 第 2 条（MCP 答案不转权限授予） | 保持 | 保持（与 D0 一致） |
| §1 / 简介 | "审批中枢" | 改述为"**远程应答的辅助通知服务**" |

---

## 6. 仍未验证清单（按风险排序）

已完成（真机）：T1–T7、勿扰/时间敏感（iPhone）、网络（前台与动作触发，F27）、**T8 APNs + NSE（F25）**、**category 合并（F26）**、后台 URLSession 机制（F28）。

| ID | 内容 | 谁来做 | 位置 |
|----|------|--------|------|
| T11 | 后台 URLSession：App **被挂起 / 被杀**时任务完成后系统回调并拉起 App（`handleEventsForBackgroundURLSession`）——F28 只验证了前台期间的传输 | 我（需要一个慢的/可控的服务端，M1 的真实 Hub 最合适） | `NetLab.swift` 已就绪 |
| T12 | `example.com` 为何在这台手机 Wi-Fi 下后台上传卡死 / 进程内走蜂窝（与路由器 IPv6 / QUIC / 运营商策略有关？） | 你（可选；M1 真实域名上线后若正常则无需再查） | — |
| T13 | APNs **生产**环境（`aps-environment: production`、`api.push.apple.com`、TestFlight/Ad Hoc 构建）；Key 在 sandbox/production 通用，但 token 不同 | 我（M2） | — |
| T6b | AirPods 的语音/点头回应；Watch 在勿扰下为何收不到时间敏感通知 | 你（可选） | — |
| R-C1 | Codex 交互式 `/hooks` 信任 + PermissionRequest 真实 stdin | 你 | RUNBOOK |
| R-RC1 | Remote Control 是否能在手机批准权限提示、Watch 是否有推送 | 你（个人账号） | RUNBOOK |
| R-CH1 | Channels 权限中继契约 | 需允许 channels 的账号 | `channel-server.mjs` 就绪 |
| M0b | auto mode 下 PreToolUse 兜底门与分类器的交互；`AskUserQuestion` 多选/Other；交互模式 MCP >2 分钟行为 | 我（等你对 D2 表态后） | — |
