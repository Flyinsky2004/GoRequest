# GR52-B · 历史修复 → 属性映射与首批测试

- 任务：GR52-B（Claude Code 独立 worktree）
- 共同基线：`ffa0437bb051a858a0a71a58566e112c8298607c`（`chore: sync sample project saved state`）
- 本轮范围：只读生产代码与历史；新增 `internal/desktop/bug_properties_test.go`、`internal/core/interop_bug_properties_test.go`、`internal/docedit/bug_properties_test.go` 与本报告。
- 验收口径：构建级 YOLO。**构建级通过，测试未跑。** 未执行普通测试套件、未执行 fuzz campaign；未修改 `SPEC.md`、`result.txt`、依赖、账本或其他 lane。

## 1. 可重现的候选全集与审计规则

### 1.1 候选生成命令

只检查当前可达 HEAD 的非 merge 历史，排除 docs-only 提交，标题命中固定修复词表：

```sh
git log --no-merges --format='%H%x09%s' ffa0437bb051a858a0a71a58566e112c8298607c \
  | awk -F'\t' 'tolower($2) !~ /^docs/ && tolower($2) !~ /^merge/ && tolower($2) ~ /fix|bug|regress|correct|preserve|guard|prevent|avoid|repair|broken|wrong|stale|leak|panic|crash|race|duplicate|truncat|keep|restore|stop|harden|stable|stay|reject|bound|clamp|normaliz|round-trip|invalid|missing|lost|silent|unexpected|unsafe|conflict|mismatch|drift|fallback|repaint|refresh|align|sync|stuck|blank|overflow|retain|roundtrip/' \
  | sort
```

统计（基线处实际执行）：

| 项 | 数量 |
| --- | ---: |
| 可达提交总数 | 499 |
| 非 merge 可达提交 | 389 |
| 其中 docs-only | 185 |
| 机械候选（上述命令） | **85** |
| 其中 `fix:` 类型 | 67 |
| 其中其他类型 | 18 |

SPEC 提到的“107 条初筛”作为候选上限线索保留；当前 HEAD 的标题无法用任一固定规则精确复现 107（换用更宽/更窄词表会得到不同数字）。本报告不凑数，以上述可重放规则的 **85** 为候选全集。无论 107 还是 85，都不等于独立 bug 数。

机械规则也会产生假阳性（例如标题含 `refresh`/`keep` 的功能提交）；因此状态以逐条人工审计为准，而不是以标题判定缺陷。

### 1.2 事件、状态与去重规则

- **事件**：一个可独立观察的用户/系统后果。同一修复提交的多个独立后果拆成不同事件 ID（本批 `2a8da40` 拆为 E002/E003，`d67054d` 拆为 E004/E005/E006）；`a98f042` 的构建接线与 `lang_js.go` 产品缺陷拆为 E019/E023。
- **去重**：merge/rebase 回灌不重复计数；同一根因的后续测试加强（如 `7a17822` 对 `4783c7f` 的 IME 回归）并入同一事件，不新增 ID。
- **证据优先级**：可达提交 diff > 现有测试 > 任务报告/账本 > LESSONS.md。无法定位引入/修复提交的，明确标“待归因”或“无独立修复 commit”，不编造哈希。
- **状态定义**：
  - **自动关系断言已存在**：现有测试已跨多个输入、项目、主题或调用计数断言一般关系，不是单 fixture。
  - **需新增（本轮已新增）**：此前只有示例/无断言，本轮沿实际修复入口新增生成输入属性或 fuzz seed。
  - **仅有示例**：有固定夹具、像素或单流程断言，但尚未形成生成属性。
  - **平台特定**：结论依赖真实窗口、原生 IME 或 OS，headless 注入不能替代。
  - **没有可证实的产品 bug**：提交主体是测试夹具、构建/合并接线或文档，不构成独立用户缺陷。
  - **待归因**：来源或引入提交未定位。

### 1.3 第一批统计

| 项 | 数量 |
| --- | ---: |
| 机械候选总数 | 85 |
| 第一批审计的候选提交（在 85 内） | 18 |
| 来自 LESSONS.md 的补充事件源 | 2（F03 watcher flake、`diagramCaption`） |
| 第一批事件总数 | 24 |
| 其中新增属性/fuzz 的事件 | 7（覆盖 4 个相互独立的修复提交） |
| 未审计机械候选 | **67**（85 − 18） |
| 本轮实际运行属性/fuzz | 0（构建级验收；命令见 §5） |

