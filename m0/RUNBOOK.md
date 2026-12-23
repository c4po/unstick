# M0 真机 / 账号侧实验手册（你来跑）

本机能自动做的部分已经做完（见 `docs/FINDINGS.md`）。下面这些**必须靠你的设备或账号**，每项都标了预计耗时、前置条件、要记录什么。
做完把「结果」列填上（或者直接把现象告诉我），我据此更新 FINDINGS 与 DESIGN v0.4。

## 0. 前置条件

| 需要 | 说明 | 必须？ |
|------|------|--------|
| ~~安装 Xcode~~ | ✅ 已装（Xcode 26.1.1，iOS/watchOS 26.1 SDK） | 已完成 |
| Apple ID | **免费 Apple ID 就够跑 T1–T7、T9**（本地通知，无需推送权限）；T8（远程推送/NSE）需要**付费开发者账号（$99/年）** | T8 才需付费 |
| iPhone Air + Apple Watch（已配对）+ AirPods Pro | 用你日常的这套设备，**Watch 要戴着并解锁**；iPhone **用数据线连到这台 Mac** | 是 |
| iPhone 打开「开发者模式」 | 设置 → 隐私与安全性 → 开发者模式 | 是 |
| Mac 与 iPhone 在同一 Wi-Fi | T9（动作→服务器延迟）用 | T9 |

## 1. 安装 lab App（约 10 分钟）

**已替你完成**：Team ID `M7EFW5NX5H` 已写进 `project.yml`；工程可生成并编译；iPhone 模拟器上的 T1/T2/T3/T5 已跑通（见 FINDINGS F19）。现在只差**一台连上这台 Mac 的真机**：

1. 用数据线把 iPhone Air 连到这台 Mac → 解锁 → 点「信任此电脑」；iPhone 设置 → 隐私与安全性 → **开发者模式** 打开并重启。
2. Xcode → Settings → Accounts 里确认已登录你的 Apple ID（Team `M7EFW5NX5H` 可见）。
3. 在 Mac 上执行（`<UDID>` 用 `xcrun devicectl list devices` 查）：
```bash
export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
cd ~/workspaces/c4po/smarthome/approval-hub/m0/ios-lab
xcodegen generate
xcodebuild -project ApprovalLab.xcodeproj -scheme ApprovalLab -destination 'id=<UDID>' -allowProvisioningUpdates -derivedDataPath /tmp/m0dd build
xcrun devicectl device install app --device <UDID> /tmp/m0dd/Build/Products/Debug-iphoneos/ApprovalLab.app
```
   首次会在你的开发者账号下创建 App ID `lab.approvalhub.m0lab` 与开发证书/描述文件（自动签名的常规行为）；如果 bundle id 被占用，改 `project.yml` 里的 `PRODUCT_BUNDLE_IDENTIFIER`。
4. iPhone：设置 → 通用 → VPN 与设备管理 → 信任你的开发者 App（免费账号 App 7 天过期）。
5. 如果连接后 `devicectl list devices` 仍为空，或签名报错，把报错原文发给我，我来继续排查。

**2026-12-22 实际状态**：iPhone Air（`<COREDEVICE-ID>`，UDID `<UDID>`，**iOS 27.3.1**）已连上并配对，但 `Developer Mode = disabled`、`connected (no DDI)`，Xcode 报 "Device is busy (Waiting to reconnect)"。
- 先在 iPhone 上：设置 → 隐私与安全性 → 拉到最底 → **开发者模式** → 打开 → 重启 → 重启后弹窗点「打开」并输入锁屏密码。（如果找不到这一项：解锁手机、保持连线，在 Xcode → Window → Devices and Simulators 里选中这台 iPhone，该开关才会出现。）
- ⚠️ 风险：这台 Mac 上的是 **Xcode 26.1.1（iOS 26.1 SDK）**，而手机是 **iOS 27.3.1**。开发者模式打开后如果仍然 "no DDI" / 无法挂载开发者磁盘映像，大概率需要升级到支持 iOS 27 的 Xcode（App Store 或 developer.apple.com/download）。到时告诉我现象即可。

