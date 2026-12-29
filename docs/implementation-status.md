# 实现状态与运行说明

状态日期：2026-12-29（上一版 2026-11-10）。本文记录**已实现的可运行代码**，与设计基线文档（`README`、`docs/*.md`）中的未来规划分开。设计文档仍描述完整目标；本文只写实际存在、已通过验证的能力。

## GR65 文档校正（2026-12-29，基线 0.2.1）

本版只做文档校正：按 [任务账本 §51–64](parallel-work-plan.md)、实际生产入口与同名测试重写 §5，并新增 [发布验收矩阵](gr65-release-matrix.md)。基线为 `0.2.1`（`57d4348`，本卡开工时 HEAD）；该提交之后没有新的功能合入证据进入本文。本轮未运行测试或实机验收，构建级结论见矩阵末节。历史分段保留原文，不改写当时状态。

## 历史状态（F01–F04 集成更新，2026-11-10 当时状态）

main 已合入 `38eedad`，本批四个 CC、五条已合并分支及五个临时 worktree 已安全清理；用户两份本地改动保留。四张阶段卡的实现、原生产品入口与自动化集成验收已完成，详细边界和验证见 [F01–F04 集成报告](task-results/integration-F01-F04-2026-11-10.md)、[任务账本 §51](parallel-work-plan.md)。M01–M04 编辑修复已先行合入，并随本次全仓测试回归。

| 卡 | 当前能力 | 保留范围 |
| --- | --- | --- |
| F01 | 非交互 OAuth、契约校验、并发、结果分页及协议扩展端口 | 非交互运行不弹交互确认 |
| F02 | SDL/Explorer/Introspection、交互订阅、有界 WS 脚本；GraphQL Query/Mutation 和已保存 WS plan 可进入 Suite/Runner | 无 Runner 订阅、Schema 代码补全或 gRPC |
| F03 | 原生离线 flowchart/sequence 子集、诊断、预览与导出 | 不支持全部 Mermaid 语法 |
| F04 | Go 类型模型、TypeScript HTTP SDK、manifest 与输出冲突保护 | 无 Python SDK；TS 命名属性与有类型 additionalProperties 组合拒绝生成 |

全仓普通测试、全仓 race、build/vet 通过，TypeScript 产物实际编译验证通过；真实窗口、IME、系统凭据及三平台验收仍待补。历史报告中的“未接线/未集成”不能作为当前缺口重复派工，也不能将本批阶段完成等同完整正式版。

## 历史状态（N01–N05 集成更新）

以下是当轮实现范围，后文按日期记录的“未接线/未测试”属于当轮历史状态，不能作为当前缺口重复派工。最终组合验证和清理证据见 [N01–N05 集成报告](task-results/integration-N01-N05-2026-11-09.md)、[账本 §46](parallel-work-plan.md)。

| 任务 | 当前实现与产品入口 | 保留边界 |
| --- | --- | --- |
| N01 发布回归 | 修复 Suite 提取编辑丢注释；修正断言计数、Mock 占用集合和生产 GET 测试夹具，保留 Core 安全策略；原四项失败已在第一轮组合测试消除 | 不以自动化代替实机验收 |
| N02 / A02-phase3 | Runner → 编辑 Suite：新建/编辑、跨集合请求、needs/排序、CSV/JSON 数据配置和有界脱敏预览、AST 保存与摘要冲突；草稿参与关闭/退出/更新保存保护 | 不含数据单元格编辑、已有 step ID 重命名和完整结果分页；非 HTTP 自动化未支持 |
| N03 / C01-phase3 | Runner 可显式启用受控 Mock，冻结规则/场景后绑定回环端口、注入本次 Suite、执行后关闭，取消/失败也回收；显示实际端口/摘要/释放结果 | 不导出 Mock 元数据到 JSON/JUnit；复杂 Schema 示例生成仍有范围限制 |
| N04 / P02-phase1 | 新建 GraphQL → 独立标签：保存/重开、Document/Variables/operationName、POST Query/Mutation 与 GET Query、data/errors/部分成功分类；复用网络/鉴权/取消 | 无 Subscription/SDL Explorer/Introspection/Schema 补全；Runner/diagnostics 明确拒绝；不是完整 P02 |
| N05 / C04-phase2 | 项目菜单 → 生成 Go SDK：显式 OpenAPI 快照、Go 标准库客户端、支持矩阵、输出预览/manifest/重复生成/人工文件和外部更改保护；过期输入/契约必须重新预览 | 首阶段仅 Go HTTP SDK 和 Raw JSON 响应；无其他语言 SDK/Proto/完整 Schema 类型生成 |

本轮同时合入上轮 U32 提示对比度、U35 退出草稿指纹、U36 存储边界文档补充。新依赖只有固定 GraphQL parser `github.com/vektah/gqlparser/v2 v2.5.64`，无 MyGo/Go 版本升级。真实桌面、输入法、系统凭据/OAuth 及三平台验收仍待补，不宣称完整正式版已完成。

