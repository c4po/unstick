# 发布到 App Store：清单与流程

> 状态：**草稿，等待审阅**。这里没有任何东西已经提交或创建。需要你的 Apple 账号、名称、联系方式的步骤都标了"你"。
> CI/服务器部分见 [DEPLOY.md](DEPLOY.md)。Apple 的要求经常变，**提交前以 App Store Connect 里的实时页面为准**。

## 1. 路线

```
你：App Store Connect 里创建 App 记录 + API key ──▶ CI：打 v0.x.y 标签 ──▶ TestFlight 内测（你自己的设备，最多 100 个内部测试员，不用审核）
                                                                    └──▶ 外部测试（需要 Beta 审核）──▶ 提交 App Review ──▶ 上架
```

先走 TestFlight 内测把"生产推送、真实域名、真实服务器"跑通，再提交审核。内测和上架用同一个构建。

## 2. 提交前要先解决的代码问题（PR #3 已实现，状态见表）

| 问题 | 为什么 | 做法 / 状态 |
| --- | --- | --- |
| **APNs 环境** | TestFlight / App Store 构建拿到的是**生产** token，必须发到生产的 APNs 地址，否则 BadDeviceToken | **本来就是对的**：`AppModel.apnsEnv` 在 Debug 构建为 `sandbox`、Release 构建为 `production`，hub 按设备记录环境。（这份文档和 DEPLOY.md 的早先版本说它"写死为 sandbox"，是我读代码时看错了，已更正。）还需要 APNs key 允许 **Production**，见 DEPLOY.md。 |
| **构建号/版本号不生效**（上传会被拒） | 三个 Info.plist 里把版本写成了字面量 `1.0` / `1`，CI 传入的 `CURRENT_PROJECT_VERSION` 和 `MARKETING_VERSION` 会被忽略，第二次上传就会因构建号重复被 App Store Connect 拒绝 | **已修**：Info.plist 改为 `$(MARKETING_VERSION)` / `$(CURRENT_PROJECT_VERSION)`（App、通知扩展、Watch 一致，Apple 要求内嵌的 target 版本相同）。已用 Release 构建验证三个包都得到传入的版本号。 |
| **没有 App 图标** | 没有图标无法通过上传校验 | **已有占位图标**（iPhone + Watch，1024×1024、无透明），由 `ios/scripts/make-icon.swift` 生成。**正式图标需要设计**：替换两个 `Assets.xcassets/AppIcon.appiconset/icon-1024.png` 即可。 |
| **没有隐私清单 `PrivacyInfo.xcprivacy`** | 用到 UserDefaults 等"需声明理由的 API"；缺声明可能被拒 | **已加**（App、通知扩展、Watch 各一份）：不跟踪、无追踪域名；声明采集的数据类型（用户 ID、设备 ID、其他用户内容；均与用户关联、仅用于 App 功能、不用于跟踪）。UserDefaults 只有 App 本体在用（存服务器地址等自己的设置），声明 `CA92.1`；没有用 App Group 的 UserDefaults，所以**不需要** `1C8F.1`。代码里没有其他需声明的 API（时间戳、磁盘空间、开机时间、键盘）。**填 App Privacy 问卷时请你对照第 5 节确认。** |
| **没有默认服务器地址** | 用户必须手输服务器 URL，对普通用户和审核员都不友好 | **已做**：构建设置 `UNSTICK_DEFAULT_HUB_URL`，Release 构建为 `https://unstick.bonesoul.com`，Debug 构建为空（测试自己填）；引导页预填，仍可改成自托管地址。 |
| **审核员无法体验功能** | 核心流程是"agent 提问 → 手机回答"，审核员没有 agent。Apple 要求能完整体验功能（Guideline 2.1） | **已做**：hub 新增 `POST /v1/test-request`（只接受设备凭证，见 API.md），App 在"没有待处理请求"的空列表和 设置→试一试 里提供按钮，发一条批准/选择题/文字题给自己；发送者显示为内置的 "Unstick test"（出生即吊销的密钥，没有任何凭证能冒充它）；走和真实请求一样的推送与回答流程，什么都不会执行。每类示例同时只保留一条等待中的，每账号每小时最多 30 条。 |
| **README 写着"M2 未开始/未选许可证"** | 对外页面过时 | 见 README。 |
| **App 界面只有中文** | App Store 审核员通常用英文环境，看不懂界面的 App 容易被拒（Guideline 2.1/4.0） | **已做**：全部约 180 条界面文字有英文（`ios/App/Localizable.xcstrings`，中文原文就是 key，英文是翻译，**英文同时是其它语言的回退**），权限弹窗（Face ID、本地网络）在 `InfoPlist.xcstrings`，通知按钮（批准/拒绝/回答）按系统语言。`ios/scripts/check-l10n.mjs`（CI）保证目录完整、占位符一致、代码里没有漏掉的中文字面量；一个 UI 测试在英文下走遍所有页面，断言屏幕上没有任何中文。测试请求的示例文字用 App 当前界面语言（`lang` 参数），不再取决于 hub 的 `HUB_LANG`。**仍待做**：英文商店文案与英文截图（见第 4 节）；通知里 hub 自己写的那一行通用文字（推送内容拿不到时才显示）仍按 `HUB_LANG`，所以上线时要把 hub 的 `HUB_LANG` 设成 `en`（hub 自己的默认值是 `zh`）。 |

