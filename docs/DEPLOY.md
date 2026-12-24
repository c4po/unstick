# 运维部署设计：CI/CD、服务器、App Store

> 状态：**已实现，等待审阅**。流水线和服务器部署文件都在仓库里，但**没有部署任何东西、没有创建任何云资源或 Apple 记录**。
> 所有会碰到你的账号、服务器、域名的步骤都是"关着的"，由你打开（第 5 节）。
> 服务器操作手册见 [deploy/README.md](../deploy/README.md)；App Store 见 [APPSTORE.md](APPSTORE.md)。

## 1. 一页纸结论

- **代码**：`main` 是唯一的发布线，只通过 PR 修改，合并前 CI 必须全绿。
- **CI**（`ci.yml`，每个 PR 和每次 push 到 main）：hub + CLI 测试（Node 22/24）、仓库里没有秘密或个人信息的扫描、workflow/shell 静态检查、
  容器镜像构建与冒烟、备份→恢复往返测试、部署脚本测试，以及 iOS 的构建 + 单元 + 契约 + UI 测试。
- **服务器**（`deploy-hub.yml`）：push 到 main 且改了 `server/` 或 `deploy/` → 构建镜像推到 GitHub 容器仓库（`sha-<提交>`）→
  **经你批准后** SSH 到服务器，只能执行一条命令 `deploy <tag>` → 拉镜像、起新版本、等健康、失败自动回滚。
- **服务器形态**：一台小 Linux 机器上的 Docker Compose：Caddy（自动 HTTPS）+ hub（SQLite）+ Litestream（持续备份到对象存储）。**刻意单实例**。
- **iOS**（`ios-testflight.yml`）：推一个 `v1.2.3` 标签 → 云端签名、归档、上传 App Store Connect → TestFlight。用 App Store Connect API key，不存 Apple ID 密码。
- 以上部署类 workflow **默认关闭**（`DEPLOY_ENABLED` / `TESTFLIGHT_ENABLED` 变量），并且各自要过一道需要你点头的 GitHub environment。

## 2. 需要考虑的事

| 方面 | 问题 | 这次的做法 |
| --- | --- | --- |
| **分支与审阅** | 代码要合进 `main`；之后不能直接推 main | PR #1 已合并，`main` 为默认分支。CI 全绿后给 `main` 加最小保护（必须走 PR + 必须通过 `CI passed`，禁止强推/删除；**不要求他人审批**，因为只有你一个人，管理员可绕过）。 |
| **仓库是公开的** | 密钥、`.p8`、本机路径、设备 ID、雇主信息一旦推上去就删不掉 | `scripts/check-public.sh` 在每个 PR 里扫描；个人专属的关键字放在仓库变量 `PUBLIC_CHECK_EXTRA`，不写进公开文件。GitHub 的 secret scanning + push protection 已开。 |
| **仓库对象格式** | 仓库最初是 SHA-256 格式（非默认），`actions/checkout`、Dependabot 等不能用 | **已转换为 SHA-1**（2026-12-23）：历史用 `git fast-export` 加 `git fast-import` 原样迁移（32 个提交，作者/日期/说明/文件树逐项核对一致，提交哈希会变）。旧仓库改名为 `c4po/unstick-sha256-archive` 留作存档，没有删除；旧仓库里的 PR/评论不会迁移。现在使用官方 `actions/checkout`（固定到提交 SHA），并启用 Dependabot。 |
| **供应链** | CI 里的第三方 action 可被篡改 | 只用 2 个官方 action，且**固定到提交 SHA**；其余全部用系统自带命令（docker、git、curl）。`GITHUB_TOKEN` 默认只读；只有推镜像的 job 有 `packages: write`。不使用 `pull_request_target`。 |
| **构建产物** | 部署的是什么、怎么回滚 | 镜像 `ghcr.io/c4po/unstick/hub:sha-<12位提交>`（另有滚动的 `main`）。回滚 = 重新部署旧标签。服务器只认标签，不接受任意镜像名。 |
| **服务器选择** | 在哪里跑 | **推荐一台普通 VPS + Docker Compose**（任何厂商，Ubuntu 24.04，1 vCPU/1 GB 够用；离大多数用户近的区域，延迟不敏感因为靠推送）。备选 Fly.io（`server/fly.toml` 还在，省运维，但没有 Litestream 的持续备份）。 |
| **单实例** | SQLite + 内存里的长轮询等待者 | 就是一台机器、一个进程、一个库文件。不做集群；要扩容先换 Postgres（设计文档 §9）。 |
| **域名与 TLS** | 官方域名 `unstick.bonesoul.com` | Caddy 自动申请/续期 Let's Encrypt 证书。你需要加一条 A 记录（**我不会动 bonesoul.com 的 DNS**）。长轮询不缓冲（`flush_interval -1`），请求体上限 1 MB，HSTS。 |
| **机密** | APNs 私钥、备份桶凭证、部署密钥、ASC 密钥放哪 | 见下表。**只在服务器的 `/opt/unstick/*.env` 和 GitHub environment secrets 里**，不进仓库、不进镜像、不进日志。 |
| **数据与备份** | 手机 token、请求文本都在 SQLite 里 | Litestream 每 10 秒把变更流式写到对象存储（R2/B2/S3），保留 14 天，每 6 小时快照。**恢复演练**：CI 每次改动都对本地副本跑一遍"写入→备份→空卷恢复→校验"；你还需要用真实的桶做一次演练。 |
| **推送（APNs）** | 开发构建用沙盒，TestFlight/App Store 用生产 | hub 按设备记录环境，App 的 Debug 构建上报 `sandbox`、Release 构建上报 `production`，所以不用改代码。APNs key 要允许 **Production**：沙盒 key `4B8BLCVA24` 只用于本机开发；上线用生产 key（`AuthKey_9SB5ZP3QLH.p8`，Key ID `9SB5ZP3QLH`）。服务器上把它的内容做 base64 放进 `hub.env` 的 `APNS_KEY_P8`，`APNS_KEY_ID=9SB5ZP3QLH`。**这把 key 不进仓库、不贴到聊天里。** |
| **谁能注册** | 目前注册只靠限速 | 上线初期**邀请制**：`HUB_REGISTER_TOKEN`（App 引导页已有"邀请码"输入）。App Store 审核时把邀请码写进审核备注。App Attest 之后再做。 |
| **升级与迁移** | 库结构升级是单向加法 | 新版本启动时迁移；旧版本**拒绝启动在更新的库上**。所以跨迁移回滚需要从备份恢复（README 有步骤）。 |
| **可用性定位** | hub 挂了怎么办 | 设计上它是"可选的辅助"（D0）：agent 侧超时/出错一律回落本地提示，不会因为 hub 挂了而卡死或自动拒绝。所以不需要多机房高可用，需要的是**及时发现**。 |
| **监控** | 谁来告诉我挂了 | 外部探活 `https://<域名>/healthz`（UptimeRobot / Better Stack 免费档，邮件+手机通知）。`/healthz` 目前不查数据库；加一个带数据库检查的 `/readyz` 是小改动，列在后续。 |
| **服务器安全** | 一台暴露在公网的机器 | 防火墙只开 22/80/443；自动安全更新；hub 容器只读、去掉全部 Linux capability；部署用户的 SSH 密钥**只能**执行部署命令（forced command）。仍要明白：这把钥匙能装任意 compose 文件，等于这台机器的 root，所以它放在受保护的 environment 里（需批准、仅 main）并固定主机密钥。 |
| **成本** | | 服务器约 $5–10/月；对象存储几乎免费（R2 免费额度内）；公开仓库的 GitHub Actions（含 macOS）免费；Apple Developer $99/年（已有）。以各家当前价格为准。 |
| **App Store** | 一长串非代码事项 | 见 [APPSTORE.md](APPSTORE.md)（隐私标签、隐私政策、审核账号、截图、图标、年龄分级、名称商标等）。 |