本轮达不到“每个历史修复都有映射”：只对首批 24 个事件给出映射/状态，其余 67 个机械候选保留为未审计数，不宣称覆盖。

## 2. 第一批审计表

### 2.1 本轮新增属性的事件

| ID | 触发条件 | 归属提交 | 函数/入口 | 原有测试 | 本轮属性/seed | 尚缺验证 |
| --- | --- | --- | --- | --- | --- | --- |
| GR52-E001 | 画布/源码编辑后保存 CRLF 文档；旧实现保存 `Buffer.String()`，行尾被归一化为 LF | `c867fd71e7496ebd76f5370dc67e16e33a491187` | `documentBytesForSave`；调用点 `saveTabSynced`、`saveTab`、`editedBytesForTab` | `TestDocCanvasChineseIMENoFinalNewlineCRLFFallbacks`（示例） | `TestBugPropertyDocumentBytesPreserveLineEndingContract`；`FuzzDocumentBytesPreserveLineEndingContract`；文件 `internal/desktop/bug_properties_test.go` | 全量属性与 fuzz 未跑；孤立 CR 不在现有 LF/CRLF 契约内，未断言 |
| GR52-E002 | 时长显示在 999.995ms→1s、59995ms→1m 等临界点必须换单位且不丢舍入；旧界面直接拼数量 | `2a8da40094d696701ebbd6e0055902b68ccfd259` | `formatDurationMs`、`formatDuration`、`formatDurationDeltaMs` | `TestDisplayDurationUnits`（示例） | `TestBugPropertyDisplayDurationUnitBoundaries`；`FuzzDisplayDurationUnitBoundaries`；同上 | 全量属性/fuzz 未跑；其他调用点的文案拼接未逐一测 |
| GR52-E003 | 字节显示在 1KiB/1MiB/…/1EiB 临界点换单位；1023.995KiB 类值必须提升 | `2a8da40094d696701ebbd6e0055902b68ccfd259` | `formatByteSize`、`compactNumber` | `TestDisplayByteUnits`（示例） | `TestBugPropertyDisplayByteSizeUnitBoundaries`；`FuzzDisplayByteSizeUnitBoundaries`；同上 | 全量属性/fuzz 未跑；负值仅覆盖 em dash 分支 |
| GR52-E004 | 同一 cURL 连续导入；默认策略必须为 `rename`，每次得到独立 ID/路径，首份不被改写 | `d67054d98f3523e078d0a037caa1f04189b6845d` | `StageCURLImport` 默认策略、`resolveEntityCollision` | `TestCURLRepeatedImportsAllocateIndependentCopies`、`TestCURLRepeatedChineseNameAcrossFolders`（示例） | `TestBugPropertyRepeatedCURLImportsStayIndependent`；`internal/core/interop_bug_properties_test.go` | 全量属性未跑；桌面导入模态的重复导入端到端仍只有既有示例 |
| GR52-E005 | 磁盘已有同 ID 请求但内存未重载；导入必须从磁盘播种 ID，改分配副本 | `d67054d98f3523e078d0a037caa1f04189b6845d` | `diskRequestIDs`、`StageCURLImport` | `TestCURLImportDetectsDiskRequestIDsWhenMemoryStale`（示例） | `TestBugPropertyDiskRequestIDsReserveStaleMemory`；同上 | 全量属性未跑；损坏/不可解析请求文件的“保守 ID”分支未生成覆盖 |
| GR52-E006 | 预览后另一路径先占用同一请求 ID；`Apply` 必须拒绝陈旧计划且不落盘，重规划分配新 ID | `d67054d98f3523e078d0a037caa1f04189b6845d` | `ImportPlan.validateRequestIDUniqueness`、`ImportPlan.Apply` | `TestCURLStalePlanCannotDuplicateIDAcrossFolders`、`TestCURLStalePreviewRejectedWithoutOverwrite`（示例） | `TestBugPropertyStaleCURLPlanCannotDuplicateID`；同上 | 全量属性未跑；并发 Apply 竞争仍只有单线程覆盖 |
| GR52-E007 | 多行块内光标位于第二行及以后；斜杠菜单必须判断光标所在行，且光标在斜杠前时关闭 | `a82f686b3759b3a0be523a0eea9c3415620942a9` | `SlashQueryAt`、`SlashQueryLine` | `TestSlashQueryAtJudgesTheCaretsLine`、`TestSlashQueryLineAcceptsOneLineOnly`（示例） | `TestBugPropertySlashQueryAtUsesOnlyCaretsLine`；`FuzzSlashQueryAtLineLocality`；`internal/docedit/bug_properties_test.go` | 全量属性/fuzz 未跑；真实画布键盘/焦点路径由既有 `doc_live_input_test.go` 示例覆盖 |

