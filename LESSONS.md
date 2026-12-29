# 错误与教训记录

写入与派工规则见 [AGENTS.md](AGENTS.md)。

条目结构由 `go test ./internal/doccheck` 校验，失败信息即模板。Seen 只计有证据的独立事件，补文档、重复测试或重复提醒不增次数；日期按实际发生或反馈日填写，无法确认标待核实；未定位的引入/修复写待定位/未修复，不编造哈希，不以文档提交冒充功能修复。

**隐藏 Markdown 标记后，还必须保持编辑态的视觉和代码操作体验。**
- `a97da79`（M01）代码块只保留围栏内容与等宽字体，仍使用通用 rich input，缺少预览容器、语言栏、高亮和代码缩进；用户反馈代码块体验没有提升。详见 `docs/task-results/M02-code-block-editing.md`。
- 修复 commit：`b3b7ea5`。
- Done right: 原生代码编辑器与闲置态共用容器、主题和 lexer；实际聚焦后验证高亮、Enter/Tab、复制、滚动、保存与撤销，不能只检查标记消失或失焦预览。
- Seen 1× (2026-11-09).

**编辑与渲染必须按同一语义处理软换行，并共用真实排版度量。**
- `a97da79`（M01）新增的 rich input 按源码逐行 Shape，普通 softbreak 变成硬换行；M03 真实入口复现 README 点击后标题下移19.5 DIP，纯文本与富文本 inset 差异也会造成位移。详见 `docs/task-results/M03-stable-document-layout.md`。
- 修复 commit：`2222d88`。
- Done right: 按 AST 区分 softbreak/hardbreak，保留 source↔visible 映射，idle/active 共用原生排版；逐帧检查行末、baseline、文字起点、后续组件Y和滚动锚点，覆盖临界宽度/CJK/CRLF/字号变化；聚焦不改源码、Dirty或Undo。
- Seen 1× (2026-11-09).

**撤销和重做必须恢复对应事务的光标与定向选区，不能重置或猜测位置。**
- `e02b918` 引入的 docBlockUndo 在恢复文本后无条件 `Select(0,0)`；M04 用户反馈段落中间删除一字后Ctrl/Cmd+Z光标跳段首，保留编辑后的cursor也不能代表删除前位置。引入行已用 git blame 核实，详见 `docs/task-results/M04-undo-caret.md`。
- 修复 commit：`4783c7f`；原生IME确认回归加强：`7a17822`。
- Done right: canonical事务前后记录定向Anchor/Head，undo/redo按目标块映射到可见位置；同时断言正文、源/UTF-16选区和逐帧caret，覆盖Delete/Backspace、反向选区、softbreak、跨块和IME。元数据有界，未知事务明确回退，不另建正文历史。
- Seen 1× (2026-11-09).

**代理必须完成自己能执行的验收，并明确区分自动化、真实窗口和实机输入法证据。**
- 用户在2026-11-10询问“验收是你去还是我去手动验证”，指出长期登记待实机验收而未继续闭环的责任问题；关联账本§47–50，未定位单一引入commit。后果是验证负担留给用户，自动化未覆盖的真实交互问题持续暴露。
- 修复 commit：责任和派工约定记录于 `08eb3d6`、`33c0338`；完整实机验收仍未完成，这些文档提交不代表验收通过。
- Done right: 主代理负责用例、可执行端到端/真实窗口、故障回归与证据；用户仅协助无法访问的平台或真实候选窗。逐项标明已实现/自动验证/实机验证/未验证，headless注入和PNG不得冒充真实IME，agent done不得替代验收。
- Seen 1× (2026-11-10).

**判断当前缺口前，必须核对主线代码和最新集成证据，不能照搬历史交付限制。**
- 正式版差距复核发现旧来源报告仍写“未接线/未执行测试”，而 `545d91f` 等后续主线集成已经完成相应入口与验证；这是新旧状态并存的文档问题，未定位单一引入commit。直接照搬会误报缺口、重复派工或恢复旧实现。
- 修复 commit：`545d91f`、`a1c06ae` 的集成状态记录提供当前证据；`33c0338` 记录复核规则。旧报告保留为历史，不代表所有状态文档已完成统一更新。
- Done right: 先查HEAD、生产入口、最新集成报告和账本，明确区分来源时状态与当前状态；合并记录保留双方证据并追加新状态，不单边取旧记录、不丢弃另一方记录。
- Seen 1× (2026-11-10).

**行/步骤并发共享的可变状态必须在锁内读写，新增的并发入口要单独跑 `-race` 验证。**
- F01 第二阶段（`e3ba1c4` 之后的未提交改动）新增 OAuth `ApplyAuth` 成功后向 `Runner.knownSecrets` 追加令牌值，同时 `buildAttemptPlan`/`dataset.go` 在其他行 goroutine 中读同一底层数组；普通 `go test` 全绿，只有 `go test -race ./internal/desktop -run TestRunnerOAuth` 报 data race。若只跑默认测试就会把真实并发缺陷当成通过交付。
- 修复 commit：`568285c`（`internal/runner/prepare.go` 增加 `secretsMu sync.Mutex` 与 `rememberSecrets`/`knownSecretSnapshot`，`runner.go`、`schema_adapter_report.go` 全部改走这两个入口）。
- Done right: 先列出哪些字段会被 row/step goroutine 并发访问，读路径返回快照副本、写路径统一走加锁方法，不在持锁期间做注册/校验等重活；新增任何并发路径后至少对该包跑一次 `-race`，而不是只跑全量默认测试。
- Seen 1× (2026-11-10).

**headless UI 断言不能依赖固定高度内层滚动区里行的几何位置。**
- F01 第二阶段 `TestRunnerResultViewRendersInLightAndDarkThemes` 用 `tt.Find("step-039")` 断言结果行可见，返回 `{X:0 Y:0 W:0 H:0}`；换成 `step-000` 同样为零，说明结果行位于 180px `ui.Scroll` 内时 `Find` 不返回可命中的几何。最初据此判断“最后一行未渲染”是错误结论，白改了一轮。 2026-12-29 GR65-menu `TestGR62NProjectMenuGroupsKeepEveryEntry` 直接 `tt.Click` 声明式菜单末项，而 420 高的 `newHeaderTester` 让绘制菜单在触发按钮下方按窗口余量截断并自行滚动，目标行在视口外；同轮核实 `HasText` 是子串匹配，对滚出视口的行仍返回 true，不能证明菜单项可见可点（本轮只编译未运行，依据为 MyGo v0.7.4 `popovermenu.go` 的 `flagScrollY`/`roomAlong` 与 `runtime.go` 在 commit 时仍记录被裁剪 label 的源码）。 GR65-table 核对 57d4348 的 TestGR64TwoTablesIsolatedAndHorizontalScrollAligned 时发现，从左端滚动 -160 会被 MyGo scrollBy 夹到 0，第三列拖柄在视口外，Find 仍可返回裁剪后的空矩形。
- 修复 commit：`568285c`（测试改为对分页 chrome 断言几何，对行内容用 `tt.HasText`）；2026-12-29 GR65-menu 在 `gr62n_test.go` 改为真实滚轮滚动并逐一要求可见矩形，随本轮提交（合入 `89b3b08`）。 GR65-table 合入 `b4b2915`。
- Done right: 只对模态窗口内直接布局的控件断言 X/Y/W/H 与窗口边界；滚动区内容用 `HasText`/内容断言，并单独覆盖滚动可用性。断言失败时先区分“元素不存在”“元素存在但不在视口”“元素在滚动容器内”，再改实现或测试。 菜单项同理：MyGo 的绘制菜单在窗口余量不足时自行滚动（`flagScrollY` + `roomAlong`），必须先把目标滚入视口再点击；`HasText` 是子串匹配，对滚出视口的行仍为 true，不能当作可见证据（2026-12-29 GR65-menu）。 使用正向位移，先比较滚动前后同列坐标，并断言完整列宽和拖柄宽度，再比较中线与边框。
- Seen 3× (2026-11-10, 2026-12-29, 2026-12-29).

**局部编辑必须确认没有顺带删掉相邻分支，编辑后立即跑该包测试与格式检查。**
- F01 开发中一次对 `classifyRunKind` 的局部替换误删了 `timeout` 分支，同一轮还出现过 Edit 遗留多余 tab；两者都由随后的编译/测试暴露，但如果只做格式化提交就会带出行为回退。 2026-12-29 GR65-menu 重写 `responseView` 工具行注释时连续局部替换留下自相矛盾的残句（既称格式组位于行尾、又称终端组，并以“Below it: a send”断句），重新读取该区间后才发现。
- 修复 commit：当场恢复，未进入任何提交（无独立修复 commit）。 2026-12-29 GR65-menu 在提交前重读该文件并统一为一个终端组说明，未进入历史提交（合入 `89b3b08`）。
- Done right: 编辑前把待改函数完整读一遍，替换片段只覆盖目标分支；编辑后先 `gofmt -l` 与 `go build ./...`/该包测试，再继续下一处；提交前 `git diff` 逐 hunk 复核，确认没有删除无关分支。
- Seen 3× (2026-11-10, 2026-11-10, 2026-12-29).

**改公共内部函数签名时，先枚举全部调用点并确认归属，测试调用点与生产调用点一起改。**
- F01 第二阶段给 `prepareDesktopRunner` 增加 `desktopRunnerOptions` 参数；若不先枚举，`runner_test.go`/`runner_integration_test.go` 会编译失败，或误改到其他路文件。实际三处调用点（1 生产 + 2 测试）都在本卡文件内，无需 integration patch。 2026-12-13 GR58 给 `stackUDP.relay` 增加 `onBytes` 参数前未枚举测试调用点，导致 `internal/capture/stack_loopback_test.go:200` 编译失败。
- 修复 commit：`568285c`（调用点同步更新）。 GR58 当场改为在 `stackUDP` 结构体上持有 `onBytes` 字段并保持 `u.relay` 原签名，未进入历史提交。
- Done right: 改签名前 `grep -rn` 全仓枚举调用点，能用结构体字段扩展时优先保持内部方法签名不变；跨卡公共文件只出 `integration.patch`，不直接改；改完 `go build ./...` + `go vet ./...` + 相关包测试，并在报告中写明“仅本卡内接线，无公共 patch”。
- Seen 2× (2026-11-10, 2026-12-13).

**界面测试的“有像素/尺寸在范围内”断言通过，不等于画面正确；必须实际查看渲染图。**
- F03 首次实现的原生 diagram 卡片只断言“ink 像素 > 0、宽度不超过窗口”，全部通过，但实际渲染 PNG 是全宽卡片、图形缩在左上、大片空白。仅靠计数断言无法发现，查看截图后才定位；相关证据 `docs/task-results/f03-visuals/`。引入于本卡实现期间的工作区，未单独提交，故无独立引入 commit。
- 修复 commit：`8cf6a911`（本卡首个提交，含比例断言与 8 张 PNG）。
- Done right: 除计数外增加 ink 包围盒与卡片尺寸的比例断言（`inkBounds` 要求图形占卡片 70% 以上、卡片不超过窗口 60%），并实际打开 PNG 目视核对亮/暗、两档字号、窄宽窗口各一张。
- Seen 1× (2026-11-10).

**跨卡公共文件的改动只交 patch 时，依赖它的测试必须在未应用 patch 时显式 skip，并给出可执行的补丁路径。**
- F03 的 diagram 画布/预览测试依赖 `doc_live.go`/`documentation.go` 的公共 hook；若直接 `t.Fatal` 会让本卡在干净基线上红，若静默通过又会掩盖未接线。未定位单一引入 commit，属于新卡实现中的设计问题，未单独提交；证据见 `internal/desktop/doc_diagram_test.go` 的 `docDiagramWired` 门控与 skip 文本。
- 修复 commit：`8cf6a911`（本卡首个提交，门控随实现一并交付）。
- Done right: 用原子标志在安装 hook 时置位，测试在渲染两帧后检查该标志并以 “requires docs/task-results/F03-integration.patch (public … hooks)” 跳过；同时保留不依赖接线、始终运行的 painter/布局断言，避免整包测试在无 patch 时全空。
- Seen 1× (2026-11-10).

**契约、报告和产品故事板中的实现描述，必须逐条对照真实代码核对，不能按设计意图或常见布局书写。**
- F03 首版 `docs/contracts/F03-mermaid-subset.md` §7 写了并不存在的 `mermaid-error`/`mermaid-rendered` 诊断 kind 和 `doc_code.go` 改动，实际实现复用 `core.DiagMermaid` 且改动的是另外 7 个文件；照此交付会让集成人按错误文件接线。引入于本卡实现期间的工作区，未单独提交。 2026-11-11 Flova 产品故事板首稿将请求/响应臆写为左右分栏；审核 `internal/desktop/workspace.go` 后确认实际为上下分栏，已在媒体制作前发现。该错误位于在线策划稿，无引入 commit。 2026-12-29 GR65-docs 初稿凭设计印象写发布说明：README 把 Windows TUN 前置概括为“受信签名版本”，未反映 GR60 每次构建生成临时 Ed25519 密钥对只签桌面与 Helper 的配对路径；macOS Helper 批准也未区分 13+ 用户批准与 12 管理员预部署。对照 `docs/gr55-macos-packaging.md`、`docs/gr53-acceptance.md` §10 与 `internal/winpair/pair.go` 后改正，未进入提交（哈希见 result.txt）。
- 修复 commit：`8cf6a911`（本卡首个提交，契约 §7 已改为 `DiagMermaid` + 真实 7 个文件）。 2026-11-11 布局描述已在同一 Flova 项目的故事板第 2 版中修正，无产品代码修复 commit。
- Done right: 写完契约后用 `git diff --name-only` 与 `grep` 逐项核对 kind 常量、文件路径和行号换算代码，并在报告里列出 patch 的 7 个文件与行号语义（围栏起始行 + 图内行号）。 软件宣传先核对实际布局，缺少截图时标注待执行代理采集，再读回在线文档复核，不能把策划模型的描述当作界面事实。
- Seen 3× (2026-11-10, 2026-11-11, 2026-12-29).

