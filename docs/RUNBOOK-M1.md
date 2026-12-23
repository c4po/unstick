# M1 真机验收手册（你来跑）

自动化测试覆盖了协议、状态机、跨租户隔离、重启与混沌（见 [M1-PROGRESS.md](M1-PROGRESS.md)）。**下面这些只有你的真机能证明**：Claude Code 的真实交互提示、你的 iPhone / Apple Watch 上的通知、以及"本地先答 / hub 挂了"时的真实手感。

## 0. 这套验收做什么、不做什么

- **hub 跑在你这台 Mac 上**（不上云、不碰 DNS、不碰 Apple 开发者后台）。iPhone 与 Mac 在同一 Wi-Fi，用来点链接回调 hub。
- 通知走**过渡通道 ntfy**（纯文字 + 一次性链接；iOS 上 ntfy 的"操作按钮"是否可用仍未证实 F16，所以**每条消息都带文字链接**，点链接会打开一个确认页，页面上再点一次按钮才生效）。真正的 App / Apple Watch 交互是 M2。
- Claude Code 用 `--settings` 指向**一个临时文件**加载 hook，**不会修改**你真实的 `~/.claude/settings.json`；Codex 这一轮不测（需要改 `~/.codex/config.toml` 并手动 `/hooks` 信任，见 V9）。
- ⚠️ **隐私**：通知文字会经过公共 `ntfy.sh` 服务器（内容已脱敏但**不是加密**）。主题名等同于密码，下面由 hub 生成 128 位随机串（hub 拒绝少于 24 位或已被别人占用的主题）；介意的话自建 ntfy 并设置 `NTFY_URL`。
- 前置：Node ≥ 22.13（本机 25.8.1 ✓）；iPhone 装好 **ntfy** App（App Store，免费）。

## 1. 启动 hub（终端 A，一直开着）

```bash
cd ~/workspaces/c4po/smarthome/approval-hub/server
export HUB_DB=$HOME/.local/share/unstick-m1/hub.db
export HUB_PUBLIC_URL="http://$(ipconfig getifaddr en0):8080"   # 若你用有线网，把 en0 换成 en1 等；要求 iPhone 能访问这个地址
export HUB_REGISTRATION=closed                                  # 账号只用下面的 admin 命令创建
export NTFY_ENABLED=1
node src/index.mjs
```

应看到一行 `unstick hub listening`，`notifiers` 里有 `ntfy`。

## 2. 建账号、订阅主题（终端 B）

```bash
cd ~/workspaces/c4po/smarthome/approval-hub/server
export HUB_DB=$HOME/.local/share/unstick-m1/hub.db
node src/admin.mjs create-user          # 记下 hub_id / agent_key / device_credential（只显示一次）
node src/admin.mjs set-ntfy <hub_id> new   # 生成并保存一个随机主题，打印出来：unstick-XXXXXXXX…
TOPIC=<上一行打印的主题>
```

iPhone → ntfy App → ＋ → 主题填 `$TOPIC`，服务器保持默认 `ntfy.sh` → 订阅。允许通知。

## 3. 配好 CLI 并自检（终端 B，之后的 Claude 也在这个终端里启动）

```bash
export APPROVAL_HUB_URL="$HUB_PUBLIC_URL"
export APPROVAL_HUB_ID=<hub_id>
export APPROVAL_HUB_KEY=<agent_key>
APPROVE=~/workspaces/c4po/smarthome/approval-hub/cli/approve.mjs
node $APPROVE doctor                    # 期望：hub reachable / credentials accepted 都是 ✓
node $APPROVE ask --title "M1 手机测试" --detail "点任意一个链接" --ttl 120
```

最后一条会阻塞：手机应收到通知 → 点「批准」链接 → 确认页 → 点按钮 → 终端打印 `approved`（拒绝则打印 `declined`，退出码 1）。**这一步先通了再往下。** 记录：通知几秒到达、链接是按钮还是纯文字、点开的页面长什么样。

## 4. 启动带 hook 的 Claude（终端 B）