最终构建、vet、不 skip 普通全仓测试全部通过；全仓 race 无 skip 通过（desktop 146.352s），最后 GraphQL 指纹增量另以相关专项 race 通过。main 已集成 `545d91f`，macOS app 打包通过；五个 CC、六个临时 worktree、九条已合并分支均已安全清理，仅保留 main/主工作区。原四项基线失败已消除，不再作为后续 skip 清单。

> 变更：2026-11-05 用户决定取消独立产品 CLI（见 [ADR-009](decisions.md)）。本文反映取消后的状态：GoRequest 只有一个产品入口——MyGo 原生桌面应用。

## 1. 已实现（MVP）

### 纯 Go Core（`internal/core`，不依赖 GUI）

- 项目定位与加载：查找 `.gorequest/project.yaml`；加载 `collections/`、`environments/`、`auth/`、`docs/`。
- 存储：UTF-8 文本、稳定字符串 ID、`schemaVersion`；严格 YAML 解析（拒绝未知字段与重复键）；有序 Header/Query 数组。
- 安全保存：内容 SHA-256 摘要比对、同目录临时文件 + 原子替换、外部修改冲突保护（`ConflictError`）；拒绝路径穿越与符号链接逃逸。
- 变量解析：项目 → 环境 → 集合 → 请求分层合并；`{{name}}` 递归解析、循环检测、缺失即报错；`{{secret.name}}` 由注入的 `SecretProvider` 提供，明文不落项目。
- 鉴权：None / Bearer / Basic / API Key（header/query/cookie）。
- HTTP 执行：方法、URL、有序 Query/Headers（重复键保留）、JSON/Text/XML Body、Header 注入防护、绝对 URL 校验、超时（请求级或默认 10s）、`context` 取消、TLS 默认验证；响应返回状态码、协议、耗时、Body 大小、Headers、Pretty/Raw、32 MB 截断标记。
- 校验：schema 版本、ID 唯一、字段/引用/超时/body 类型/鉴权检查，返回结构化 `Issue`。
- 测试：`httptest` 覆盖执行、超时、取消、冲突、路径穿越、重复 ID、变量/鉴权、Body 往返；CLI 已删除后由 core 测试与桌面构建共同验证。

### MyGo 原生 Desktop（`cmd/gorequest-desktop` + `internal/desktop`，唯一产品入口）

- MyGo **Native UI**：GPU 绘制、无 HTML/JS/WebView 主界面。
- **IDE 式项目启动与窗口分层（应用级 `Manager` 统一管理）**：
  - 独立的轻量**欢迎/项目选择窗口**（约 720×480，可调整，最小 560×360）：只有品牌标题、独立滚动的最近项目列表（名称 + 次级路径，同名项目可直接区分）、打开项目按钮、设置入口和状态行，不渲染请求编辑工作区；首次无项目启动不会先闪出一个 1200×820 的大空窗口。
  - 每个项目在自己的**项目工作窗口**（默认 1200×820，标题含项目名）中打开。成功打开后显示并聚焦项目窗口、隐藏欢迎窗口；重复打开同一规范化路径会聚焦已有窗口，不创建第二个编辑状态。
  - 工作区左栏只保留当前项目的 Requests/Documents 与本窗口的 Settings，并提供清楚的 “Open Project…”（原生目录选择器）和 “Projects”（再次唤起欢迎窗口）入口，无需退出程序即可换项目；全局最近项目列表已从工作区左栏移除。
  - 共享配置与最近项目列表由应用级对象唯一持有（单一 `configStore`），不再有多个实例互相覆盖。