**连上设备后我可以直接替你跑**（不需要你点按钮，只需要你**戴着 Watch、锁屏看手腕**）：
```bash
xcrun devicectl device process launch --device <UDID> --terminate-existing lab.approvalhub.m0lab -- -m0request 1 -m0fire two -m0delay 15 -endpoint http://<Mac局域网IP>:8099/act
# -m0fire: two | four | text | auth | fg | plain | ts     -m0delay: 秒（给你时间锁屏）
```
也就是说：你只要告诉我"设备已连好 + UDID"，每个测试我来触发、记日志，你只需要报告 Watch 上**看到了什么**、**点了什么**。
- 付费账号做 T8：改用 `xcodegen generate --spec project-push.yml`（带 `aps-environment` 与 NSE）。

App 首页：先点「1. Request notification permission」→ 允许。每个测试都是：**触发 → 锁屏 → 等 N 秒 → 在设备上操作 → 打开 App 看日志**。

> 记录要点：日志里每个动作会写一行 `RESPONSE action=… appState=…`。`appState=background` 表示动作是在 App 不在前台时送达的（模拟器上已验证成立）。
> **重要**：横幅收起时不显示按钮，需要下拉/长按展开。真机上请同时记录「锁屏上要几步才能点到按钮」。

## 2. 设备测试 T1–T9（每项 3–5 分钟）

| ID | 步骤 | 要观察 / 记录 | 结果 |
|----|------|---------------|------|
| **T1** 两个动作镜像到 Watch | 点 *T1*，锁 iPhone，**戴着 Watch 并抬腕** | ① Watch 是否弹出通知？② 通知上是否看得到 Approve/Deny？横幅直接可点，还是要下滑/长按才出现？③ 在 Watch 上点 Approve：日志是否出现 `RESPONSE action=approve`，`appState` 是什么？（iPhone 保持锁屏） | |
| **T2** 四个动作 | 点 *T2*，分别在 iPhone 锁屏（长按）和 Watch 上看 | 横幅**只显示前 2 个**？长按/Watch 长看是否能看到全部 4 个？点 C、D 是否都能送达？ | |
| **T3** 文本输入动作 | 点 *T3*，在 Watch 上点「Reply…」 | Watch 提供听写 / 涂鸦 / 预设短语？输入的文字是否出现在日志 `text="…"`？是否要求先解锁 iPhone？ | |
| **T4** 需要认证的动作 | 点 *T4*，在 iPhone 锁屏和 Watch 上各点一次 "Approve (auth)" | iPhone：是否要求 Face ID/密码？Watch：是否能直接点（戴着并解锁时）？还是提示"在 iPhone 上解锁"？ | |
| **T4b** 时间敏感 | 开启一个勿扰/专注模式，点 *T4b* | 是否穿透专注模式？（免费账号可能没有 time-sensitive 权限：App 里 "Permission: … timeSensitive=…" 那行的值如果是 0/1 记下来） | |
| **T5** 前台 vs 后台动作 | 点 *T5*，分别点 "Open app" 和 "Background" | "Background" 是否**不打开 App** 就送达？Watch 上点 "Open app" 会发生什么？ | |
| **T6** AirPods 播报 | 设置 → 通知 → **播报通知**（Announce Notifications）→ 开启，并为「Approval M0」打开；戴上 AirPods Pro 连接 iPhone，锁屏；点 *T6* | 是否被 Siri 读出来？能否直接语音回复/操作？（普通通知预期只读不能答；这是我们要确认的下限）。另外：AirPods Pro 2 的**点头/摇头**能否回应 Siri 的提示？ | |
| **T7** App 被杀后 | 把延迟设成 30 s，点 *T1*，**立刻上滑杀掉 App**，等通知到达后在锁屏/Watch 上点动作，然后重新打开 App | App 被杀时点动作：日志是否仍有 `launch …` + `RESPONSE`？（`options=` 里应能看到 notification 相关启动原因） | |
| **T9** 动作→服务器延迟 | Mac 上 `node m0/lab/echo-server.mjs`；App 里填 `http://<Mac 的局域网 IP>:8099/act`（脚本启动时会打印 IP）；做 T1，点 Watch 上的 Approve | echo-server 打印 `app->server N ms`；日志里 `POST … -> 200 in N ms`。**记下 Watch 点按到 server 收到的总耗时**（用手机秒表粗测即可） | |
| **T8** 远程推送 + NSE 动态按钮（**需付费账号**） | `xcodegen generate --spec project-push.yml` 重装；App 里点 "Register for remote push"，日志会出现 `APNs token: …`；Mac 上：<br>`node m0/lab/apns-send.mjs --key AuthKey_XXX.p8 --key-id … --team-id … --topic lab.approvalhub.m0lab --token <token> --category m0.two`<br>再试动态按钮：`… --actions "yes:Yes,no:No,later:Later"` | ① 预注册 category 的远程推送，Watch 上是否有按钮？② `--actions` 动态按钮：标题是否带 `[NSE ran]`？按钮是否真的变成 Yes/No/Later（还是回落到无按钮）？——**这决定"每个请求不同选项"能否用 NSE 实现** | |

