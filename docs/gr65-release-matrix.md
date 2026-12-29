# 发布验收矩阵（GR65 · 0.2.1 基线）

本矩阵保留 0.2.1 当时的判断。后续合入的代码、验证范围与遗留项见 [GR65 集成报告](task-results/GR65.md)。

> 状态：2026-12-29 校正。基线为 `0.2.1`（`57d4348`）。本轮只做文档校正与构建级检查，**未运行测试、race、fuzz 或实机验收**。本文件中的"证据"是源码位置或[任务账本](parallel-work-plan.md)已记录的历史结论，不代表本轮重新通过。正式发布须另行授权。

## 1. 基线与本轮差别

- 共同基线：`0.2.1` 标签指向 `57d4348`，本卡开工时 HEAD 与该提交一致，工作树除任务书外干净。
- 本轮只改文档：`README.md`、`docs/implementation-status.md`、本文件与 `LESSONS.md`；未改生产代码、测试、依赖或生成物。
- 账本 §51–64 已合入 main 的构建级记录优先于旧实现状态 §5；历史分段保留原文，不回填当时不存在的结论。
- 0.2.1 与本轮待验证的差别：0.2.1 是功能代码快照；本文件把"已实现"与"已验收"分开，未因文档齐全把任何一项改为完成。

## 2. 版本计划与出口

| 版本 | 范围 | 出口条件 | 授权 |
| --- | --- | --- | --- |
| 0.2.1 | 当前基线快照 | 已打标签；功能范围见[实现状态](implementation-status.md) | 已存在 |
| 0.2.2 | 文档校正与缺陷修复，不新增功能 | README、实现状态与本矩阵一致；构建级检查通过 | 本地提交即可，发布另授权 |
| 0.3 | 收口 GR53–GR64 已合入能力的实机验收（抓包三模式、Helper、文档编辑、协议与 SDK） | 第 3、6 节相关条目转为实测通过，失败项修复或明确降级 | 发布另授权 |
| 0.4 | 结构性缺口：gRPC、Python SDK、自定义排序、格式迁移入口 | 每项有独立设计与验收条目，不以"预埋"冒充完成 | 发布另授权 |
| beta | 全平台矩阵、升级回滚与签名演练 | 第 3–6 节全部有实测证据；已知限制写入发布说明 | 发布另授权 |
| rc | 范围冻结后的回归与候选构建 | 冻结后无未评审改动；回归、race 与实机记录齐全 | 发布另授权 |

版本号只表示计划顺序，不代表日程或已达成状态。

## 3. 功能验收矩阵（AC-01–AC-16）

状态口径：**已实现**指生产入口存在且能编译；**部分实现**指有明确范围限制；**未实现**指没有对应代码。验收状态单列，一律以"本轮未跑"为默认。