- **启动/恢复规则**（`planStartup`，可无窗口测试）：显式 `-project` 路径 > 开启“启动恢复上次项目”时记录的上次活动项目 > 欢迎窗口。显式路径无效时显示欢迎窗口与错误，不静默改开其他项目；恢复目标失效/损坏时回到欢迎窗口并清除该失效记录，不反复自动重试。不再隐式探测当前工作目录下的 `.gorequest`。
- **最后活动项目记录**：只在成功打开/激活后写入 `GoRequest/config.json` 的 `lastProject`（不是最近列表第一项）；与旧配置兼容（新增字段缺失时按默认值处理，`restoreLastProject` 未设置默认开启）。关闭项目或返回项目选择会更新/清除该记录；正常退出应用不清除，因此重启仍能恢复最后活动项目。
- 打开项目使用平台原生目录选择器（`mygo.Dialog.Open` 目录模式）；取消不改变状态，打开失败只在所属窗口状态栏提示，不加入列表、不改变当前项目。
- 真实多项目独立：每项目的标签页、未保存编辑、选中项与环境选择各自保留，切换不丢数据；不同项目窗口不会串请求结果、环境或标签页。
- 工作区内当前项目的 Requests/Documents 在左栏分组展示，新请求/新文档入口位于右侧工作区顶栏并归属当前项目。
- 原生设置面板（`ui.Modal`，欢迎窗口与项目窗口均可打开）：外观（跟随系统/浅色/深色，真实生效并持久化）、界面语言（简体中文/English，默认简体中文，切换即时生效并持久化）、启动恢复开关（真实生效并持久化）与应用信息（版本、平台、Go 版本、配置文件位置、最近项目数）。设置往返不清空编辑。
- 最近项目列表、最后活动项目、恢复开关、外观偏好与界面语言保存在 `GoRequest/config.json`，不写入受 Git 跟踪的项目文件；配置缺失、损坏或不可用时不崩溃，退化为内存/默认行为。
- **界面语言（中文化）**：所有可翻译的界面文案集中在 `internal/desktop/i18n.go` 的单一翻译表（`messages` 结构体 + 简体中文/English 两份目录），视图只引用消息字段、不硬编码自然语言；缺失翻译是结构体空字段，由反射测试逐个字段校验（两种语言均不得为空）。默认简体中文；设置面板用语言选择器（各自以本族文字显示「简体中文 / English」）切换，选择即时在下一帧作用于所有已打开窗口（欢迎窗口与各项目窗口共用同一个 `configStore`，按帧读取当前语言），并持久化为稳定令牌（`zh-CN`/`en`）。未知、缺失或旧版本配置（无 `language` 字段）一律回退为简体中文，旧配置其余字段照常加载，无需迁移。外观、启动等既有稳定英文令牌不受界面语言影响。**不翻译**用户内容（请求/文档名称、正文、值）、HTTP 方法/正文类型/鉴权模式等技术枚举、存储哨兵（`(none)`、`(root)`）、模板语法（`{{variable}}`、`{{secret.name}}`）与品牌名。切换语言不重新加载项目、不清空标签页、脏编辑、环境草稿或响应，纯属显示层变化。
- **窗口生命周期与数据保护**：关闭欢迎窗口不影响正在编辑的项目窗口；有其它项目时关闭一个工作窗口仍继续运行；最后一个项目关闭后返回欢迎窗口；无窗口遗留进程（真实关闭最后一个窗口时按平台行为退出）。关闭项目窗口或退出应用时，对 Dirty 标签弹出保存/放弃/取消原生模态：保存失败或冲突则阻止关闭，取消则保留窗口。
- 后台 HTTP 结果通过**发起请求的窗口**的 `Window.Update` 投递；关闭窗口会取消其所属请求并防止回调再访问已销毁窗口，不再依赖全局“最后设置的窗口”。
- 右侧工作区顶部只保留当前项目/环境与工作区操作（环境切换、新请求、新文档、保存、关闭项目），下方仍是请求/文档标签页、编辑区和响应区。
- **接口文件夹（层级树）**：左侧 Requests 区为真实层级树，展示根目录接口、文件夹、子文件夹和文件夹内的接口；文件夹可展开/折叠，展开状态按项目保存（切换项目不串）。没有 `collection.yaml` 的历史目录与中间父目录以合成节点正确显示。同名接口以方法前缀与悬停（方法 + URL + 相对路径）区分，当前请求/选中文件夹高亮明确。Documents 分组保持独立可用。
  - “新建文件夹”为原生弹窗表单（名称 + 父文件夹说明），写到现有 `collection.yaml`（合法 `schemaVersion`/稳定 `id`/`name`），空文件夹创建后在树中即时可见、重开项目仍在；同父目录重名被拒绝，跨父目录同名允许。名称经 slug 化并拒绝绝对路径、`..`、路径分隔符注入。
  - “新建接口”改为带名称输入与“目标文件夹”说明的原生弹窗；选中文件夹时默认创建到该文件夹，否则到根目录。创建成功后展开父节点、选中并打开新接口标签，树即时更新且不重新 `openProject`、不丢失其他未保存编辑。
  - 已有接口提供工作区顶栏“Move…”入口：原生弹窗选择目标文件夹（含根目录）。脏内容时先提供 Save & Move / Discard & Move / Cancel 决策；保存或移动失败保留输入与标签。移动保持稳定请求 ID，更新真实相对路径、标签归属、集合变量继承与树，目标冲突不覆盖、失败不损坏原文件（先写目标再删源，删除失败回滚目标）。
- **已打开接口标签栏**：工作区上方可点击切换的标签条，每项显示请求名（请求带 HTTP 方法前缀）、Dirty 标记 `•` 和独立关闭按钮；文档标签同样可切换/关闭。标签多或窗口窄时标签条横向滚动，另提供“Open Tabs (N)”菜单，枚举当前项目所有已打开请求/文档，可定位切换、单独关闭，并提供关闭当前/其他/全部。关闭不删除接口文件；无标签时回到可用空态，左侧树仍可操作。
  - 关闭脏标签必须经 Save / Discard / Cancel；Save 冲突或失败不关闭。批量关闭逐项决策，取消后未决定内容不丢。关闭发送中的请求会取消其 context，异步回调只更新其自身标签；关闭不在活动位的前序项时保持当前标签身份，重复打开同一请求只激活已有标签。