**围栏内代码的诊断行号必须换算到文档坐标，且不能假设闭合围栏一定存在。**
- F03 在 docgen 与 core 诊断里直接使用图内行号会指向错误行；同时项目解析器的 fenced block 可能止于最后一行内容，闭合围栏可省略，按“最后一行一定是围栏”处理会吃掉真实源码行。引入于本卡实现期间的工作区，未单独提交。
- 修复 commit：`8cf6a911`（本卡首个提交，docgen 与 core patch 均换算文档坐标）。
- Done right: 用 `1 + strings.Count(src[:b.Start], "\n")`（core 用 `lineColumnAt`）加图内行号得到文档行；剥离围栏时仅在最后一行确以 ``` 或 ~~~ 开头时删除，并用真实文档样例断言 `line 22:3` 这类跨围栏行号。
- Seen 1× (2026-11-10).

**通过 `Project.Store` 直接写入文档后，必须重新打开项目再做导出预览，否则新文档不在内存索引里，容易误判为导出缺陷。**
- F03 生成离线导出工件时先 `WriteAtomic` 再 `PreviewExport`，结果输出缺少新文档，一度怀疑导出代码；实际是项目内存状态未刷新。引入与修复都在临时验收脚本内，未进仓库，无功能提交可指。
- 修复 commit：无（临时脚本改为 `core.OpenProject(p.Dir)` 后重跑，脚本已删除，未提交）。
- Done right: 先写入、再 `OpenProject` 重新加载，然后 `PreviewExport`/`RunExport`；把真实导出的 HTML/Markdown/SVG 保留为 `docs/task-results/f03-artifacts/` 证据。
- Seen 1× (2026-11-10).

**按固定前缀长度切字符串前，必须先确认长度足够；能表达“去掉前缀”的意图时用 `strings.TrimPrefix`，不要用字节切片。**
- F03 的 `internal/docgen/render.go` 中 `diagramCaption` 写成 `s.Title[len("flowchart "):]`，`Scene.Title` 若短于 10 字节（如未来非 `flowchart ` 前缀或异常场景）会 panic；当前调用路径恰好总有该前缀所以测试未暴露，属自查发现未上线缺陷；引入于本卡实现期间的工作区，未单独提交。
- 修复 commit：`8cf6a911`（本卡首个提交）。
- Done right: 改为 `strings.TrimPrefix(s.Title, "flowchart ")`，语义即“去掉前缀”，短字符串安全；改后 `gofmt -l` 干净并重跑 `go test -count=1 ./internal/docgen ./internal/diagram`（`ok 1.531s` / `ok 0.297s`）。
- Seen 1× (2026-11-10).

**全量测试出现与本卡无关的偶发失败时，既不能算作通过，也不能只重跑一次就宣布无关，要保留两次证据并说明归因依据。**
- F03 全量 `go test ./...` 首次在 `internal/core` 的 `TestWatcherStormCoalescingAndTempFileFiltering` 失败（`collections/burst.request.yaml changed on disk since it was read`），本卡未改 watcher；若直接写成“全绿”就是虚报。该 flake 的引入 commit 待定位（不在本卡范围）。
- 修复 commit：无（非本卡缺陷）；证据为 `/tmp/F03-final-tests.log` 的失败与 `/tmp/F03-core-retry.log`、`/tmp/F03-final-tests2.log` 的干净重跑。
- Done right: 报告中列出失败用例、原始错误、本卡是否触及相关代码的判断依据，以及单包重跑和第二次全量（23 包全 ok）的结果，不隐藏失败。
- Seen 1× (2026-11-10).

**测试和文档核对断言必须对照实际输出规则，不能凭“应该长这样”的直觉写期望值。**
- F04（`cc/F04-sdk`，共同基线 `08eb3d66`）`model_test.go` 的 `TestCJKModelAndFieldNames` 对可选字段断言 `"类型 string"`，而 Go 后端对非必填字段渲染为 `Optional[string]`；测试首次运行即失败，需回头核对 `goPropertyType` 才定位，浪费一轮验证。详见 `docs/task-results/F04.md`。 2026-11-11 临时核对 Flova 故事板时用“请求在上”字面子串匹配实际的“请求编辑在上”，造成断言误报；这是核对脚本错误，不能据此判定故事板布局错误。 2026-12-13 GR59-P 的两个测试夹具同样凭直觉拼装：以太网帧把 ethertype 放到 16 字节偏移、读取合成包时把后续包算进首包长度，`TestPCAPMagicAndLinkTypes` 与 `TestPCAPWriteProxyPayloadSynthesis` 当场失败。 2026-12-13 GR59-F 自写 `packet_view_test.go` 初稿把非 IPv4 回退路径的载荷长度按 0 断言（实际应为整个 Raw）、UTF-8 截断少算 1 字节、深拷贝断言拿被修改后的副本与原文比较；TCP data offset 越界用例还因 helper 按 offset 分配头部而从未走到夹紧分支，首次运行 `go test -run TestGR59` 才暴露。 2026-12-14 GR61-M 编写 BPF 截断用例时只把 caplen 写大而记录仍按 caplen 分配完整缓冲，实际测到的是 caplen>datalen 分支而非截断分支，断言会错误通过；自审时按 rest-hdrlen 逐项推导后改为真实截短切片。 2026-12-15 GR62-I 工作区初稿把泄露断言写成与实际夹具不同的 secret 占位符，断言永远无法命中真实值；自审逐字对照夹具后修正，未进入提交，本轮仅编译也不能替代该核对。 2026-12-15 GR62-Q 的渲染用例在 `openRequestTabs` 之后直接对 `tabs[0]` 断言，而该辅助函数把最后一个标签设为活动页；首帧实际渲染的是未设置 URL 的第二个标签，投影必然为空。自审时改为在首帧前显式 `ps.active = 0`。 2026-12-21 GR63-UI 首轮 `b9d1201` 的 `TestGR63ImportPolicyDropdown` 在中文用例里硬编码 `[BLOCKED]`/`[READY TO APPLY]`，而中文渲染为 `[已阻止]`/`[可应用]`；同一轮 `TestGR63CompactRecordRowUsesOneKeyedRoot` 与 `TestGR63DensitySwitchBilingualWidth` 用 `openGR53CaptureTestProject` 后取 `gr53Capture(false)`，该夹具不进入抓包页而返回 nil，行测试必 panic。静态验收退回。 2026-12-22 GR64-code 返修首轮把清空语言写成 `" text"`+rest（多出空格），与同轮测试期望的 `"```text …"` 相矛盾；本轮仅编译不运行，主会话静态复核与测试字面值对照才发现，未进入修复提交（哈希见 result.txt）。 2026-12-29 GR65-assert 同轮三处夹具按理想值写期望：TestGR62RSignatureTracksSendFields 把 ps.envSel 恢复成空串，而 newProjectState 默认选第一个环境 dev；TestPairRejectsWrongRoleAndArch 对 amd64 图片要求 ErrBadArch，而 Verify 先经 CheckImage 返回 ErrBadMachine；TestGR64CodeLanguagePickerTouchesOnlyItsBlock 在围栏 go→python 变长后仍用改写前的 docedit.Parse 偏移查第二块。按实际默认值、检查顺序与重新解析的偏移修正，随本卡提交（哈希见 result.txt）。 2026-12-29 GR65-format 的 v1 Schema 与文档初稿同样凭直觉书写：duration 正则给每个分量都允许符号（time.ParseDuration 只允许开头一个），clientAuthMethod 枚举漏掉 NormalizedClientAuthMethod 接受的 public 别名，Schema README 对当轮新增测试覆盖范围的描述与实际用例不符；均在提交前逐条对照 core 源码修正，未进入历史提交（哈希见 result.txt）。 2026-12-29 GR65-menu 给响应工具行的终端组写间距断言时按最后一个分段文本 `Tree` 计算右缘，忽略其左侧还有 Pretty/Raw 两段，期望值会与真实布局相差约两个分段宽；自审按 `NativeSegmented` 的 padding 逐项换算后改为量到首个分段 `Pretty`，本轮只编译未运行。
- 修复 commit：`0859b95`（F04 本卡提交，修正与报告同次提交）。 2026-11-11 临时核对脚本按语义容纳等价描述，无独立修复 commit。 GR59-P 夹具修正随 `8f007da` 提交，未单独拆分修复 commit。 2026-12-13 GR59-F 在工作区逐条重算期望值并把越界夹具改为固定 20 字节 TCP 头后覆写 data offset，无独立提交，哈希见 result.txt。 GR61-M 在同一工作区提交前修正，未进入历史提交（哈希见 result.txt）。 GR62-I 在同一工作区提交前修正，未进入历史提交（哈希见 result.txt）。 GR63-UI 返修按语言目录读取徽标，单独构造抓包控制器，见账本 §63。 GR65-assert 在同一工作区按项目默认环境、Verify 的检查顺序与改写后重新解析的块偏移修正，随本卡提交（合入 `4b2d7c6`）。 GR65-format 的三处 Schema/README 偏差在同一工作区提交前逐条对照 core 源码修正，未进入历史提交（合入 `d80900d`）。 2026-12-29 GR65-menu 在提交前把间距改量到首个分段 `Pretty`，未进入历史提交（合入 `89b3b08`）。
- Done right: 写断言前先读后端映射函数（本例 `goPropertyType`/`tsType`），按必填/可空/可选三种组合各取一个真实样例；断言可执行的最小片段（`名称 string`、`类型 Optional[string]`、`fields["类型"]`）而不是整段文本。 自然语言文档核对必要事实和语义，避免无关措辞差异触发失败。 构造二进制夹具时按实际协议字段偏移逐字节核对，并从包头记录的 incl_len 切出单包，不假设后续字节属于同一包。 构造“截断/越界”夹具时改变的是缓冲区本身而不是头部声明，并确认修正后用例确实走到目标校验分支而不是相邻分支。 写泄露断言时把夹具里的真实字面量复制到断言列表并数一遍出现处，避免手抄占位符。 用辅助函数搭好夹具后先核对它留下的默认状态（活动标签、语言、渲染模式），需要其他状态时显式设置再断言首帧。 独立渲染子组件前，核对页面入口本来会初始化的状态。 量分段控件的组内间距时，以该组首个分段的左缘减去前导控件的右缘，不要用末段文本的位置推断整组宽度（2026-12-29 GR65-menu 自审）。
- Seen 12× (2026-11-10, 2026-11-11, 2026-12-13, 2026-12-13, 2026-12-14, 2026-12-15, 2026-12-15, 2026-12-21, 2026-12-22, 2026-12-29, 2026-12-29, 2026-12-29).

**判断记录是否已是某协议包时，不能只看版本半字节，必须校验首部长度、总长与受支持的上层协议。**
- GR59-P 首版 `pcapEncodePacket` 以 `len >= 20 && Raw[0]>>4 == 4` 判定 IPv4；明文 HTTP 响应以 `H`（0x48）开头且长度满足条件，被原样写成 LINKTYPE_RAW，追加的响应包在重开时无法解析而丢失。本卡自测 `TestPCAPWriteProxyPayloadSynthesis` 在提交前暴露，未进入已交付版本。
- 修复 commit：`8f007da`（`pcapLooksLikeIPv4` 同时校验 IHL、IPv4 总长与 TCP/UDP 协议，写后重开两种载荷路径均验证）。
- Done right: 对“原始字节已是某协议包”的判定同时检查版本、首部长度、总长和本软件实际支持的上层协议；用参与方真实载荷（以 `GET `、`HTTP/1.` 开头的明文）做写入→重开往返，而不是只构造规整 IP 包。
- Seen 1× (2026-12-13).

**本机 PATH 上的工具链版本不满足生成物要求时，测试必须明确 skip 并说明“未执行”，不能报失败也不能报通过。**
- F04 中 `TestTypeScriptTypecheckIfAvailable` 直接调用 PATH 上的 `tsc`，本机为 TypeScript 2.9.2，无法解析生成物的 `.ts` import specifier 与 `rewriteRelativeImportExtensions`；表现为编译错误，容易被误读为生成器缺陷。
- 修复 commit：`0859b95`（加入 `tsc --version` 版本闸门与 `GOREQUEST_TSC` 覆盖）。
- Done right: 先 `--version` 判定 5.7+ 门槛，低于门槛 `t.Skipf("TypeScript %s is too old (5.7+ required); type checking was not run")`；缺工具时 skip 文案写明“未运行类型检查”；交付报告同步写“仅用本地缓存 5.9.3 验证过一次，生成器不捆绑、不自动安装 TypeScript”。
- Seen 1× (2026-11-10).

**生成的文档必须引用实际实现的名字，不能按常见写法描述。**
- F04 生成的 TypeScript README 写路径参数使用 `encodeURIComponent`，而实现是自写的 `encodePathValue`（为与 Go `net/url.PathEscape` 逐字节对齐）；文档与代码不一致会让使用者按错误语义排查。
- 修复 commit：`0859b95`（修正生成 README 文案并纳入生成测试断言）。
- Done right: 生成 README 的每个行为描述都对应一个被测试覆盖的标识符；改名或替换实现时同步改文案，并把该文案纳入生成测试的 `strings.Contains` 断言集合。
- Seen 1× (2026-11-10).

**新增 i18n 字段必须同一提交内补齐全部语言字面量，并靠反射测试兜住遗漏。**
- F02 的 WebSocket 脚本工作区一次性给 `wsWorkspaceMessages` 增加 32 个字段，只改了结构体就继续接线，`wsWorkspaceMessagesEn/Zh` 留空；若不补齐，`TestWSWorkspaceMessagesCoverEveryField` 会直接失败，界面也会出现空白标签。
- 修复 commit：`9db46f1`（F02交付，F02 脚本工作区），未单独拆分修复 commit。
- Done right: 加字段时立即补 EN/ZH 两份字面量并跑 `go test ./internal/desktop -run TestWSWorkspaceMessagesCoverEveryField`；反射测试是最后一道闸，不能等 UI 接线完成才发现。
- Seen 1× (2026-11-10).

**新增 UI 分区必须同时接线标签、分区 case 和上下两栏路由，否则功能实际不可达。**
- F02 实现了 `wsPlanSection`/`wsPlanResultPane` 全套渲染，却没有第四个 tab 标签、没有 `wsConfigSection` 分支、下方面板也未按分区切换；编译和单测都通过，但用户永远看不到脚本入口，等于未交付。
- 修复 commit：`9db46f1`（F02交付，`websocket_ui.go` 三处接线），未单独拆分修复 commit。
- Done right: 新分区落地时按“标签 → 分区渲染 → 上下两栏路由”三处清单逐项核对，并写 `ui.NewTester` 测试断言该分区可见且手动面板被替换；只测纯函数渲染不足以证明入口可达。
- Seen 1× (2026-11-10).

**调用依赖 entry 作用域的解析前，必须显式检查 `tab.Entry == nil`。**
- `wsPlanRun` 直接调用 `core.Project.ResolveVars(tab.Entry, …)`，而 `ResolveVars` 会解引用 `entry.CollectionVars`；未挂接请求的 tab 会 panic，而不是给出可读错误。
- 修复 commit：`9db46f1`（F02交付，`websocket_plan.go` 的 nil-entry 守卫），未单独拆分修复 commit。
- Done right: 在获取路径/项目检查之后立即守卫 `tab.Entry == nil` 并返回用户可读错误；测试用一个只设置 `Owner` 的 `&Tab{}` 断言走错误分支而非崩溃。
- Seen 1× (2026-11-10).

**给标签/徽标并行数组插入分区时，必须同步移动徽标下标或改为按标签推导，不能用旧下标。**
- F02 在 GraphQL 工作区 `labels` 的索引 2 插入 Schema 分区后，`graphql_ui.go` 仍保留 `badges[2] = badgeCount(kvCount(tab.HeaderRows))`，Header 数量徽标因此渲染到 Schema 标签上；编译、vet 和既有测试都不会发现，因为徽标是纯视觉输出。`git show HEAD:` 证实基线四标签版本中 Headers 就在索引 2，是本卡插入分区引入的回归。
- 修复 commit：`9db46f1`（F02交付，`graphql_ui.go` 改为 `badges[3]` 并加注释、`graphql.go` 的 section 注释同步改为五分区），未单独拆分修复 commit。
- Done right: 插入/删除分区后同时核对标签数组、分区 case、上下栏路由和徽标下标四处；`uikit.UnderlineTabs` 的下标与标签并行，最好按标签值或常量推导而非硬编码；至少用 `ui.NewTester` 断言徽标出现在预期分区。
- Seen 1× (2026-11-10).

**异步启动的 UI 动作，测试必须用真实完成信号同步，不能假设调用返回后状态已就绪。**
- 新增 `websocket_plan_test.go` 时，`wsPlanRun` 在 goroutine 内连接，测试却在其后同步断言 `running`，必然失败；取消测试还错误断言失败步为 1，实际取消发生在尚未连接完成时，首个适用守卫/步骤才是事实。
- 修复 commit：`9db46f1`（F02交付，测试以服务器握手 `accepted` 信号为同步点），未单独拆分修复 commit。
- Done right: 用测试服务器握手/回显信号或 `waitWS` 等待真实状态变化，不用 sleep 也不假设同步完成；断言按实际执行顺序取“最后一个已执行步骤”，并核对 `FailedStep` 与 `len(res.Steps)-1` 一致。
- Seen 1× (2026-11-10).

**给协议适配器设计前，必须先核对端口结构体实际透出的上下文，不能假设从 Plan 推断。**
- F02 第二阶段设计 Runner 适配器时发现 `runner.ProtocolRequest` 只含 `{StepID, Entry, Plan, ExecuteOptions, Redactor}`，没有计划文件路径、也没有变量表；若想当然“从 Plan 取步骤与模板值”，计划的 send/await 步骤和 `{{var}}` 模板都无处而来，适配器会变成不可用的假接线。端口设计 `e3ba1c4` 即如此，无单一回归 commit。
- 修复 commit：`9db46f1`（F02交付，新增 `internal/protocolrun/planref.go` 用请求扩展 `Extensions["wsPlan"]` 携带计划引用；接线补丁提出 `Variables map[string]string` 的最小端口扩展）。
- Done right: 设计 adapter 前先读端口源码，把所需上下文分成“端口已透出 / 需最小端口扩展 / 可用 Extensions 兼容入口绕过”三类；能走扩展的就不动冻结端口，必须动端口的在 patch 里给出最小改动与理由，并临时应用端口验证编译后再撤回。
- Seen 1× (2026-11-10).

**模块编译通过不代表产品可达，跨卡接口必须以真实端到端路径验收。**
- F01 `e3ba1c4`/`568285c` 与 F02 `9db46f1` 分别交付端口/协议模块，但变量没有透传、桌面没有装配适配器，Suite仍只选HTTP；F03 `8cf6a91` 的画布和诊断也依赖未应用的公共patch。只合并来源会留下“有模块无入口”的功能缺口。 GR65 初始文件范围漏掉 WebSocket 接收回调定义，分支单独构建也未覆盖 Runner 读取 Latest、Suite 拒选订阅及 gRPC 弹窗下的快捷键。
- 修复 commit：`c1f17ce`（Mermaid入口）、`bd1978d`（Runner适配、Suite选择、变量/数据/依赖校验、失败事实）。 GR65 的 `99f434f` 传递帧序号，`b1f9396` 接入 WS 计划、订阅选择及弹窗保护，运行待验。
- Done right: 在集成树实际点击Schema入口，并以同一Runner跑loopback GraphQL/WS；检查业务errors、失败close码、报告JSON与未知计划/本机路径拒绝，不能仅测试fake port或适配器能编译。 拆分时从调用点反查回调定义和所有消费者，合并时对照桌面入口、保存校验、协议执行与并发事件来源。
- Seen 2× (2026-11-10, 2026-12-29).

**新后台操作必须随所属标签和窗口关闭取消，并阻止旧代际回写。**
- F02 `9db46f1` 的订阅/Introspection有启动和按钮取消，但未接removeTab/cancelAllRequests；Introspection worker还读取UI状态，关闭或修改界面可能留下连接或产生旧结果回写。
- 修复 commit：`bd1978d`。
- Done right: 共用gqlTeardownTab取消所有操作，在UI线程冻结计划/网络/鉴权输入，worker只执行冻结值，回写校验generation；测试关闭实际标签后服务端观察到订阅和Introspection连接终止。
- Seen 1× (2026-11-10).

**保存生成的Schema必须保护已有手写文件，不能直接WriteAtomic覆盖固定文件名。**
- F02 `9db46f1` 将Introspection固定写入schemas/introspected.graphql，第二次保存可能覆盖用户已有Schema；原子写保证写入完整，不代表允许覆盖。
- 修复 commit：`bd1978d`。
- Done right: 选择未占用目标并以SaveChecked空基线创建；UI点击保存回归先放置手写文件，断言其字节不变且新引用指向另一个文件。
- Seen 1× (2026-11-10).

**SDK类型必须忠实表达契约，不能用可声明但无法正确赋值的交叉类型掩盖不支持项。**
- F04 `0859b95` 将命名字段与受约束additionalProperties输出为TypeScript Record交集；索引签名也约束命名字段，可能令合法JSON无法赋值，或让实现者被迫放宽类型。
- 修复 commit：`bd1978d`。
- Done right: 纯map和unknown开放对象照常生成；TypeScript对“命名字段+受约束额外键”明确拒绝，Go不受该限制；回归测试同时检查TS拒绝和Go仍可生成，并实跑tsc。
- Seen 1× (2026-11-10).

**调用已有接口前也要核实参数类型，不能凭变量名猜测签名。**
- 本次集成未提交编辑中，将Plan误传给buildExecuteOptionsForTab的AuthScheme参数，编译立即失败；没有进入来源或功能提交。 2026-12-21 GR63-UI 工作区编写 `gr63_ui_test.go` 时按 Ref 的用法把 MyGo `Element.Bounds` 写成 `Bounds(c)`，测试源码编译立即报 `too many arguments in call to ...Bounds`，未进入历史提交。 2026-12-21 GR63-Search 返修在 `TestGR63SearchInputKeepsFocusAcrossMetaTransitions` 中把 `float32` 传入 `ui.NewTester`/`tt.SetSize`（签名为 `int`），`go vet -p 2 ./...` 当场报错。 2026-12-22 GR64-settings 工作区编写 `gr64_settings_test.go` 时未核对 `config.go:317` 的声明，把无返回值的 `a.mgr.cfg.setCaptureInspectModal(true)` 写成 `if err := ...; err != nil`，`go vet -p 2 ./...` 与测试编译当场报错，未进入提交。
- 修复 commit：`bd1978d`（改为解析并传入实际有效AuthScheme）。 GR63-UI 在同一工作区提交前改为无参 `Bounds()`，未进入历史提交（哈希见 result.txt）。 GR63-Search 在工作区提交前将 `startW`/`nextW` 改为 `int`（无独立修复 commit，哈希见 result.txt）。 GR64-settings 在工作区提交前去掉返回值判断（无独立修复 commit，哈希见 result.txt）。
- Done right: 修改调用前读取声明与相邻调用点，随后立即编译最小相关包；静态类型错误在继续组合验证前解决，不把失败输出掩盖为通过。 Element 与 Ref 的几何读取方式不同，测试读取控件矩形前先核对 MyGo `api_gen.go` 的方法签名（`Element.Bounds()` 无参，`Ref.Bounds(c)` 需要上下文），再用测试源码编译确认。
- Seen 4× (2026-11-10, 2026-12-21, 2026-12-21, 2026-12-22).

**HTTP取消测试的服务端必须先消费请求体，再观察断连，并在失败时清理连接。**
- 本次集成临时TestFormal4CloseCancelsIntrospection的handler未读POST正文就等待Context.Done，出现取消断言失败并在Server.Close阻塞，最终30秒测试超时；这是测试夹具错误，不是据此证明产品取消失败。
- 修复 commit：`bd1978d`（夹具读完正文，补CloseClientConnections兜底；订阅/取消专项随后通过）。
- Done right: 用io.Copy(io.Discard,r.Body)读完请求，再通过明确channel观察服务端Context取消；有独立超时和连接清理，保留首次失败及修正后的证据。
- Seen 1× (2026-11-10).

**全局界面缓存不能以强指针永久持有已关闭的文档状态。**
- F03 `8cf6a91` 使用全局 map 以文档状态指针作键缓存图表；即使关闭文档，map 仍持有其状态，清理回调不能正常释放该对象。
- 修复 commit：`bd1978d`（改用 weak.Pointer 键并由 runtime.AddCleanup 清理）。
- Done right: 缓存不拥有界面对象生命周期，使用弱引用或显式关闭移除，检查清理回调本身也不捕获强引用。
- Seen 1× (2026-11-10).

**Flova 上传缺少项目上下文时，必须显式指定已核实的 API 版本。**
- 2026-11-11 GoRequest 产品短片策划任务（无引入 commit）：按 Flova Skill 示例直接执行 `flova upload <logo>`，CLI v0.0.16 返回 `config_error`；账号默认偏好无法判定上传对象的协议版本，导致本轮素材上传中断。
- 修复 commit：无（本机 CLI 调用修正，未修改产品代码）；核对新建项目返回 `version: 3` 及 `flova upload --help` 后，使用 `--api-version v3` 上传，实际返回 `code: 0`。
- Done right: 先确认目标项目协议，再用 CLI 当前支持的版本或项目参数上传，成功后才将原始上传结果传给同一项目的 `flova run --file-from`；不改写结果中的 `api_version`，不把上传令牌或签名 URL 写入仓库。
- Seen 1× (2026-11-11).

**原生界面素材可由应用自身快照接口导出，但必须与桌面录屏和实机交互验收明确区分。**
- 2026-11-11 产品短片取材排障（无引入 commit）：当前宿主的屏幕录制、辅助功能预检均返回 false，外部桌面录屏不可用；需要取得实际产品界面，同时保护用户正在运行的窗口、配置与未提交数据。
- 修复 commit：无（隔离临时源码副本中的取材工具，未修改产品代码）；在独立原生窗口调用 MyGo v0.7.4 `Window.CapturePage()`，导出当前界面场景的 6 张 2800×1640 PNG，并实际查看请求、文档、Runner、Diff 画面。素材及取材源码保留在 `/private/tmp/flova-gorequest-production-20261111/`。
- Done right: 从已提交代码建立临时副本，独立创建演示项目与本地状态，不改 HOME 或用户配置；通过产品实际发送和 Runner 入口取得 HTTP 200、3 步通过的结果，再导出自身窗口场景。该接口按 `ui/window.go` 的当前 scene 栅格化输出，必须称为原生界面快照，不能声称取得了桌面录屏或真实键鼠/IME 验收证据。
- Seen 1× (2026-11-11).

**要求保留原版 Logo 时，应直接合成原始文件，不能把参考图生成当成原样使用。**
- 2026-11-11 Flova 产品短片生产轮（无引入 commit）：已明确要求原样使用 Logo，服务仍用参考图生成片尾，并在终态结果中承认没有直接放置源文件；若直接交付会违反品牌保真要求。问题在正式导出前发现。
- 修复 commit：无（素材和在线时间线修正）；从原始 PNG 等比合成确定性品牌卡 `07-original-logo-endcard.png`，原 Logo SHA-256 仍为 `fc29afc1ac3a8c1eb36227b9c18a7d1ab53ba1bdbcf868978aa67b018ac5e206`；Flova 已返回 26–30 秒改为直接使用该图、移除模型生成片尾。最终成片已截帧目视核对，片尾与原卡的 SSIM 为 0.993419（导出另含平台水印）。
- Done right: “作为参考图生成”不等于使用原始图像；原 Logo 只做等比放置，品牌名和地址用确定性排版，再上传为最终画面素材并禁止再次重绘；检查实际时间线引用，导出后核对末帧，不能把服务自述保真当成完整验收。
- Seen 1× (2026-11-11).

**Flova 缺少连续变换能力时，应预渲染真实界面运动素材，再交回同一个 Composition 剪辑。**
- 2026-11-11 产品短片生产轮（无引入 commit）：Flova 将缓慢推近实现为多个静态裁切片段硬切；后续核实当前时间线只有固定位置/缩放，没有关键帧，不能把这种效果称为平滑运镜。首稿尚未交付。
- 修复 commit：无（临时取材流程修正）；由原生 PNG 预渲染 7 段连续推近/平移 MP4，实际验证 H.264、1920×1080、30fps、无音轨及逐段精确时长，并抽帧查看响应和 Diff；已在原 Composition 替换 4–26 秒；最终导出采样确认工作台镜头帧持续变化，成片完整解码通过：视频为 1080p30，视频与音频时长均为 30.000 秒。
- Done right: 将本地预渲染限定为真实界面源素材，保留唯一的 Flova 项目和 Composition；按已批准分镜映射到 4–26 秒，保留已有旁白、音乐与片尾，不重画 UI、不让用户代替代理制作素材；最终仍由 Flova 装配和导出，检查视频资源实际播放且没有退回静态裁切。
- Seen 1× (2026-11-11).

**报告统计必须逐批求和并固定同一快照；`git ls-files` 不含未跟踪文件，报告/result.txt 自身也不得计入它引用的字节数。**
- 2026-12-12 GR52-S 计数排障（无引入 commit）：`git ls-files -z ... | xargs -0 wc -c | tail -1` 在 xargs 分批时只保留最后一批，"生产 + 测试"字节和与全部 Go 字节不一致才暴露少算；同日独立验收发现报告 §1 混用改动后生产行数（143,219）与提交前索引文件数（812/220），提交后实测为 814/221，且工作区字节 11,280,691 与基线对象 11,280,906 不一致，两处都会让报告虚报基线。详见 `docs/task-results/GR52-S.md` §1。
- 修复 commit：无（测量脚本未进仓库；计数教训见 `51b3244`，报告快照修正见本卡后续提交，哈希见 result.txt）。
- Done right: 统一用 `xargs -0 wc ... | awk '$0 !~ / total$/ {s+=$1} END {print s}'` 逐批求和；行数/文件数/字节数按同一明确快照取数（基线用 `git ls-tree`/`git cat-file`，当前用 HEAD），并用"生产 + 测试 = 全部 Go"与"基线 + 新增 = 当前"交叉核对；报告/result.txt 自身不计入被引用统计，全仓字节明确标为基线。
- Seen 2× (2026-12-12, 2026-12-12).

**Flova 导出状态查询发生传输错误时，应恢复原任务，不能把本地退出当作渲染失败。**
- 2026-11-11 产品短片导出（无引入 commit）：聚合 CLI 在查询 `export_status` 时遇到 `unexpected EOF` 并退出 4；返回 `terminal: false`，真实传输中断原因待查，不能据此编造后端渲染失败结论或重复创建导出。
- 修复 commit：无（运行恢复）；按返回的 `retry_status` 查询原 task ID，实际得到 `code: 0`、`terminal: true`、`status: done` 和可用导出地址；随后下载最终 MP4，完整解码、900 帧、1920×1080、30fps 与双声道 AAC 校验通过。
- Done right: 保留 project、timeline、task ID 和原始 JSON 结果；原聚合进程退出后，才用返回的同任务恢复命令检查，成功后只在内存解析签名地址并下载，不在消息或仓库暴露地址；最终文件存在且通过核验才算交付。
- Seen 1× (2026-11-11).

**通过 Herdr 的登录 shell 包裹启动代理后，必须核实初始任务实际送达。**
- GR52（共同基线 `ffa0437`）以 `/bin/zsh -lc` 包裹 `agy` 和 `claude` 传给 `space.new` / `tab.new`，窗口返回终端 ID，但本轮三个已就绪终端的 `hc get` 显示 `launch_task`、`first_message` 均为空，首屏仍在空提示符，任务尚未启动。 GR60 同一调用形式再次出现空回执，t1nw、t1nx、t1ny、t1nz 的 turn 为 0，首个终端仍显示空提示符。GR61 四个终端也在启动后保持 idle、turn 0 且无首条投递记录，补发后均报告正在读取 SPEC.md。GR62 的六个 Claude Code 终端同样停在空提示符，核对各自目录后用 hc send --if idle --wait 补发一次，六路均进入 working。 GR63 的两个登录 shell 标签也未自动投递校准任务，且误用 hc key，CLI 返回 unrecognized subcommand。GR64 四个标签的 --task 文本在 zsh -lc 脚本之后，实际前台 CLI 未收到；turn 为 0 且 first_message 与 launch_task 均为空。 GR65 校准时 `zsh -lc` 后的任务参数没有送到前台代理，目录信任后 turn 非零仍可能停在空提示符。
- 修复 commit：无产品改动。核对精确终端的状态和首屏后，用 `hc send` 补发一次，并确认进入 working。AGY 遇到已授权的新 worktree 信任提示，先确认路径和提示，再提交确认键。 本轮经 `hc send --if idle --wait` 补发并等待回执。首轮完成后的状态为 done，首次带 --if idle 返修报 status_mismatch 且没有投递，核对完成信号后改用 hc send --wait。 查看 hc keys --help 后按已核对的路径确认信任，用 hc send --if idle --wait 补发，两个终端均回报 done 并写入校准文件。GR64 逐一核对路径与首屏，再对空闲终端补发并确认进入 working。 GR65 在核对首屏、路径和消息记录后用 `hc send` 补发，三路校准均产出预期文件。
- Done right: 开 tab 后检查初始消息送达和工作状态；遇到没有投递记录的空提示符，等待终端就绪再发送，保留失败与后续确认记录。直接 argv 与登录 shell 包裹的投递表现都以实际终端证据为准。 用 `--if idle` 避免向已工作终端重复发送。GR61 另发现 Herdr 的 zsh -lc 未加载交互式 nvm，npm 不可见；先取本机 nvm 工具目录，在预检与正式启动中使用相同 PATH。 按键使用 hc keys，先核对当前版本帮助。 以实际任务回执和输出判定是否启动，不能只看 turn。
- Seen 7× (2026-12-12, 2026-12-14, 2026-12-14, 2026-12-15, 2026-12-21, 2026-12-22, 2026-12-29).

**统计修复候选时，用单行标题明确区分标题匹配和整份提交消息匹配。**
- GR52（`ffa0437`）在首报将 `git log --grep` 的 107 条整消息匹配描述成标题匹配。固定 HEAD 并只取 `%s` 后，标题匹配为 91 条。两次搜索结果都只能作为候选，无法对应独立缺陷数。
- 修复 commit：无产品改动。账本 §52 同时列可重跑口径和各自数字。复查时本机 Git 拒绝合写的 `-Ei`，改用 `--extended-regexp --regexp-ignore-case` 后复现 107 条。管道计数前应检查 Git 本身是否成功。
- Done right: 要统计标题时用 `git log <base> --no-merges --format='%s' | rg -ic 'fix|bug|regress|修复'`。审计事件时同时查实际 diff、任务报告和已知教训，把合并回灌与同一修复的补充提交去重。
- Seen 1× (2026-12-12).

**优化子串搜索时不得用手写 O(n·m) 逐起点比对替代标准库线性匹配。**
- `5b5c654`（GR52-P 首轮）在 `internal/core/network_json.go` 新增 `containsLowerASCII` 对每个候选起点逐字节循环比对；而桌面查找框没有查询长度上限，长查询与长 JSON 字段组合会退化为 O(n·m) 最坏复杂度，独立验收退回。详见 `docs/task-results/GR52-P.md`。
- 修复 commit：`3bf2b39`（移除 `containsLowerASCII`/`isASCIIString`，恢复 `strings.Contains(strings.ToLower(...), q)` 标准库线性匹配）。
- Done right: 无长度闸门的用户输入搜索保留标准库 `strings.Contains`（底层字节算法/Rabin-Karp 保证线性时间）；若需进一步降分配，应基于预小写化缓冲等不劣化最坏复杂度的方案，而不是手写双重循环。
- Seen 1× (2026-12-12).

**单线程收敛写入的缓存只保留必要失效标志，不堆砌与统一清除重叠的版本或常量字段。**
- `5b5c654`（GR52-P 首轮）在 `internal/desktop/network_ui.go` 与 `response_view.go` 为已串行收敛在 UI 线程的响应树缓存同时维护 `flatValid`、两套版本号（`treeVersion`/`flatTreeVer`、`collapseVersion`/`flatCollapseVer`）以及固定常量副本 `flatMaxMatches`，增加状态面与审查负担，被独立验收指出冗余。
- 修复 commit：`3bf2b39`（删除上述 5 个冗余字段，所有树替换/重置/折叠写入口统一经 `invalidateJSONTreeFlat()` 清除 `flatValid` 与 `flatRows`）。
- Done right: 当缓存所有写入口已私有化且串行收敛于同一线程时，用单一有效标记 + 统一失效函数即可精确控制命中，编译期常量直接引用而不复制进结构体，仅在存在不可拦截的外部变更源时才引入版本号。
- Seen 1× (2026-12-12).

**有限状态模型检查命中预期反例后，必须逐条核对反例轨迹的因果顺序，防止陈旧状态字段制造伪反例。**
- 2026-12-12 GR52-I 工作区初版 `scripts/check-stream-invariants.py`（未提交，无独立引入 commit）在建模 `WebSocketTransport` 队列溢出（`I-12`）时将 `last_recv_err = "context.DeadlineExceeded"` 持久保留在状态里且未在非 `Receive` 转移清除，导致 BFS 给出长度为 3 的伪反例（先 `Receive` 超时、后发生溢出，却触发 `overflow != "" and last_recv_err == DeadlineExceeded`）；脚本依然退出 0，若不目视核对轨迹就会交付因果倒置的反例。
- 修复 commit：无（GR52-I 首次提交前在工作区当场修正，未进入历史提交）；改为仅在 `st.overflow != ""` 已成立后的 `Receive` 超时转移上置位 `timeout_after_overflow`，并拆分为 `I-12a`（溢出后被超时掩盖，4 步）和 `I-12b`（溢出丢帧后静默交付 `[1, 3]` 断层，5 步），同时将 `HOLD` 断言改为撞上 `max_states` 上限即失败（fail-closed）。
- Done right: 预期 `COUNTEREXAMPLE` 的检查在脚本退出 0 后仍需逐条读取 `shortest_ce` 轨迹确认因果链与源码逐行对应；跨步骤事件断言用显式历史见证标志（仅在前提成立后的目标转移置位）而非残留临时字段，且 `HOLD` 断言在触及状态预算上限时必须返回非零。
- Seen 1× (2026-12-12).

**形式化证明的每个前提必须按具体计数器、空值守卫、通道生命周期和回调终止性逐项收紧，不能由单一边界泛化。**
- `5cc6d98`（GR52-I 首轮交付）被独立验收退回：§1 将 `n < 2^64` 误述为保证全部 `uint64` 计数不回绕（忽略 `notify` 对每条满订阅注册都可累加 `SubscriberDrops`）并将线性前缀扫描 `snapshotFrom` 误写为二分；`I-04c` 使用全局 `SubscriberDrops` 时未限定恰好 1 条全程不变的开放非 nil 注册，也未说明通道未关闭与回调有限步终止前提；`I-04e` 误称 `Subscribe` 后 `Snapshot` 无损（忽略满通道丢弃与环驱逐）；`I-07` 漏写 `Version ∈ {0,1}`、步字段合法及非 nil `Transport`（`run.go:113-115` 在 `tr == nil` 时返回 `len(Steps) == 0`）。
- 修复 commit：`72265f4`。
- Done right: 为每个状态计数器单独写出增长上界与不回绕前提，逐行对照源码早退守卫（nil 指针、版本号、字段校验）与运行时阻塞/panic 条件（已关闭通道、回调终止性），把全局守恒限定到唯一不变注册或改写为每注册贡献形式，并对丢失边界补建反例模型（如 `I-04f`）。
- Seen 1× (2026-12-12).

**只读不变量验证车道不得在 Go 测试里预锁未决修复方案，也不得把契约分歧预设为产品缺陷或写死会被合法修复破坏的起点。**
- `5cc6d98`（GR52-I 首轮交付）被独立验收退回：`internal/stream/invariant_model_test.go` 用环境变量门控了 `I-03`/`I-05`/`I-06` 的未决后修复断言，并在已证明测试里硬编码 0-based `next == Appended`（会与未来 `I-03` 一基序号修复方案冲突）；报告与模型中的 `I-05b` 将后脱敏截断与原始 `PayloadLen` 的分歧预设为“假截断”产品缺陷，越过了现有后脱敏截断实现契约。
- 修复 commit：`72265f4`。
- Done right: Go 测试仅保留当前真正已证明的不变量，并通过 `baseSeq := log.next` 保持对当前 0-based 与未来 1-based 起点的兼容，把未决候选断言留在报告与模型脚本；对“原始字节假设”与“现行后脱敏截断契约”（`I-05b`/`I-05d`）先分别陈述并验证现行契约，再中性说明后续契约选项。
- Seen 1× (2026-12-12).

**跨平台功能先按发行矩阵划定平台和验收边界，再开始接入系统层。**
- GR53 原型在核对发行目标前选了 macOS/Linux，缺失 Windows，用户要求先规划并覆盖 macOS/Windows。原型未提交，普通账户创建 utun 返回 operation not permitted。发行目标见 README.md 与 .github/workflows/release.yml。
- 修复 commit：无产品提交，已将原型独立保留，本轮先登记方案和平台分工。
- Done right: 先核对两端各架构、安装器和便携包内容，分开规划权限、接口与路由生命周期。分别记录交叉编译、驱动加载、实际收发和异常退出恢复证据，缺环境的项保留未验证。
- Seen 1× (2026-12-12).

**用 Go overlay 跨分支做构建级检查时，新增包的工作目录需要真实存在。**
- GR53 合并前静态验收（无产品引入 commit）首次用 overlay 映射两个 helper 目录中的源码，go list 和 go build 能识别新包，但 vet 因 chdir 到不存在的 cmd/gorequest-tun-mac 而失败。该输出来自工具工作目录，不是平台实现编译失败。GR64 的临时预览入口直接位于模块外，go run 报 use of internal package gorequest/internal/desktop not allowed。
- 修复 commit：无（仅改临时验收流程，未改产品）。在 K 工作区建立两个空包目录后重新覆盖，四目标 build、vet 和测试包仅编译全部成功，随后移除临时空目录。GR64 将临时 main.go 映射为模块根目录内的虚拟入口后，成功构建并采集表格原生预览。
- Done right: 构建前逐项核实分支提交及只读源码映射，先排除文件重叠，明确新增目录的归属。需要导入 internal 时同时映射入口，使用模块内相对路径启动。工具需要实体工作目录时只建缺失的空目录，结束后以 rmdir 移除本次创建的空目录。分别保留构建、静态检查与未执行测试的证据。
- Seen 2× (2026-12-12, 2026-12-22).

**构建级验收的辅助检查也要核实依赖、转义和每条命令的退出状态。**
- GR53 跨卡验收时 Python 环境没有 yaml 模块，临时文档统计又因 awk 竖线过度转义而报错，管道最后的 uniq 仍能返回 0。另一次临时清理命令因强制删除参数被执行环境拒绝。均未进入产品代码。2026-12-13 GR55-B 仅含打包脚本和文档，验收脚本在 pipefail 下用 grep 选取 Go 文件，空匹配导致提前返回 1。另一次 zsh 核对命令把未加引号的等号标签当作命令路径展开。2026-12-13 GR58-D 核对抓包 UI 时把 `rg -rn "…"` 当作带行号的递归查询，`-r` 实际把 `n` 当作替换文本，输出被整体改写，一度误判源码标签异常。 GR62 汇总交付再遇 zsh 等号展开，且按猜测的文件名查找 ExecuteWithOptions 和复盘校验器时遇到路径不存在。白名单脚本在 JavaScript 模板中丢失正则反斜线，首轮误报 4 个抓包文件。 2026-12-15 GR62-Q 首次 overlay 构建把输出经管道交给 head，再用 `${PIPESTATUS[0]}` 取首命令退出码；zsh 的变量名是全小写 `pipestatus`，输出为空，构建是否成功无法判断。改为重定向日志后 `$?` 为 0，未掩盖真实失败。 2026-12-29 GR65-assert 用 grep -Fc 给 LESSONS 锚点计数时把带反引号的哈希片段放进双引号，zsh 先执行命令替换并报 command not found: fd826a8，grep 实际匹配的是去掉反引号后的片段，计数仍返回 1；同日用 BSD cat -A 检查隐藏字符也因不支持该参数直接失败。 2026-12-29 GR65-ci 用 `cat -A` 查看工作流时 macOS 自带 BSD cat 报 illegal option，临时检查未执行，属直接套用 GNU 选项。 GR65 集成助手首次从临时脚本目录读取 LESSONS.md 失败，另有未引用的等号标签触发 zsh 展开。
- 修复 commit：无（验收命令当场修正）。改用 Ruby YAML 解析工作流，逐项确认表格列数分布为 50 行 9 列和 20 行 2 列，临时清理仅 unlink 单一临时映射并 rmdir 本次空目录。 GR65-ci 改用 `sed -n` 读取工作流片段。GR55 改用 sed 允许无 Go 文件，打印标签加引号，重新完成全部检查。 GR62 使用 lane- 前缀，按符号与 rg --files 定位到 internal/core/plan.go、internal/doccheck/doccheck_test.go。以原始字符串传递正则后复核六路实际文件，越界列表均为空。 GR62-Q 改为 `cmd > log 2>&1; echo EXIT:$?` 并保留日志尾部。 从仓库根运行并通过 PYTHONPATH 加载临时模块，输出标签加引号。
- Done right: 优先使用已安装解析器，明确核对管道各阶段错误与预期非空输出，跨多层命令优先传字面字符串；清理只处理已知本次创建的文件与空目录。ripgrep 的 `-r` 需要替换文本参数，递归加行号应写 `rg -n`；发现输出被整体替换时先核对命令参数再判断结果。 读取管道中某一命令的退出码前先确认当前 shell 的变量名与语法，拿不到时退回无管道的重定向加 `$?`。 辅助脚本先核对工作目录和仓库根。
- Seen 8× (2026-12-12, 2026-12-13, 2026-12-13, 2026-12-15, 2026-12-15, 2026-12-29, 2026-12-29, 2026-12-29).

**校验地址时先检查 IPv6 区域标识，再对映射地址做 Unmap。**
- 2026-12-12 GR53-K 提交前静态审查发现，`internal/capture/config.go` 的 `endpoint` 先调 `netip.Addr.Unmap` 再检查 `Zone`。标准库对 IPv4 映射地址改用 IPv4 的无区域表示，导致带区域的映射地址可绕过拒绝规则。另有直接比较地址文本无法识别同一上游的等价 IP 写法。
- 修复 commit：无独立提交，已在 GR53-K 首次提交前调整校验顺序，上游比对按端口和去映射后的 IP 判断。
- Done right: 先检查原始地址中不允许的属性，再归一化比对；回归覆盖带区域的映射地址、映射环回地址和同一上游的不同 IP 写法。按本轮要求只编译测试，未执行。
- Seen 1× (2026-12-12).

**批量局部替换必须保证每条目标片段在文件内唯一，并核对实际替换次数。**
- 2026-12-12 GR53-P 编写 `internal/capture/proxy_test.go` 时，对 `defer origin.Close()` 两行目标做批量替换，因同文件有三处相同片段，7 处编辑实际触发 9 次替换，将 `closeRelease()` 误写入另两个测试函数；随后 `go vet -p 2 ./...` 在 `proxy_test.go:670` 报 `undefined: closeRelease`。若误替换碰巧可编译，在只编译不运行的构建级交付中会留下隐蔽回归。 GR65-table 更新复盘时用空白行定位条目结束，最后一条直接结束于文件尾，脚本写入前抛出 ValueError。 2026-12-29 GR65-stream 编辑 scripts/check-stream-invariants.py 时，I-05 的四项返回语句也匹配 I-04 六项返回语句的前缀，唯一性断言在写入前中止了编辑。
- 修复 commit：无独立提交，已在 GR53-P 首次提交前补足函数级上下文恢复另两处清理代码，并重跑 `go vet -p 2 ./...` 与编译级测试通过。 改用唯一标题与四条项目符号定位，写入前检查 Seen 行。 GR65-stream 核对两处返回语句后按函数范围匹配完整行，未误改文件，无独立修复提交。
- Done right: 局部编辑的 `Target` 始终包含函数头或唯一上下文，执行后核对工具返回的替换次数是否等于预期编辑数；每次批量替换后立即执行 `gofmt -l`、`go vet` 与 `git diff` 复核。 文本替换应同时覆盖文件中部和末尾。 返回语句应包含行尾，避免命中更长元组的前缀。
- Seen 3× (2026-12-12, 2026-12-29, 2026-12-29).

**代理统计定长请求体时不能只依赖 `io.EOF` 触发上传完成回调。**
- 2026-12-12 GR53-P 提交前静态审查发现，`internal/capture/proxy_handler.go` 的 `proxyCountReadCloser.Read` 最初只在 `err == io.EOF` 时启动 HTTP 响应头超时计时器；对于带确定 `Content-Length` 的请求，Go `http.Transport` 通过 `io.CopyN`/`io.LimitedReader` 精确读满字节后不会再发起下一次 `Read`，若末次读取返回 `(n, nil)` 则计时器永远不会启动。
- 修复 commit：无独立提交，已在 GR53-P 首次提交前改为在 `err == io.EOF` 或 `expected > 0 && total >= expected` 时触发一次回调，并在 `TestProxyTimeouts` 增加定长 POST 响应头超时回归（按本轮要求只编译未运行）。
- Done right: 包装 `http.Request.Body` 做流式计量或阶段切换时，同时按 `io.EOF` 与 `ContentLength` 到达上界判定主体读完，并用 `sync.Once` 保证回调仅执行一次；超时测试同时覆盖无体 GET 与定长 POST。
- Seen 1× (2026-12-12).

**TUN 的目标地址限制与本机源地址校验应分开处理。**
- 2026-12-12 GR53-T 提交前静态审查发现，`internal/capture/stack_service.go` 初稿在 `acceptIP` 对源地址强制要求 `IsGlobalUnicast()`。若虚拟接口使用链路本地单播源地址，发往已选目标的包会在进入协议栈前被误丢弃。未在实机复现。
- 修复 commit：无独立提交，在 GR53-T 首次提交前修正。源地址允许链路本地单播，目的仍须精确匹配会话的 IPv4。
- Done right: 按通信方向分别核对源和目的，保留 K 的目标校验与栈内 /32 约束。`TestStackSourceAndTarget` 对同一链路本地地址分别用作源和非目标目的做相反断言，本轮仅编译。
- Seen 1× (2026-12-12).

**授予单次设备能力前，须同时核对调用账户、实际调用进程和签名身份。**
- 2026-12-12 GR53-M 提交前静态复核发现，`cmd/gorequest-tun-mac/main.go` 初版只比较 socketpair 的 LOCAL_PEERCRED 与 SUDO_UID。若账户获准非交互调用 helper，同账户的其他程序也可能自行构造请求。未实际运行提权或设备操作。
- 修复 commit：无独立提交，随本卡首次交付。增加内核对端 PID、进程祖先关系、启动时间及同团队桌面签名检查，缺少身份依据拒绝交付。
- Done right: 将授权账户与可获设备的进程分开审查，限制签名要求的输入，核对身份检查前后是否仍为同一进程。验收应覆盖同 UID 非桌面进程、签名不符、对端退出与取消，构建不能代替实机验证。
- Seen 1× (2026-12-12).

**单个 IPv4 单播目标还须根据本机接口掩码排除子网号与定向广播。**
- 2026-12-12 GR53-M 提交前静态复核发现，`cmd/gorequest-tun-mac/route.go` 初版检查 IsGlobalUnicast、RTF_BROADCAST 和本机地址，但没有覆盖无独立广播主机路由的子网边界，例如本地 192.0.2.1/24 的 192.0.2.255。
- 修复 commit：无独立提交，随本卡首次交付。按接口 IPv4 掩码排除本机、网络与广播目标，保留 /31 的对端语义。
- Done right: 用 /24、非整字节前缀、/31 和 /32 做边界回归，明确区分地址类别检查与接口相关限制。本轮仅编译测试源码。
- Seen 1× (2026-12-12).

**Windows IP Helper 的初始化函数可能写入非法占位值或开启额外标志，创建路由前必须明确覆盖。**
- 2026-12-12 GR53-W 提交前静态复核发现，`internal/capture/win_route.go` 初稿调用 `InitializeIpForwardEntry` 后只填写接口、目标、下一跳、度量和协议，遗漏 `SitePrefixLength` 和四个布尔标志。按 [Microsoft 说明](https://learn.microsoft.com/en-us/windows/win32/api/netioapi/nf-netioapi-initializeipforwardentry)，初值包括非法站点前缀和开启的 Publish 等标志，不能直接用作本机临时 /32。未实际改动路由。
- 修复 commit：无独立提交，GR53-W 首次提交前已在 `winHostRoute` 显式设置合法前缀并清除 Loopback、AutoconfigureAddress、Publish 和 Immortal。
- Done right: 对照初始化和创建两个 API 的字段约束，检查传入系统的完整行。回归只构造内存行并检查接口、/32、下一跳和标志。本轮仅编译，不以构建证明实机路由生效。
- Seen 1× (2026-12-12).

**创建虚拟适配器前应检查驱动包兼容性，不能只排查是否调用卸载 API。**
- 2026-12-12 GR53-W 首轮静态审查发现，只调用 WintunCreateAdapter、从不调用 WintunDeleteDriver 仍有风险。[Wintun 上游 DriverInstall](https://github.com/WireGuard/wintun/blob/master/api/driver.c) 在发现旧版兼容驱动时有停用适配器及移除旧包的路径。初稿遗漏此检查，未实际运行。
- 修复 commit：无独立提交，GR53-W 提交前在 `internal/capture/win_ring.go` 增加 `winCheckDrivers`，通过未注册的设备信息项枚举兼容包，拒绝与已校验 DLL 内嵌 INF 不同或无法核对的包。
- Done right: 沿创建接口核对驱动存储区的隐式操作，先校验再创建，保留多版本共存、检查后并发变化和真实驱动安装路径为实机验收项，不凭 API 名称断言无副作用。
- Seen 1× (2026-12-12).

**解析工具结果前先核对命令的实际返回结构。**
- 2026-12-12 GR53-W 查阅公开 API 资料时，临时查询脚本假设返回对象带 content 数组，对未定义值调用 map 抛出 TypeError，首次查询未能展示资料。同日 GR53 清理前，主会话误用 hc get 的 labels 字段过滤 hc ls --json 摘要，触发 KeyError，未执行清理动作。2026-12-22 GR64 清理前将 hc ls 的 status 字符串当作 hc get 的嵌套对象，调用 get 失败。
- 修复 commit：无，查询脚本未进仓库。改为读取工具原始返回值，随后取得 Wintun 与 IP Helper 的文本资料。清理前改用 hc ls --label 精确筛选，核对专用 space 与 8 个终端一一对应。GR64 直接核对列表中的状态值，用 hc ls --label 限定空间并比对五个终端 ID。
- Done right: 对类型未固定的查询先检查返回值，再按实际结构提取文本，区分脚本报错与来源不可用。列表与详情的字段分别核对，执行清理前比对完整 ID 集合。关闭空间返回后，等待终端退出再核对活动列表。
- Seen 3× (2026-12-12, 2026-12-12, 2026-12-22).

**调用 `uikit.ActionCursor` 时必须先设置 `.Disabled(...)`，不能先设光标再禁用。**
- 2026-12-12 GR53-U 静态审查发现，`internal/desktop/capture_ui.go` 初稿对开始/停止/清空按钮写成 `uikit.ActionCursor(btn).Disabled(...)`；而 `internal/desktop/uikit/action_cursor.go` 在调用当下读取 `e.IsDisabled()` 且 MyGo v0.7.4 不会清除禁用控件的显式光标，导致禁用按钮仍显示手型光标，编译与 vet 均不会报错。
- 修复 commit：无独立提交，已在 GR53-U 首次提交前改为先 `.Disabled(...)` 再传给 `uikit.ActionCursor(...)`。
- Done right: 对可能禁用的按钮始终写成 `uikit.ActionCursor(ui.Button(c, label).Disabled(cond))`（或 `uikit.PrimaryButton(...).Disabled(cond)`），先写禁用态再应用光标；修改前核对 `internal/desktop/uikit/action_cursor.go` 契约，按本轮构建级要求仅作编译检查，未执行 UI 测试。
- Seen 1× (2026-12-12).

**POSIX Shell 用 `od` 解析二进制头时必须加 `-v` 并禁用通配展开，防止重复字节触发路径展开。**
- 2026-12-12 GR53-B 提交前静态审查发现，`scripts/gr53-stage-capture.sh` 与 `scripts/gr53-verify-manifest.sh` 初稿用 `od -An -tx1` 且未加 `set -f` 就执行未加引号的 `set -- $bytes`；重复 16 字节行会被 `od` 压缩为 `*`，在未禁通配展开时会把当前目录文件名展开进字节数组。另 `git diff --cached --check` 暴露多行字面量 `IFS` 引入行尾空白，且未暂存新文件不会被裸 `git diff --check` 检查。
- 修复 commit：无独立提交，已在 GR53-B 首次提交前改为 `od -v -An -tx1`、`tr '\t\r\n' '   ' | tr -cd '0-9a-fA-F '`、单行 `IFS=' '` 并以 `set -f` / `set +f` 包裹 `set --`。
- Done right: 二进制字节解析一律使用 `od -v` 禁止 `*` 省略，统一空白为单空格并仅保留十六进制与空格，在分词前后切换 `set -f`/`set +f` 且立即校验 `$#`；新增文件暂存后再跑 `git diff --cached --check`。
- Seen 1× (2026-12-12).