| 编号 | 场景 | 实际入口 | 可复核证据 | 仍需的复现步骤 | 通过判据 | 状态 |
| --- | --- | --- | --- | --- | --- | --- |
| AC-01 | Native 基础闭环 | `cmd/gorequest-desktop`、`internal/desktop` | MyGo 原生 UI，无 WebView 主窗口；构建级编译通过 | 真实窗口打开项目、编辑请求/Markdown 并调用本地 HTTP | 主窗口无网页实现，编辑与发送闭环可用 | 已实现 · 未实机验收 |
| AC-02 | 保存与外部编辑 | `internal/core/store.go`（`SaveChecked`）、`file_watcher.go` | 摘要基线冲突检测、同目录临时文件原子替换 | 外部改名/删除/修改后保存；制造冲突并恢复双方 | 不覆盖外部改动，冲突两边可取回 | 已实现 · 回归未跑 |
| AC-03 | HTTP 与响应 | `internal/core/plan.go`（`ExecuteWithOptions`）、`network*.go`、`cookies.go`、`body*.go` | 方法、有序 Query/Headers、全部 Body 类型、代理、重定向、TLS 与 Cookie Jar | 受控本地服务的成功/失败/取消/大响应与二进制用例 | 语义正确，Pretty/Raw/二进制受限可读 | 已实现 · 回归与实机未跑 |
| AC-04 | 环境与凭据 | `internal/core/variables.go`、`identity_*.go`、`environment.go` | 分层变量、Secret 引用、系统凭据与本地文件后端 | 本机绑定密钥、生产目标确认、撤销凭据 | 值来源可见，明文不落项目 | 已实现 · 系统凭据与 OAuth 实机未验 |
| AC-05 | Git 与导入 | `internal/gitservice`、`internal/core/interop_*.go`、`openapi_import.go` | 状态/Diff/选择性提交/Pull/Push；cURL、Postman、便携包导入与损失报告 | 真实远程仓库、冲突与撤销预检 | 不打开应用也能审阅；失败不覆盖文件 | 已实现 · 远程凭据实机未验 |
| AC-06 | Suite 与数据 | `internal/runner`、`internal/suiteedit`、`dataset.go` | 依赖/排序、CSV/JSON 数据配置、行数与字节上限、脱敏预览 | 登录→提取→查询→校验套件，两行数据并发 | 判定、提取类型与错误分类一致，无竞态 | 部分实现 · 单元格编辑与实机未做 |
| AC-07 | 桌面测试自动化 | `internal/desktop/runner_ui.go`、`internal/runner/report.go` | 桌面内运行集合/套件；JSON 与 JUnit 报告（`ExportReports`） | 桌面内以保存快照运行并导出两种报告 | 分类正确，报告可被 CI 解析 | 已实现 · 实跑未验收 |
| AC-08 | OpenAPI | `internal/core/openapi_export.go`、`openapi_import.go`、`schema_validator.go` | 3.1/3.2 导入导出、引用校验、降级与损失报告 | 3.1/3.2 × YAML/JSON 全矩阵往返 | 关键语义一致，错误可定位 | 已实现 · 矩阵未跑 |
| AC-09 | OAuth 与 OIDC | `internal/core/oauth.go`、`oauth_flows.go`、`oidc.go` | PKCE、Client Credentials、Device、刷新、JWKS/issuer/audience | 受控 IdP 的成功与失败正反例 | 令牌获取与拒绝路径均正确 | 已实现 · 正反例矩阵未跑 |
| AC-10 | GraphQL | `internal/core/graphql*.go`、`internal/desktop/graphql_*.go`、`internal/protocolrun` | Query/Mutation/Subscription、SDL/Explorer/Introspection；订阅按契约不入 Runner | 桌面内订阅收发、错误与取消 | 数据/错误模型与桌面操作一致 | 已实现 · 实机未验 |
| AC-11 | WebSocket | `internal/websocket`、`internal/desktop/websocket_*`、`internal/protocolrun` | 文本/二进制、Ping/Pong、关闭、异常、有界脚本计划 | 本地 WS 服务的收发、超时、重放 | 无静默重连，取消即释放 | 已实现 · 实机未验 |
| AC-12 | gRPC | 无 | `go.mod` 与 `internal/` 无实现或依赖 | 先完成设计与实现 | 四模式、Reflection/Proto、Metadata/Trailers/Deadline | 未实现 |
| AC-13 | Mock | `internal/mockserver` | 规则、场景、延迟、访问记录、套件生命周期；`ValidateBindAddress` 默认回环 | 运行套件前后核对端口与资源 | 规则确定，启动关闭无残留 | 已实现 · 生命周期实机未验 |
| AC-14 | 性能 | `internal/diagnostics` | 阶段耗时、分位数、JSON/CSV 导出与基线比较 | 用已知样本核对分位数与缺失阶段 | 缺失阶段不当 0，对照一致 | 已实现 · 对照未跑 |
| AC-15 | 文档与图表 | `internal/markdown`、`docedit`、`docgen`、`diagram`、`docmention`、`doctable` | 原生预览与画布编辑、GFM 表格、`@` 引用、离线导出、Mermaid 子集 | 两人 Git 共享、断网打开引用与图表 | 未知语法明确回退，导出离线可用 | 已实现 · 两人共享与实机未验 |
| AC-16 | 代码生成 | `internal/sdkgen`、`internal/snippet` | Go 与 TypeScript HTTP SDK、五种语言 Snippet、manifest 与冲突保护 | Go/TS 产物实际发等价请求；重复生成 | 输出稳定、冲突不覆盖；Python SDK 未提供 | 部分实现 · 产物编译未跑 |

AC-06 的逐单元格编辑、N02 的 step ID 重命名与数据内容编辑仍属未实现范围，不因本矩阵存在而改变。AC-16 因缺 Python SDK，整体不满足"Go/Python/TS 等价"判据，保持未通过。

## 4. 升级、回滚与兼容

- 格式版本：`SupportedSchemaVersion = 1`（`internal/core/model.go`）。高于该值的 `schemaVersion` 在 `yaml_strict.go` 明确拒绝并注明 refusing execution or downgrade，`project.yaml` 同样校验；不会静默降级或改写。
- 保存：`SaveChecked` 比对读取摘要后写入，冲突返回 typed error，不覆盖外部修改；同目录临时文件加原子替换。
- 迁移：本轮核对不到项目格式自动迁移入口（`migrat` 仅命中 OpenAPI/Swagger 导入），因此不存在"迁移到一半"的自动风险，也不宣称支持跨主版本迁移。
- 回滚：项目文件为纯文本且版本为 1，旧版本应用可继续读取；回滚前用 Git 提交或备份，回滚以恢复文件为准。配置缺失或语言未知时回退默认值（`parseLanguage`）。
- 待验：真实旧版本应用回退、损坏文件与只读目录下的恢复演练。