- 环境管理：工作区顶栏 Env 选择旁提供“New Env”“Edit Env”两个可发现入口。新建/编辑使用 MyGo `ui.Modal` 原生面板：环境 ID（新建可输入，编辑只读）、逐行 Key/Value 变量表格（增删行；重复 Key、填了 value 未填 Key 报错；纯空白行忽略；value 原样保留空串、内部/有效空格、URL、`:`、`=`、`{{variable}}`、`{{secret.name}}`）、独立的密钥名称声明列表（仅声明名称，不读取/回填/打印真实密钥值）。选择 `(none)` 时编辑禁用并提示原因，新建始终可用；没有环境的项目可从零创建。保存经 Core `NewEnvironment`/`SaveEnvironment` 复用 `SaveChecked`（新建要求目标文件不存在、编辑按读取基线做冲突检测），成功后即时更新该项目的 `Environments`/`EnvOrder` 与下拉（新建自动选中、编辑保留当前选择），不重新 `openProject`，不丢失标签、脏编辑、响应或表单草稿，也不修改其他项目；取消不写盘，脏草稿关闭需确认放弃，保存失败保留输入与错误。每个已加载环境记录真实相对路径与基线摘要，支持 `.yml` 及文件名≠环境 id，路径穿越/符号链接逃逸由 Store 拒绝。
- 请求编辑：方法选择、URL、超时、Params/Headers、Body（JSON/Text/XML）、Auth（none/bearer/basic）。
  - Params/Headers 为结构化逐行 Key/Value 表格：Enabled 勾选、可编辑 Key、Value、删除，固定列标题、独立滚动与“Add row”。每行有稳定 UI 标识，删除中间行不串行。Key 输入框为可编辑的自动补全框（MyGo 原生 `Autocomplete`）：可按输入过滤、上下键选择、Enter 确认、Escape 关闭，且允许任意自定义输入；Headers 与 Query 使用互不混用的建议集合，Content-Type/Accept 的 Value 提供媒体类型建议（仍可自由输入）。
  - 结构化行状态直接映射 `core.KV`：有序往返保留重复键、空 value、含 `:`/`=`/有效空格的值以及 `{{variable}}`/`{{secret.name}}`；已保存的禁用行打开后仍可见并保持禁用；纯空白行在保存/发送时被丢弃，填了 value 却漏 key 的不完整行就近提示并在保存/发送时报错。Query value 不按 `&`/`=` 切分，Header value 不按 `:` 切分。
- 发送/取消（后台 goroutine + `Window.Update`），响应区显示状态码/协议、耗时、大小、发送中/错误/取消状态。执行回调始终更新发起请求的项目的标签，切换项目后不会串到其他项目。
  - Body / Headers 分段切换，默认 Body。Body 编辑器只显示响应正文；Pretty/Raw 仅作用于正文，Pretty 复用 `ExecResult.Pretty` 的缩进 JSON（原生编辑器启用 JSON 高亮），Raw 保留原始正文，均不拼入 HTTP 头或状态行。
  - Headers 以只读 Key/Value 表格展示并保留重复头（不转成会丢重复的 map），可滚动、可选中复制；Authorization/Set-Cookie 等敏感头保持脱敏（`***`），切换视图不泄露。
  - 空正文、非 JSON、非法 JSON（回退原文）、请求错误/取消、32 MB 截断均有合理表现；截断提示在正文之外展示，不写入 JSON 正文。正文/头编辑器缓存按响应版本与 Pretty/Raw 状态失效，切换不出现旧内容、不每帧重建或重复解析。
- Markdown 编辑/原生预览/分栏，文档保存。
- 保存请求与文档带冲突检测；脏标记。

### 示例

- `examples/sample-project/`：可运行的最小项目（项目、环境、鉴权、请求、Markdown）。
- `examples/demo-server/`：本地 HTTP 演示服务（供桌面手动联调）。

## 2. 构建与运行

```bash
# 构建与测试
go build ./...
go test -race ./...
go vet ./...

# 桌面应用（唯一入口）
go build -o bin/gorequest-desktop ./cmd/gorequest-desktop
./bin/gorequest-desktop -project examples/sample-project

# 本地演示服务（可选，供桌面手动联调）
go run ./examples/demo-server -addr 127.0.0.1:4010
```

密钥通过桌面本地凭据后端或环境变量 `GOREQUEST_SECRET_<NAME>` 注入；项目文件只保存 `{{secret.name}}` 引用。**不提供产品 CLI。**

## 3. 验证结果

在本机（darwin/arm64，Go 1.27.3）执行并通过：