**反向失败检查必须核对实际报错内容，不能只因退出非零就判定命中目标分支。**
- 2026-12-12 GR53-B 静态验证四目标缺失产物 fail-closed 行为时，首轮在 zsh 用 `set -- $target` 拆分 `"darwin arm64"`，zsh 默认不拆分变量导致传入空 `--arch` 触发 `Usage:` 退出 2；脚本虽打印 `OK fail-closed`，实际只测到了参数解析失败，未走到缺失源码/产物检查分支。
- 修复 commit：无（本地验证命令修正，未修改产品代码）；改为嵌套 `for os in darwin windows; do for arch in arm64 amd64` 后，全部四目标均输出真实的缺失 `cmd/gorequest-tun-*` 与缺失输出目录错误。
- Done right: 负向检查不仅断言退出码非零，还要目视或断言具体报错关键字指向预期的业务守卫分支；在 zsh/sh 中拆分参数使用独立变量或显式循环，不依赖未加引号的变量分词。
- Seen 1× (2026-12-12).

**暂存与清理脚本不得对共享资源目录整目录 `rm -rf`，也不得用整目录 `.gitignore` 遮蔽无关资源。**
- `4700040`（GR53-B 首轮交付）被独立验收退回：`scripts/gr53-stage-capture.sh` 在 stage/clean 及失败回滚（`PARTIAL_DIR`）直接整目录 `rm -rf resources/<platform>-<arch>`，且 `.gitignore` 忽略整层 `/resources/<platform>-<arch>/`；既会误删或遮蔽非本卡资源，也未拦截已有同名组件与符号链接边界。
- 修复 commit：无独立拆分，随 GR53-B 返修提交一并修复（哈希见 result.txt）。
- Done right: 严禁对共享或目标目录执行 `rm -rf`；暂存前检查目录、祖先、清单及目标路径均非符号链接且无既有同名文件，以 `set -C` 原子新建并写入含文件名与 SHA-256 的 `.gr53-staged-manifest`；失败回滚与 `clean` 仅删除本次清单拥有且哈希未变的文件，空目录仅在本次创建时 `rmdir`，保持 `clean` 幂等，并将 `.gitignore` 缩小到具体生成文件。
- Seen 1× (2026-12-12).