## 3. 你要在 Apple 那边做的事

1. **App Store Connect → Apps → ＋ → 新建 App**：平台 iOS；名称；主要语言；Bundle ID 选 `com.bonesoul.unstick`（扩展和 Watch 的 ID 会随主 App 一起出现）；SKU 随意（如 `unstick-ios`）。
   - **名称**：App Store 上名称全局唯一，创建时才知道 `Unstick` 是否可用；**商标检索我还没做，需要你同意后再做**（设计文档里记录的待办）。
   - 类别建议：开发者工具（Developer Tools）或效率（Productivity）。
2. **API key（给 CI 用）**：Users and Access → Integrations → App Store Connect API → Team Keys → 新建。云端签名需要创建分发证书和描述文件，建议 **Admin** 角色；这把 key 权限大，所以只放在受保护的 GitHub environment 里，不用时撤销。下载 `.p8`（只能下载一次），记下 Key ID 和 Issuer ID。
   本机：`base64 -i AuthKey_XXXX.p8 | tr -d '\n' | pbcopy`，直接粘进 GitHub secret `ASC_KEY_P8`。**不要把它贴到聊天里。**
3. **GitHub**：environment `testflight`（必须你批准、仅 main/标签）→ secrets `ASC_KEY_ID`、`ASC_ISSUER_ID`、`ASC_KEY_P8`；仓库变量 `TESTFLIGHT_ENABLED=true`。
4. 打标签 `git tag v0.1.0 && git push origin v0.1.0` → workflow 归档、上传。上传后 App Store Connect 处理约十几分钟，之后在 TestFlight 里把构建分配给内部测试员（你自己）。
5. 第一次有 Watch 应用的构建可能需要在 App Store Connect 里确认出口合规（代码里已声明 `ITSAppUsesNonExemptEncryption=false`，只用系统的 HTTPS）。

要求的构建环境：自 2026-04-28 起，上传的 App 必须用 **Xcode 26 或更新、iOS 26 SDK** 构建——CI 已选用最新的 Xcode 26，满足。

## 4. 商店页面需要准备的内容

| 项目 | 说明 | 状态 |
| --- | --- | --- |
| 名称（≤30 字符）、副标题（≤30）、描述、关键词（≤100 字符）、宣传文字 | 中英文各一套较好 | 我可以起草，你定稿 |
| **隐私政策 URL**（必填） | 见第 5 节；必须是公开可访问的页面 | 草稿要点已列；**上线由你决定** |
| **支持 URL**（必填） | 一个能找到联系方式的页面（可以是 GitHub 仓库的 Issues 页或网站的 `/support`） | 待定 |
| 联系邮箱 / 电话（审核联系人） | 审核员联系你用；**建议用专用的非个人邮箱**，支持页上的邮箱会公开 | 你 |
| 截图 | iPhone 6.9" 一套（如 1320×2868，其余尺寸可由它缩放）；**含 Watch App 时还需要 Apple Watch 截图**。我可以在模拟器里按固定数据截取 | 待做 |
| 图标 | 1024×1024，无透明、无圆角 | **需要设计** |
| 年龄分级问卷 | 新分级为 4+/9+/13+/16+/18+，问卷在 App Information 里回答。本 App 无内容、无社交、无购买；预计 4+，以问卷结果为准 | 你回答 |
| 价格与地区 | 免费；地区默认全部 | 你 |
| **欧盟 DSA 交易者身份** | 在欧盟上架需声明你是否为"交易者"；个人开发者会在欧盟商店页显示姓名/地址/电话 | 你决定是否上架欧盟 |
| **卖家名称** | 个人账号上架后公开显示的是你的**个人姓名**；想显示公司名需要组织账号（需要 D-U-N-S 号） | 你决定 |

## 5. 隐私：标签与政策（草稿要点）

**这个 App 与官方 hub 实际上收集什么**（按目前代码；填写 App Privacy 时请你对照确认）：