- `go build ./...`：成功（含 Desktop 原生 UI）。
- `go vet ./...`：无报告。
- `go test -race ./...`：全部通过（core 覆盖率约 56%）。新增 `internal/desktop` 测试覆盖：配置持久化与损坏容错、最近项目去重与上限、路径规范化、打开失败不污染状态、重复打开去重、项目切换保留标签/未保存编辑/环境选择、无效路径点击回退选中、跨重启恢复列表；并用 MyGo `ui.NewTester` 无窗口跑真实视图，验证空态、打开项目、设置面板开关与窄窗口（760×560）布局不崩溃。
- 原生 UI 技术验证：完整桌面程序构建后启动，窗口创建并持续运行（本轮由外部终止），确认窗口与事件循环正常、无 WebView 主界面路线可行。真实窗口中的点击交互（打开两个项目、切换、设置往返等）未做人工操作验证，相应逻辑改由上面的无窗口测试覆盖。
- 请求表单 / 响应展示改造：新增 `internal/desktop/request_form.go`、`response_view.go` 及逻辑测试（`request_form_test.go`、`response_view_test.go`）。覆盖：响应正文不混入响应头元数据、Pretty/Raw 正文分离、重复头保留与 Authorization/Set-Cookie 脱敏、空/非 JSON/非法 JSON 回退、截断提示在正文之外；表单与 `core.KV` 的有序往返（重复键/空 value/含 `:`/`=`/空格/`{{var}}`/`{{secret.x}}`）、禁用行保留、空白行丢弃、漏 Key 报错、建议集合分离与筛选、删除中间行标识稳定。`go build ./...`、`go vet ./...`、`go test -race ./...` 均通过。
- `examples/demo-server` 可作为本地服务供桌面手动联调；core 的 HTTP 行为已由 `httptest` 覆盖。
- 多分支集成：环境编辑、文件夹树与标签管理均归属独立项目窗口，共享应用级配置；无窗口测试覆盖欢迎窗口/恢复规则、环境编辑、文件夹/标签操作以及窗口关闭保护。新增集成测试验证多窗口隔离、文件夹中的未保存接口不受环境保存影响、关闭最后一个标签后的空态，以及环境草稿在项目窗口关闭时的保存/放弃/取消和校验失败保护。合并结果通过 `go build ./...`、`go test -race ./...`、`go vet ./...`；真实窗口交互尚未人工验收。
- 环境管理（新建/编辑当前环境）：新增 `internal/core/environment.go`、`internal/core/environment_test.go`、`internal/desktop/environment_editor.go`、`internal/desktop/environment_editor_test.go`。Core 用真实临时文件覆盖：新建与编辑往返、空值及模板保留、重复 ID 与目标文件已存在拒绝（不覆盖）、真实 `.yml` 路径且文件名≠id、连续保存、外部修改/删除冲突、非法 ID 与非法变量 Key、失败不污染内存，以及 `ResolveVars`/`BuildPlan` 在保存后使用新环境值。Desktop 用 `ui.NewTester` 与状态测试覆盖：无环境时新建可用而 `(none)` 不可编辑、编辑载入实际变量与密钥声明、保存刷新与自动选择、校验失败保留输入、取消/放弃不写盘、项目隔离、既有脏请求标签不丢失。`go build ./...`、`go vet ./...`、`go test -race ./...` 均通过。**限制**：真实窗口中的鼠标交互（新建、编辑、取消、切换后发送）未做人工操作验证（本环境无法人工点击），相应逻辑由上述无窗口测试覆盖，不虚报为人工验收通过。
- 接口文件夹与标签管理（本轮）：`internal/core` 新增 `folders.go` 及 `folders_test.go`，覆盖空/嵌套文件夹重开、根目录与指定目录新建请求、重复/非法名称与路径穿越、移动成功保持 ID、目标冲突不覆盖、移动失败不损坏源文件、外部修改冲突、集合变量即时继承、无 `collection.yaml` 历史目录显示、树与索引同步；并修正 `Store.resolve` 使尚不存在的叶子目录在符号链接根下（如 macOS `/var`）也能安全创建。`internal/desktop` 新增 `tab_actions.go`、`tab_bar.go`、`collection_tree.go`、`forms.go` 及 `tab_actions_test.go`、`collection_tree_ui_test.go`，覆盖重复打开复用标签、关闭首/中/末与非活动项、关闭当前/其他/全部与空态、脏内容 Save/Discard/Cancel、保存冲突不关闭、批量取消保留未决定内容、关闭发送中标签取消 context、项目隔离、移动到文件夹保持标签与 ID；并用 `ui.NewTester` 驱动真实视图验证建文件夹→在其内新建接口→展开/折叠、标签关闭按钮、“Open Tabs”菜单切换/关闭、移动弹窗、脏关闭弹窗与窄窗口。`go build ./...`、`go vet ./...`、`go test -race ./...` 均通过。真实窗口中的鼠标交互仍未做人工操作验收。
- 界面语言（中文化，本轮）：`internal/desktop` 新增 `i18n.go` 集中翻译表与 `i18n_test.go`。覆盖：翻译表逐字段完整（反射校验简中/英文两种目录均无空字段）、中文目录确为真实翻译而非英文拷贝；默认语言为简体中文、`parseLanguage` 归一化（`zh`/`zh-CN`/`en`/`en-US`/`English` 及未知值回退）、语言标签往返；配置语言默认值、持久化到 `config.json` 的稳定令牌、以及旧配置（无 `language` 字段）或未知值的向后兼容回退；用 `ui.NewTester` 以简体中文渲染真实欢迎/工作区/设置视图并断言显示中文、不显示英文控件；驱动设置面板真实语言 Select 从 English 切换到简体中文且下一帧即时生效并持久化；验证多项目窗口共享同一配置、语言切换同时作用于所有窗口；并验证切换语言不丢失脏标签、请求条目指针与环境草稿。既有英文文案测试通过测试构造器显式置为英文，行为断言未被削弱。`go build ./...`、`go vet ./...`、`go test -race ./...` 均通过。**限制**：真实窗口中的鼠标交互（打开设置、点击语言下拉）未做人工操作验收，由上述无窗口 `ui.NewTester` 测试覆盖；`examples/**` 由另一并行工作负责，本次未改动。

