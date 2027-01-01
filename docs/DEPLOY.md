# 运维部署设计：CI/CD、后端托管、App Store

> 状态（2026-12-26）：**CI 和 TestFlight 流水线已实现；后端的容器镜像、Helm chart 和 kind 测试已实现（G4）；镜像发布流水线 `publish-hub.yml` 已合并，并在 2026-12-26 实际跑通一次（构建、检查、推送到 GHCR、签名、验签）；GCP 上的 Terraform 和部署流水线已写好（G5，在单独的 PR 里等你按实际情况调整；按两个 GCP 项目的设计：入口负载均衡在边缘项目，其余都在工作负载项目，经 Private Service Connect 连起来）**，但 **Terraform 从未 plan/apply 过，部署流水线从未运行过，GKE 专有的 chart 对象也没在真实集群上用过**：没有部署任何东西、没有创建任何云资源，只做过静态检查（`terraform validate`、tflint、actionlint、chart 渲染测试和一组「名字必须一致」的检查）。真实云上的验证是 G6。App Store Connect 里已建好 Unstick 的 App 记录（你建的），TestFlight 已传过一个构建（0.1.0，build 4）。
> 会碰到你的账号、云、域名的步骤都是"关着的"，由你打开（第 5 节）。App Store 见 [APPSTORE.md](APPSTORE.md)。
>
> 早先的方案是"一台 VPS + Docker Compose（Caddy + Node hub + Litestream 备份 SQLite）"。后端改成 Go + Postgres、部署到 Kubernetes 之后，
> 这套文件（`deploy/`、`deploy-hub.yml`、Node 版 hub）随 Node 版一起删除了，从未部署过；最后一个包含它们的提交是 `6996b0f`。

## 1. 一页纸结论

- **代码**：`main` 是唯一的发布线，只通过 PR 修改，合并前 CI 必须全绿（给 `main` 加分支保护还没做，等你同意）。
- **CI**（`ci.yml`，每个 PR 和每次 push 到 main）：
  - Go hub：gofmt、`go mod tidy`、vet、staticcheck、带竞态检测的测试（每个测试一个独立 schema，跑在 Postgres 17 上）、可移植性规则（不引入云 SDK、应用代码里没有云名称）、已知漏洞扫描。
  - 验收：CLI 的测试（Node 22 / 24）对着**编译好的 hub 进程**跑；iOS 的契约测试和 UI 测试也对着它跑（macOS runner 上装 Postgres 17）。
  - 容器与 Kubernetes（G4）：`helm` 任务检查 chart（lint、对 GCP / AWS 两个覆盖文件和一份打开全部选项的取值都渲染、按 Kubernetes schema 校验、该拒绝的配置确实被拒绝）；`kubernetes` 任务构建 hub 镜像（amd64，并确认 arm64 也能构建）、检查镜像本身（非 root、没有 shell、没有测试工具），再在 kind 集群里装两副本加一个真的 Postgres：一个副本上的答复立刻唤醒另一个副本上挂着的长轮询、滚动升级期间请求零失败且挂起的 ask 与长轮询不丢、删除或强杀 Pod 不丢数据、中断预算拒绝驱逐最后一个就绪副本、从 Secret 挂载的 Apple 推送密钥被 hub 读取、网络策略拦住其他命名空间对指标端口的访问。两个任务都是 `CI passed` 的必要条件。
  - Terraform（G5）：`terraform` 任务运行 `deploy/terraform/check.sh`，对两个根（`gcp` 工作负载项目、`gcp-edge` 边缘项目）各做：`fmt -check`、不连后端的 `init`（用提交进仓库的 `.terraform.lock.hcl` 锁定 provider 版本）、`validate`、tflint，再检查 chart、values 文件、两条工作流、Terraform 之间**必须一致的名字**（PSC NAT 子网名、两个根的区域、数据库地址段、三个机密和对应的 K8s Secret、工作流读的仓库变量）：这类不一致别的测试都发现不了，只会表现为第一次部署失败。CI 里没有任何能改云资源的凭据，也不做 `plan`。
  - 仓库里没有秘密或个人信息的扫描、workflow/shell 静态检查、App 的中英文字符串目录检查，以及 iOS 构建 + 单元测试。