**macOS Intel（`darwin/amd64`）经 `go build` 产出的辅助程序默认无 ad-hoc 签名，须在打包前完成签名并保留执行位。**
- `4700040`（GR53-B 首轮交付）被独立验收指出：Go 1.27 链接器仅对 `darwin/arm64` 自动写入 ad-hoc 签名（`cmd/link/internal/ld/lib.go` 的 `NeedCodeSign`），`darwin/amd64` 产出的 `gorequest-tun-mac` 默认未签名；`scripts/gr53-verify-manifest.sh` 要求 `codesign --verify --strict`，需保证打包前即具合法签名且不丢可执行位。
- 修复 commit：无独立拆分，随 GR53-B 返修提交一并修复（哈希见 result.txt）。
- Done right: 在 macOS 宿主暂存 `gorequest-tun-mac` 时先执行 `codesign --verify --strict`，未签名则调用 `codesign --force --sign -`，随后重新设置 `chmod 0755` 并复核 Mach-O 架构、执行位与 `codesign --verify --strict`，并在 `staged` / `macos-dev-app` / `release` 校验路径保持一致。
- Seen 1× (2026-12-12).

**合并或删除章节标题后，必须立即重排并复查后续编号的连续性。**
- GR53-D 文档工作区（无引入 commit）：为压缩行数合并“协议行为”与“状态区分”两节时删掉了原第七节标题，却未同步重排后续“八、九、十、十一”，标题一度从六直接跳到八；交付前用标题清单检查发现并修正，未进入提交。
- 修复 commit：无（工作区当场修正，修正随本卡文档提交交付）。
- Done right: 合并或删除章节后立刻用 `rg -n '^#{1,3} '` 列出全部标题，核对中英文编号连续；压缩行数与结构调整分开执行，完成后统一复查。
- Seen 1× (2026-12-12).

**跨卡文档必须按实际提交的接口契约核对记录语义、平台信任与恢复路径，不能按计划稿或直觉书写。**
- GR53-D 首轮 `efe9d90` 被静态核对退回：文档写成隧道状态与业务状态分列、存在可点击恢复入口、公共包可直接使用 TUN；而 GR53-K `741f95d` 记录的是已结束流（最多 512 条、目标仅 host:port，CONNECT 只记结果），GR53-M `deac083` 要求同 Apple 团队签名的固定 helper 与管理员保护路径，GR53-W `8d77945` 要求桌面与 helper 同受信叶证书及签名 Wintun，异常退出依赖设备生命周期回收而非重新打开恢复。
- 修复 commit：本卡后续文档提交（哈希见 result.txt）。
- Done right: 写跨卡文档前先 `git show` 对应提交的契约与实现，按字段、错误值和信任前置逐项对照；公共 ad-hoc 或未签名包明确只保证代理入口，不提供绕过校验或免密提权指导；没有证据的能力保留“待验”。
- Seen 1× (2026-12-12).

**代理需要保留对端声明的逐跳响应头名单，才能完整过滤。**
- 2026-12-12 GR54 实跑 `TestProxyHTTPThreeExits` 时三种出口均泄漏测试头 X-Resp-Hop。`f13e7e6` 的单流 Transport 和 `e2eb7e4` 的模拟上游强制关闭连接，Go 测试服务会用 close 覆盖 Connection 字段中的逐跳名单，导致过滤器失去依据。
- 修复 commit：`32ce127`。单流由 Finish 关闭连接，模拟上游显式释放空闲连接，保留原过滤断言。
- Done right: 测试自定义逐跳字段时逐段核对实际收到的 Connection 值。在直连、HTTP 上游、SOCKS5 三条路径上都执行请求与响应过滤测试。
- Seen 1× (2026-12-12).

**CONNECT 接管连接后要保留半关闭语义，区分数据传输错误和重复关闭。**
- 2026-12-12 GR54 实跑 `TestProxyConnectThreeExitsAndBufferedBytes`，`e2eb7e4` 在 Hijack 后继续用请求上下文，客户端写端 EOF 可让 HTTP 服务器取消该上下文并截断回包。新增 TLS 测试在 Rosetta 下另复现 `f13e7e6` 的 Relay 双向复制均成功却报错，跟踪到转发 FIN 时 CloseWrite 返回 ENOTCONN。
- 修复 commit：`32ce127`。已接管的隧道使用代理生命周期，只有复制成功后 CloseWrite 返回 ENOTCONN 才视为已关闭。保留读取失败、连接重置及其他写入错误。
- Done right: 用真实 TLS、半关闭后回包、窗口关闭和 `TestRelayDisconnectAfterEOF` 分别覆盖。按阶段记录错误，不能用 HTTPS 业务响应成功推断隧道收尾成功。HTTP 只统计正文，检查双向非零字节要发送带正文的请求。
- Seen 1× (2026-12-12).

**模拟窗口的断言也必须与异步快照刷新同步。**
- 2026-12-12 GR54 用 -race 发现 `93cf434` 的 `TestGR53CaptureRecordsFilterCapClearNarrowAndThemes` 在 w.do 退出后读取记录数，与 applySnapshotOnUI 写快照并发。启动中断言也有相同访问模式。
- 修复 commit：`32ce127`。在同一 w.do 内完成操作和即时状态断言。
- Done right: 测试按真实窗口线程约束访问控制器，异步观察用同步信号，针对抓包窗口连续跑 -race。
- Seen 1× (2026-12-12).

**权限说明须与当前平台真正支持的授权流程一致。**
- 2026-12-12 GR54 的 macOS 原生窗口仍使用 `93cf434` 的通用授权弹窗提示。用户询问密码与设置入口，核对 `84224ba` 后确认 macOS 后端需要预授权，临时签名包在授权前就会失败。 2026-12-13 用户追问其他工具如何安装，GR55 的界面把项目对 Apple 团队签名的要求泛化为所有临时签名版都不能安装。
- 修复 commit：`32ce127` 更新 macOS 中英文前置条件、组件与权限错误提示。首次安装和系统授权引导仍未实现。 GR56 的 `4a53dfc` 对强化运行时临时签名构建另加系统安装器流程，实际授权待验。
- Done right: 分开验证组件不受信、授权被拒和已受信成功三种状态。只有确实注册了可审批服务时才引导用户前往对应设置。 区分系统能力与项目限制，分别测试本机安装、团队签名注册和损坏组件拒绝。
- Seen 2× (2026-12-12, 2026-12-13).

**校验 launchd 套接字父目录时要核实系统目录的组写权限。**
- 2026-12-13 GR55-R 静态复核发现，`internal/capture/mac_daemon.go` 初稿对所有父目录一律拒绝组写。本机 `ls -ld /private/var/run` 显示该目录为 root:daemon、0775，会在探测端点前拒绝正常目录，也会挡住无端点时的预部署通路。
- 修复 commit：无独立提交，随 GR55-R 首次提交修正。只对固定目录和系统 daemon 组允许组写，仍要求 root 所有、禁止其他人写入，并检查调用者实际写权限。
- Done right: 逐级核对规范路径、属主、组和模式，测试覆盖默认目录、其他组、其他目录和全局可写模式。本轮仅编译测试，未访问服务。
- Seen 1× (2026-12-13).

**接收 Unix 描述符时，清理条件不能依赖正文读取字节数。**
- 2026-12-13 GR55-R 提交前检查发现，`macReadFrame` 初稿在拒绝零字节附带描述符时只在 n > 0 才关闭新 fd。另有轮询器在进入回调前返回错误的路径，此时默认零值不能作为有效 fd 关闭。未在实机复现。
- 修复 commit：无独立提交，随 GR55-R 首次提交修正。每次进入轮询前都将接收 fd 置为 -1，出错按是否取得所有权关闭本次及之前的描述符。
- Done right: 分别审查轮询超时、空载荷、附加权利及多段读取的失败出口。用本地 socketpair 覆盖异常描述符和非 utun 句柄拒绝，本轮仅编译。
- Seen 1× (2026-12-13).

**核对本地 API 和源码前，先按符号查找定义并核实文件名与手册格式。**
- 2026-12-13 GR55-R 只读排查期间，按猜测指定了不存在的 SDK 头文件、压缩版 codesign.1.gz 和带 less 的 doccheck 文件名。部分查询报缺失或触发 zsh 的 no matches found，管道后续输出容易遮住前面的失败。 2026-12-13 GR55-U 查阅提示条、记录和标签控件时按名称猜测文件，读取 notice.go、record.go、tab_item.go 报文件不存在。组合命令的后续输出正常，不能据此判断每段源码都已读到。 2026-12-29 GR65-assert 核对 GR62-R 与文档画布入口时按猜测执行 wc -l internal/desktop/gr62r.go、gr64_code*.go、view.go，其中 gr62r.go 与 view.go 并不存在（实际为 gr62r_state.go，欢迎页视图在 welcome.go），命令以退出码 1 结束；组合输出里没有报错行，若不看退出状态会误以为文件已读到。 GR65-table 首次统计文件行数时将白名单 doc_canvas*.go 交给 zsh 展开，基线没有匹配项，导致整条 wc 未执行。 2026-12-29 GR65-sub 核对流事件脱敏时误猜 internal/stream/log.go，rg 报路径不存在，组合查询后续仍有输出。2026-12-29 GR65-stream 核对 FrameHandler 调用方时猜测存在 internal/graphql 目录，rg 报路径不存在，其余路径仍有输出。 2026-12-29 GR65-grpc 盘点入口时猜测存在 app_test.go、workspace_test.go 和 internal/graphql，wc、rg 报路径不存在，组合查询仍返回其他结果。
- 修复 commit：无，查询未进入产品。改读实际的 SecCode.h、未压缩的 codesign.1 和 internal/doccheck/doccheck_test.go。 GR55-U 使用 rg 核实 uikit/components.go、capture/records.go 和 uikit/tab.go 后完成查阅。 本次只读查询改用 rg --files 及已核实路径重新统计，无产品改动。 GR65-sub 改为检索 internal/stream 目录，确认 Log.Append 与 applyRedactionLocked 在 stream.go。GR65-stream 改用全仓 Go 符号检索，确认 GraphQL 订阅回调在 internal/websocket/subscription.go。 GR65-grpc 按 buildProjectMenu、cancelAllRequests 和 EvaluateTarget 搜索实际实现及测试，无产品改动。
- Done right: 先列目录或对目录执行 rg，再按找到的路径读取声明。遇到空结果，区分文件名未匹配、文件不可读和声明本身不存在。 组合查询逐项核对输出与错误。 可选 glob 用 rg --files -g 传入字面量。跨包追踪回调先用 `rg -n 'FrameHandler|\.Latest\(' --type go` 找出所有消费者。
- Seen 7× (2026-12-13, 2026-12-13, 2026-12-29, 2026-12-29, 2026-12-29, 2026-12-29, 2026-12-29).

**镜像校验清理时，应确认挂载点确实切换到了新设备。**
- GR55-B 提交前静态复核发现，`scripts/gr55-verify-macos.sh` 初稿在 attach 前就创建临时目录，退出时只按目录是否存在决定是否调用 detach。挂载失败时目录依然存在，会对普通目录尝试卸载并忽略错误。本轮未实际挂载。
- 修复 commit：无独立提交，随 GR55-B 首次提交修正。记录挂载前的设备号，检查私有目录未变成符号链接且设备号已变化后才读取镜像和执行卸载，卸载失败时报错。
- Done right: 分开核对挂载失败、内容验证失败和正常退出三条路径。只对本次挂载点执行 detach，空目录使用 rmdir，禁止递归删除挂载目录。
- Seen 1× (2026-12-13).

**解释系统注册错误前应先核对 NSError 的 domain。**
- 2026-12-13 GR55-M 提交前静态复核发现，`internal/capture/helper_darwin.go` 初稿直接把 NSError.code 映射为 SMErrors.h 的枚举，其他错误域的同值错误可能被误报为签名不合格或缺组件。未调用注册接口。
- 修复 commit：无独立提交，随 GR55-M 首次交付。动态读取 ServiceManagement 的错误域常量，未知域保留实际查询状态并返回 ErrService。
- Done right: 对照本机 SMAppService.h 的版本约束，不能在 macOS 13/14 强制解析 macOS 15 才导出的错误域。以相同错误码、不同错误域做内存回归，核对注册失败与刷新状态分开处理。本轮仅编译。
- Seen 1× (2026-12-13).

**验证 launchd plist 的整数时要核对 NSNumber 的类型。**
- 2026-12-13 GR55-M 提交前静态复核发现，`internal/capture/mac_registration_bundle_darwin.go` 初稿只用 isEqualToNumber: 比较 SockPathMode，无法区分整数 438 和实数 438.0。launchd.plist(5) 要求整数。未实机注册。
- 修复 commit：无独立提交，随 GR55-M 首次交付。先限定整数编码，再核对 438。
- Done right: 解析属性列表时同时核对容器结构、字段类型与值。用仅修改数值类型的内存 plist 覆盖回归，本轮仅编译。
- Seen 1× (2026-12-13).

**切换 MyGo 主页面时需保留控件内部的滚动状态。**
- 2026-12-13 GR55-U 提交前静态检查发现，初稿在 App.View 中按条件替换两个带 Key 的容器，仅保留了显式 TrackScroll 的位置。MyGo v0.7.4 的 runtime.go 中 prune 会清理未构建且不属于保留页面的状态，导致 uikit/tab_scroll.go 用 ui.Local 保存的请求标签栏横向位置丢失。未实跑窗口。2026-12-22 GR64 在 `9445fb3` 与模式分支组合预览中用下拉选择 TUN，等菜单消失再模拟 HelperMissing，首帧显示抓包但第二帧跳回外观。一次性定位已被消费，ui.Local 中的分类未能跨帧保留。
- 修复 commit：无独立提交，随本卡首次提交改为每个 App 使用 ui.Router，固定复用两个页面，以 TransitionNone 只构建当前页。GR64 将选中分类放在项目 App 上，关闭时重置，侧栏点击后同步分类状态，提交见账本 §64。
- Done right: 对照控件的状态所有权检查切页，分别覆盖显式 ScrollState 和 ui.Local。TestGR55RequestStripKeepsLocalScroll 先滚动真实标签栏，再往返两次比较同一标签的位置；按本轮要求仅编译。下拉操作、关闭过渡、异步结果、弹窗显示要连贯预览，检查后续帧。GR64 的 12 帧原生预览均保留 Helper 提示，补 TestGR64HelperRedirectSurvivesDropdownDismissal 源码。
- Seen 2× (2026-12-13, 2026-12-22).