### 2.2 其余已审事件（含状态与后续）

| ID | 触发条件 | 归属提交/证据 | 函数/入口 | 状态 | 既有测试 | 尚缺验证/后续 |
| --- | --- | --- | --- | --- | --- | --- |
| GR52-E008 | 只改 URL 后保存，inherit/none/ref/inline 与 API Key 三位置必须逐字保留 | `90045ed1d72e0c7ddc8f45ba71df58a2885df214` | `fillTabFromRequest`、`requestFromTab`、`fillAuth` | 自动关系断言已存在（10 组模式矩阵 + 重开校验） | `TestURLOnlyEditPreservesAllAuthSemantics` | 生成属性可覆盖任意 URL/模式组合；系统凭据后端仍为平台特定 |
| GR52-E009 | 从另一项目的历史行恢复/删除，只能作用于该项目 | `cd9059e3f5c8a3f1144071a64a6336ef2c2352e2` | `historyKey`、`restoreHistory`、`store().delete` | 自动关系断言已存在（双项目隔离） | `TestHistoryAllProjectDeleteTargetsOwningProject`、`TestHistoryRestoreAnotherProjectWindow` | 可生成属性覆盖多项目键/窗口组合 |
| GR52-E010 | 菜单或拖拽移动请求/文件夹后，树立即刷新且只请求一帧 | `42fc5047aea511506b3aca378229faee572a4c19` | `moveRequestTo`、`moveFolderTo`、`requestTreeRepaint` | 自动关系断言已存在（位置 + 恰好 1 次 repaint） | `TestMoveRequestRefreshesTreeImmediately`、`TestMoveRequestByIDRefreshesTreeImmediately`、`TestMoveFolderRefreshesTreeImmediately`、`TestMoveRequestRefreshesRenderedTree` | 可对树形/目标文件夹生成属性 |
| GR52-E011 | JSON 标点/运算符颜色必须可读，且介于 Text 与 Muted 之间 | `82e1e463e0bbea5c8cf83e065cf030d6a3a6b1a5` | `EditorTheme` 的 TokenPunctuation/Operator | 自动关系断言已存在（≥4.5:1 对比度 + 亮度夹逼） | `TestSyntaxPunctuationReadable`、`TestSyntaxExistingMappingsIntact` | 目前亮/暗两组；可对 palette 变体生成属性 |
| GR52-E012 | 中文输入法下新建/重命名文件夹，拒绝后保留已输入文本 | `299250399c377e61164caf53b3a05a8b339df4a7` | `folderNameInput`、`folderNameSubmit` | 平台特定 + 仅有示例 | `TestNewFolderChineseNamePersists`、`TestRenameRequestChineseThroughIME`、`TestRenameRejectedFolderNameKeepsField` 等 | 真实原生 IME 需实机；可先做 headless 属性：任意名称/拒绝次数下文本不丢 |
| GR52-E013 | 只读响应首行不应有活动行底色，gutter 去折叠列且保留间距 | `6fd461ba821e08db9754390ff50845dcf2381359` | `responseEditorFor`（`NoActiveLine`/`NoFolding`） | 仅有示例（像素/几何） | `TestR8ResponseFirstLineHasNoActiveLineBackground`、`TestR8ResponseGutterNarrowAndGap`、`TestR8ReadOnlyFlagsSurviveThemeSwitch` | 可生成属性覆盖尺寸/主题/降级模式；属视觉采样 |
| GR52-E014 | WebSocket 成功连接后必须进入 `StateOpen`，否则写入被拒 | `040970af383d063446372ecc9d1aeca313837bca` | `websocket.Connect` 状态赋值 | 仅有示例 | `TestConnectSendReceivePingClose`（断言 `StateOpen`） | 可对连接/握手失败/关闭序列做状态机属性 |
| GR52-E015 | 密钥值保存成功后对话框关闭；失败保留输入 | `c909b83db1180d9b696db6ffa8b048deaf0ae6d3` | `saveSecretEntry`、`closeSecretEntry` | 仅有示例 | `TestSecretEntrySuccessfulSaveAutoClosesAndPreservesContext`、`TestSecretEntryFailureKeepsDialogAndRetryInput` | 可对后端错误类别生成属性；真实钥匙串平台特定 |
| GR52-E016 | 标签栏滚动条在标签上方、关闭按钮与图标同轴，命中区不缩小 | `2fda3fad999f6d23fc47531c832332b7f3919db7` | `uikit.TabScroll`、`uikit.TabClose` | 仅有示例（几何） | `TestUI01TabStripGeometryAndNativeScrolling`、`TestUI01InlineTabGeometryAndCloseProtection` | 可对宽度/标签数生成几何属性；真实窗口待验 |
| GR52-E017 | 无配置目录时历史面板必须显示不可用诊断，而不是空列表 | `8fba460a42ebf38f4e9a83fb623b5eeec3406f1e` | `reloadHistory` 的 `HistoryUnavailable` | 仅有示例 | `TestHistoryUnavailableWithoutConfigDirectory` | 可对错误类型/语言生成属性 |
| GR52-E018 | 撤销/重做必须恢复事务光标与定向选区，跨块、反向选区、源码模式 | `4783c7f75ad6a83dd75025409d7e192ace8ff86b`；IME 加强 `7a178223b38441c8face912fa138a5a338e6c763` | `docCaretHistory.record/sync`、`commitDocBlock`、`docBlockUndo` | 定向矩阵示例 + 平台特定（原生 IME 残余） | `TestM04CaretMatrix`、`TestM04HistoryCrossBlockAndBranch`、`TestM04NativeCodeAndComposition`、`TestM04DraggedReverseSelection`、`TestM04SourceModeTransactionFallback` | 可生成编辑/选区序列属性；真实 IME 需实机 |
| GR52-E019 | `lang_js.go` 被 Go 当作 `GOOS=js` 构建约束，JS/TS 生成器被静默排除 | `a98f04260d170db36ad7d3e7259842e6f1b481ee` | `snippet.Generate`、`renderJavaScript`/`renderTypeScript` | 自动示例断言已存在（语言生成测试） | `TestSnippetDuplicateHeaders`（`LangJavaScript`）、`TestSnippetSensitiveHeaderLiteralScrubbed`（遍历 `Languages()`） | 运行期无法检测构建约束；可加源码布局守护测试（禁止意外 `_<GOOS>.go` 命名） |
| GR52-E020 | 全量测试偶发 `collections/burst.request.yaml changed on disk since it was read` | LESSONS.md §“全量测试出现与本卡无关的偶发失败…”；引入 commit 待定位 | `TestWatcherStormCoalescingAndTempFileFiltering` / watcher | 待归因 | 该测试本身；两次证据记录在 LESSONS.md | 复现与 flake 归类；不得据此判定产品失败或通过 |
| GR52-E021 | OAuth `ApplyAuth` 成功后写 `knownSecrets`，其他行 goroutine 并发读同一底层数组 | `568285c2edf23a95c8b8775c682dbca499ed1f8e` | `rememberSecrets`、`knownSecretSnapshot`、`secretsMu` | 已有 `-race` 定向验证；需新增并发属性 | `go test -race ./internal/desktop -run TestRunnerOAuth`（LESSONS.md 记录） | 生成并发交错/多行属性；本轮未新增 |
| GR52-E022 | `diagramCaption` 使用 `s.Title[len("flowchart "):]`，短标题/无前缀会 panic | LESSONS.md §“按固定前缀长度切字符串…”；修复 `8cf6a911bdc2ddf4ea51cd807de6d4bf88af3b00` | `internal/docgen` `diagramCaption`（已改 `strings.TrimPrefix`） | 需新增（纯函数边界属性；超出本轮文件白名单） | 未找到专门针对短标题的测试 | 下一批在 `internal/docgen` 新测试中覆盖任意标题；本轮不新增文件 |
| GR52-E023 | 五路交付合并后多处编译/接线错误 | `a98f04260d170db36ad7d3e7259842e6f1b481ee` | 合并接线的调用点/类型适配 | 没有可证实的产品 bug（构建/集成修复） | 编译门禁与后续测试 | 无需属性；E019 的语言生成缺陷单独计数 |
| GR52-E024 | docgen 测试夹具请求 ID 与测试期望不一致 | `d576d602e8f92643512947569baf62f9eb557851` 中的 `fixture_test.go`/断言对齐部分 | docgen 测试夹具 | 没有可证实的产品 bug（测试夹具对齐） | `internal/docgen/fixture_test.go` 相关用例 | 无需属性；同提交的 `render.go`/`export.go`/`card.go` 产品修复不在本事件内 |