- **后端**：Go hub，所有状态在一个普通的 PostgreSQL 17 里，**多副本、无状态**，部署在 Kubernetes 上并放在云厂商的负载均衡后面。已选 GCP（GKE + Cloud SQL），**保留以后迁到 AWS 的灵活性**：Go 代码里没有云 SDK 和云名称（CI 强制），云相关的东西只在配置、Helm 覆盖文件和 Terraform 里。
- **iOS**（`ios-testflight.yml`）：推一个 `v1.2.3` 标签 → 云端签名、归档、上传 App Store Connect → TestFlight。用 App Store Connect API key，不存 Apple ID 密码。
- 部署类 workflow **默认关闭**（`TESTFLIGHT_ENABLED` 变量），并且要过一道需要你点头的 GitHub environment。

## 2. 需要考虑的事

| 方面 | 问题 | 现在的做法 / 计划 |
| --- | --- | --- |
| **分支与审阅** | 代码要合进 `main`；之后不能直接推 main | `main` 是默认分支，所有改动走 PR。分支保护（必须走 PR + 必须通过 `CI passed`，禁止强推/删除；**不要求他人审批**，管理员可绕过）等你同意再开。 |
| **仓库是公开的** | 密钥、`.p8`、本机路径、设备 ID、雇主信息一旦推上去就删不掉 | `scripts/check-public.sh` 在每个 PR 里扫描；个人专属的关键字放在仓库变量 `PUBLIC_CHECK_EXTRA`，不写进公开文件。GitHub 的 secret scanning + push protection 已开。 |
| **仓库对象格式** | 仓库最初是 SHA-256 格式，`actions/checkout`、Dependabot 等不能用 | **已转换为 SHA-1**（2026-12-23）。旧仓库改名为 `c4po/unstick-sha256-archive` 留作存档，没有删除。 |
| **供应链** | CI 里的第三方 action 可被篡改 | 只用官方 action（GitHub 自己的，加上 HashiCorp、Google、Sigstore 等产品方自己维护的：`hashicorp/setup-terraform`、`terraform-linters/setup-tflint`、`sigstore/cosign-installer`、`google-github-actions/auth`、`google-github-actions/get-gke-credentials`），且**固定到提交 SHA**；其余用系统自带命令。`GITHUB_TOKEN` 默认只读。不使用 `pull_request_target`。唯一带写权限的是 `rerun-unacquired.yml`（`workflow_run` 触发，只有 `actions: write` 用来重跑任务）：它只用默认分支上的脚本，不检出、不运行 PR 的代码，不用 secrets，并忽略来自 fork 的运行。Dependabot 每周为 action、Go 依赖、Docker 基础镜像（摘要）和 Terraform provider 提 PR，合并前仍要看 CI。 |
| **构建产物** | 部署的是什么、怎么回滚 | 一个 Go 静态二进制的容器镜像（`hub/Dockerfile`：distroless、非 root、基础镜像固定到摘要、amd64/arm64 都能构建，已写好并在 CI 里检查）。由 `publish-hub.yml` 推到 GitHub 容器仓库（公开），标签 `sha-<提交>`，用 cosign 无密钥签名；部署只认**摘要**，部署前先验签（`deploy-hub.yml`）；回滚 = `helm rollback` 或部署旧摘要（约定：迁移只加不删，旧版本的 Pod 能在新库上运行——**这一点还没有测试覆盖**，第一次真的需要回滚前先在预发环境演练一次）。发布流水线会让 CI 对外发布东西，所以默认关闭（仓库变量 `PUBLISH_ENABLED`），由你打开；第一次推完后要检查包的可见性：不是 public 的话集群无凭据拉不到（部署流水线会先检查并说明）。`ghcr.io/c4po/unstick/hub` 已经是 public；包里还有 2026-12-24 的 7 个早先 Node 版 hub 的旧镜像（标签 `main` 和 `sha-<12 位>`，`main` 仍指向旧镜像）：部署只认摘要，不受影响，要不要删由你定。Helm chart 在 `deploy/helm/unstick`，用法和约定见它的 README。 |
| **多副本** | 长轮询、调度器在多个 pod 上怎么协调 | 都在 Postgres 里：等待者登记在 `ask_waiters` 表，状态变化用 `LISTEN/NOTIFY` 叫醒别的 pod，调度器每个 pod 都跑、靠条件 `UPDATE` 认领。**LISTEN 连接必须直连 Postgres**，不能经过事务池代理（PgBouncer、RDS Proxy）。详见 [hub/README.md](../hub/README.md)。 |
| **负载均衡** | 长轮询最长 50 秒 | 负载均衡的后端/空闲超时必须大于 50 秒。两家的规则不同：**AWS ALB** 的空闲超时（默认 60 秒）要**小于** hub 的 keep-alive（`HUB_IDLE_TIMEOUT_SEC`，默认 65 秒），否则 ALB 会往 hub 刚关掉的连接上发请求而得到 502，所以覆盖文件取 60；**GCP 区域外部应用负载均衡**对后端的连接保持 600 秒（固定），Google 建议后端 keep-alive 取 620 秒，所以 GCP 覆盖文件设 `hub.idleTimeoutSec: 620`，后端服务的响应超时（边缘项目的 Terraform，`timeout_sec`）取 65 秒（大于 50 秒的长轮询；默认 30 秒会切断长轮询）。经 Private Service Connect 的后端不支持健康检查；`X-Forwarded-For` 和全局负载均衡一样是「客户端地址, 负载均衡地址」，所以代理跳数仍是 2。这些数字来自两家的文档，**还没有在真实负载均衡上验证**（G6）。 |
| **域名与 TLS** | 官方域名 `unstick.bonesoul.com` | 由负载均衡/Ingress 终结 TLS。你需要加 DNS 记录（**我不会动 bonesoul.com 的 DNS**）。请求体上限由 hub 自己执行（64 KiB）。 |
| **机密** | APNs 私钥、数据库密码、部署凭据、ASC 密钥放哪 | 见下表。**不进仓库、不进镜像、不进日志。** |
| **数据与备份** | 手机 token、请求文本都在 Postgres 里 | 交给托管 Postgres 的自动备份与时间点恢复；上线前配置，并用真实环境做一次恢复演练。账号删除后备份里的数据最长保留多久，要在隐私政策里如实写。 |
| **数据保留** | 隐私政策要写"保留多久" | hub 自带清理任务，默认已处理请求 30 天、活动日志 90 天、已吊销的 key/设备 30 天后删除（`HUB_RETENTION_*`，`0` = 永久保留）。多副本用 Postgres 咨询锁保证同一时刻只有一个在删，分批小事务，不拖慢推送。`unstick_retention_last_success_timestamp_seconds` 太旧（或不存在）时告警：已在 Terraform 的告警里。 |
| **推送（APNs）** | 开发构建用沙盒，TestFlight/App Store 用生产 | hub 按设备记录环境，App 的 Debug 构建上报 `sandbox`、Release 构建上报 `production`，所以不用改代码。APNs key 要允许 **Production**：沙盒 key `4B8BLCVA24` 只用于本机开发；上线用生产 key（`AuthKey_9SB5ZP3QLH.p8`，Key ID `9SB5ZP3QLH`）。hub 用 `APNS_KEY_P8`（PEM 或其 base64）或 `APNS_KEY_PATH`，加 `APNS_KEY_ID`、`APNS_TEAM_ID`、`APNS_TOPIC`；**要么全配要么都不配**，配一半会拒绝启动。**这把 key 不进仓库、不贴到聊天里。** Go 版的推送目前只对着一个替身 Apple 服务器测过，还没连过真正的 Apple。 |
| **hub 的语言** | hub 自己写的几行文字（推送内容拿不到时的通用句等）的语言 | `HUB_LANG` 默认是 `zh`；面向 App Store 审核和英文用户的官方服务要设成 `en`。 |
| **谁能注册** | 目前注册只靠限速 | 上线初期**邀请制**：`HUB_REGISTER_TOKEN`（App 引导页已有"邀请码"输入），或 `HUB_REGISTRATION=closed`。App Store 审核时把邀请码写进审核备注。App Attest 之后再做。 |
| **升级与迁移** | 库结构升级是单向加法 | hub 启动时自动迁移（`HUB_AUTO_MIGRATE=0` 关闭，`unstick-hub migrate` 可单独执行）；库比代码旧会拒绝启动，库比代码新则继续运行，所以滚动升级可以先迁移再换 pod。跨迁移回滚需要从备份恢复。 |
| **可用性定位** | hub 挂了怎么办 | 设计上它是"可选的辅助"，不是闸门：agent 侧超时/出错一律回落本地提示，不会因为 hub 挂了而卡死或自动拒绝。多副本 + 滚动升级本来就覆盖了单个 pod 的故障。 |
| **监控** | 谁来告诉我挂了 | `/healthz`（存活）、`/readyz`（就绪：数据库可达、schema 够新、LISTEN 已连上、没在排空）；`HUB_METRICS_ADDR` 在独立端口提供 Prometheus 指标（**不要**经公网负载均衡暴露）。G5 的 Terraform 里已有：托管 Prometheus 采集（chart 的 `PodMonitoring`）、HTTPS 探活（在边缘项目的 Terraform 里；DNS 指向负载均衡之后再打开 `enable_uptime_check`，否则一开始就报警）和 10 条邮件告警（探活、区域负载均衡 5xx——这两条在边缘项目，其余在工作负载项目——清理任务、推送失败、卡住的 ask、唤醒监听连接、连接池、Cloud SQL 的 CPU/磁盘/连接数）。**告警只对着文档里的指标名写过，没见过真实数据**，第一次部署后要对照指标浏览器核对。 |
| **优雅退出** | 升级时不要掐断长轮询 | 收到 SIGTERM：`/readyz` 先变 503 → 按 `HUB_DRAIN_SEC` 继续服务 → 结束所有长轮询（agent 会重连到别的 pod）→ 停调度器 → 释放自己的登记。pod 的 `terminationGracePeriodSeconds` 要大于 `HUB_DRAIN_SEC` + 20。 |
| **成本** | | 托管 Kubernetes + 托管数据库比一台小 VPS 贵；上线前按当时价格估一次。公开仓库的 GitHub Actions（含 macOS）免费；Apple Developer $99/年（已有）。 |
| **App Store** | 一长串非代码事项 | 见 [APPSTORE.md](APPSTORE.md)（隐私标签、隐私政策、审核账号、截图、图标、年龄分级、名称商标等）。 |