**MyGo 的 HasText 会匹配子串，判断某个导航项是否存在时要匹配完整标签。**
- 2026-12-13 GR55-U 静态核对发现，TestGR55WorkspaceSwitchAndShortcuts 初稿用 HasText 检查“文件”标签是否隐藏，抓包空态的“本地文件”也会命中。MyGo v0.7.4 的 headless.go 使用 strings.Contains，直接断言会误报侧栏仍在显示。 GR56 在 `d277b0e` 复现 U32 几何断言失败。GR55 增加工作区条后，路径已不在窗口顶部 46 DIP 内，中文 Find("请求") 还会先命中同名切页。 2026-12-29 GR65-assert 的 TestWelcomeSeparatedFromWorkspace 用 tt.HasText("Send") 判断编辑区控件是否存在，欢迎页的 "Send a Request" 动作按钮同样命中，断言在控件本不存在的窗口里直接失败；本卡改用 i18n_test.go 的 hasExactLabel 逐字比较完整标签。 2026-12-29 GR65-settings 复核 `b3490b3` 的抓包齿轮用例发现，详情遮罩下仍能找到背后的设置文字，点击却不会打开设置。修正先关闭详情的操作顺序后，初稿仍用标题判断弹窗，英文 `InspectDefaultLabel` 和 `InspectTitle` 都是 Flow details，中文前者也包含后者。
- 修复 commit：无独立提交，本卡首次提交前改为使用 i18n_test.go 的 hasExactLabel。 `fd826a8` 将路径断言限定在请求工作区，以项目按钮为定位基准。 GR65-settings 在本卡提交前改为判断包筛选框与弹窗状态，合入 `9baf38c`。
- Done right: 将控件标签与说明文案分开判断，检查导航项时使用完整标签或可见几何，同时检查切回后控件确实出现。中英文用例仅编译，未运行。 同名项先隔离查找范围，再断言相对位置。U32 两个语言用例均已通过。 判断弹窗先核对两种语言的控件名与遮罩层级。用 `TestGR64CaptureGearEntriesMutexDismissAndShortcutGuard` 分别检查 Esc 后点齿轮和控制器直接替换弹窗，核对 `inspectModalOpen` 与详情独有的 `InspectSearchPlaceholder`。
- Seen 4× (2026-12-13, 2026-12-13, 2026-12-29, 2026-12-29).

**助手安装按钮的可见性和操作权限要分别检查。**
- 2026-12-13 GR55-U 返修静态核对发现，captureHelperPanel 无条件绘制安装按钮，allows 只禁用了点击。macOS 12 的 HelperLegacy 仅支持管理员预部署，初次探测时也无法确定是否支持应用内安装。原测试对所有状态都要求显示按钮。
- 修复 commit：无独立提交，随 GR55-U 首次提交按探测结果显示按钮，保留临时签名时的禁用按钮与原因。
- Done right: 在 TestGR55HelperStatesAndActions 中分别检查首次探测、各状态的完整按钮标签与动作权限，HelperLegacy 保留预部署说明和刷新，只有 HelperNotRegistered 可申请安装。本轮仅编译，未实跑。
- Seen 1× (2026-12-13).

**本地安装包要检查实际安装目录及权限清单，避免接管共享目录。**
- 2026-12-13 GR56 初版以根目录为安装位置，解包后 lsbom 显示共享的 Library 和 PrivilegedHelperTools 也进入载荷，可能影响已有目录权限。未实际安装。
- 修复 commit：`4a53dfc` 将安装根改为 GoRequest 专属目录，仅向 LaunchDaemons 安装固定名称的 plist。
- Done right: 用 pkgutil --expand-full 检查 PackageInfo 的 install-location 和 auth，以 lsbom 核对所有者与权限，再验证 plist、脚本语法及 Helper 字节一致性。
- Seen 1× (2026-12-13).

**验证 CDHash 前先确认测试样本与交付物架构一致。**
- 2026-12-13 GR56 使用多架构样本验证单一 CDHash 时，其他架构无法满足同一哈希。随后拆分样本误用了 lipo 的 -out 参数。
- 修复 commit：无独立提交，仅临时验证样本。核对工具用法后改用 -thin 和 -o，改以单一架构样本和实际构建的应用验证。
- Done right: 用 lipo -archs 先确认切片。分别核验各架构产物的签名和标识，只有执行过动态校验的目标才记录运行结果。
- Seen 1× (2026-12-13).

**验证 launchd 监听描述符时要覆盖真实的套接字激活与重命名。**
- 2026-12-13 GR57 用户报告 TUN 设备不可用。由 `b01ef6d` 引入的监听检查假设内核名称等于公开路径且 SO_ACCEPTCONN 可读。macOS 27.2.1 上服务反复退出 73，独立 LaunchAgent 实测内核保留 launchd 暂存路径，查询该选项返回 ENOPROTOOPT。探针第一次在公开节点就绪前连接也遇到缺失或拒绝。
- 修复 commit：`18b5164` 分别检查固定的公开节点与 launchd 交付的唯一监听描述符，允许受限的 Listener 暂存名称。仅在选项不受支持时排除已连接流，仍要求 Accept 成功及双向身份核验。桌面端单独报告 Helper 超时。
- Done right: 检查实际激活结果、属主、监听名称、握手与超时。探针需要等候公开地址开始接受连接。TestLaunchSocketName 和 TestMacDaemonTimeout 覆盖名称边界和错误映射，真实系统服务另以 TCP 往返及路由回收验收。
- Seen 1× (2026-12-13).

**区分 Helper 激活成功、会话存活和真实数据往返。**
- 2026-12-13 GR57 修正监听后，两次单地址验证在 utun 挂载约 15 毫秒后退出，界面显示抓包服务异常终止。后一次成功完成 TCP 往返。2026-12-13 GR58 实机（macOS 27.2.1 arm64）通过新「复制诊断信息」捕获首次现场：`helper.state=enabled`、`open_ms=running_ms=first_error_ms=done_ms=307`、`device.last_health=ok`、`packets_read=0`，首因落在 `device_read` 的 `mac_read_eof`——即 `macDevice.ReadPacket` 首次 `unix.Read` 即返回 `(0, nil)` 并触发即时清理。底层 XNU 触发条件（存活 `SOCK_DGRAM` 瞬时零读 vs 内核真实 `SS_CANTRCVMORE`/`POLLHUP`）待实机复验，不能编造根因。
- 修复 commit：本轮在 `internal/capture/mac_packet.go` 遇到 `n == 0` 时通过 `raw.Control` 探查 `O_NONBLOCK`、`SO_ERROR`、`poll`（`POLLHUP`/`POLLERR`/`POLLNVAL`）、`UTUN_OPT_IFNAME`、设备健康与一次 `MSG_DONTWAIT` 复读；仅当证实套接字存活（无 HUP/ERR 且复读返回 `EAGAIN` 或真实包）才计入 `device.read_zero_ignored` 并继续（带连续上限防空转），否则按精确脱敏细分子码退出。仍待实机复验。
- Done right: 区分设备读写、协议栈退出与接口变化，在 datagram `utun` 首次 `read == 0` 时必须先核查套接字与接口内核态再区分瞬时空读和真实断开，并记录可复制的脱敏细分子码与计数。`TestMacReadZeroProbeAndEOFClassification` 覆盖瞬时零读恢复、伴随真包恢复、真实 HUP 退出、不健康零读与零读突发上限。
- Seen 2× (2026-12-13, 2026-12-13).

**单地址收发通过不能代表已覆盖本机应用的日常网络请求。**
- 2026-12-13 GR58 用户反馈仍异常终止，且未看到预期的本机请求。GR57 仅对一个合成 IPv4 目标做了 TCP 往返。当时 Config.TargetIPv4、macOS 的主机路由和 stackService.acceptIP 均限定单一目的地址，流列表还区分活动流与已结束记录。中断原因仍待查。2026-12-14 用户反馈浏览器访问局域网服务时 TUN 无记录。现场确认浏览器连接已建立，目标同时是默认网关，路由指向物理网卡。
- 修复 commit：`ba9b2c6` 增加全部公网 IPv4 范围，仍排除私网。macOS 单目标模式保留 `84224ba` 的网关及已有主机路由保护。此次网关流量不在两个范围内，未改路由策略。会话异常终止另行验收。
- Done right: 明确显示抓包范围和记录时机。使用多个受控目的地址和独立客户端核对覆盖范围，在失败后保留可复制的脱敏诊断，不能仅凭一条成功记录判断整机捕获或稳定性。排查漏抓时先对照浏览器连接、目标路由和默认网关，再核对 `TestPublicIPv4RoutesDisjointAndExact` 与 `TestMacRouteConflicts`。若目标是网关，在实际出口网卡上按目标地址和端口观察。
- Seen 2× (2026-12-13, 2026-12-14).

**TCP 分段时，识别了 HTTP 请求行也要等字段完整才能保存 Host。**
- 2026-12-13 GR59-S 提交前静态复核发现，`sniffHTTP` 初稿忽略最后一行是否已换行，在 `Host: api.` 处断开的请求会先发布半个域名，后续 `captureRequest` 又只补空字段，完整请求头解析后仍显示残缺值。未进入历史提交。
- 修复 commit：随 GR59-S 首次提交修正。仅从已换行的字段取 Host，收到完整请求头后用解析结果更新同一 HTTP 流的元数据。
- Done right: 区分协议锁定与字段收齐，在 `TestGR59TupleAndPlainHTTP` 里拆开请求行、Host、分块长度与响应头结束符，分别检查中间快照和最终值。本轮只编译抓包测试。
- Seen 1× (2026-12-13).

**会话重启后，先检查临时命令封装是否还在。**
- 2026-12-13 GR59-S 恢复工作时直接调用重启前缓存的只读查询函数，`eval(...) is not a function` 导致首次工作区核对未执行。恢复后该绑定不可用，具体清理机制待查。 GR60 同一会话中又把指令封装和 C 任务书保存在同一个键，导致调用报 SyntaxError；异步单元返回前新写的封装也未能在下一单元读取。GR64 用嵌套模板字符串保存任务书生成函数时出现 SyntaxError，未生成文件。
- 修复 commit：无产品代码改动。重新定义查询函数后用 `git status -sb`、`git log -1 --oneline` 和文件行数核对磁盘状态。 从落盘任务书复核内容并恢复命令封装，对尚未返回的单元独立绑定等待。
- Done right: 恢复时先用原始命令读取工作区状态，确认临时函数可用后再复用；按磁盘实际状态续做，不重复写文件。 按用途区分键名，异步调用完成前不要依赖它新写入的临时绑定。嵌套模板直接用 String(函数) 保存，逐树核对生成文件的实际大小。
- Seen 3× (2026-12-13, 2026-12-14, 2026-12-22).

**按版本半字节识别 IPv4 前，必须结合记录协议来源和明文 ASCII 载荷排除误判。**
- GR59-F 首轮 `8291908` 的 `parsePacketView` 只凭 `len(raw) >= 20 && raw[0]>>4 == 4` 与 IHL 范围判断 IPv4；代理模式产出的明文 HTTP 记录（`L4Proto=TCP`、`PayloadOffset=0`）以 `GET ...`（'G'=0x47，IHL 28）或 `HTTP/1.1 ...`（'H'=0x48，IHL 32）开头，长度足够时被误判为 IPv4，导致 `HasIPv4=true`、`PayloadLen=0`、`PayloadText` 为空、`Sniff=nil`，代理 HTTP 包检查失效。独立验收在提交后指出。
- 修复 commit：本轮返工提交（哈希见 result.txt）。
- Done right: 识别 IPv4 前先看 `pkt.L4Proto`：HTTP/CONNECT 直接排除；TCP/UDP 要求 `raw[9]` 分别为 6/17；空提示只接受 1/6/17 控制字节协议；另要求 IP TotalLen ≥ IHL。用 ≥40 字节的 GET/HTTP 响应样例在 `L4Proto=TCP` 与空值下回归 `HasIPv4=false`、`PayloadLen==len(raw)`、`PayloadText==string(raw)`。
- Seen 1× (2026-12-13).

**无 Entry 的 request 标签页不能发送或保存，内存草稿必须携带内存 Entry 与空基线。**
- `7ebcb8e`（GR59-U 首轮）`GR59CaptureOpenInRequests` 创建 Kind=request 但 Entry==nil 的 Tab，`requestFromTab`（`internal/desktop/tab.go:141`）与 `saveTab`（`internal/desktop/project_state.go:364`）都会直接返回 “no request”，草稿无法发送、脏标签保存也失败；`forms.go:98`、`snippet_state.go:119`、`performance.go:126`、`workspace_management.go:271` 等处还对 `tab.Entry` 无判空解引用，存在空指针风险。独立验收发现，首轮测试反而断言 Entry==nil，固化了该缺陷。
- 修复 commit：本轮返修提交（哈希见 result.txt）。
- Done right: 草稿持有仅存在于内存的 `*core.RequestEntry`（`Request` 带 SchemaVersion、Protocol、Name、唯一 ID 与 HTTP 定义；RelPath 位于 collections/ 下并用 `Store.Exists` 避开已有文件；`BaselineDigest` 与 `Tab.Baseline` 保持空串），用 `fillTabFromRequest` 填充 Tab 字段，不调用 `NewRequest`/`SaveRequest*`、不加入 `project.Requests`；回归断言 Entry 非 nil、ID 不在 project.Requests、`Store.Exists(RelPath)` 为 false 且 `requestFromTab` 无错误。
- Seen 1× (2026-12-13).

**滚动容器内的主要操作按钮必须固定在可见区域，集成交付必须实际运行新增 UI 用例。**
- `7ebcb8e`（GR59-U 首轮）把「在请求页打开」按钮放在 `MaxHeight(210)` 的 HTTP 交换 Scroll 内容末尾；完整交换渲染后按钮落到可视区之外，`ui.Tester.Click` 按文本找到元素但点击不触发回调。合并后首次运行 `TestGR59CaptureInspectFlowPacketsAndHex` 实测草稿标签数仍为 0、路由仍在 `/capture`。U 交付时按构建级只编译未运行该用例，因此未被发现。
- 修复 commit：本轮集成修复提交（哈希见 [GR59 集成报告](docs/task-results/integration-GR59-2026-12-13.md)）。
- Done right: 主操作放在滚动区外的固定行（本例移到交换内容上方的右对齐行）；集成合入后实际运行新增 UI 用例，而不是只编译；点击断言核对副作用（草稿标签数、页面路由），不能只看 `Click` 是否报错。
- Seen 1× (2026-12-13).

**导入 CMD 版 cURL 要区分语法转义和数据里的字面插入符。**
- 2026-12-14 用户报告 Chrome 复制的多行命令残留插入符。基线 `c8f9295` 的 `tokenizeCURL` 只处理 POSIX 风格续行和引号，未识别 CMD 的续行、引号和括号转义。引入提交待定位。
- 修复 commit：`bb32d38`，审查修正 `b63251c`（GR60-C 主线提交），仅构建级。
- Done right: 在词法层按上下文还原引用和续行，保留普通数据里的插入符。用脱敏多行示例覆盖 LF、CRLF、客户端提示头、嵌套 JSON 和 Cookie 秘密槽。
- Seen 1× (2026-12-14).

**发布包必须能满足程序运行时的组件信任条件。**
- GR60 用户反馈 Windows TUN 不可用。基线 `c8f9295` 中 `winVerifyBundle` 要求两个 EXE 具备受信同叶签名，但 release.yml 与 mygo.json 没有配置相应签名。已确认这会阻止未签名包，用户机器的实际失败点待查。
- 修复 commit：GR60-W 主线提交 `859bf28`、`e55a145` 增加配对构建，Windows 实机待验。
- Done right: 核对最终安装包和便携包的真实产物与运行时验证路径，分别覆盖同批、错配、缺件、用户拒绝、启动收发及停止回收。交叉编译不能代替平台验收。
- Seen 1× (2026-12-14).

**发布二进制资源前，用 Git 对象与源文件哈希双重核对传输。**
- 2026-12-14 GR60-G 发布时直接读取整份 Base64，命令输出在约 1 MiB 处截断。改分块后，`dd if=~/...` 未展开路径，且丢弃标准错误掩盖了空输入。两次均在本机检查时中止，未提交错误数据。
- 修复 commit：无产品代码改动。使用绝对路径，按 720000 字节分块编码并比对 Git blob，见资源提交 `575014f`。
- Done right: 使用绝对路径并保留读错误，按 3 的倍数分块编码。核对原件长度、blob 和树对象，发布后从实际下载 URL 读回并比对 SHA-256。
- Seen 1× (2026-12-14).

**受严格依赖范围约束时不要直接跑 `go mod tidy`，它会带入无关条目并改写既有 indirect 归属。**
- 2026-12-14 GR60-G 接入 `github.com/oschwald/maxminddb-golang v1.12.0` 后执行 `go mod tidy`，go.sum 额外加入 testify v1.12.1、arbovm/levenshtein、dgryski/trifles、go.yaml.in/yaml/v3 等与本卡无关的条目，并把既有 `golang.org/x/image` 从 indirect 移入 direct，超出 SPEC 的“仅 maxminddb 必要项”；提交前复核 `git diff -- go.mod go.sum` 发现，未进入历史提交。
- 修复 commit：无独立修复提交（工作区 `git checkout -- go.mod go.sum` 后手写 maxminddb require 与两条 go.sum，随本卡代码提交 `f4e4bf9` 交付）。
- Done right: 依赖白名单受限时手写必要 require/go.sum，并以 `go build -mod=readonly ./...` 验证最小 go.sum 足够；不要沿用 tidy 的全仓整理结果，暂存前复查依赖 diff 只含本卡条目。
- Seen 1× (2026-12-14).

**限定文件白名单的改动中，禁止对整个目录批量 gofmt，必须先按白名单逐个格式化。**
- 2026-12-14 GR60-U 工作区收尾执行 `gofmt -w internal/desktop/*.go`，顺带删除了白名单外 `oauth_test.go` 的行尾空行并使其出现在 `git status`；尚未提交，已用 `git checkout --` 还原，无功能影响。
- 修复 commit：无（工作区当场还原，未进入历史提交；本卡主线提交见任务账本 §60）。
- Done right: 只对 `git status` 中确认属于本卡白名单的 Go 文件执行 gofmt，或先用显式文件清单驱动；格式化后立即 `git status -sb` 复核没有多出文件，发现越界改动用 `git checkout -- <file>` 还原而不是将错就错提交。
- Seen 1× (2026-12-14).

**同一目录的持久化存储必须共享一个实例，退出前要显式等待已派发的写盘。**
- 2026-12-14 GR60-U 首轮 `244bc95` 每次调用 `capture.OpenHistoryStore` 都新建 `localHistoryStore`，各自持有自己的 mutex；多窗口、后台自动保存与手动保存会并发 read-modify-write `index.json` 并丢记录；`gr53CaptureOnWindowClosed` 派发的无等待 goroutine 在最后一个窗口退出时可能丢档。独立审查退回。
- 修复 commit：`6ff4eb7`。
- Done right: 在 Manager 上按目录懒加载并缓存唯一成功实例，后台闭包只捕获冻结目录与 Manager 而非 App；所有写盘任务经统一 tracker 在 goroutine defer 中登记完成，主入口在事件循环返回后做有界等待；历史刷新维护代次，本地重命名/删除也推进代次，旧 reload 不得覆盖新结果。
- Seen 1× (2026-12-14).

**复制真实数据时不能沿用界面显示上限，必须补齐单独存储的协议字段并区分文本/二进制。**
- 2026-12-14 GR60-U 首轮 `244bc95` 的 `gr60HTTPHeadersCopy` 按界面 100 行上限截断（捕获可有 512 头），整条请求漏掉 `HTTPExchange.Host`，整条响应缺少协议/状态行，含 NUL 的有效 UTF-8 也按文本复制；独立审查退回。
- 修复 commit：`6ff4eb7`。
- Done right: 复制走完整捕获切片；请求缺 Host 时补 `Host: <ex.Host>`，响应输出 `Proto StatusCode StatusText`；正文仅在 UTF-8 且无 NUL 时按文本，否则 Hex；用 512 头、Host 去重、NUL 与换行用例回归。
- Seen 1× (2026-12-14).

**为留白压缩既有控件的点击区不可接受，应增高容器并同步维护几何断言。**
- 2026-12-14 GR60-U 首轮 `244bc95` 为在 navHeader 标签下留 6 DIP，把 28 高工作区标签压到 23；独立审查指出不应牺牲点击区。
- 修复 commit：`6ff4eb7`。
- Done right: 保持 28 高标签与整行底部留白，非堆叠路径把标题栏增高到约 58 DIP（band+36），品牌保持居中；同步更新 `brand_chrome_layout_test.go` 中受影响的 compact separator 断言为 58 DIP，仅改相关行。
- Seen 1× (2026-12-14).

**同一外部资源的后台首次加载与用户下载必须用代次互斥，旧结果不能覆盖新状态。**
- 2026-12-14 GR60-U 首轮 `244bc95` 的 geo 首次异步 `ipgeo.Load` 与手动 `ipgeo.Download` 可并发；旧加载的失败回调可能把下载成功后的状态改回失败/缺失，或遗留 loading。
- 修复 commit：`6ff4eb7`。
- Done right: 加载与下载各持代次，下载启动时推进 loadGen 并结束 loading；加载回调仅在同一代次下写状态；窗口关闭也推进代次；用“加载阻塞→下载成功→释放旧加载”的用例断言数据库保留且 stale 计数增加。
- Seen 1× (2026-12-14).