### 机密放在哪里

| 机密 | 用途 | 位置 |
| --- | --- | --- |
| APNs `.p8`、key id、team id | hub 发推送 | 服务器 `/opt/unstick/hub.env`（属主 `deploy`，权限 600） |
| 备份桶凭证 | Litestream | 服务器 `/opt/unstick/backup.env` |
| `HUB_REGISTER_TOKEN` | 邀请制注册 | 服务器 `hub.env`；发给受邀者 |
| `DEPLOY_SSH_KEY`、`DEPLOY_KNOWN_HOSTS` | CI → 服务器 | GitHub environment `production` 的 secrets |
| `ASC_KEY_ID`、`ASC_ISSUER_ID`、`ASC_KEY_P8` | CI → App Store Connect | GitHub environment `testflight` 的 secrets |
| `PUBLIC_CHECK_EXTRA` | 公开仓库扫描的个人关键字 | GitHub 仓库变量（不是 secret，但不写进代码） |

## 3. 设计

```
 PR ──▶ ci.yml ──────────────────────────────▶ 必须全绿才能合并到 main
                  hub/CLI · 公开扫描 · lint · 容器+备份恢复 · iOS 构建与测试

 main ─▶ deploy-hub.yml ─▶ 构建镜像 ─▶ ghcr.io/…/unstick/hub:sha-<提交>
                              │
                              └▶ [DEPLOY_ENABLED=true 且 你批准 production] ─ SSH ─▶ unstick-deploy deploy <tag> files
                                    拉镜像 → 装配置 → 起新版本 → 等 healthy → 失败则恢复旧版本和旧配置
                                    → 从外部再测一次 https://<域名>/healthz

 标签 v1.2.3 ─▶ ios-testflight.yml ─▶ [TESTFLIGHT_ENABLED=true 且 你批准 testflight]
                  归档(云端签名) → 导出并上传 App Store Connect → TestFlight
                  版本号 = 标签，构建号 = workflow 运行序号（单调递增）
```