### 机密放在哪里

| 机密 | 用途 | 位置 |
| --- | --- | --- |
| APNs `.p8` | hub 发推送 | Secret Manager（你用 `gcloud secrets versions add` 自己填，**不经过 Terraform 和它的状态**）→ 部署时由部署流水线复制成集群里的 Secret；不进仓库和镜像 |
| key id、team id、bundle id | 同上 | 不是机密，在 `deploy/values/prod-gcp.yaml` |
| 数据库连接串 | hub 连 Postgres | Terraform 生成口令并写进 Secret Manager（**口令会以明文留在 Terraform 状态里**，见 `deploy/terraform/gcp/README.md`）→ 部署时复制成集群里的 Secret |
| `HUB_REGISTER_TOKEN` | 邀请制注册 | Secret Manager（你填）→ 部署时复制成集群里的 Secret；发给受邀者。换机密后重新部署会自动滚动重启 Pod（部署把各机密的版本号写在 Pod 注解上） |
| 云的部署身份 | CI → 云 | GitHub OIDC → Workload Identity Federation（`deploy/terraform/gcp/iam.tf`），不存任何长期密钥；Google 一侧只认**本仓库（数字 ID）的 `production` 环境、`main` 分支**；这个身份只能操作集群和读那三个机密，不能改云资源 |
| `ASC_KEY_ID`、`ASC_ISSUER_ID`、`ASC_KEY_P8` | CI → App Store Connect | GitHub environment `testflight` 的 secrets |
| `PUBLIC_CHECK_EXTRA` | 公开仓库扫描的个人关键字 | GitHub 仓库变量（不是 secret，但不写进代码） |