**离开 TUN 模式和离开抓包页都要结束当前 Helper 请求。**
- 2026-12-14 GR60-U 在 `244bc95` 给抓包页增加历史和 IP 库加载时，`capturePageChanged` 在代理模式提前返回，跳过了原有的 `helper.leave()`。切回 TUN 时旧请求可能阻止新探测或回写过期状态。复核 `6ff4eb7` 时发现。 2026-12-22 GR64-settings 首轮 `d6c0a83` 在 `TUN <-> Passive` 间切换时未重置 `prompted` 也未取消旧模式 `pending`，导致上一模式失败关窗后切到另一模式失败不弹，且旧检查可能拦截新请求；退回返修。
- 修复 commit：`988f1f9`。 GR64-settings 在工作区 `captureHelper` 增加 `visitMode` 与 `switchMode`，仅在 `TUN <-> Passive` 切换或切代理时重置检查生命周期（保留 `settingsActive`）并在回调核对 `selectedMode() == mode`（本轮返修哈希见 result.txt）。
- Done right: 页面仍打开时单独处理退出 TUN 的取消和状态清空。用 `TestGR60SwitchToProxyEndsHelperVisit` 验证切换后保留设置窗口、取消旧探测、拒绝延迟完成。显式切换 `TUN <-> Passive` 也要重置 `prompted` 并取消旧 `pending`，用 `TestGR64HelperModeSwitchResetsLifecycle` 覆盖双向切换、陈旧回执拒绝和代理清理。本轮仅编译该用例。
- Seen 2× (2026-12-14, 2026-12-22).

**双解码器（POSIX/cmd）的策略检查必须覆盖所有引号状态，未引用分隔符与未续行换行也要计入单条命令限制。**
- `bb32d38`（GR60-C 首轮）`tokenizeCURLCmd` 的 cmdQuoted 分支在反引号/`$()` 检查前直接 continue，混用原生双引号可绕过命令替换拦截；未引用 `;` 和未以 `^` 续行的另一行命令没有单条命令限制，同时引用内普通 URL 的单个 `&` 被误拦。独立审查退回一次，合入前已修正。
- 修复 commit：`b63251c`。
- Done right: 命令替换检查放在所有引号状态之前；未引用 `;`、`&&`、非续行换行按 blocked/loss 拦截，引用内 `;` 与单个 `&` 作为数据；新增回归覆盖原生双引号替换、未引用分隔符、LF/CRLF 裸换行与引用内 `&`/`&&`，并逐条复查原断言；本轮仅编译未运行测试。
- Seen 1× (2026-12-14).

**判断一次性临时目录是否位于仓库内时，先解析别名再按卷判断；只有可确定的跨卷路径算仓库外，无法判别的路径一律拒绝。**
- `859bf28`（GR60-W 首轮）`cmd/gorequest-winpair` 的 `checkOutsideRoot` 把 `filepath.Rel` 的任何错误都当仓库外放行；独立审查指出该逻辑既可能跳过指向仓库内的符号链接/联接别名，也无法区分“跨卷”和“无法判别”。首轮逻辑已随提交进入历史，修复于本轮返修提交。
- 修复 commit：`e55a145`。
- Done right: 对根与目标都做 `filepath.Abs` + `filepath.EvalSymlinks`；仅 `VolumeName` 不同可按仓库外放行；同卷用 `Rel` 校验，`Rel` 或解析错误一律拒绝；只按本次创建的空目录叶路径移除，不跟随链接。
- Seen 1× (2026-12-14).

**含 defer 清理的函数必须用命名返回值接收合并后的错误，清理注册须在子进程启动前封口。**
- `859bf28`（GR60-W 首轮）`runOrchestrate` 返回值为匿名、defer 只改写局部 `err`，恢复 `mygo.json`、移除一次性种子或生成文件失败不会传给调用者，发布可在配置未恢复时继续；同轮信号 goroutine 还可能与本轮后续的 `clean.add` 并发。独立审查发现，修复于本轮返修提交。
- 修复 commit：`e55a145`。
- Done right: 函数用命名返回 `(err error)`，defer 执行 `err = finishCleanup(c, err)`，清理错误经 `errors.Join` 合并；所有 cleanup 注册完成后 `seal`，之后 `add` 返回错误，信号仅取消子进程 context，由主路径统一清理；回归覆盖逆序执行、封口拒绝与两类错误合并。
- Seen 1× (2026-12-14).

**Windows 上 0600/0700 不构成访问控制，一次性私钥目录必须用受保护 DACL 或等价的仅当前用户机制。**
- `859bf28`（GR60-W 首轮）`runOrchestrate` 用 `os.MkdirTemp` + `WriteFile(0600)` 保存一次性 Ed25519 种子；Windows 只把 mode 映射为只读属性，目录 ACL 仍随 `%TEMP%` 继承，其他账户可能读取。独立审查指出，修复于本轮返修提交。
- 修复 commit：`e55a145`。
- Done right: Windows 用 `windows.CreateDirectory` 配 `SecurityDescriptorFromString("D:P(A;OICI;FA;;;SID)")` 创建仅当前用户的受保护目录（子文件继承该 ACE），非 Windows 用 `MkdirTemp`（0700）；目录仍先解析别名并确认不在仓库内，失败只移除此轮创建的空叶目录。
- Seen 1× (2026-12-14).

**合并并行复盘时应核对分支最终增量，返修可能重写本分支已有条目。**
- 2026-12-14 GR60-W 集成时，临时脚本假定每个提交只在 LESSONS.md 末尾追加。返修 `e55a145` 修订了 `859bf28` 的跨卷判断，前缀断言中止，尚未合入主线。2026-12-22 GR64 比对脚本以双换行切段，基线末条保留了文件尾换行，追加后该换行成为分隔符，导致同一条目被误判为多路改写。
- 修复 commit：无产品代码改动。核对共同基线和 W 两版差异后，保留其余分支全部条目，按 W 最终版本合入，见任务账本 §60.3。GR64 核对该条五份原文哈希一致，按段去掉末尾换行后，148 条复盘与预期一致。
- Done right: 分别核对共同基线、当前主线和任务分支最终内容，保留其他分支的独立条目，确认被更正的旧规则不会重复写回。对非复盘文件另行核对变基前后对象。逐条比对前排除文件末尾与段间分隔符差异，保留条目内容和重复标题检查。
- Seen 2× (2026-12-14, 2026-12-22).

**ioctl 的 u_int 参数必须传类型正确的指针，不能把值直接当参数或使用更宽的整型变量。**
- GR61-M 首轮 `f04c735` 的 `bpfConfigure` 用 `unix.IoctlSetInt` 设置 BIOCSBLEN/BIOCIMMEDIATE/BIOCSSEESENT；核对 `golang.org/x/sys/unix/ioctl_unsigned.go` 后确认 `IoctlSetInt` 执行 `ioctl(fd, req, uintptr(value))`，即把值本身当作用户地址；而 SDK `net/bpf.h` 定义这三个请求为 _IOW（u_int），内核会解引用 4 字节指针，运行时必然 EFAULT。独立审查退回一次，未实机运行。
- 修复 commit：本轮返修提交（哈希见 result.txt）。改为 `bpfIoctlUint32` 传 `*uint32`，读取改用 `bpfIoctlGetUint32`。
- Done right: 改 ioctl 前先读 x/sys 实现确认 setter 语义（传值还是传指针）；_IOW/_IOWR 用与声明宽度相同的局部变量取址（u_int → uint32），_IOR 同样按宽度读回；用 seam 和无特权真实 ioctl（socketpair 上的 FIONBIO）回归，既覆盖请求序列又证明传的是指针而非值。
- Seen 1× (2026-12-14).

**只读抓包只交付完整帧：caplen 与 datalen 不一致的记录必须跳过并继续解析后继记录。**
- GR61-M 首轮 `f04c735` 的 `macDrainBPFRecords` 只拒绝 caplen > datalen，把 caplen < datalen 的快照截短记录也交给 `emit`，违反 SPEC“传完整 Ethernet 帧”的约定；独立审查退回。
- 修复 commit：本轮返修提交（哈希见 result.txt）。截短记录按 BPF_WORDALIGN 前进并计入跳过，后继完整记录仍交付。
- Done right: 交付前区分“记录头合法”“记录完整”“载荷是有效 Ethernet 帧”三个条件；用“截短帧 + 完整后继”夹具断言 frames=1、skipped=1 且交付内容等于后继帧，而不是只断言不崩溃。
- Seen 1× (2026-12-14).

**int 转 uint32 或线上宽字段前必须先验证上界，不能在打包语义里静默截断。**
- GR61-M 首轮 `f04c735` 的 `openPassiveSource` 只检查 index > 0 就 `uint32(index)`；64 位调用方传入大于 2^32-1 的 int 会回绕成另一个网卡 index 发给 Helper。独立审查要求核对上界；首轮未实机触发。
- 修复 commit：本轮返修提交（哈希见 result.txt）。增加 `macBPFMaxIndex = 1<<31-1`（与 Helper 端拒绝范围一致），并补 0/-1/上界+1/nil emit 的参数拒绝测试。
- Done right: 跨宽度转换前在入口处同时校验下界与上界，并让桌面与 Helper 使用同一上界；测试覆盖边界值本身及其 +1，而不只测典型值。
- Seen 1× (2026-12-14).

**GetProcAddress 得到的是函数入口，读取字符串前必须先调用函数，不能把入口地址当数据。**
- GR61-W 首轮 `29829292` 在 `internal/capture/npcap_windows.go` 把 `pcap_lib_version` 的函数入口地址直接传给 `npcapReadString`，读到的是入口机器码而非版本串，Npcap 产品/版本校验必然失败或误判；GR61-W 独立审查退回，未合入主线。
- 修复 commit：本轮返修提交（哈希见 result.txt）。
- Done right: 经 `syscall.SyscallN` 调用函数指针后再读取其返回的 `const char *`；回归必须覆盖调用层，用 `windows.NewCallback` 构造本地假库函数返回包级保活的字符串地址，不能只测解析器。
- Seen 1× (2026-12-14).

**snaplen 必须覆盖最大 IPv4 报文加上 Ethernet/VLAN 链路层头，而不是只取 IP 最大长度。**
- GR61-W 首轮 `29829292` 将 Npcap snaplen 设为 65535，小于 65535 字节 IPv4 报文 + 14 字节 Ethernet 头 + 4 字节 VLAN 头的完整帧；最大合法帧会被截断后按长度校验丢弃，GR61-W 独立审查退回。
- 修复 commit：本轮返修提交（哈希见 result.txt）。
- Done right: snaplen 至少 65535+18，缓冲与长度上限同步；补恰好等于 snaplen 与 snaplen+1 的边界夹具，并在步骤文档写明 14+4 头的来源与实机最大帧验证。
- Seen 1× (2026-12-14).

**Windows 系统错误文本按系统 ANSI 代码页本地化，权限关键词匹配必须先转码再覆盖中英文。**
- GR61-W 首轮 `29829292` 的 `npcapOpenError` 只匹配英文 errbuf 关键词；中文 Windows 的“拒绝访问/权限不足”以 ANSI 代码页返回，会被误映射为 `ErrDeviceUnavailable`，管理员限制提示也随之错误；GR61-W 独立审查退回。
- 修复 commit：本轮返修提交（哈希见 result.txt）。
- Done right: 先按 `CP_ACP` 将 errbuf 转 UTF-16/UTF-8，再匹配英文与简繁中文的拒绝访问/权限/提升类关键词；回归用系统代码页编码中文夹具并在无法无损表示时显式 skip，同时以纯匹配器用例覆盖中文文本，文档说明管理员限制下的两条合法用户路径。
- Seen 1× (2026-12-14).

**批量重写渲染函数时，替换片段必须携带完整属性链并接上真实数据源，不能留占位调用。**
- 2026-12-14 GR61-K 工作区（无引入 commit）：重写抓包记录行时局部替换漏掉 `.Radius(6)`，新增监听地址复制图标按钮初稿又写成 `c.WriteClipboard("")` 占位、未接入实际地址值；两处在首次构建前阅读 diff 时发现并修正，未进入提交。
- 修复 commit：无独立修复提交，在首次提交前的工作区当场修正（本卡提交哈希见 result.txt）。
- Done right: 替换整段渲染代码前先列出原调用链的属性与数据来源，Edit 后逐行对照 diff 确认属性无丢失；新增控件必须从调用点传入实际值，提交前用 `gofmt`、包构建与 `git diff` 逐 hunk 复查。
- Seen 1× (2026-12-14).

**并行卡的公开接缝符号必须用本卡独占前缀命名，不能占用通用名。**
- 2026-12-14 GR61-K 首轮 `2e9df9f` 在 `internal/capture/passive.go` 定义 `passiveOpenError` 与 `passiveService`，与 M 的平台实现同名，四路真实组合编译失败；K 独立 overlay 编译无法发现。2026-12-22 GR64-code 的 `45dd44f` 与 GR64-table 的 `7ed5a7d` 都定义 docBlockComposing，组合 overlay 构建在 doc_live_edit.go:55、doc_code.go:149 报重复定义。
- 修复 commit：本轮返修提交（哈希见 result.txt），改为 `passiveSessionOpenError`/`passiveSessionService` 并同步测试。GR64 集成复核时移除 code 分支重复的包级声明，保留两类组字保护，见任务账本 §64。
- Done right: 平台卡只共享 SPEC 约定的 `openPassiveSource`，其余泛型符号统一加本卡/会话前缀；交付前列出新包级符号与并行卡声明对照，组合验收必须用真实实现而非只有 overlay 占位。
- Seen 2× (2026-12-14, 2026-12-22).

**抓包 Clear 推进代次后，被动流表必须在下一次可观测帧上换组，否则同一长连接永远不再显示。**
- `2e9df9f` 的 `passiveRunner` 只按 tuple 复用条目；`Session.Clear` 重建设备存储并递增 generation 后，旧 flow 的 `captureIP` 被代次守卫丢弃，runner 仍持续喂旧条目，长连接直到重连都不再产生可见记录。用户退回指出。
- 修复 commit：本轮返修提交（哈希见 result.txt）；下一帧先 `Finish` 失效旧流（代次不符会 forget 旧 tuple 预留），再以当前代次 `Begin` 新组，并补 Clear+同元组新流与 PCAP 写出重开回归。
- Done right: 被动 flow 条目额外核对 `flow.generation == session.log.generation`；发现不一致时先结束旧流再建新组，旧包组/尾包不得混入新记录；回归覆盖清空后续包、新组计数、旧 ID 无包与 PCAP 往返。
- Seen 1× (2026-12-14).

**实时抓包不能复用离线 pcap 解码的长度宽松容忍，必须先做严格帧校验。**
- `2e9df9f` 的 `handleFrame` 直接依赖 `pcapDecodePacket`；该函数为离线导入容忍 IPv4 TotalLen 小于首部或大于捕获长度、UDP 长度为 0 或与 IP 载荷不符，实时会话会把这些坏帧记成流/数据包。
- 修复 commit：本轮返修提交（哈希见 result.txt），新增 `passiveFrameIP` 严格校验后再解码。
- Done right: 实时路径单独校验 Ethernet/VLAN 偏移、IPv4 版本/IHL/TotalLen（小于 IHL 或大于捕获长度拒绝）、TCP/UDP 最小长度与 UDP 长度精确匹配；用合成坏长度帧断言不建流、不存包，同时保留离线导入的宽松行为。
- Seen 1× (2026-12-14).

**多个长标签的选项不要挤进横排分段控件，状态值旁的操作图标不能靠文字 Grow 推到位。**
- 2026-12-14 GR61-K 首轮 `2e9df9f` 的网卡选择把“名称 + IPv4”放进横排 Segments，多个长名称会挤没；监听地址文字 `Grow(1)` 把复制 icon 推到行最右，脱离值。 GR63 在 1150 宽中文抓包页见密度选项紧贴，840 宽英文 Comfortable 被截断。1024×660 导入页的默认冲突策略也被截断，见账本 §63。
- 修复 commit：本轮返修提交（哈希见 result.txt），网卡改用 `uikit.Select`（冻结时 `Disabled` 且忽略 Changed），地址文字去除 `Grow(1)`、间距 6、图标固定 `Shrink(0)`。 GR63-UI 分支 `b9d1201` 和 `23b75e2`。
- Done right: 候选多且标签长时使用下拉或有界可滚选项，并在冻结态禁用控件与回调；值旁 icon 用自然宽度文字 + 小间距 + 固定尺寸按钮，避免布局把关联控件分离。 等分控件要按最长标签为每格预留内边距，检查中英文实际渲染。
- Seen 2× (2026-12-14, 2026-12-21).

**不同抓包模式共用错误码时，按出错会话选择恢复提示。**
- GR61-K 的 `bb2a67d` 仍把网卡授权和设备错误映射成 TUN 启动失败，网卡清理失败还会提示检查路由。组合审查通过 capture_ui.go 的 gr53RenderCaptureBanners 定位。
- 修复 commit：本轮主会话在 K 分支补充双语网卡提示，提交见账本 §61。清理失败按已冻结配置选择提示，避免后续切换草稿误报。
- Done right: 核对各模式的权限、缺件、打开和关闭路径，用 TestGR61PassiveErrorsUseInterfaceGuidance 检查脱敏提示及原有 TUN 文案。本轮只编译。
- Seen 1× (2026-12-14).

**MyGo 会先画流内子元素、最后画绝对定位子元素，装饰性叠层必须用 Draw 画在文本下面。**
- 2026-12-14 GR61-U 用户报告亮色抓包详情 modal 内活动 segment 文字与白色胶囊融合、看似白字（基线 `e5c526d` 的 `uikit.Segmented` 用 `ui.Box(...).Absolute()` 画胶囊，无单一引入提交）。MyGo v0.7.4 `paint.go` 明确先画 in-flow 子元素、后画 absolute 子元素，标签被不透明胶囊整块盖住；只给父级 `TextColor` 无法修复。
- 修复 commit：本轮 GR61-U 提交（哈希见 result.txt）。
- Done right: 用 `track.Draw`（`ui.Painter.Fill`/`Shadow`）在子元素之前画胶囊、阴影和分隔线，标签与图标显式 `.TextColor(col)`；回归在真实 `ui.Modal` 里按亮/暗统计标签矩形相对胶囊底色的前景像素（`TestGR61SegmentLabelsStayAboveCapsuleInModal`），并覆盖 hover、滑动态与 ReduceMotion；本轮仅编译未运行这些用例。
- Seen 1× (2026-12-14).

**声明已复用共享 API 前必须逐处接线并核对布局几何，不能按计划书写交付报告。**
- 2026-12-14 GR61-U 首轮 `cb31488` 被用户退回：result.txt 写“主/次页签使用 TabContent”，实际二级 Raw/Payload/Text 只换文本；目标行与请求/响应标题文字仍 `Grow(1)`，复制图标被推到行尾；`track.Draw` 的 `r` 是外框却按整宽画胶囊，未减去 Padding(2) 与选项单元对齐。
- 修复 commit：本轮 GR61-U 返修提交（哈希见 result.txt）。
- Done right: 接入共享组件后逐处搜索调用确认（`gr59RenderPacketHex` 内也包 TabContent），复制图标所在行的文字去掉 Grow 并以 4–8 DIP 间距回归断言（目标行、请求/响应标题），Draw 内按 content box（padding/border）计算胶囊与分隔线，并用 `tt.Find` 返回的父元素矩形（commit 先父后子）验证胶囊与标签 cell 对齐。
- Seen 1× (2026-12-14).

**macOS BPF 记录头的最小长度要按字段末尾计算，帧起点要读 bh_hdrlen。**
- 用户反馈 macOS 网卡被动抓包列表为空。`59aa1d3` 把含尾部填充的 sizeof(struct bpf_hdr) 20 字节当作最小长度，读到以太网上的 18 字节头便中止整批。原测试只构造 20 字节头，遗漏了这个布局。
- 修复 commit：`69e24f5`。
- Done right: 对照 XNU 的 SIZEOF_BPF_HDR 和 bif_hdrlen 对齐公式，用 SDK 核对 bh_hdrlen 偏移 16、宽度 2。TestMacBPFEthernetBatchReachesSession 用独立的 18 字节夹具覆盖批内填充和末帧无填充，检查双向流计数及原始 IP 字节。旧实现返回 frames=0 skipped=1，修复后两帧均入同一会话。
- Seen 1× (2026-12-14).

**在 Darwin 上调用 Interface.Addrs 前先验证网卡索引为正。**
- `59aa1d3` 的 bpfEligibleInterface 对索引为零的模拟网卡查询地址。Go 的 net/interface_bsd.go 在此情况下返回所有接口的地址，有 IPv4 的主机上 TestBPFInterfacePolicy 误判模拟网卡可用。生产请求入口已有索引校验，未发现该问题导致用户漏抓。
- 修复 commit：`69e24f5`。
- Done right: 在读取地址的函数内也拒绝非正索引。用 TestBPFInterfacePolicy 独立验证链路属性、零索引拒绝和 IPv4 地址筛选，并在有 IPv4 的 macOS 主机执行。
- Seen 1× (2026-12-14).

**实机并开相同应用时，隔离数据目录后仍要验证操作目标。**
- 2026-12-15 桌面易用性走查时，第二个进程使用独立 HOME，但 Computer Use 按相同应用路径选中了原窗口。裸可执行文件也无法按应用名定位。写入前已识别窗口，原窗口切回原筛选。无产品引入提交。
- 修复 commit：无产品改动。给临时应用副本使用独立标识，核对可执行文件 SHA-256、空白欢迎页和测试数据目录后才开始新建与发送。详见 `docs/design/desktop-ux-review-2026-12-15.md`。
- Done right: 分别确认进程、窗口和数据目录。辅助功能点击后核对焦点与字段值，再用真实鼠标位置或键盘复测。独立标识副本仅用于常规交互，不能据此验收签名、权限和系统集成。
- Seen 1× (2026-12-15).