## 3. 新增属性与 fuzz seed 明细

### 3.1 `internal/desktop/bug_properties_test.go`

**E001 文档行尾**

- `TestBugPropertyDocumentBytesPreserveLineEndingContract`：7 份文档 × 5 种编辑 × LF/CRLF/混合/无末尾换行，断言
  1. `documentBytesForSave` 与 `Buffer.LineEnding()` 一致：任何 CRLF 文档保存后没有裸 LF，纯 LF 文档没有 CR；
  2. `Buffer.String()` 始终是 LF 归一化编辑表示；
  3. 保存 → 重新 `NewBuffer` → 再保存字节稳定；
  4. nil tab / 空 DocEditor 安全返回 nil。
- 旧实现直接保存 `String()`：对 CRLF 文档第 1 条立即失败，正是 `c867fd7` 的症状。
- 混合 LF/CRLF 只在 MyGo 现有契约内断言：源含任一 CRLF 时，持久化统一为 CRLF；孤立 CR 被生成器与 fuzz 跳过并在测试注释中说明。
- `FuzzDocumentBytesPreserveLineEndingContract` 种子：
  - `("## Win Heading\r\n\r\n> Win Quote\r\n", "Edited Heading", 0)`
  - `("plain\nlines\n", "", 1)`
  - `("mixed\r\none\ntwo\r\n", "中文😀\n尾行", 2)`
  - `("", "tail", 1)`
  - 参数类型：`string, string, uint8`；fuzz 对孤立 CR 输入 skip。