## 3. 设计

```
 PR ──▶ ci.yml ───────────────────────────────▶ 必须全绿才能合并到 main
          Go hub · CLI/iOS 对编译好的 hub 的验收 · 公开扫描 · lint · iOS 构建与测试

 标签 v1.2.3 ─▶ ios-testflight.yml ─▶ [TESTFLIGHT_ENABLED=true 且 你批准 testflight]
                  归档(云端签名) → 导出并上传 App Store Connect → TestFlight
                  版本号 = 标签，构建号 = workflow 运行序号（单调递增）

 后端 ─▶ 每个 PR：构建镜像 → 检查镜像 → kind 里装 Helm chart 做 Kubernetes 级测试（已有）
          已有、默认关闭，2026-12-26 跑通过一次：publish-hub.yml（`main` 上改了 `hub/` → 构建 → 检查镜像 → 推到 GHCR → cosign 签名并验签）
          已写好、从未运行：Terraform（`deploy/terraform/gcp` 工作负载项目 + `deploy/terraform/gcp-edge` 边缘项目，只由你在本机 apply）→ deploy-hub.yml（手动触发、默认关闭，GitHub OIDC，`helm upgrade --atomic`）
```

## 4. 现状

已实现并在本地和 CI 验证：
- Go hub（G1）、多副本模式（`ask_waiters`、`LISTEN/NOTIFY`、`/readyz`、`/metrics`、优雅退出）、苹果推送通道，以及对着编译好的 hub 跑的验收测试。
- CLI 的 65 个测试、iOS 契约测试 4 个、UI 测试 6 个，都对着 Go hub 通过。
- Go hub 的容器镜像（`hub/Dockerfile`）、Helm chart（`deploy/helm/unstick`，含 GCP / AWS 覆盖文件）和 kind 上的 Kubernetes 测试（G4）：两副本、跨副本唤醒、滚动升级、删除或强杀 Pod、中断预算。
- 五个 workflow（`ci.yml`、`ios-testflight.yml`、`rerun-unacquired.yml`，以及默认关闭的 `publish-hub.yml`、`deploy-hub.yml`）、`scripts/check-public.sh`、`scripts/rerun-unacquired-jobs.sh`、`ios/ExportOptions.plist`、`ios/scripts/pick-simulator.mjs`。
- iOS 在**无 Apple 账号的环境**里的构建方式：模拟器单元测试用 ad-hoc 签名（`CODE_SIGN_IDENTITY=-`）；完全不签名会让钥匙串/App Group 测试失败，所以没有用。

