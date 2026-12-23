# M2 第一块真机验收手册（Unstick App + APNs 推送）

这一块要证明的只有一件事：**agent 提问 → 真正的 APNs 推送 → iPhone / Apple Watch 上点按钮 → 答案回到 agent**，体验要达到 M0 实验 App 的水平。ntfy 不再参与。

自动化部分已完成（见 [M2-PROGRESS.md](M2-PROGRESS.md)）：App 的 32 个单元测试，以及"App 的客户端 + 答案队列 对 **真实 hub 进程**"的契约测试都通过。下面只有真机能证明。

## 0. 前提

- hub 跑在你这台 Mac 上，**手机通过 Wi-Fi 访问它**（点按钮时 App 直接请求 hub），所以 iPhone 与 Mac 在同一个 Wi-Fi；推送本身走 Apple，不经过 ntfy。
- App 是**开发签名**的构建，推送走 **sandbox** 网关（hub 自动按设备登记的环境选网关）。
- APNs 密钥 `AuthKey_4B8BLCVA24.p8` 在项目根目录（已被 `.gitignore` 排除）。**不要打开、打印或提交它**，下面只用它的路径。
- App 由我装到你连着的手机上（需要你解锁手机、保持连接）；Watch 端不需要单独装，通知会镜像过去。

## 1. 启动 hub（终端 A，一直开着）

```bash
cd ~/workspaces/c4po/smarthome/approval-hub/server
export HUB_DB=$HOME/.local/share/unstick-m2/hub.db
export APNS_KEY_PATH=$HOME/workspaces/c4po/smarthome/approval-hub/AuthKey_4B8BLCVA24.p8
export APNS_KEY_ID=4B8BLCVA24
export APNS_TEAM_ID=M7EFW5NX5H
export APNS_TOPIC=com.bonesoul.unstick
node src/index.mjs
```

应看到 `unstick hub listening`，`notifiers` 里有 **`apns`**（没有就是密钥路径或三个变量有误，hub 会直接报错）。局域网测试可以让注册保持开放；**不要把这个 hub 暴露到公网**。

## 2. 在手机上开户（App）

1. 打开 **Unstick**。服务器地址填 `<Mac 的局域网 IP>:8080`（`ipconfig getifaddr en0`），选「创建账号」→「创建账号并开始」。
2. 允许通知。首次访问局域网时 iOS 会问「是否允许查找并连接本地网络设备」→ **允许**。
3. 弹出「交给你的 agent」页：标识码 + 密钥只显示一次。点「复制 agent 配置」，通用剪贴板会同步到 Mac；之后点「我已保存，继续」。
4. 设置（右上角齿轮）→「检查连接」，应全是 ✓：服务器可达、凭证有效、**推送 token 已登记到服务器**。

## 3. 配好 CLI 并发第一条（终端 B）

```bash
export APPROVAL_HUB_URL="http://<Mac 的局域网 IP>:8080"
export APPROVAL_HUB_ID=<标识码>
export APPROVAL_HUB_KEY=<agent 密钥>
APPROVE=~/workspaces/c4po/smarthome/approval-hub/cli/approve.mjs
node $APPROVE doctor
node $APPROVE ask --title "M2 手机测试" --detail "点批准或拒绝" --ttl 120
```

手机（和 Watch）应**弹出通知**，带「批准 / 拒绝」按钮；点「批准」→ 终端打印 `approved`。**这一步先通了再往下。** 记录：通知几秒到达、手机和 Watch 是否都弹出、按钮点下去到终端出结果几秒。

## 4. 用例（把「结果」列填上，或直接把现象告诉我）

| # | 操作 | 预期 | 结果 |
|---|------|------|------|
| W1 | **锁屏**，发 `ask`（低风险），**不解锁**，长按通知点「批准」 | 终端 `approved`；通知消失。记录耗时（F27：锁屏时网络可能慢 8 秒以上） | |
| W2 | 手机放口袋，**只在 Apple Watch 上**点「批准」/「拒绝」 | 终端出结果；Watch 上没有"点了没反应" | |
| W3 | 打开 App：待处理列表、点进详情 | 标题、命令、核对码、剩余时间都对；详情里点「批准」也行；通知上的核对码与终端打印的一致 | |
| W4 | `--risk medium`：锁屏发一条 | 点「批准」**要求先解锁**；「拒绝」不需要 | |
| W5 | `--risk high`：发一条 | 通知上（手机和 Watch）**只有「拒绝」**，正文里写明批准要用 Face ID；点开进 App，点「批准」要 **Face ID**，通过后终端 `approved`；通知上点「拒绝」→ 终端 `declined` | |
| W6 | 在 App 切换器里**划掉 App**，再发一条，直接点通知上的「批准」 | 终端出结果（冷启动路径，F20/F26） | |
| W7 | 终端 A `Ctrl-C` 停 hub，发一条前先在手机上点已有通知的「批准」 | App 顶部出现"有 1 个答案还没送达"；重启 hub（同样环境变量），打开 App，答案自动补发，列表恢复 | |
| W8 | 同一条通知手机、Watch 各点一次 | 先到的生效，后点的提示"已被处理过"，不会重复回答 | |
| W9 | 带 `--ttl 10` 发一条，等它过期再点按钮 | App 里显示"已过期，agent 已回到本地提示" | |
| W10 | 开启 AirPods 的「播报通知」，戴上发一条 | AirPods 里听到播报（F23） | |
| W11 | 设置 →「检查连接」；关掉 Wi-Fi 再点一次 | 出现 ✗ 并说明原因，不崩溃 | |
| W12 | **点通知正文**（不点按钮）三种情形各一次：① App 在后台 ② App 在前台 ③ 划掉 App 后。每种都先解锁手机再点 | App **不闪退**，直接进入这条 ask 的详情页（不用手动找）；终端窗口的日志里有 `didReceive … route=open` 且之后没有崩溃 | ✅ 2026-12-23 通过（①有控制台日志佐证） |
| W13 | 点按钮（批准/拒绝）之后，等 10 秒再打开 App | App 不曾崩溃：手机「设置 → 隐私与安全性 → 分析与改进 → 分析数据」里没有新的 `Unstick-…` 日志 | ✅ 2026-12-23 通过（我用 `devicectl` 查设备崩溃日志目录，修复后无新文件） |

## 5. 收尾

终端 A `Ctrl-C`。想清数据就删 `~/.local/share/unstick-m2/`（我没有删文件的权限，由你来）。App 里「设置 → 断开连接」只清这台手机上的凭证。

## 6. 回报什么

W1–W11 的「结果」，加终端 A 里和这些用例对应的几行 hub 日志（日志不含密钥）。**特别想知道**：① 通知到达的延迟，和 M0 实验 App 比怎么样；② Watch 上是否稳定出现按钮；③ W1 锁屏点按钮的耗时。