## 3. 账号/软件侧实验

### R-C1 — Codex 交互式 hook 信任（约 10 分钟，无需设备）
目的：验证 Codex hook 的**信任流程**以及 **PermissionRequest 的真实 stdin**；顺便确认"你在 TUI 里先答时，在跑的 hook 会不会被终止"。
```bash
mkdir -p ~/m0-codex && cd ~/m0-codex && git init -q
mkdir -p .codex && cp ~/workspaces/c4po/smarthome/approval-hub/m0/fixtures/codex-hooks.json .codex/hooks.json
export M0_LOG=$HOME/m0-codex/hook.jsonl M0_CTL=$HOME/m0-codex/ctl
echo "sleep=120,allow" > $M0_CTL
codex -a on-request -s read-only        # （参数以 `codex --help` 为准）在 TUI 里：信任该项目 → 输入 /hooks → 审阅并信任 3 个 hook
```
然后让 Codex 执行 `touch x.txt`（会触发审批）。观察并告诉我：
1. 信任流程长什么样？信任状态存哪（`~/.codex` 下哪个文件改了，可 `ls -lt ~/.codex | head`）？
2. 审批弹窗期间 `pgrep -f hook-logger` 是否有进程（hook 在阻塞）？
3. 你在 TUI 里点「允许」后，那个 hook 进程是被终止了，还是留着？（`hook.jsonl` 里有没有 `signal` 行）
4. `hook.jsonl` 里 `start` 行的 `input` 字段（真实 stdin 结构）——整行发给我即可。
清理：`rm -rf ~/m0-codex`（以及在 `/hooks` 里禁用这三个 hook）。

### R-RC1 — Claude Remote Control 能否在手机批准权限（约 10 分钟，**需要允许 Remote Control 的 claude.ai 账号**）
> 这一步会向你的真实账号注册会话，所以我没有代跑。企业（Enterprise）账号需要 Owner 开启；个人 Pro/Max 账号可直接测。
```bash
claude --remote-control                 # 或在会话里 /remote-control
# 会话里 /config → 打开 "Push when actions required"
```
手机装 Claude App，打开该会话，让 Claude 执行一个需要权限的命令（如 `touch x`）。记录：
1. 手机（和 Watch）是否收到推送？推送上有没有按钮？
2. 在手机 App 里能不能**批准/拒绝**这个权限提示（还是只能看）？
3. 手机和电脑同时作答会怎样（先到先得？）？

### R-N1 — ntfy iOS 按钮到底出现在哪（约 5 分钟，免费）
```bash
T=m0-$(openssl rand -hex 6); R=${T}-reply
# 手机装 ntfy App，订阅主题 $T；Mac 上先监听回执主题：
curl -s ntfy.sh/$R/json &
curl -H "Title: ntfy action test" -H "Actions: http, Approve, https://ntfy.sh/$R, method=POST, body=approved; http, Deny, https://ntfy.sh/$R, method=POST, body=denied" -d "Deploy build 4711?" ntfy.sh/$T
```
锁屏/横幅/长按/Watch 上分别能看到按钮吗？点了之后上面 `curl …/json` 是否收到 `approved`？（主题名是随机的，但 ntfy.sh 主题是"知道名字就能读写"，测完别复用。）