**取消请求的耗时要从发送现场一直核对到历史详情。**
- 2026-12-15 桌面实测取消慢请求后，状态栏显示 3.84s，历史行和详情均为 0ms。引入 `recordHistoryFailure` 的 `9fcf000` 未传入耗时。当前 `internal/desktop/app.go` 在状态栏计算耗时，`history.go` 的失败路径只补充错误，未设置 Duration。
- 修复 commit：GR62-H `fe62e3b`，普通失败与流式取消/失败在结束处冻结同一耗时，历史记录增加兼容的 `durationTimed` 标志，缺值显示破折号；构建级通过，测试未运行。
- Done right: 同一结束事件记录一次耗时，提供给状态栏和历史。用受控慢请求覆盖取消和超时，核对状态栏、历史行、详情及重新加载后的记录，区分未采集和真实的零值。
- Seen 1× (2026-12-15).

**默认态与次级动作必须按任务书和最近一次尝试建模，不能用旧断言或旧回执兜底。**
- 2026-12-15 GR62-I 首轮 `b5598d6` 被独立验收退回：`OpenImportModal` 对所有来源默认展开文件与 ID 明细，单条 cURL 仍未做到摘要优先；同轮“查看请求”只凭 `LastReceipt` 显示，新输入或新预览失败后仍指向上次成功导入。保留旧默认的理由是兼容既有 `import_export_zh_test.go`/`u21_u25_integration_test.go` 的展开态断言，属于把测试现状当成需求。 2026-12-29 GR65-import 集成时发现这两个白名单外用例仍断言展开态行（`待写入文件变更`/`[新建]`/`[已重命名]`），而单条 cURL 预览已默认折叠，属于上轮登记的待集成更新项未闭环。
- 修复 commit：本轮返修提交（哈希见 result.txt）。GR65-import 在同一提交按摘要与 plan 的目标路径重写断言，并把重复导入的重命名判定改为 plan 的 `Action`/`Renamed`，合入 `5c40d1f`。
- Done right: 默认态按来源分别实现并加回归（cURL 折叠、非 cURL 保持原流程）；行为变更导致白名单外旧断言失效时在 result.txt 列出待集成更新项，并在下一次触碰这些文件时立即闭环。成功后跳转绑定最近一次成功尝试，新输入/切换来源/新预览（含失败）/撤销都使跳转失效，撤销凭据独立保留。 后续卡片落地默认态变更后，主动搜索引用旧文案（标题、徽标、tag）的用例，改用可见摘要或 plan 值断言，不用隐藏行兜底。
- Seen 2× (2026-12-15, 2026-12-29).

**自动命名识别必须结合创建来源的 ID 规则与冲突后缀，不能只匹配显示文本。**
- 2026-12-15 GR62-I 首轮 `b5598d6` 的 `gr62iTabAutoDisplay` 只比较 `METHOD + endpoint`，手写 `POST orders`（`NewRequest` 生成 `post-orders`，无 `req-` 前缀）也被当作自动名去掉方法；冲突副本 `req-…-copy[-N]` 又未参与来源判断。被独立验收退回。
- 修复 commit：本轮返修提交（哈希见 result.txt）。
- Done right: 复用 core 的 `sanitizeSlug` 提供 `GR62IImportedRequestID(id,name)`，只接受 `req-<slug>` 及 `-copy`/`-copy-N` 冲突后缀；手写或重命名后 slug 不匹配时保持原样，并用真实 ID 夹具覆盖两种后缀。
- Seen 1× (2026-12-15).

**宣称安全/已脱敏的值必须整段匹配安全模式；未知字段默认遮蔽，不能因子串包含而整段放行。**
- 2026-12-15 GR62-I 首轮 `b5598d6` 的 `gr62iSummaryMaskedValue` 只要值里出现 `{{secret.` 就整段返回，`prefix{{secret.x}}suffix` 的混合原文会绕过遮蔽；`gr62iSummaryHeaderItem` 对未知请求头直接保留原值。独立验收退回。
- 修复 commit：本轮返修提交（哈希见 result.txt）。
- Done right: 安全引用用整段正则 `^\{\{secret\.[A-Za-z0-9_.-]+\}\}$` 判定，混合值一律 `***`；请求头区分内置凭据头（sanitizer）、少量已知安全头（显示脱敏值）与未知头（只显示名称并遮蔽值），并用未知头与混合引用夹具回归。
- Seen 1× (2026-12-15).

**截断展示列表要用切片截断并单独汇总余量，不能用索引与阈值比较当作循环断点。**
- 2026-12-15 GR62-Q 的 `gr62qIssueHints` 初稿在 range 全部条目时写 `i == bad[gr62qIssueLimit]` 作为跳出条件：只有 1–3 个坏项时 `bad[3]` 直接越界 panic，超过 3 个时 `continue/break` 组合也不会正确截断。自审发现时未构建、未提交。
- 修复 commit：无（工作区当场改为 `shown := bad; if len(shown) > gr62qIssueLimit { shown = shown[:gr62qIssueLimit] }`，其余数量单独输出汇总行）。
- Done right: 展示上限用切片截断得到待遍历集合，余量用 `len(all)-limit` 单独上报；自审时按 0、1、limit、limit+1 四种数量检查循环边界，而不是只看典型输入。
- Seen 1× (2026-12-15).

**增量投影的计数和身份匹配必须命中缓存并保持线性，重复项前插/删除不能让 ID 抢占或复用已删 ID。**
- `cf66910`（GR62-Q 首轮）静态验收退回：`gr62qCount` 每帧重新解析 URL；`gr62qRebuildProjection` 对每个新行两次遍历全部旧行，长 URL 每次地址编辑 O(n²)；重复项前方插入新行时，同下标匹配把后续重复行的 ID 抢给前移行；删除首个重复项时，通用重匹配又把已删行的 ID 分配给幸存项。
- 修复 commit：本轮返修提交（哈希见 result.txt）。计数命中 `gr62qProjection` 缓存；重建先按同位置同 raw 且为该 raw 旧行队首锁定，再按 raw 队列线性分配余项；删除直接在原投影上按 URL 顺序重排幸存行，已删行不参与匹配。
- Done right: 用指针复用断言证明缓存命中、用前插/删除重复项的 ID 断言覆盖抢占，并以 300 项列表验证重建后 ID 保持；复杂度按“旧行各入队一次、新行常数次匹配”复核，不再写内层全量扫描。
- Seen 1× (2026-12-15).

**MyGo 覆盖层在内容构建后记录来源焦点，对话框内的 AutoFocus 会让关闭后无法回到来源控件。**
- GR62-H 实现历史详情初始焦点时，初稿在关闭按钮上用 `AutoFocus()`；阅读 MyGo v0.7.4 源码确认 `widgets.go` 的 `coreOverlay` 先执行 `fn()` 构建内容、再对覆盖层调用 `scope.go` 的 `openOverlay`，后者把当时的 `rt.focused` 记为 opener。AutoFocus 已把焦点改到对话框内按钮，关闭后 `restoreFocus` 找不到原行，静默丢失焦点。提交前改为把关闭按钮放到操作树首位，依赖对话框 `arrangeFocus` 的默认聚焦；构建级验证通过，未进入历史提交。
- 修复 commit：GR62-H `fe62e3b`。
- Done right: 需要关闭后回到来源控件时，不要在打开帧用 AutoFocus 改变焦点；先核对 MyGo 的 `openOverlay`/`arrangeFocus`/`restoreFocus` 调用顺序，再决定是调整控件树顺序让默认聚焦落在安全控件，还是用 `ui.Handle` 记录来源并在关闭后显式恢复。
- Seen 1× (2026-12-15).

**记录身份比较必须先按项目隔离，双方有 ID 时只按 ID，不能再用时间戳兜底。**
- GR62-H 首轮 `fe62e3b` 的 `gr62hSameHistoryRecord` 注释写“双方有 ID 时按 ID，否则按时间戳”，实现却在 ID 不同后继续比较时间戳：同一毫秒内的两条不同记录、跨项目同一时间戳都会被误判为同一条，删除时会误关详情或错误裁剪。首轮静态验收退回，未合入。
- 修复 commit：GR62-H 第二轮本地提交（哈希见 result.txt）：先排除双方非空且不同的 ProjectKey，双方 ID 非空时只比较 ID，仅旧记录缺 ID 时以非零时间戳回退。
- Done right: 身份比较写成有序规则（项目 → ID → 仅旧数据时间回退）；表驱动覆盖不同 ID 同时间、跨项目同时间、零时间戳无 ID、仅一方有 ID，并双向断言；删除流用同时间戳两条记录断言详情保持打开。
- Seen 1× (2026-12-15).

**流式取消相位的存储分类不能依赖 err/ctx 恰好非空，必须与状态行同源。**
- GR62-H 首轮 `fe62e3b` 的 `integration.patch` 在 `StreamPhaseCanceled` 分支只透传 err 与 ctx.Err()；二者都为 nil 时 `recordHistoryFailureElapsed` 记为 OutcomeError，而状态行固定显示取消。首轮静态验收指出后修正。第二轮 2e708d3 仍会在执行器同时返回其他错误时误分类，测试还把错误分类视作跳过条件。
- 修复 commit：GR62-H 第二轮本地提交（哈希见 result.txt）：新增 `gr62hCanceledPhaseCtx`，相位为 canceled 且两者皆空时补 `context.Canceled`，补丁改为传入该值，记录不伪造错误文本。接线时移除该辅助函数，直接按已确定的取消相位传 context.Canceled，保留原执行错误。
- Done right: 对“相位即事实”的结束路径单独给出分类来源，状态行与历史共用同一判定；覆盖记录入口与 finishStreamSend 的空错误、连接错误、超时竞态，错误分类必须使断言失败。
- Seen 1× (2026-12-15).

**未落盘的内存草稿必须排除在文件同步扫描之外，否则扫描会把缺失的候选路径当作外部删除并关闭草稿。**
- GR62-N 工作区（无引入 commit）：`gr62nQuickDraft` 初稿只拦截了保存与自动保存，但 `fileSyncController.collectOpenBuffers` 会把所有 request 标签页交给 `ScanAndSync`；草稿的候选 RelPath 既不在磁盘也不在项目索引，一次外部文件触发的扫描可能产生 `BufferActionCloseDeleted` 并在 `SyncNow` 里 `removeTab`，丢掉用户刚输入的草稿内容。提交前静态复核 `openBufferForTab`→`SyncNow` 路径时发现，未进入任何提交。
- 修复 commit：无独立修复提交，随本卡首次提交在 `openBufferForTab` 对 quick draft 返回 false（哈希见 result.txt）。
- Done right: 内存草稿不进入 sync engine 的 open buffer 集合，也不参与自动保存；保存、关闭、全部保存、手动保存四条路径都在写入前拦截并走命名弹窗；用 `AutoSaveTick` 与 `saveAllDirty` 回归断言候选路径始终不存在、草稿身份不变。
- Seen 1× (2026-12-15).

**显式保存的草稿弹窗必须只在 Save 分支触发，Discard 必须不写盘并继续关闭队列。**
- GR62-N 首轮 `d557a1a` 在 `resolveCloseDirty` 把 `gr62nIsQuickDraft(t)` 判断放在 `if save` 之前，`forms.go` 的放弃按钮以 `resolveCloseDirty(false)` 调用时也会打开命名弹窗；主会话验收退回一次。后果是“放弃”被替换成命名流程，且关闭队列被无谓挂起。
- 修复 commit：本轮返修提交（哈希见 result.txt）。
- Done right: 先按动作分支（`if save && gr62nIsQuickDraft(t)`）再按标签类型；Discard 走原有移除路径、不产生任何文件；补放弃不写盘并清空关闭队列、弹窗取消保留草稿与关闭暂停、Save 确认后保存并继续关闭三条流程测试。
- Seen 1× (2026-12-15).

**内存草稿的首次保存必须单次原子创建完整内容，不能先建占位再二次写并用删除兜底。**
- GR62-N 首轮 `d557a1a` 用 `project.NewRequest` 先写占位请求，再用 `SaveRequestPreserving` 二次写入；失败后调用 `DeleteRequest` 且忽略清理错误。若清理失败会留下占位条目，且两次写盘之间暴露了不完整状态；主会话验收要求改为单次写入并禁止失败后删除。
- 修复 commit：本轮返修提交（哈希见 result.txt），新增 `internal/core/gr62n_draft.go` 的 `CreateRequestFromDraft`。
- Done right: 复用 `sanitizeCollectionRel`、`uniqueRequestIdentity` 与 `newRequestWith` 的注册方式；一次 `SaveChecked` 空基线直接写完整编辑内容，成功后才更新 `Requests`、`Order`、树与标签；ID/路径同时排除项目、磁盘与其他未保存标签占用的身份；失败不产生文件也不改动内存。
- Seen 1× (2026-12-15).

**HTTP 发送快捷键的断言要区分协议和焦点作用域。**
- GR62-N 的 48d9c2c 扫描整个 desktop 包，把 graphql_ui.go 和 websocket_ui.go 的专属处理也当成重复注册，还会在 HTTP 旧入口复现时跳过检查。接线前的静态复核发现此问题。
- 修复 commit：随 GR62-N 公共入口接线提交，见任务账本 §62。
- Done right: 核对各协议实际渲染入口，保留单一窗口级 HTTP 入口断言，重复注册必须报告失败。后续分别用侧栏、地址栏、参数表、GraphQL 和 WebSocket 验证分派。
- Seen 1× (2026-12-15).

**错误分类必须对照错误在真实调用链中的构造与包装方式，类型断言不能假设底层类型被保留。**
- GR62-R 首版 `gr62rURLFailure` 只按 `*url.Error` 判断 URL 解析失败；核对 `core.BuildTrackedPlanWithOptions` 后发现它用 `configErrorf("invalid url %q: %v", …)` 把 url.Error 拍平成文本，类型和 Op 全部丢失，真实发送路径的非法端口不会被识别为地址问题。工作区自查发现，未进入历史提交，无单独引入 commit。
- 修复 commit：随本卡首次提交修正（哈希见 result.txt）；同时按 `Op == "parse"` 排除 OAuth 等传输型 `*url.Error`，并识别 core 的稳定英文包装文本（invalid url / must be absolute / request url is empty）。
- Done right: 写错误分类前 grep 错误构造点，确认用 `%w` 还是 `%v`、是否经过 RedactError 重建消息；类型断言覆盖不到时按稳定的消息前缀分类，并同时排除同类型但不同语义的错误（url.Error 的 Op）。回归用真实 buildTrackedTabPlan 失败路径构造错误，而不是手搓 url.Parse 错误，并覆盖传输型 url.Error 不误判为地址问题。
- Seen 1× (2026-12-15).

**面向用户的错误详情不能依赖 Redactor 兜底：未注册的 URL userinfo/query 会原样保留，必须按来源剥离并限长。**
- GR62-R 首轮 `e1ed08a` 的 `gr62rMarkPreSendFailure` 保存 `RedactError(err).Error()` 全文；`core.BuildTrackedPlanWithOptions`（`internal/core/identity_redact.go`）用 `%q` 把完整 rawURL 写进错误，而 `RedactError`/`RedactString` 只替换已注册值，未注册的地址 userinfo、查询串因此进入 issue 内存与可展开详情；端口 token 也未限长。主会话审查退回。7ee52fa 按逗号、方括号等切断 URL，可能在含标点的凭据或 IPv6 地址后留下查询值。
- 修复 commit：本卡返修提交（哈希见 result.txt）。URL 问题只保留固定的解析分类与过滤、限长后的端口 token；其他错误的详情先 RedactError，再把嵌入式 URL 收敛为 scheme://host 并限长，不再保留原始错误全文。
- Done right: 任何进入 UI 或 Tab 状态的错误文本都要按数据来源消毒，不能假设 Redactor 认识所有敏感值；URL 只保留固定分类/有限 token，其他文本剥离 URL 的 userinfo、路径、query、fragment 并设置长度上限。回归覆盖未注册 userinfo + token 查询 + 坏端口（真实 buildTrackedTabPlan 失败路径）、非 URL 错误里的地址清洗、超长端口以及实际渲染文本。接线时把合法的 URL 标点纳入清洗范围，增加 IPv6 与参数含标点的用例。
- Seen 1× (2026-12-15).

**归档交付记录时不要提交临时 `.patch` 文件：`git diff --cached --check` 会把补丁内容当作新增行报空白错误。**
- 2026-12-15 GR62 收尾把六份 `result.txt` 与四份 `integration.patch` 复制到 `docs/task-results/gr62/` 并暂存，`git diff --cached --check` 对补丁上下文中的 `+ \t`、行尾空白和 EOF 空行报错，提交被阻断；这些补丁在变基合入后已不能反向应用，保留还会误导再次应用。
- 修复 commit：无独立修复提交（提交前删除四份补丁，只归档 result.txt，随 `04f8ee1` 交付）。
- Done right: 交付记录只归档 `result.txt`（GR59/GR60/GR61 同惯例）；`integration.patch` 仅在派工时用于临时接线，确认接线已进入提交后删除；暂存后先跑 `git diff --cached --check`，报错时按文件类型核对来源而不是直接提交。
- Seen 1× (2026-12-15).

**核对 Herdr 清理结果时只看 `spaces` 与活动终端，`recent` 会保留已关闭空间名，按名称 grep 会误报未清理。**
- 2026-12-15 GR62 关闭专用空间后，`herdr-app ls | grep -c "GoRequest · UX"` 仍返回 1；检查 JSON 发现该名称只出现在 `recent` 历史列表，`spaces` 内已无该空间，六个任务终端与协调终端也不在活动终端列表。
- 修复 commit：无产品代码改动（按 `spaces` 和活动终端集合复核，未重复关闭空间）。
- Done right: 清理后用 JSON 解析 `spaces` 并比对具体终端 ID 集合，或对活动终端列表逐项核对；空间名出现在 `recent` 不代表仍在运行，不据此重复关闭或删除其他资源。
- Seen 1× (2026-12-15).

**即时模式 UI 的布局节点一经创建就进入父容器，重赋变量不会撤销它。**
- GR63 采集发现 `d92dc2a` 的 capture_ui.go:607、609 先创建舒适行，紧凑时又创建相同 key 的行。带记录的紧凑预览触发 MyGo 严格模式 duplicateKey，普通应用记录警告并共享交互状态。
- 修复 commit：GR63-UI 分支 `b9d1201`。
- Done right: 每条流只创建一个根，按密度设置样式。用多条合成记录检查实际行数、行距和来回切换后的选择，不能只看列表容器高度。
- Seen 1× (2026-12-21).

**协议字段搜索要能区分同名摘要与真实字段。**
- GR63 用户要求按 HTTPS SNI 搜索。`d92dc2a` 的 gr62cMatchesQuery 将目标、摘要和 SNI 统一作子串匹配，无法排除只有 CONNECT 目标命中的记录。基线缺专用字段选择。
- 修复 commit：GR63-Search 分支 `6f33c9a`、`22d6c24`、`f0bd3d3`。
- Done right: 保留通用搜索，按所选协议提供字段，并只匹配对应元数据。用目标相同但 SNI 不同或缺失的记录检查活跃、完成与离线列表。
- Seen 1× (2026-12-21).

**返修超时后接手工作树前，要确认终端已停写。**
- GR63-UI 在 2026-12-22 等待返修满 30 分钟时，hc 返回 timeout、working。发出 Esc 后 Claude Code 还在编辑 gr63_ui_test.go，第一次构建没有覆盖后续修改。无产品引入提交。
- 修复 commit：核对 Ctrl+C 后 hc wait 已回报 idle，重新审查完整差异并验证，接手提交 `23b75e2`。
- Done right: 区分等待超时与任务结束。确认目标会话停止写入再暂存，检查未完成的复盘、Seen 和实际文件范围，按最终暂存内容重跑构建检查。
- Seen 1× (2026-12-22).

**响应式布局不得因显示状态切换把受焦控件在 `Row` 与 `Column→Row` 之间搬迁，否则控件身份与输入焦点会丢失。**
- `6f33c9a`（GR63-Search 首轮）在 `internal/desktop/gr63_search_ui.go` 中按 `stacked`（`hasMeta && contentW < 600`）在顶层 `Row` 与 `Column→Row` 两套树形间切换；主会话 Go overlay 原生快照确认在宽 840、540 且协议全部/字段通用/初始空串时，点击输入框后依次 `Type("a")`、`Type("p")`、`Type("i")` 仅得到 `a false`、`a false`、`a false`（首字让 `hasMeta` 从 `false` 变为 `true`，触发树形变更导致输入框身份与焦点丢失），而宽 1440 因未切换树形正常得到 `api true`。本轮仅构建未执行测试，未在自查阶段覆盖逐字符输入。
- 修复 commit：本轮返修提交（哈希见 result.txt）。所有宽度与状态固定渲染 `Column("gr63-search-bar") → Row("gr63-search-primary") → [Select, Input]`，仅让计数与重置在同行尾部与第二排 `Row("gr63-search-meta")` 间切换，不自动抢焦点。
- Done right: 始终把可交互的输入/下拉控件固定在同一带 Key 父节点的前部恒定槽位，仅条件渲染或移动其后的次级元素；回归源码补齐宽/窄（1440/840/540）点击后逐字符输入、退格与清空后再输入、跨阈值缩放时的文本与 `Focused` 断言。主会话复核发现原夹具从 540 跳到 1440 同时替换整个页面父节点，无法隔离搜索栏响应式行为。改为 540→760、840↔1440 分别跨搜索栏断点。原生预览确认三个初始宽度均可逐字输入，未执行测试套件。
- Seen 1× (2026-12-21).