**部署命令的约束**（`deploy/deploy.sh`，安装为 root 所有的 `/usr/local/sbin/unstick-deploy`）：只接受 `deploy <tag> [files]`，
`<tag>` 必须匹配 `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`；配置包只取三个指定文件，必须是 ≤64 KiB 的普通文件（拒绝符号链接），先过 `docker compose config` 校验；
同一时间只允许一个部署（带过期锁识别）；先拉镜像（失败则什么都没改），再备份当前配置，再切换；失败时恢复旧配置与旧标签。
这些行为由 `deploy/test/run.sh` 里 46 项检查覆盖（用假 docker），并确认过测试会在代码被破坏时失败。

**服务器上的布局**：`/opt/unstick/{compose.yml,Caddyfile,litestream.yml}`（由 CI 推送）、`{hub.env,backup.env,.env}`（你手工创建）、
`.env` 里的 `HUB_TAG` 由部署脚本维护（所以服务器上手动 `docker compose up` 不会偏离当前版本）。

## 4. 这次交付了什么

已实现并在本地验证：
- `deploy.sh` + 46 项测试；`bootstrap-server.sh`、`compose.yml`、`Caddyfile`、`litestream.yml`、三份 env 模板（shellcheck 通过）。
- 三个 workflow（actionlint 通过）、`scripts/check-public.sh`、`ios/ExportOptions.plist`、`ios/scripts/pick-simulator.mjs`。
- iOS 在**无 Apple 账号的环境**里的构建方式已在本机验证：模拟器单元测试用 ad-hoc 签名（`CODE_SIGN_IDENTITY=-`）76 项通过；完全不签名会让钥匙串/App Group 测试失败，所以没有用。

CI 在 GitHub 上已全绿（含 `macos-26` runner、容器与备份恢复往返）。macOS runner 有时拿不到机器，job 会在约 15 分钟后被放弃；`CI passed` 此时给出警告而不是失败，重跑该 job 即可。

**没有做、也不会替你做**：创建服务器/桶/DNS、App Store Connect 里的 App 记录、API key、商标检索、隐私政策上线。

## 5. 需要你决定或完成的事

| # | 事项 | 我的建议 |
| --- | --- | --- |
| 1 | **服务器**放哪、哪个厂商 | 一台 Ubuntu 24.04 VPS（任意厂商），区域选你的用户多数所在地。要极简可选 Fly.io，但我们的备份方案是为 VPS 设计的。 |
| 2 | **DNS**：`unstick.bonesoul.com` 的 A 记录指向服务器 | 你来加。 |
| 3 | **备份桶**：Cloudflare R2（或 B2/S3）+ 只能访问该桶的 key | R2，免费额度内。 |
| 4 | **APNs 生产 key** | 在开发者后台确认现有 key 是否允许 Production；否则新建并更新 `hub.env`。 |
| 5 | **注册策略** | 先邀请制（设 `HUB_REGISTER_TOKEN`）。 |
| 6 | **GitHub 设置**：environments `production`/`testflight`（必须你批准、仅 main）、secrets、变量 | 见 deploy/README.md 与 APPSTORE.md。 |
| 7 | **许可证**（现在是"未选择"，公开仓库默认保留所有权利） | 你决定；自托管是产品目标之一，通常选 Apache-2.0 或 MIT；是否与雇主 IP 政策冲突由你自己判断。 |
| 8 | ~~仓库从 SHA-256 转回 SHA-1~~ | **已完成**。旧仓库 `c4po/unstick-sha256-archive` 可以由你决定何时归档或删除（我不会删除 GitHub 上的东西）。 |
| 9 | App Store 相关（名称、图标、隐私政策、联系邮箱、年龄分级…） | 见 [APPSTORE.md](APPSTORE.md)。 |

## 6. 首次上线顺序

1. 审阅并合并这个 PR（CI 绿）。合并后 `deploy-hub` 会构建并推送第一个镜像（部署 job 因开关关闭而跳过）。
2. 把 ghcr 的包设为 Public。
3. 准备服务器、DNS、桶、APNs 生产 key → 跑 `bootstrap-server.sh` → 创建三份 env → 配 GitHub secrets/变量 → `DEPLOY_ENABLED=true` → 运行 Deploy hub。
4. 用 `approve` CLI 对真实域名做一次端到端：注册 → 提问 → 手机/手表回答。
5. App 侧的上架准备（图标、隐私清单、默认服务器地址、测试请求、版本号修复）已在 PR #3 → 配 `testflight` → 打 `v0.1.0` 标签 → TestFlight 内测 → 提交审核。界面已有中英文两套（PR #4），提交审核前还需要英文的商店文案和截图。

## 7. 已知限制与后续

- `/healthz` 不检查数据库；后续加 `/readyz`。
- 镜像只构建 `linux/amd64`；ARM 服务器需要换 runner 或加多架构构建。
- Litestream 固定在 0.3.13（稳定、已测）；0.5 系列已发布，升级是单独的评估。
- Dependabot 每周为固定的 action SHA、基础镜像和 compose 里的镜像版本提 PR；合并前仍要看 CI。
- 备份在账号被删除后最长保留 14 天，隐私政策里要如实写明。
- 还没有集中日志/指标；单机用 `docker compose logs` 够用，用户多了再加。