**E002 时长单位**

- `TestBugPropertyDisplayDurationUnitBoundaries`：34 个边界/非有限值；断言单位提升阈值（ms<1000、单 s<60、复合 m/s<60 且为整数）、分量顺序、舍入误差上界（ms≤0.0051、s≤5.1、复合≤500.1ms）、相邻显示单调、`formatDuration` 与 `formatDurationMs` 在整数毫秒范围内一致。
- 旧行为在 999.995ms、59995ms 等临界点会留下未提升或错误精度的显示；属性同时覆盖输入量级与舍入边界两个维度。
- `FuzzDisplayDurationUnitBoundaries` 种子：`-2, -1, 0, 0.004999, 0.005, 0.01, 4.2, 999.99, 999.995, 1000, 59999.999, 60000, 60500, 90000, 3600000, 86400000, 9.22e12`（float64）。
- 超过 `1e14ms`（`time.Duration` 显示域之外）在 fuzz 中跳过；NaN/±Inf 断言 em dash。

**E003 字节单位**

- `TestBugPropertyDisplayByteSizeUnitBoundaries`：所有 1KiB…1EiB 边界的 ±2 字节、0/1/1023/1024/1025、`MaxInt64-1`/`MaxInt64`；断言 <1KiB 精确 `n B`、显示值在 `[0,1024)`、字节误差 ≤`0.005*unit + 0.5`、序列单调。
- `FuzzDisplayByteSizeUnitBoundaries` 种子：`-1, 0, 1, 1023, 1024, 1025, 1048575, 1048576, 1048577, 1<<30, 1<<40, 1<<50, 1<<60, MaxInt64`（int64）；正文还断言 `format(n) ≤ format(n+1)`。

### 3.2 `internal/core/interop_bug_properties_test.go`