已写好但**只做过静态检查、从未运行**（G5）：`deploy/terraform/gcp`（工作负载项目：网络和 PSC NAT 子网、Autopilot 集群、Cloud SQL、Secret Manager、Workload Identity、监控；运行手册在它的 README）、`deploy/terraform/gcp-edge`（边缘项目：公网入口——区域外部应用负载均衡、地址、证书、告警）、`deploy/values/prod-gcp.yaml`、两条流水线，以及 GCP 覆盖文件里的内部负载均衡 Service、`ServiceAttachment` 和 `PodMonitoring`。**服务附件不在 Terraform 里**：由 GKE 按 chart 里的 `ServiceAttachment` 创建（它生成内部负载均衡转发规则的名字，Terraform 引用不了）。两个项目要分两次 apply 边缘根（先地址和证书，部署之后再接负载均衡）。

**只想试一试的最便宜做法**：`deploy/terraform/gcp-poc`——一个项目里一台免费额度内的 `e2-micro` 虚拟机，Docker 里跑 Postgres 17、hub 和 Caddy（自动申请证书），没有负载均衡、Kubernetes 和 Cloud SQL，约每月 0–4 美元（只有保留的外部地址收费）。没有高可用，也没有备份（README 写了怎么自己备份）。它由手动触发的 `terraform.yml` 运行：GitHub OIDC → Workload Identity Federation → 服务账号 `unstick-terraform`（项目 Owner，**只放在你愿意交给这条工作流的项目里**）；Google 一侧只认本仓库（数字 ID）、`terraform` 环境、`main` 分支和 `terraform.yml` 这个文件；每次运行都要你在 `terraform` 环境里批准。项目 ID 和项目编号放在这个环境的 **secrets** 里（仓库和它的 Actions 日志是公开的，GitHub 会在日志里遮掉 secret 的值）。流水线只接受本仓库发布流水线签过名的镜像摘要。**同样只做过静态检查（`terraform validate`、tflint、shellcheck、离线 `plan`），从未 plan/apply、从未在真实虚拟机上启动过。**

macOS runner 有时拿不到机器（GitHub 的 macOS arm64 容量不足）：iOS 任务排队约 15 分钟后被放弃，一步也没跑。这不是测试结果，所以：
- `CI passed` 此时给出警告而不是失败，不挡合并；
- `rerun-unacquired.yml` 会在这样的 CI 运行结束后自动重跑失败的任务，**最多 3 次**。只有"任务 0 步 + GitHub 注释写明没分到 runner"才重跑，真正的失败、被新提交取消的运行都不会；而且只重跑该分支上最新的一次运行。判断规则在 `scripts/rerun-unacquired-jobs.sh`；
- 3 次都排不上，就手动重跑：`gh run rerun <run-id> --failed`，或在 Actions 页面手动触发 "Re-run jobs that never got a runner" 并填入运行 ID。

合并前，iOS 改动仍要看到 iOS 任务真正通过一次；看到的是警告就不算。

**没有做、也不会替你做**：创建云资源、DNS、App Store Connect 里的 App 记录、API key、商标检索、隐私政策上线。

## 5. 需要你决定或完成的事