| 数据 | 来源 | 用途 | 与用户关联 | 用于跟踪 |
| --- | --- | --- | --- | --- |
| 推送 token（设备标识类） | iOS | App 功能（发推送） | 是（账号） | 否 |
| 账号标识（hub_id）和各设备/agent 的凭证哈希 | App 注册时生成 | App 功能 | 是 | 否 |
| **请求内容**：agent 发来的标题、说明、命令、选项，以及用户的回答 | agent 通过 API 发给 hub；用户在 App 里回答 | App 功能 | 是 | 否 |
| IP 地址 | 网络请求 | 限速/防滥用的计数只在内存里，不落库。**但每把 agent key 会记下它最近一次被使用的来源 IP（`keys.last_used_ip`）**：用途是让你在 App 的"密钥"页看到是哪台机器在用这把 key（防盗用），随 key 保存，key 被吊销 30 天后删除，账号删除时一并删除。hub 的请求日志只有方法、路由、状态码、耗时；入口层（负载均衡/Ingress）的访问日志取决于上线时的配置，云厂商的网络层可能另有记录，政策里如实写，上线前核对 | 是 | 否 |

不使用任何第三方分析/广告 SDK，不采集位置、联系人、照片、健康数据。通知内容默认走"最小载荷"：推送本身不带请求内容，通知扩展回 hub 取。

**隐私政策必须写清**：收集了什么、为什么、保留多久（请求过期后的保留期；**账号删除后备份最长再保留 14 天**）、如何删除（App 内"删除账号"已有，满足 5.1.1(v)）、第三方处理方（Apple APNs、服务器托管商、备份存储商）、联系方式、自托管时数据归自托管者。
**放哪里**：建议 `https://unstick.bonesoul.com/privacy` 与 `/support`，由 hub 或入口层提供静态页（部署方式定下来之后再选）。我不会替你发布政策文本，因为它是对外的法律性陈述，需要你确认内容与联系邮箱。

**数据保留（已实现，默认值即政策要写的数字，由你确认）**：hub 内置清理任务（`HUB_RETENTION_*`，见 `hub/README.md`），默认：已处理（不再等待）的请求 **30 天**后删除（标题、说明、命令、选项和回答，以及它们的活动记录）；活动日志（只记发生了什么、何时，不含请求内容）**90 天**；已吊销的 agent key（含它最近的来源 IP）和已吊销的设备 **30 天**。待处理的请求、在用的 key/设备、账号本身不会被清理，账号只在用户删除时删除（一次性全部删除）。备份是数据库自己的，政策里单独写。**政策里写的数字必须与线上实际配置一致**；改了默认值就同步改政策。

## 6. 提交审核时的"审核备注"（草稿，英文）

> Unstick lets AI coding agents (for example Claude Code or Codex) ask their human a question and receive the answer from the iPhone or Apple Watch. The reviewer does not need an agent: after onboarding, tap **Send a test request** to receive a sample approval request as a real push notification, answer it from the notification, the app, or the Watch, and see the result.
> Server: the app is pre-filled with the production server. Sign-up is invitation-only during the launch; use invite code **<code>** on the first screen.
> The app does not require notifications to be useful (requests also appear in the in-app list), but notifications are its main interface. Time Sensitive notifications are used only for requests that are waiting for a person to decide. Accounts can be deleted in Settings → Delete account.

（邀请码放这里，不放进仓库。）

## 7. 审核风险点与对策

| 审核准则 | 风险 | 对策 |
| --- | --- | --- |
| 2.1 完整性/可体验 | 审核员没有 agent，看不到任何请求 | "发送测试请求"按钮 + 审核备注 + 邀请码 |
| 4.2 最低功能 | 被视为一个只会转发通知的壳 | 说明核心价值（批准/拒绝/选择/语音文字回答、Watch、风险分级、Face ID 确认高风险）；测试请求能完整展示 |
| 4.5.4 推送 | 推送不能是必需的 | 请求列表在 App 内可下拉刷新，不开通知也能回答 |
| 5.1.1 隐私 | 缺政策、标签与实际不符 | 第 5 节 |
| 5.1.1(v) 删除账号 | 必须 App 内可删 | 已有（设置→删除账号，且会通知服务器删除） |
| 时间敏感通知 | 滥用会被拒 | 只用于"正在等人决定"的请求，且默认关闭，用户在设置里自行开启"朗读" |
| 1.5 开发者信息 | 支持 URL 打不开 | 上线前自测 |

## 8. 之后的发布节奏

- 补丁/特性：PR → CI 绿 → 合并 → 打标签 → TestFlight → 自测 → 在 App Store Connect 把该构建提交审核。
- 版本号取自标签，构建号取自 workflow 运行序号，所以重打同一个标签不会因构建号重复而被拒。
- 服务器与 App 的兼容：hub 的 API 只做加法；先部署 hub，再发 App。

## 参考

- [Apple：Upcoming Requirements（SDK 最低版本等）](https://developer.apple.com/news/upcoming-requirements/)
- [App Store Connect 帮助：截图规格](https://developer.apple.com/help/app-store-connect/reference/app-information/screenshot-specifications)
- [Apple：Age Rating Updates](https://developer.apple.com/support/upcoming-requirements/requirement-20260131a)
- [Apple：Privacy manifest files](https://developer.apple.com/documentation/bundleresources/privacy-manifest-files)