```bash
mkdir -p ~/.local/share/unstick-m1 ~/unstick-m1-lab
sed "s#\"approve hook#\"$APPROVE hook#" ~/workspaces/c4po/smarthome/approval-hub/integrations/claude-code/settings.snippet.json > ~/.local/share/unstick-m1/claude-settings.json
cd ~/unstick-m1-lab
claude --permission-mode default --settings ~/.local/share/unstick-m1/claude-settings.json
```

必须用 `--permission-mode default`：你日常是 auto mode，分类器放行的调用不会询问，也就不会出现在手机上（F7，符合"只镜像、不新增"）。下面每个用例都对 Claude 说"请运行 `touch vN.txt`"（换成对应编号），它会弹出权限询问。

## 5. 用例（把「结果」列填上，或直接把现象告诉我）

| # | 操作 | 预期 | 结果 |
|---|------|------|------|
| V1 | 另开终端 `node $APPROVE away on`，让 Claude 运行 `touch v1.txt`。**本地弹框先别点** | 本地弹框在；几秒内 iPhone（和 Apple Watch 镜像）收到 ntfy；点「批准」链接 → 确认页 → 按钮 → **本地弹框消失，Claude 继续**，`v1.txt` 出现。记录：到达延迟、Watch 是否震动/显示、AirPods 是否播报 | |
| V2 | 同上运行 `touch v2.txt`，手机点「拒绝」 | Claude 收到拒绝信息，停手或换方案；`v2.txt` 不存在 | |
| V3 | `node $APPROVE away off`（回到电脑前），运行 `touch v3.txt`，**30 秒内本地点允许** | 手机**什么都不会收到**（等 40 秒确认）；`v3.txt` 出现 | |
| V4 | 运行 `touch v4.txt`，等手机收到通知（约 30 秒后），**然后在本地点允许** | Claude 继续；手机上已发出的通知撤不回（ntfy 文字通道的已知限制，M2 的 APNs 会替换成"已在电脑上处理"）；再点旧链接应提示已处理 | |
| V5 | 终端 A `Ctrl-C` 停 hub，运行 `touch v5.txt` | **与没装 Hub 时完全一样**：只有本地弹框，没有报错、没有卡顿（记录从提问到弹框的延迟）。验完重新启动 hub（同样的环境变量） | |
| V6 | `away on`，运行 `touch v6.txt`，手机收到后终端 A `Ctrl-C`，**在本地点允许** | Claude 继续，hook 进程静默退出。重启 hub 后 `node src/admin.mjs list-users` 显示 `pending 0` | |
| V7 | `node $APPROVE off`，再 `away on`，运行 `touch v7.txt` | 手机**什么都不收到**，只有本地弹框；`node $APPROVE on` 恢复 | |
| V8 | `away on`，运行 `touch v8.txt`，手机收到后终端 A `Ctrl-C` 并在 **10 秒内**同样环境重启，再点手机链接 | 链接仍有效，Claude 继续（hub 状态与链接签名都在库里） | |
| V9 | （可选）Codex：把 `integrations/codex/config.snippet.toml` 加进 `~/.codex/config.toml`，在 Codex 里 `/hooks` 信任后重复 V1。**这会改你真实的 Codex 配置，所以由你决定要不要做** | 同 V1；`approve doctor` 会提示 Codex 静默跳过未信任 hook | |

## 6. 收尾

```bash
node $APPROVE away off ; node $APPROVE on
unset APPROVAL_HUB_URL APPROVAL_HUB_ID APPROVAL_HUB_KEY
```

终端 A `Ctrl-C` 停 hub。想清掉数据就删 `~/.local/share/unstick-m1/`，并在 ntfy App 里取消订阅该主题（我没有删除文件的权限，这一步由你来）。

## 7. 回报什么

V1–V8 的「结果」，加上终端 A 的 hub 日志里与这些用例对应的几行（日志不含密钥）。**特别想知道三件事**：① ntfy 的操作按钮在你的 iPhone 上是否出现（决定过渡通道能不能当主通道）；② Watch / AirPods 的表现；③ V5 里 hub 挂掉时 Claude 有没有任何可感知的卡顿。