## 4. B01 / B03 / B05 / B09 并行交付集成（2026-11-06）

四个交付分支已合并，并补齐公共入口；本节为当前状态，之前各轮描述与交付报告中的“尚未接线”是交付时的历史状态。详见[本轮集成记录](task-results/integration-2026-11-06.md)。

- **文件刷新与保存保护（B01）**：真实项目窗口打开/关闭自动启动/停止有界轮询监听，外部更改经所属窗口 UI 队列刷新；脏请求/文档进入三版本冲突处理。顶栏、标签关闭/移动与退出保存接入同步保存；请求与环境编辑使用注释/字段保留写回。环境草稿单独持有打开时的路径/摘要，后台刷新不能推进其保存基线，外部修改后保存拒绝覆盖并保留草稿。普通项目加载启用有界读取、YAML AST 审计及扩展字段支持。
- **完整 HTTP Body（B03）**：自定义方法、urlencoded、form-data/multipart、Binary、项目相对文件及显式本机映射；原始 Query 编辑与编码预览。发送使用带文件边界/取消/上传上限的构建路径，同时复用 B05 的敏感值追踪；现有参数拖拽、键盘流转、URL 变量来源与点击补变量入口保留。
- **基础鉴权与凭据（B05）**：继承/none/ref/内联的编辑保存语义与 API Key 三位置可用；普通加载与外部刷新均更新文件夹鉴权。系统凭据适配按项目 ID/本地克隆路径隔离，显式注入和环境变量仍可使用，错误与历史 URL 接入统一脱敏。**仍缺**可复用方案管理、文件夹鉴权编辑、钥匙串录入 UI、设备目标策略配置/生产操作确认，以及重定向传输接线；不能将整张 B05 卡勾为完成。
- **文档工作台（B09）**：大纲、项目内全文搜索/定位、相对链接导航、本地图片/附件导入、缺失链接诊断及 Markdown 兼容矩阵已接入现有文档页；B01 刷新后新文档可打开。打开不自动下载远程图片、执行 HTML 或启动浏览器。Mermaid/派生接口卡片/整套离线导出仍归 C03。
- **验证与限制**：本机 darwin/arm64、Go 1.27.3 的 `go build ./...`、`go vet ./...`、`go test -race ./...`，以及新增跨交付集成用例通过。覆盖鉴权 ref 修改后同步保存、带 Secret 的复杂 Body 实发、外部刷新后的文件夹鉴权/新文档、窗口生命周期监听回收、环境草稿与磁盘双方保留；真实窗口人工交互及 Windows/Linux 实机尚未验收。Core 文档工具目前直接使用 MyGo 的纯 Go Markdown parser 子包（没有 GUI/窗口/平台传递依赖），严格移除全部 MyGo 包路径依赖仍待 R01 评审处理。

## 4.1 第二批基础工作台集成（2026-11-06）

B02/B04/B06/B07/B08 已进入本轮集成分支，公共入口与组合回归已补齐，主分支快进后生效。详见 [第二批集成记录](task-results/integration-foundation-2026-11-06.md)。旧交付 patch 仅作为历史接线说明，不应重复套用。