### R-CH1 — Channels（可选，需要允许 channels 的账号）
个人 Pro/Max 账号：新建一个空目录，放一个 `.mcp.json`（`mcpServers.m0chan` → `node …/m0/lab/channel-server.mjs`，env 带 `M0_LOG`/`M0_CTL`；同时在 `--settings` 里设 `enableAllProjectMcpServers:true`），`claude --dangerously-load-development-channels server:m0chan`，让它执行一个需要权限的命令，看 `$M0_LOG` 里是否出现 `permission_request`；把 `$M0_CTL` 设为 `allow` / `deny` / `sleep=5,allow` 观察"先答者胜"。

## 4. 做完后
- 把 T1–T9 的结果列（哪怕只有一句话）和 R-* 的现象发给我。
- 我会更新 `docs/FINDINGS.md`（把 🔬 变 ✅/❌），然后把 §5 的 D1–D8 合并为 **DESIGN v0.4**，并重估 M1–M3 的工期。
- 清理：lab App 可直接卸载；`m0/` 目录下没有任何密钥（`apns-send.mjs` 只读取你传入路径的 `.p8`，不记录）。


## 5. 真机状态（2026-12-22，设备侧 M0 已完成）
- ✅ 设备已注册到你的开发者账号（Team `M7EFW5NX5H`，Individual 付费），已签名、安装、启动成功；**无需你再碰 Xcode**。
- ✅ 当前安装在手机上的是**推送变体**：`xcodegen generate --spec project-push.yml`（`aps-environment: development` + NSE）。免费账号才用 `project.yml`。
- ✅ 我可以直接从手机里拉 App 日志：`xcrun devicectl device copy from --device <ID> --domain-type appDataContainer --domain-identifier lab.approvalhub.m0lab --source Library/Preferences/lab.approvalhub.m0lab.plist --destination out.plist`，再 `plutil -convert json`。
- ✅ 手机已授予「无线数据」，网络探测正常（此前的 "hostname could not be found" 是该权限未开）。
- 启动 App 做自动化测试要求**手机已解锁**；本次用一个"重试到解锁为止"的小脚本绕开（`launch-when-unlocked.sh` 在作业临时目录，不入库）。
- 远程推送：`node m0/lab/apns-send.mjs --key <AuthKey_XXXX.p8 路径> --key-id <KeyID> --team-id M7EFW5NX5H --topic lab.approvalhub.m0lab --token <设备token> [--mutable --category m0.fg --actions "yes:Yes,no:No"]`。设备 token 在 App 日志的 `APNs token:` 行。**`.p8` 是凭证**：权限 600、已在 `.gitignore`、不要提交；用完建议移出项目目录。

## 6. 真机测试结果汇总（2026-12-22，4 轮 + T8–T10）
结果与结论全部在 `docs/FINDINGS.md` §4.4、F18–F28、D9–D15；原始 App 日志在 `m0/evidence/device-round*-applog.txt`（最后一份 `device-round7-10-applog.txt`，APNs token 已脱敏）。
- ✅ 动作送达（后台 / 强退）、Watch 文本输入、AirPods 播报、时间敏感穿透勿扰（iPhone）、前台网络。
- ✅ **T8**：APNs（token 鉴权，sandbox）→ 预注册 category 与 NSE 动态按钮都成立（F25）。
- ⚠️ **F26**：App 启动时 `setNotificationCategories` 会抹掉 NSE 注册的动态 category——必须合并（已在 lab App 修复并验证）。
- ⚠️ **F27**：锁屏时动作触发的请求可能先等 8.5 s（早先 3 次在 25 s 超时处失败）；解锁时 <0.5 s。
- ✅/❓ **F28**：后台 URLSession 机制可用（`1.1.1.1`/`apple.com` <350 ms），但对 `example.com` 的上传全部卡住；"App 被挂起/杀死后系统回调"尚未验证。
- ⏳ 仍待你做（可选）：R-C1（Codex `/hooks` 信任）、R-RC1（Remote Control）、R-N1（ntfy）；**DESIGN 已更新到 v0.5 草案**（v0.4 的 D0 定位与三个默认值已确认；v0.5 新增"多用户 + 标识码/密钥"，见 DESIGN §3.7、§8 F 组、§12 #22–#29），等你最终审核后才进入 M1。