## 5. 签名与分发

| 目标 | 实际做法 | 证据 | 通过判据 | 状态 |
| --- | --- | --- | --- | --- |
| macOS 默认构建 | 桌面与 Helper 均 ad-hoc 签名，启用强化运行时 | `docs/gr55-macos-packaging.md` | 应用可启动；TUN 按签名条件显示安装或拒绝 | 本地 DMG 启动有记录，下载首开待验 |
| macOS 受信构建 | 构建机提供 40 位 SHA-1 身份 `GOREQUEST_MACOS_SIGN_IDENTITY`，App 与 DMG 同身份；不公证 | 同上、`release.yml` | 团队签名一致，签名失败即中止 | 待验 |
| macOS Helper 安装 | 仅 `/Applications` 完整 App 经 SMAppService 注册，用户批准后方可使用 | 同上 | 未批准不可用，撤销后回退固定状态 | GR57 一次安装与激活通过，其余待验 |
| Windows 配对签名 | 每次构建生成临时 Ed25519 密钥对，只签桌面与 Helper 两个 EXE；安装器、卸载器与 Wintun DLL 不参与 | `internal/winpair`、`cmd/gorequest-winpair` | 同批可校验，替换/混用/截断被拒 | 待验 |
| Windows 定位说明 | 配对签名只证明两 EXE 同批，不证明发布者，也不是 Authenticode 替代 | `internal/winpair/pair.go` 包注释 | 帮助与发布页如实说明 | 文档已写明，实机待验 |
| Windows 依赖 | 官方 Wintun DLL 同架构且签名有效、固定 SHA-256；网卡模式另需官方 Npcap | `docs/gr53-acceptance.md` §10 | 缺件或错配显示固定错误，代理仍可用 | 待验 |
| 发布工作流 | 四目标：macOS Intel/Apple Silicon、Windows x64/ARM64 | `.github/workflows/release.yml` | 四目标产物齐全且可复现 | 未在 CI 重跑 |

签名与抓包的具体条目见[抓包跨平台验收矩阵](gr53-acceptance.md)第 1、2、7、10 节；本文件只汇总出口，不重复其全部编号。

## 6. 抓包矩阵

三种接入模式共用一套记录、诊断与历史路径；模式字符串为 `proxy`、`tun`、`passive`（`internal/capture/config.go`）。

| 模式 | 平台前置 | 出口 | 已验证 | 待验 |
| --- | --- | --- | --- | --- |
| 本机代理 | 无需 Helper | 直连 / HTTP 上游 / SOCKS5 | 旧抓包模态下 macOS arm64 直连、HTTP 上游与 SOCKS5 各有部分记录（GR53 验收矩阵 N-01、N-02、N-04；独立源地址待验，新入口未重验） | Windows 两架构、代理出口失败路径、长连接回收 |
| TUN | macOS 需签名 Helper 并批准；Windows 需配对标包、Wintun DLL 与 UAC | 直连（默认单 IPv4） | GR57 一次单地址直连收发与路由回收 | 全部公网 IPv4、上游出口、UDP、异常退出、Windows 两架构 |
| 网卡（被动） | macOS Helper；Windows 另装 Npcap | 无出口概念 | GR61 修复 BPF 头误判，回环夹具两帧入流 | 新版经安装器授权的真实网卡、Windows Npcap、目标过滤 |

共同边界：仅 IPv4（被动模式）、HTTPS 与 QUIC 不解密、被动模式不做 TCP 重组保证、不保证捕获全部报文；抓包功能不自动联网，IP 归属库仅在用户点击下载时获取。记录默认不保存查询值、敏感头、正文与凭据；自动保存默认关闭，开启后 PCAP 可能含明文正文与凭据。条目与状态以 [GR53 验收矩阵](gr53-acceptance.md)和 [抓包工作台说明](gr60-capture.md)为准。

## 7. 本轮构建级检查

| 命令 | 结果 |
| --- | --- |
| `git diff --check 57d4348` | 退出 0 |
| `git diff --cached --check`（暂存本卡文件后） | 退出 0 |
| 本次新增/修改 Go 文件的 `gofmt -l` | 本卡未改 Go 文件，无输出 |
| `go build -p 2 ./...` | 退出 0 |
| `go vet -p 2 ./...` | 退出 0 |
| `go test -p 2 -exec=/usr/bin/true -run '^$' ./...` | 退出 0，仅编译测试包，未执行用例 |

**构建级通过，测试未跑。** 本表不构成系统验收；静态复核与编译不能替代真实窗口、输入法、系统凭据、签名与三平台实机。