- **B02 工作区**：新建项目向导、应用本地全局工作区、请求跨工作区复制/移动及预览、全文搜索/面包屑、最近项目管理、编辑器/自动保存偏好。互转在应用时再次保护脏缓冲与内联凭据，并以最新保存内容更新目标内存。全局目录和偏好不写入共享项目。
- **B06 历史**：脱敏请求/响应快照、结果/时间/项目筛选、保留期限/条数/字节限额、详情/删除/清除/恢复，默认不保存正文；历史文件在应用本地目录。全部项目视图只读合并，不批量清理其他项目；跨进程多实例写入仍需后续协调。
- **B07 Git**：独立 Git 服务与原生状态/Diff/选择提交/Pull/Push 面板；隔离索引防止夹带用户暂存内容，显式操作禁用仓库 hook，远程操作需用户触发。临时本地 bare 仓库验证通过；真实远程凭据与三平台窗口尚未验收，未实现分支/冲突解决 UI。
- **B08 互操作**：cURL、Postman Collection/Environment、原生便携包的预览/确认/撤销与脱敏导出；脚本不执行，OpenAPI 明确转交 A03。导入和撤销保护受影响的脏/发送中缓冲，撤销预检磁盘摘要；附件使用受摘要保护的原子写入/删除，拒绝覆盖预览后出现的新文件及删除后续编辑。
- **B04 网络/响应**：阶段超时、重定向、HTTP/SOCKS5 代理、CA/mTLS 本机槽位映射、隔离内存 Cookie Jar、JSON 树、二进制检视/保存、传输/解压双口径及阶段 Trace；请求设置面板和主发送路径已接线。网络新增 URL/跳转/Cookie/代理元数据纳入统一脱敏并深拷贝，避免导出暴露会话数据。生产策略需要确认时当前会拒绝发送，交互确认流程尚缺；系统证书/代理和保存对话框三平台实机待验收。
- **验证边界**：构建、静态检查和 race 全仓自动化，以及设置组合/Git 导航/导入撤销/跨工作区最新内容/历史与 Git 可见性回归；真实窗口、系统保存对话框及 Windows/Linux 实机未验收。B04 网络响应已接入发送路径，新增实发用例覆盖 Cookie Jar 与本地历史共存。

## 4.2 全分支集成（2026-11-06）

11 条功能/UI 交付分支已合入 main，公共接线与必要跨卡修复完成。详见 [最终集成报告](task-results/integration-all-final-2026-11-06.md) 与 [账本 §14.1](parallel-work-plan.md)。

- **R01 / A01 / A03 / A04 / B05-UI / UI01–UI06**：Runner Core（纯 Go 引擎，无桌面 UI）、OpenAPI 3.1/3.2 导入导出与 JSON Schema 校验、OAuth 2.0/OIDC（PKCE、client credentials、device、refresh、JWKS、隔离令牌存储）、可复用方案/文件夹鉴权/凭据管理/生产操作确认 UI，以及标签滚动、手型指针、响应工具栏、窗口拖拽、品牌位置、Markdown 阅读偏好六项 UI 修复，均已接入应用公共入口。
- **鉴权**：请求 Auth 页现有 `oauth2`/`oidc` 一等内联模式（随请求保存、发送时注入令牌）；复用 ref/继承的 OAuth 方案以只读检视呈现，编辑须走身份管理方案编辑器，避免"仅改内存、保存请求不保存方案"的假保存。B05 方案编辑器对 oauth2/oidc 方案只读显示，编辑保存不会静默转成 bearer 丢失 OAuth 配置。
- **生产确认**：设备本地策略对生产环境的变更请求要求精确一次确认；确认只授权首跳，重定向不沿用。自动化测试用本地 `httptest` 验证真实发送，无公网依赖。
- **UI 组合**：UI04 拖拽与 UI05 品牌安全带、UI06 设置组/跨窗口刷新、UI02 手型与各分支新布局已组合；带 `ui04_integration` 标签的组合门禁通过。
- **验证边界**：`go build ./...`、`go vet ./...`、`go test -race ./...`、`-tags ui04_integration` 组合专项及跨卡回归均通过。**A01 Runner Core 与 A03 Schema 端口未做跨包 adapter 联合接线**，不宣称 Runner/Schema 联合验收或完整 Runner 桌面 UI（A02 未开发）；真实窗口/macOS 拖动、系统钥匙串/浏览器真实 OAuth、原生文件对话框及 Windows/Linux 三平台实机未人工验收。

## 4.3 A02-phase1 / FIX06 / FIX07 代码合并（2026-11-07）

A02第一阶段已合并并接入项目菜单/模态：离线Schema adapter/预检、保存快照集合/Suite Runner、取消/结果及JSON/JUnit导出。FIX06紧凑设置高度与FIX07发送按钮hover/pressed反馈同时合并。详见任务账本§18及各自交付报告。

**验证边界**：按用户本轮明确要求，没有运行构建、vet或测试；分支交付者已有验证记录不等于合并后组合通过，当前状态为代码集成、组合与人工验收待补。完整A02的可视化断言/提取编辑、Suite/数据编辑等仍缺；Schema支持范围、OAuth/上传限制以A02-phase1报告为准。

## 4.4 FIX08/FIX09 与 Mock/性能诊断首阶段（2026-11-07）

代码已合并：FIX08请求超时卡片/生效来源/无效输入反馈及URL区域快捷入口；FIX09环境密钥名称旁设置/更新本机秘密值、绑定状态与复用系统凭据管理，声明名与真实值仍分离。

C01首阶段新增确定性HTTP Mock引擎、场景/显式启停/有界脱敏记录、Schema子集生成与受控Suite生命周期；C02首阶段新增受控低并发采样、逐跳观察/独立样本数/nearest-rank分位数、门禁、基线比较与JSON/CSV导出。两者项目菜单和模态已接线。实现范围/边界见C01-phase1/C02-phase1报告及任务账本§20。