**E004 重复 cURL 独立副本**

- `TestBugPropertyRepeatedCURLImportsStayIndependent`：3 条命令（GET/POST/PUT）× 3 个名称（ASCII/中文/带空格）× 3 个文件夹（根/英文/中文）× 2/3 次重复。
- 断言：默认策略 `rename`、每次 ID/路径唯一、后续副本标记 renamed、方法/URL/显示名保留、首份字节不变、重开项目后全部存在。

**E005 磁盘 ID 播种**

- `TestBugPropertyDiskRequestIDsReserveStaleMemory`：3 个名称 × 3 个目标文件夹；先在 `collections/existing` 写入目标 ID 的请求文件但不重载内存。
- 断言：导入改分配副本 ID/路径、既有文件字节不变、重开后两份请求都保留。

**E006 陈旧计划拒绝**

- `TestBugPropertyStaleCURLPlanCannotDuplicateID`：2 个名称 × 2 个目标文件夹；预览后把同一 ID 写到 `collections/intruder`。
- 断言：`Apply` 返回 `ErrRequestIDConflict`（`IsStaleImportConflict`）、目标路径未写、intruder 未改；重规划得到新 ID 并成功，重开后两份都在。

### 3.3 `internal/docedit/bug_properties_test.go`

**E007 斜杠菜单光标行**

- `TestBugPropertySlashQueryAtUsesOnlyCaretsLine`：
  - 有效维度：2 种行尾 × 6 种列表/缩进前缀 × 5 种查询（含中文、下划线/连字符、空查询）× 3 种前缀行 × 3 种后缀行；对每一个字节光标位置断言只有“光标所在斜杠行且位于斜杠之后”返回查询。
  - 无效维度：2 种行尾 × 3 前缀 × 3 后缀 × 9 种路径/URL/双斜杠/非斜杠行；所有光标位置都必须返回 false。
- 旧实现按块首行判断：光标在第二行及以后时属性失败，正是 `a82f686` 的症状。
- `FuzzSlashQueryAtLineLocality` 种子（`prefix, query, suffix string; markerIdx, eolIdx, validFlag uint8`）：
  - `("intro", "h2", "tail", 0, 0, 1)`
  - `("", "标题 2", "", 1, 1, 1)`
  - `("first", "", "", 2, 0, 1)`
  - `("first", "x", "after", 3, 0, 0)`
  - fuzz 把前缀/后缀清洗为无斜杠单行，把查询清洗为合法字符集；`validFlag` 为偶数时追加 `/` 构造非法查询。

## 4. 后续完整验证命令（本轮未运行）

```sh
# 确定性属性（三个包）
go test ./internal/desktop -run 'TestBugProperty' -count=1
go test ./internal/core -run 'TestBugProperty' -count=1
go test ./internal/docedit -run 'TestBugProperty' -count=1

# 只运行 fuzz seed corpus（普通模式下 f.Add 种子会被执行，不是 campaign）
go test ./internal/desktop -run 'FuzzDocumentBytesPreserveLineEndingContract' -count=1
go test ./internal/desktop -run 'FuzzDisplayDurationUnitBoundaries' -count=1
go test ./internal/desktop -run 'FuzzDisplayByteSizeUnitBoundaries' -count=1
go test ./internal/docedit -run 'FuzzSlashQueryAtLineLocality' -count=1

# fuzz campaign（本轮禁止执行）
go test ./internal/desktop -run '^$' -fuzz '^FuzzDocumentBytesPreserveLineEndingContract$' -fuzztime=30s
go test ./internal/desktop -run '^$' -fuzz '^FuzzDisplayDurationUnitBoundaries$' -fuzztime=30s
go test ./internal/desktop -run '^$' -fuzz '^FuzzDisplayByteSizeUnitBoundaries$' -fuzztime=30s
go test ./internal/docedit -run '^$' -fuzz '^FuzzSlashQueryAtLineLocality$' -fuzztime=30s

# 并发/竞态补充（core 属性本身只做文件系统隔离，仍建议加 race 复查）
go test -race ./internal/core -run 'TestBugProperty' -count=1
```

## 5. 本轮实际执行与结果