**自动定位到恢复分类时必须把未就绪原因与操作置于首屏并归零滚动，统一设置内容不得按入口省略偏好项。**
- 2026-12-22 GR64-settings 首轮 `d6c0a83` 主会话原生预览注入 `HelperMissing` 后，540 和 1200 宽弹出的抓包分类首屏只显示配置卡，看不到 Helper 失败原因与操作；同轮 `gr64_settings.go` 在抓包页省略了 `AutoSave` 偏好（仅请求页可见），且 `settings.go` 未跟踪右栏滚动，重新定位不会回到顶部；同时 `gr60_capture_test.go:330` 若弹窗与主页面出现重复标签，`tt.Click(m.AutoSaveLabel)` 会命中弹窗背后主页面行导致误点遮罩。
- 修复 commit：本轮返修本地提交（哈希见 result.txt）。
- Done right: darwin 需 Helper 且 `!ctrl.helper.ready()` 时把 Helper 面板置于配置卡之前；右栏 `ui.Scroll` 绑定 `settingsRightScrollKey` 的 `ScrollState` 并在定向跳转和切换分类时归零 `X/Y`；两个入口始终渲染同一套抓包设置项，弹窗内自动保存复选框设置唯一无障碍 `.Label(...)` 并在测试中先滚入可视区再点击断言 `a.showSettings` 仍为真；用 `TestGR64HelperMissingTopPlacementAndScrollReset` 与 `gr60_capture_test.go` 回归（本轮仅编译未跑）。
- Seen 1× (2026-12-22).

**替换源码区间时，保留后缀从被替换子串的末尾开始，文件行尾的 \r 不能被算进替换区。**
- 2026-12-22 GR64-code 工作区初稿 `docCodeWithLanguage` 用 `indent+runLen+len(info)+cr` 求开围栏行的拼接点，CRLF 源码的 `\r` 会被整体丢弃：`"```go title=x\r\nbody"` 会变成 `"```text title=x\nbody"`；自审按字段逐字节推导期望值时发现，未进入历史提交（哈希见 result.txt）。
- 修复 commit：随本卡首次提交交付（哈希见 result.txt）。
- Done right: 把源码分成保留前缀、被替换子串、保留后缀三段，拼接点取前缀加子串长度，不含任何行尾控制字符；用 LF/CRLF、带属性与纯清除用例断言全文逐字节。纯函数无变化时返回 false，避免同义改写弄脏文档。
- Seen 1× (2026-12-22).

**下拉弹窗关闭后必须把真实输入焦点还给原活动编辑器，并在同一帧完成 Focus，选区与后续按键才不丢失。**
- 2026-12-22 GR64-code 返修补退：主会话原生预览从纯文本选 JSON 后高亮正常，但点进编辑器再选 Go 后 `tt.Focused("doc-canvas-editor")` 为 false，逐字输入 x 丢失；选择弹窗把焦点交还给 trigger（或清空），活动编辑器没有重新 Focus，而选区与后续输入都依赖真实焦点。
- 修复 commit：随本卡返修提交交付（哈希见 result.txt）。
- Done right: 选择变更成功后，若该块是活动块，在同一帧设置 `be.focusPending` 让页内编辑视图在弹窗状态更新后重新取得焦点；回归源码先设置光标，再通过真实下拉改选语言，断言 Focused、选区不变并连续输入落在正文。
- Seen 1× (2026-12-22).

**判断输入法组字是否未完成时，必须同时检查该输入实际使用的标记来源（原生 editor 与富文本 marked），不能只看其中一个。**
- 2026-12-22 GR64-code 返修：事务只查 `docCodeComposing(active.ed)`，普通富文本活动块的组字状态在 `docRichInput.marked/preedit` 中，切换语言时提交会把未完成 preedit 写入文档；主会话退回指出。
- 修复 commit：随本卡返修提交交付（哈希见 result.txt）。
- Done right: 切换前同时检查 rich.marked 与 editor 的 markedActive，目标块和活动块都查，并用富文本 Compose 夹具断言文档不变。
- Seen 1× (2026-12-22).

**事务编辑前必须核对候选块源码与选择器建立时的源码一致，不能只按 Start/Kind 认定同一个块。**
- 2026-12-22 GR64-code 返修：同起点可能已经换成另一个代码块，仅比较 Start/Kind 会把旧 be 的语言写到新块；主会话要求防止过期 be.srcBase 误写。
- 修复 commit：随本卡返修提交交付（哈希见 result.txt）。
- Done right: 初始目标必须满足 `target.EditText() == be.srcBase`；提交后的重定位继续校验区间与源码，不一致就安全返回 false，并用“同起点替换为另一代码块”的用例断言不写入。
- Seen 1× (2026-12-22).

**拖动手势的目标尺寸须在进入拒绝非法值的 setter 前夹紧，并保留未夹紧总位移；内容最小高度须优先于上限。**
- `7ed5a7d`（GR64-table 首轮）`handleColDrag`/`handleRowDrag`/`handleCornerDrag` 直接把 `start+total` 传给拒绝非正值的 `resizeColumn`/`resizeRow`，从约 181 宽单步拖 `-300` 时传入负值导致原宽不变、未能夹到下限；同次提交 `resizeRow` 写成 `min(max(height, minH), limit)`，长文本 `minH > limit` 时会裁剪正文。
- 修复 commit：本轮返修提交（哈希见 result.txt）。
- Done right: 交互拖动入口对有限目标值先按合法区间夹紧再调用带守卫的 setter，保留直接传非法值的拒绝语义及未夹紧的 `totalDX`/`totalDY` 供回拉 1:1 追踪；行高统一用 `max(minH, min(height, limit))` 确保内容下限优先于上限；回归同时覆盖单步负向拖拽夹紧、越界回拉与 `minH > limit` 长文本夹具。
- Seen 1× (2026-12-22).

**自定义控件的坐标转换须收敛在原生命中入口内，内容相对坐标与控件相对坐标必须分开。**
- `7ed5a7d`（GR64-table 首轮）仅在 `docRichInput.input` 的指针分支扣减了 `cellFill` 的 `padX`/`padY`，未同步到公开原生命中入口 `IndexForPoint`，导致直接调用 `IndexForPoint` 的坐标偏移错误；同时 `KeyUp`/`KeyDown` 把内容相对坐标 `caret` 传入该入口也有双重扣减风险。 GR65-table 基线 57d4348 的 TestGR64EmptyCellFullClickPaddingAndTyping 在第二行左上角加 2 DIP 点击，落进上一行居中的 6 DIP 拖柄，指针未传到单元格。
- 修复 commit：本轮返修提交（哈希见 result.txt）。 GR65-table 合入 `b4b2915`。
- Done right: `IndexForPoint` 作为控件相对坐标入口统一处理 `cellFill` 内边距扣减，`input()` 指针分支传原始事件坐标，任务标记独立计算偏移；内容相对坐标（如 `KeyUp`/`KeyDown` 的 `caret`）走 `indexForContentPoint`；回归直接覆盖带内边距的 `IndexForPoint`（左上/右下留白与正文中间）。 拖柄保留捕获，静止释放时用实际输入框 PointerPosition 判断可见区域并复用富文本命中，拖动不切走选区。
- Seen 2× (2026-12-22, 2026-12-29).

**MyGo 无头测试中滚出可视区的元素仍会返回零宽高矩形，点击与间距断言前必须先滚入裁剪视口并校核宽高。**
- 基线 `57d4348`（MyGo v0.7.4 `ui/runtime.go` `intersect(vis, clip)` 与 `ui/headless.go` `targetCenter`）：被滚动容器完全裁剪的元素仍以 `{X: vis.X, Y: vis.Y, W: 0, H: 0}` 进入 `rt.labels`；`targetCenter` 仅校验窗口边界而非裁剪边界，导致 `TestGR60CaptureInspectDockModalToggleAndCopy` 点击 `Copy Response` 静默落空（剪贴板仍为请求）、`TestGR60CaptureGeoStatesAndLookups` 在 GR64 统一设置固定 380 DIP 右栏里点击 `GeoDownload` 静默落空并超时，而 `TestGR61InspectCopyIconGeometryAndClipboard` 因 `respTitle.W` 坍缩为 0 误算间距 `100.7 DIP`。另 `download-success-updates-list-and-language-cache` 在安装 `geoDirFn`/`geoLoadFn` 前调用了 `GR53OpenCapture`，且 `GR60CaptureDownloadGeo` 成功分支未清 `c.geo.missing`。
- 修复 commit：`2363287`（构建级通过，测试未跑）。
- Done right: 嵌套滚动面板（`gr62c-inspect-body-scroll` 与 `gr59-inspect-page`）及 GR64 设置右栏中的目标在点击或测距前先滚入视口（复用 `gr65InspectScrollTo`/`gr64ScrollSettingsRightTo`），在同一帧校核 `W > 0` 与足够 `H`，每次复制断言前清空 `copied`；所有 mock（`geoDirFn`/`geoLoadFn`/`geoDownloadFn`）必须在 `GR53OpenCapture()` 前安装，下载成功时同步清 `c.geo.missing = false`。
- Seen 1× (2026-12-29).

**`GR53OpenCapture` 派发的本地历史重载与 IP 库首次加载不受 `WaitCaptureWrites` 跟踪，测试收尾及关窗前必须先等其完成。**
- 基线 `57d4348`：`TestGR53CaptureCancelStartEscapeWindowDestroyAndIsolation` 调用 `GR53OpenCapture()` 后异步执行 `gr59CaptureReloadHistory()`（在 `t.TempDir()/capture-history` 下 `os.MkdirAll`）与 `gr60EnsureGeoLoaded()`（读 `t.TempDir()/ipgeo`）；这些读取/建目录任务未计入 `Manager.WaitCaptureWrites`，且 `win.Close()` 后 `win.Update` 不再回写 `historyBusy`/`geo.loading`，返回时与 `t.TempDir()` 的 `RemoveAll` 竞态易触发临时目录非空偶发。此外切回 `CaptureTab` 会再触发一次历史重载，若与首次重载重叠，后发先至可能让 `historyBusy` 提前归零。
- 修复 commit：`2363287`（构建级通过，测试未跑）。
- Done right: 首次 `GR53OpenCapture()` 后先用 `gr65InspectWaitLocalIO` 等 `!ctrl.historyBusy && !ctrl.geo.loading` 与 `WaitCaptureWrites` 再触发后续重载或关窗，并用 `t.Cleanup(gr65InspectDrainLocalIO)` 在 LIFO 顺序下先于 `t.TempDir()` 清理收尾；对 stub 会话同时等待 `parentCtx.Done()` 与 `Done()`，不使用 `time.Sleep`。
- Seen 1× (2026-12-29).

**可访问名与占位符是两回事：Placeholder 只绘制在输入框里，测试与辅助技术要靠 Label 定位控件。**
- `84fda81`、`320f6ab`（GR62-N）给侧栏筛选框只设了 `Placeholder(m.FilterPlaceholder)`，同轮三处快捷键用例却用 `tt.Click`/`tt.Focused` 以该文本定位；MyGo v0.7.4 只为带 `Label` 的元素登记 label 节点，这三处断言在本轮静态复核时确认无法命中（本轮只编译未运行）。
- 修复 commit：随本轮 GR65-menu 本地提交（合入 `89b3b08`），`nav.go` 的筛选框补 `.Label(m.FilterPlaceholder)`。
- Done right: 需要按名称定位或供辅助技术识别的控件同时设 `Placeholder` 与 `Label`（GR63 搜索框已是此写法）；写 `Find`/`Focused`/`Click` 断言前先确认目标确有 label 节点，而不是只看到占位符文本。
- Seen 1× (2026-12-29).

**换行工具行的末端控件必须收进同一个自动外边距组，组后再追加控件会把整组推离右缘。**
- `813db6c`（GR62-R）把展开/还原按钮追加在带 `Margin(0, 0, 0, ui.Auto)` 的格式组之后，按钮占据行尾；`Tree` 文本右缘到面板右缘的空隙因此由约 25 DIP 变成 65 DIP（多出 32 的按钮宽度与 8 的间距），`TestResponseFormatSwitchRightAlignedAfterActions` 记录的 65 DIP 正与此吻合（静态换算，未运行用例）。
- 修复 commit：随本轮 GR65-menu 本地提交（合入 `89b3b08`），展开按钮与格式切换收进同一自动外边距组，按钮在前、格式切换在后。
- Done right: 一个换行行只保留一个 `ui.Auto` 左外边距组，所有应贴右的控件按次序放进该组；新增末端控件时先算清它对既有右缘空隙的影响，再用 `Find` 的矩形断言组内次序、间距与右缘空隙。
- Seen 1× (2026-12-29).

**生成 Python 代码时不得将规范字符串拼入 f-string，也不得依赖 `$` 锚点校验标头名或按字母序输出 `TypeAlias`。**
- 2026-12-29 GR65-python 工作区初稿 `internal/sdkgen/py_backend.go` 将 `m.Discriminator` 等规范字符串拼入 `f"..."`（含 `{...}` 的规范可触发 Python f-string 表达式求值），并用 `re.compile(r"...$")` 校验标头名与 HTTP 方法（Python `$` 会匹配尾随 `\n`）；另将 `TypeAlias` 按字母序输出（`AAAUnion`/`AAAOuterAlias` 会早于 `ZZZCat` 触发导入期 `NameError`），且 `internal/sdkgen/py_backend_test.go:48` 初稿的 `got != TemplateVersionPython || got != "py/1"` 被 `go vet` 检出 `suspect or` 并导致 `EXIT_VET=1`、`EXIT_TEST_COMPILE=1`。均在提交前发现，未进入历史提交。
- 修复 commit：`a8b2ce8`（构建级通过，测试未跑）。
- Done right: 规范字符串一律用 `pyQuote` 作为普通字符串拼接、绝不进入 f-string，标头/方法正则改用 `\A...\Z` 与 `fullmatch`；`models.py` 先输出全部枚举与 `@dataclass` 类（配合 `from __future__ import annotations`），再按拓扑序输出 `TypeAlias`/`typing.Union`；常量与字面值拆成两条断言，并由 `go vet -p 2 ./...`、`TestPythonNonASCIIAndInjectionQuoting` 与 `TestPythonModelOrderingAvoidsForwardRefNameError` 覆盖（本轮仅编译未跑）。
- Seen 1× (2026-12-29).

**测试非阻塞入队溢出唤醒时不能依赖无缓冲通道触发 `default`，必须直接驱动溢出信号或先占满缓冲队列。**
- 2026-12-29 GR65-ws 工作区 `internal/protocolrun/gr65_ws_test.go` 初稿的 `TestGR65TransportQueueOverflow` 使用 `cap=0` 的 `frames` 通道并发执行 `Receive` 与 `enqueueFrame`；当 `Receive` 先阻塞在 `case msg := <-frames:` 时，非阻塞 `select { case frames <- msg: default: }` 会直接与接收者会合成功而不会进入 `default:` 溢出分支，本轮仅编译不运行，提交前静态复核发现，未进入历史提交。
- 修复 commit：`70d8d6a`（构建级通过，测试未跑）。
- Done right: 唤醒测试使用带缓冲空队列并直接调用 `setOverflow` 关闭 `overflowCh`，避免与 `frames` 产生无缓冲会合；队列满溢出测试先在单线程下将 `cap=1` 队列填满再调用 `enqueueFrame` 验证拒绝与无断层帧。
- Seen 1× (2026-12-29).

**将队列满的静默丢弃改为立即失败后，必须同步排查突发流量用例是否会抢先触发队列溢出。**
- 2026-12-29 GR65-ws 修复 `I-12` 后，既有 `internal/protocolrun/transport_test.go` 的 `TestLiveWebSocketFloodHitsRetainBound` 为验证 `MaxRetainMessages=5` 连续发送 100 帧（高于 `defaultFrameQueue=64`）；若读泵在 `runAwait` 消费前读到第 65 帧，会改为返回队列溢出而非 `retained message bound`，引入竞态失败风险。本轮仅编译未运行测试。
- 修复 commit：`70d8d6a`（构建级通过，测试未跑）。
- Done right: 将该用例突发帧数改为 `20`（高于 `MaxRetainMessages=5` 且低于 `defaultFrameQueue=64`）并补 `ReceivedCount==5`/`BytesReceived==25` 断言，同时在 `TestGR65LiveWebSocketQueueOverflowWithoutNewFrames` 中单独覆盖 `defaultFrameQueue+2` 帧的确定性溢出路径。
- Seen 1× (2026-12-29).

**同窗的一次性设置跳转要在选定目标的同一帧清掉过期请求。**
- 2026-12-29 GR65-settings 核对基线失败报告和 `b3490b3` 的 `settingsBodyForApp`，先请求抓包再请求关于时，关于分支跳过了 `consumeCaptureSettingsTarget`，下一帧旧标志会把页面带回抓包。控制器直接打开设置时也只靠渲染条件隐藏详情，关闭设置后仍可能重弹。
- 修复 commit：`9baf38c`（构建级通过，测试未跑）。
- Done right: 仅消费本窗口的关于请求，同时取走抓包目标。切换到设置时清除详情弹窗标志，保留流选择、筛选和布局偏好。回归覆盖两种请求顺序、连续帧、手动切换、关闭后重开和欢迎窗口隔离。
- Seen 1× (2026-12-29).

**跨帧检查取消时，夹具的清理必须晚于被测动作。**
- 2026-12-29 GR65-settings 工作区初稿在 `w.do` 内写了 `defer req.cancel()`，回调返回时便取消了模拟检查，早于下一帧由关于跳转触发的 `gr64ExitCaptureSettings`，会混淆取消来源。静态复核时发现，未进入历史提交。
- 修复 commit：提交前在 `TestGR64ProjectCategoriesWelcomeCompatibilityAndAboutRedirect` 改用 `t.Cleanup(req.cancel)`，随本卡交付。
- Done right: 在跳转渲染前确认上下文仍有效，渲染后检查 context.Canceled、pending 清空和旧回执被拒绝，测试结束后再兜底清理。
- Seen 1× (2026-12-29).

**表格的源码边界必须包括没有行内文本的分隔行与空数据行。**
- GR65-table 基线 57d4348 的手输回归在 gr64_table_test.go:199 失败。internal/markdown.nodeEnd 取末个行内节点的位置，无正文时表格范围止于表头，分隔行末的光标找不到所属块，网格也拿不到完整源码。
- 修复 commit：`b4b2915`（构建级通过，测试未跑）。
- Done right: 在画布缓存解析结果时按表头和分隔行修正范围，合并逸出的空行节点，定位光标、渲染及替换共用相同区间。逐字输入时区分可解析前缀与用户正在补齐的尾管道，覆盖组字、下一帧、撤销重做与相邻段落。
- Seen 1× (2026-12-29).

**步骤引用迁移和删除保护要覆盖同一组引用来源。**
- 2026-12-29 GR65-suite 未提交初稿允许 RenameStep 迁移 Suite 变量值中的步骤引用，但原 CanDeleteStep 只查其他步骤、请求与 Suite 后置动作。若仅变量引用该步骤，更名后再删除会留下失效模板。静态复核发现，未进入历史提交。
- 修复 commit：`d7fb75d`（构建级通过，测试未跑）。
- Done right: 删除前也检查 d.Variables 的模板，按完整步骤 ID 匹配。TestGR65RenameVariableDeleteGuard 以仅变量引用的夹具检查更名后拒删，移除变量后允许删除。本轮只编译。
- Seen 1× (2026-12-29).

**重新发现服务时，确认操作要绑定清理旧描述符后的输入。**
- GR65-grpc 工作区初稿在清空旧方法之前抓取确认快照。已有方法时再次查询生产目标，第二次点击的空方法与快照不符，导致重复提示。静态复核 gr65GrpcStart 发现，未进入历史提交。
- 修复 commit：`507f510`（构建级通过，测试未跑）。
- Done right: 先核对上次操作、输入与环境，再清旧方法并冻结本次输入。回归覆盖已有本地方法后对生产目标查询 Reflection、确认一次和拒绝旧窗口回调。
- Seen 1× (2026-12-29).

**拆分 Go 状态与渲染文件后应逐文件清理导入。**
- GR65-grpc 的 grpc_ui.go 保留了只由 grpc.go 使用的 grpcclient 导入，首次 go build -p 2 ./internal/desktop 在第 12 行报 imported and not used。
- 修复 commit：提交前删除未用导入，随 `507f510` 交付。
- Done right: 文件拆分后分别核对包引用并构建所属包，再对最终改动执行全仓构建和静态检查。
- Seen 1× (2026-12-29).

**删除临时工作树后要同时核对 Git 登记、磁盘目录和分支。**
- GR65-import 的 `git worktree remove` 返回 255，登记消失但 `.git` 指针和部分已跟踪文件仍在磁盘，具体原因待查。Claude Code 退出后还会生成被忽略的会话记录。
- 修复 commit：无产品改动。先核对代理终止、分支已合入和工作树范围，逐个比对残留文件与 `5c40d1f` 对象，确认指针后只移除匹配的副本及空目录。
- Done right: 清理前后分别核对 `git worktree list`、实际路径与 `git branch --list`。遇到未知文件或哈希不符就保留，先查清差异。
- Seen 1× (2026-12-29).

**读取文件尾部时，工具输出收尾的 `]` 不是文件内容，必须用字节工具核对。**
- 2026-12-30 复核 stash@{1} 时，`git diff stash@{1} main -- internal/desktop/oauth_test.go` 末行显示 `+]`，据此一度怀疑 stash 里是多出一个方括号；实际 `git cat-file -s` 显示工作区与 main 的 blob 等长（12157），`od -An -c` 尾部为 `}\n}\n\n`，唯一差异是文件末尾多一个空行。Read 会把行数之外的最后一行显示为 `]`，`wc -l` 报 977 行的 LESSONS.md 被读到 978 行 `]` 也是同一现象。
- 修复 commit：同批提交，随 `internal/desktop/oauth_test.go` 末尾空行修正一起落地。
- Done right: 判断尾部差异时用 `wc -l`、`git cat-file -s`、`od -An -c | tail` 三重核对真实字节；Read 的末行标记与 `git show`/`git diff` 的收尾显示都不作为字节证据，macOS 上没有 `cat -A`。
- Seen 1× (2026-12-30).