**未验证**：本轮按用户先不执行测试约束，没有运行构建、vet或测试；尤其C01/C02交付也未执行这些检查，当前仅为代码集成，不能宣称可运行/正式验收通过。真实窗口/系统凭据/三平台仍待验收。完整C01/C02主卡不勾。

## 4.5 编译修复与用户Logo（2026-11-07）

FIX10与BRAND01已合并：Mock复选框参数顺序与性能诊断相关编译错误已修复；用户原始Logo已嵌入应用，接入运行时Dock/窗口图标、欢迎页、README，并提供icns资源和最小未签名macOS.app生成脚本。原图与嵌入副本哈希相同，源图保留透明边界与设计。

组合 `go build ./...` 实际通过；未运行测试套件或真实窗口/图标/打包应用，真实Dock/Finder及Windows/Linux仍待验收。§4.4中的“未构建”是当轮历史状态，本轮已消除已发现编译阻塞，不据此宣称Mock/性能功能验证完成。详见账本§23及FIX10/BRAND01报告。

## 4.6 五条并行增量集成（2026-11-07）

已合并A02断言/提取结构化编辑、C01 Mock规则/场景编辑、C03稳定请求引用派生文档与离线Markdown/HTML导出、C04 cURL/Go/Python/JS/TS Snippet、P01共享有界流与WebSocket手工会话。文档/菜单/模态公共接线已应用；P01新增固定依赖gorilla/websocket v1.5.3。各阶段边界和提交见任务账本§25及五份交付报告。

本轮用户明确要求先不跑测试，未执行构建/vet/测试或真实应用/网络验收；只做格式/语法解析、diff和接线静态核对，不能宣称编译通过或正式版完成。Suite完整编排、复杂Mock Schema、Mermaid渲染、SDK/Proto生成、WebSocket完整Runner调度及各交付报告列出的限制仍后续。

## 5. 尚未实现与未验证（2026-12-29 校正）

以下按当前源码核对。此前分段中“未接线/未支持”的描述属于当时状态，不再作为当前缺口；已实现项不重复列在缺失清单。

已实现、不再列为缺失：

- GraphQL Subscription、SDL Explorer 与 Introspection：`internal/desktop/graphql_subscription.go`、`internal/desktop/graphql_schema_ui.go`；订阅按 [F02 契约](contracts/F02-protocols.md) 不进入 Runner。
- 有界 WebSocket 脚本与 Runner 接线：`internal/protocolrun`、`internal/protocolrun/runneradapter`，桌面 `internal/desktop/runner_snapshot.go` 使用该适配器。
- Mermaid flowchart/sequence 子集：`internal/diagram`、`internal/desktop/doc_diagram.go`，范围见 [F03 契约](contracts/F03-mermaid-subset.md)。
- TypeScript HTTP SDK：`internal/sdkgen` 的 `LanguageTypeScript`，范围见 [F04 支持矩阵](contracts/F04-sdk-support-matrix.md)。
- Runner 结果分页与筛选：`runner.QueryResult`（`internal/runner/resultview.go`），桌面入口 `internal/desktop/runner_ui.go`。

仍缺或未验证：

- gRPC 四种模式：`go.mod` 与 `internal/` 均无实现或依赖，AC-12 保持计划。
- Python SDK：生成器只支持 Go 与 TypeScript；Python 目前只有请求 Snippet。
- Suite 数据源：支持 none/CSV/JSON 文本配置、行数与字节上限及脱敏预览；逐单元格编辑未实现（N02 保留边界）。
- 文件夹与请求顺序：按相对路径排序，可拖入文件夹，但不能拖动排序或保存自定义顺序。
- Git：可显示当前分支、状态/Diff、选择性提交与 Pull/Push；分支切换、提交历史浏览与冲突解决 UI 未实现。
- 实机验收：真实窗口、输入法、系统凭据与浏览器 OAuth、系统证书/代理、原生保存对话框、三平台与 Helper 批准/撤销。
- 抓包与打包：实机缺口见[发布验收矩阵](gr65-release-matrix.md)的签名与抓包矩阵；Windows 公开发行包只保证本机代理。
- 字节级原始排版保真与全部实体的统一保真保存仍需完善；请求/环境的注释保留及基础鉴权 ref/继承往返已补齐。
- 基线测试：上一轮记录 1857 通过、21 失败、1 跳过，其中 20 个可复现；本轮未复跑，不判定原因，也不宣称修复。

上述限制在进入 Beta/1.0 前按[路线图](roadmap.md)与[设计决策](decisions.md)的待决策项处理，不因本文存在而改变其计划状态。

## 6. 代码结构

```text
cmd/gorequest-desktop/  MyGo 原生 UI 入口（唯一产品入口）
internal/core/          模型、存储、变量、鉴权、执行、校验（纯 Go）
internal/platform/      环境变量密钥等 OS 适配
internal/desktop/       原生 UI 视图与交互状态（仅依赖 core）
examples/sample-project 可运行示例项目
examples/demo-server    本地演示 HTTP 服务
```