| # | 事项 | 我的建议 |
| --- | --- | --- |
| 1 | **云账号与项目**（GCP）、区域 | 选离大多数用户近的区域；推送不靠延迟，长轮询对延迟不敏感。 |
| 2 | **DNS**：证书验证用的 CNAME，之后 `unstick.bonesoul.com` 的 A 记录指向边缘项目的负载均衡地址 | 你来加。 |
| 3 | **APNs 生产 key** | 在开发者后台确认现有 key 是否允许 Production；否则新建。 |
| 4 | **注册策略** | 先邀请制（设 `HUB_REGISTER_TOKEN`）。 |
| 5 | **GitHub 设置**：environment `testflight`（必须你批准、仅 main）、secrets、变量；分支保护 | 见 APPSTORE.md。 |
| 6 | **许可证**（现在是"未选择"，公开仓库默认保留所有权利） | 你决定；自托管是产品目标之一，通常选 Apache-2.0 或 MIT；是否与雇主 IP 政策冲突由你自己判断。 |
| 7 | App Store 相关（名称、图标、隐私政策、联系邮箱、年龄分级…） | 见 [APPSTORE.md](APPSTORE.md)。 |
| 8 | 旧仓库 `c4po/unstick-sha256-archive`、旧的容器包 `unstick-hub` | 何时归档或删除由你决定（我不会删除 GitHub 上的东西）。 |

## 6. 上线顺序

1. 镜像、Helm、Terraform、发布和部署流水线都已写好（G4、G5）；**创建任何云资源之前问你**。GCP 覆盖文件里 GKE 专有的对象（`ServiceAttachment`、`PodMonitoring`）、经 Private Service Connect 的整条路径（区域负载均衡 → PSC NEG → 服务附件 → 内部负载均衡 → Pod）和两个覆盖文件里的代理跳数（`HUB_TRUSTED_PROXY_HOPS`）只是按文档写的，要在真实集群和真实负载均衡上验证一次。
2. 你照 `deploy/terraform/gcp/README.md` 一步步做：建两个 GCP 项目（工作负载项目、边缘项目）并各自绑定结算 → 给两个项目各引导一个状态桶 → 工作负载根 `terraform plan`（把计划给我看）→ `apply` → 边缘根第一次 `apply`（地址和证书）→ 在 DNS 里加证书验证记录 → 用 `gcloud` 把 APNs 生产 key 和邀请码放进 Secret Manager → 设 GitHub 仓库变量（两个根各有一份输出）→ 运行发布流水线（已跑通；包已是 public）→ 运行部署流水线（建出内部负载均衡和服务附件）→ 读出服务附件的 URL，边缘根第二次 `apply` → （G6）把 DNS 的 A 记录指向边缘项目的负载均衡地址。
3. 真机验收：对着 Go hub 做一遍完整流程，包括一次真正的苹果推送（目前只在替身 Apple 服务器上验证过）。
4. 用 `approve` CLI 对真实域名做一次端到端：注册 → 提问 → 手机/手表回答。
5. 配 `testflight` → 打 `v0.1.0` 标签 → TestFlight 内测 → 提交审核。界面已有中英文两套，提交审核前还需要英文的商店文案和截图。

## 7. 已知限制与后续

- 苹果推送只对着替身验证过，要等真机和真正的 Apple 服务器。
- 同一个 ask 的"请求推送"和"已处理替换推送"在同一时刻在途时，到达顺序可能颠倒（旧 Node 版也是这个形状，没有改）。
- 提醒推送比首次推送安静（没有声音，文案通用），沿用旧行为。
- 把一个设备的 `apns_env` 记错（沙盒 token 发到生产）会让 Apple 返回 `BadDeviceToken`，token 会被永久丢弃。
- LISTEN 连接不能经事务池代理；调度器的扫描间隔固定 1 秒。
- 备份在账号被删除后还会保留一段时间，隐私政策里要如实写明。
- 没有集中日志；指标已有，告警规则上线时补。
- Terraform、两条流水线、GKE 专有对象都只做过静态检查（见顶部状态）：第一次 `plan`/`apply`/部署就是它们第一次碰真实的 API，出的问题要当作信息，不是意外。已知的几个高风险点（数据库用户在 `public` schema 的权限、Pod 到 Cloud SQL 私网地址的路径、服务附件拿不到 URL 或连接停在 `PENDING`、后端服务的均衡模式、告警的指标名）写在 `deploy/terraform/gcp/README.md` 的最后一节。**这套设计的合规问题（用个人信用卡的项目对外暴露集团结算的服务）要你自己和负责的人定**；总费用比单项目多约每月 20 美元（多一个负载均衡转发规则，外加 PSC 和负载均衡的数据处理费）。
- Terraform 状态里有数据库口令的明文；状态桶只能你自己访问。