| 命令 | 结果 |
| --- | --- |
| `go build ./...` | exit 0（日志 `/tmp/gr52b-build.log` 为空） |
| `go vet ./...` | exit 0（日志 `/tmp/gr52b-vet.log` 为空） |
| `gofmt -l internal/desktop/bug_properties_test.go internal/core/interop_bug_properties_test.go internal/docedit/bug_properties_test.go` | 无输出，exit 0 |
| `git diff --check` / `git diff --cached --check` | 见提交前检查；无 whitespace 错误 |
| `go test -run '^$' ./...` | exit 0；所有包 `[no tests to run]`（仅编译/链接，无测试被选中） |

**构建级通过，测试未跑。** 本轮没有执行 `go test` 的常规用例、没有执行 fuzz campaign、没有启动真实应用或网络。所有“既有测试”只表示代码中存在并可被后续命令运行，不表示本轮已验证通过。

## 6. 后续并行分片（公共文件归属）

| 分片 | 独占文件（新） | 只读生产文件 | 说明 |
| --- | --- | --- | --- |
| S1 core-interop | `internal/core/interop_bug_properties_test.go` | `internal/core/interop_curl.go`、`interop_types.go` | E004–E006；不要改公共模型/加载入口 |
| S2 desktop-docs-units | `internal/desktop/bug_properties_test.go` | `internal/desktop/document_bytes.go`、`display_units.go` | E001–E003；同一文件含两类属性，后续 lane 需串行或交 patch，不能并行改同一文件 |
| S3 docedit-slash | `internal/docedit/bug_properties_test.go` | `internal/docedit/slash.go` | E007；纯函数属性 |
| S4 desktop-undo-ime | 新文件（未在本批白名单） | `doc_live_edit.go`、`doc_undo_caret.go`、`doc_live_input_test.go` | E018；与 S2 共享 desktop 包时避免同时改 helper |
| S5 docgen-snippet | 新文件（下一批） | `internal/docgen/render.go`、`internal/snippet/*` | E019/E022；需新增包内测试文件，超出本轮白名单 |

公共约束：`SPEC.md`、`result.txt` 不入 Git；`LESSONS.md` 各 worktree 追加自己的条目；本报告与 `docs/task-results/` 由集成人最终合并；`go.mod/go.sum`、账本与实现状态文件不由本 lane 修改。

## 7. 未完成项、限制与拟议后续

- **未审计 67 个机械候选**：只完成首批 18 个提交（24 个事件）的逐条状态；其余仅是候选计数，不能视为缺陷数或已覆盖。
- **未运行属性与 fuzz**：按构建级 YOLO 约束只编译/链接；§4 的命令留给后续完整验证。
- **平台/人工项**：E012（原生中文 IME）、E016（真实窗口标签几何）、E018（原生 IME 撤销）、E013（真实像素观感）仍需要实机或真实窗口证据；headless 属性不能冒充。
- **E022 `diagramCaption`**：纯函数边界属性适合下一批，但需要 `internal/docgen` 新测试文件，超出本轮白名单，未实现。
- **E019 构建约束**：运行期属性无法检测 `_js.go` 这类文件名构建约束；建议下一批增加源码布局守护测试（扫描生成器文件名后缀与预期 GOOS 白名单）。
- **E021 并发**：已有 `-race` 定向验证，但未生成并发交错属性；建议在 runner/OAuth 分片增加 `-race` 属性。
- **孤立 CR / 混合行尾**：MyGo Buffer 的现有契约是 LF/CRLF；孤立 CR 未纳入断言。若产品需要逐行保留任意行尾，应先立契约与迁移任务，不在本批擅自修改行为。
- **未修任何产品行为**：本轮没有修改生产代码；未发现需要立即修复的新行为问题。上述“需新增/下一批”均为拟议任务，不代表已修复。

## 8. 交付文件

- `internal/desktop/bug_properties_test.go`（新增）
- `internal/core/interop_bug_properties_test.go`（新增）
- `internal/docedit/bug_properties_test.go`（新增）
- `docs/task-results/GR52-B.md`（本报告）

未修改 `SPEC.md`、`result.txt`、`LESSONS.md`（本轮未出现新的、需要复盘的独立错误）、账本、依赖、生产源码或示例项目。提交哈希与实际验证输出见同目录 `result.txt`（不入 Git）。
