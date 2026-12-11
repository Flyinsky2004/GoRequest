# GR52-P · JSON 响应树性能交付报告

## 1. 任务概况与验证口径

- **共同基线**：`ffa0437bb051a858a0a71a58566e112c8298607c`（分支 `agy/gorequest-perf-1212`）
- **修订说明（第 2 轮）**：首轮提交 `5b5c654` 经独立验收退回后，本轮完成两项修订：① 移除 `internal/core/network_json.go` 中带最坏 O(n·m) 逐起点循环的 `containsLowerASCII`，恢复标准库 `strings.Contains(strings.ToLower(...), q)` 匹配（无需新增查询长度限制），保留其余等价 Core 优化；② 精简 `tabNetworkState` 与 `response_view.go` 中冗余的版本字段与常量字段（删除 `treeVersion`、`collapseVersion`、`flatTreeVer`、`flatCollapseVer`、`flatMaxMatches`），统一由 `flatValid` 与 `invalidateJSONTreeFlat()`/`resetJSONTree()` 覆盖串行写入口失效。
- **平台与工具链**：`go version go1.27.4 darwin/arm64` · `Darwin 27.2.0 arm64` · `Apple M4`
- **构建级验收状态**：**构建级通过，测试未跑**（严格按 SPEC §5 执行 `go build ./...`、`go vet ./...`、`git diff --check`、`gofmt -l` 与 `go test -run '^$' ./...` 编译链接验证；未运行普通测试套件或 fuzz campaign；专项基准按 §5 使用 `-run '^$' -bench ... -benchmem -count=5` 默认 `-benchtime=1s` 顺序执行，与基线 `ffa0437` 计时规则完全一致）。
- **结论边界**：
  - 在接近 `core.MaxJSONTreeNodes = 5000` 的固定合成响应（**4,986 节点**，未截断，深度 0..5，73,372 B）上，桌面 JSON 响应树**共享派生热路径**（同一树、同一查询、同一折叠状态）达到 **1,698×–10,176×** 加速（相对 `ffa0437` 基线）与 **0 B/op、0 allocs/op**（相对同树未缓存路径亦达到 **1,249×–10,180×**）。
  - **非热路径**（换查询、单点折叠、全折/全展、换响应冷解析）达到 **1.51×–3.88×** 加速（其中换查询在恢复标准库线性匹配后仍由单帧双调用去重保持 **1.99× / 2.11×** 加速与分配减半；冷解析保持 **3.88×** 加速与 **-67.8%** 分配）。
  - **无头真实 UI 完整单帧**（`a.responseView` 查找打开、28 可见过滤行）达到 **4.53×** 加速（784.7 µs → 173.3 µs）与 **-95.7%** 分配削减（2,668 → 116 allocs/op）。
  - **绝不声称整个桌面应用快 100 倍**：整帧渲染（尤其是 4,986 行全展开时的 MyGo widget 布局与绘制）、网络 I/O 与非树视图不在本切片 100× 范围内，见第 7 节剩余成本分析。

## 2. 改动文件与源码定位（当前修订版）

| 文件 | 变更内容 | 关键源码位置 |
| --- | --- | --- |
| `internal/desktop/network_ui.go` | 仅扩展 `tabNetworkState` 中响应树缓存必需字段（`builtResp` 弱引用、`hasBuiltTree`、`flatValid`、`flatRawQuery`、`flatNormQuery`、`flatRows`、`flatMatchCount`、`flatCapped`），无冗余版本/常量字段，沿用现有 `weak.Pointer[Tab]` + `runtime.AddCleanup` | `tabNetworkState` (`L444-L460`)、`tabNetByWeak` (`L468`)、`tabNetStateFor` (`L553-L573`) |
| `internal/desktop/response_view.go` | 新增唯一共享缓存入口 `flattenedJSONTreeFor`；将 `responseFindBar` 与 `responseJSONTreeView` 两个真实调用点接入该入口；所有树/折叠写入口统一经 `invalidateJSONTreeFlat` / `resetJSONTree` / `expandAllJSONTree` / `collapseAllJSONTree` / `setJSONTreeCollapsed` 清除失效状态；错误/空/非树分支通过 `clearStaleJSONTreeFor` 及时释放旧节点 | `responseView` (`L185`)、`responseFindBar` (`L366`, `L402`)、`responseBodyArea` (`L625-L657`)、`invalidateJSONTreeFlat` (`L694`)、`resetJSONTree` (`L706`)、`expandAllJSONTree` (`L728`)、`collapseAllJSONTree` (`L736`)、`setJSONTreeCollapsed` (`L748`)、`clearStaleJSONTreeFor` (`L773`)、`ensureJSONTreeFor` (`L790`)、`flattenedJSONTreeFor` (`L819`)、`responseJSONTreeView` (`L851`, `L853`, `L875`)、`collapseAllContainers` (`L938`) |
| `internal/core/network_json.go` | 保留 `ParseJSONTree` / `FlattenJSONTree` 公开签名与全部语义（含 nil、错误、capped、重复对象键按 `n.Path` 语义、顺序/深度、自动展开与折叠）：`formatSubtreeJSON` 改为自底向上复用子节点已格式化的 JSON 并预估 Builder 容量 + 纯 ASCII 引号快速路径；`FlattenJSONTree` 保留空查询无折叠单次预分配快路径、合并 `matchedPaths`/`ancestorVisible` 为单一 `vis map[string]int` 与 `isCollapsed` 提前短路；查询匹配使用标准库 `strings.Contains(strings.ToLower(...), q)`，消除手写 O(n·m) 最坏路径 | `ParseJSONTree` (`L62`)、`isPlainJSONASCII`/`marshalJSONString`/`writeJSONString` (`L292-L324`)、`formatSubtreeJSON` (`L336-L384`)、`FlattenJSONTree` (`L392-L427`)、`matchJSONNode` (`L474-L478`)、`scanJSONMatches` (`L480-L516`)、`appendFilteredJSONRows` (`L518-L553`) |
| `internal/desktop/response_json_tree_perf_test.go` | 4,986 节点固定合成 fixture、8 组桌面基准（含 `Uncached`/`Cached` 成对子基准与真实无头 `a.responseView` 单帧基准，计时前逐行校验输出等价并用包级 sink 防编译器消除）及失效/等价单元测试 `TestResponseJSONTreeCacheEquivalenceAndInvalidation` | 新增 |
| `internal/core/network_json_bench_test.go` | 同结构 4,986 节点 Core 侧 `ParseJSONTree` 与 6 组 `FlattenJSONTree` 基准 | 新增 |

## 3. 生命周期、所有权与失效核对（源码审计）

1. **Tab 移除与无强引用**：`ps.removeTab(tab)`（`internal/desktop/tab_actions.go:48-89`）从 `ps.tabs` 移除后，`tabNetByWeak`（`internal/desktop/network_ui.go:468, 553-573`）仅持有 `weak.Pointer[Tab]` 并通过 `runtime.AddCleanup` 回收条目。`tabNetworkState.builtResp` 亦为 `weak.Pointer[core.ExecResult]`，不强引用 `Tab`、`App`、`projectState` 或已被替换的 `ExecResult`。
2. **Response 生命周期与 Reset / Replacement**：
   - 正常发送完成：`internal/desktop/app.go:415-417` 与 `finishStreamSend` (`L474-L476`) 在 `win.Update`（UI 线程）替换 `tab.Resp` 并 `tab.respVersion++`。
   - SSE 流增量刷新：`internal/desktop/sse_stream.go:201-214, 243-263` 在 UI 线程更新 `tab.Resp.Body` 并 `tab.respVersion++`。
   - 发送失败/取消：`internal/desktop/app.go:404-405` 设置 `tab.Resp = nil; tab.RespErr = ...`（不递增 `respVersion`）；测试/调用也可能替换 `tab.Resp` 指针而不递增 `respVersion`。
   - `ensureJSONTreeFor`（`response_view.go:790`）同时校验 `ts.hasBuiltTree && ts.builtRespVer == tab.respVersion && ts.builtResp.Value() == tab.Resp`，且 `tab == nil || tab.Resp == nil` 立即 `resetJSONTree()`；`responseView` 与 `responseBodyArea` 在错误/空/二进制/超阈值/非 JSON/非 Body 分支调用 `clearStaleJSONTreeFor(tab)`（`L773`），避免在离开树视图或换响应后滞留旧节点，同时在同一 JSON 响应下切换 Pretty/Raw/Tree 保持缓存温热。
3. **输入所有权与精简失效**：
   - `ts.collapsedPaths` 为 `desktop` 包私有字段，所有响应树及折叠写操作在 UI 线程串行收敛于 `resetJSONTree`、`expandAllJSONTree`、`collapseAllJSONTree`、`setJSONTreeCollapsed`，任一实际状态改变均统一调用 `invalidateJSONTreeFlat()` 清除 `flatValid` 与 `flatRows`（不再维护冗余的版本计数器或常量字段）。
   - 查询按 Go `string` 值比较：热命中先判断 `ts.flatValid && query == ts.flatRawQuery`（0 alloc）；不一致时按 `strings.ToLower(strings.TrimSpace(query))` 比较 `flatNormQuery`（与 `core.FlattenJSONTree` 语义一致），查询变化或清空即精确失效重建。
   - 无效 JSON：`ParseJSONTree` 返回 `root == nil, err != nil` 时记录 `hasBuiltTree = true` 与 `jsonTreeErr`，`flattenedJSONTreeFor` 返回 `(ts, nil, 0, false)`，`responseJSONTreeView` 按原逻辑回退到 `editor.View`，后续帧不再重复解析无效 JSON。
4. **UI 线程**：所有 `responseView` / `responseFindBar` / `responseJSONTreeView` / `tab.Resp` 写入均在 UI 线程（`a.View` 与 `win.Update`）执行；跨路径唯一触及 `tabNetworkState` 的 `buildExecuteOptionsForTab` 仅通过受 `tabNetMu` 保护的 `tabNetStateFor` 读取 `policyConfirmed`。

## 4. 当前修订版实测基准结果（第 2 轮，与基线同计时方式）

- **合成 Fixture**：311 条嵌套订单对象数组 + 元信息，共 **4,986 节点**（99.7% `core.MaxJSONTreeNodes`，未截断，含 1,247 容器节点、深度 0..5、混合大小写字符串/数字/布尔/null）；桌面变体 `"a"`/`"b"` 为 **73,372 B**，Core 变体 `"core"` 为 **74,308 B**。
- **统计口径**：同一机器、同一 Go 1.27.4 工具链、顺序单跑无并发争用，全部使用相同命令参数（`-benchmem -count=5`，默认 `-benchtime=1s`），取 5 次运行的**中位数**。
  - **基线（`ffa0437`）**：在修改任何生产源码前，于基线 `ffa0437` 运行相同 fixture 与相同调用边界测得（`-benchtime=1s -count=5`）。
  - **同树未缓存（`Uncached`）**：在当前修订版中直接调用 `ensureJSONTreeFor` + `core.FlattenJSONTree`（包含当前 Core 优化、不含桌面扁平缓存），隔离桌面缓存自身收益。
  - **当前修订版（`Cached` / 最终代码）**：调用生产真实入口 `a.flattenedJSONTreeFor(tab)`（及 `BenchmarkResponseJSONTreeUIFrameFindActive` 调用完整 `a.responseView`）。

### 4.1 桌面入口基准（`./internal/desktop`）

命令：`go test -run '^$' -bench '^BenchmarkResponseJSONTree' -benchmem -count=5 ./internal/desktop`（退出码 `0`）

| 场景（4,986 节点，73,372 B） | 实测范围与输出 | 基线 `ffa0437` 中位数 (ns/op · B/op · allocs) | 同树 `Uncached` 中位数 | 当前修订 `Cached` 中位数 | 相对 `ffa0437` 倍率 | 相对 `Uncached` 倍率 |
| --- | --- | --- | --- | --- | --- | --- |
| `HotFrameFindAndTree` | 热路径：单帧 `responseFindBar` + `responseJSONTreeView`（2 次调用，查询 `"NeedleToken"`，28 行 / 13 命中） | 501,555 ns · 64,928 B · 2,552 | 501,786 ns · 62,144 B · 2,536 | **49.29 ns · 0 B · 0** | **10,175.6×** | **10,180.3×** |
| `HotTreeOnlyEmptyQuery` | 热路径：查找栏关闭、单帧 `responseJSONTreeView`（1 次调用，空查询，4,986 行） | 46,385 ns · 509,928 B · 16 | 30,516 ns · 122,880 B · 1 | **24.44 ns · 0 B · 0** | **1,897.9×** | **1,248.6×** |
| `HotTreeOnlyCollapsed` | 热路径：半折叠 156/311 项（1 次调用，空查询，2,646 行） | 39,808 ns · 239,592 B · 14 | 39,913 ns · 248,624 B · 12 | **23.45 ns · 0 B · 0** | **1,697.6×** | **1,702.1×** |
| `QueryChangeFrame` | 变查询：每帧切换 `"NeedleToken"` ↔ `"us-west-7"`（2 次调用：首调 miss + 次调 hit） | 515,317 ns · 78,864 B · 2,561 | 544,179 ns · 69,037 B · 2,538 | **258,513 ns · 34,520 B · 1,269** | **1.99×** | **2.11×** |
| `CollapseToggleFrame` | 折叠更新：每帧切换 `$.items[0]` 折叠态（1 次调用，空查询，4,986 ↔ 4,971 行） | 86,105 ns · 509,928 B · 16 | 48,497 ns · 320,928 B · 7 | **48,895 ns · 320,898 B · 7** | **1.76×** | **0.99×** |
| `CollapseAllExpandAllFrame` | 折叠更新：每帧交替 Collapse All / Expand All（1 次调用，6 ↔ 4,986 行） | 39,705 ns · 255,137 B · 10 | 27,878 ns · 61,512 B · 1 | **26,302 ns · 61,512 B · 1** | **1.51×** | **1.06×** |
| `ColdResponseReplaceFrame` | 冷路径：每帧替换 `tab.Resp` + `respVersion++`（`ParseJSONTree` + `FlattenJSONTree`） | 2,707,151 ns · 4,236,680 B · 102,475 | 696,029 ns · 1,427,418 B · 32,967 | **698,524 ns · 1,427,418 B · 32,967** | **3.88×** | **1.00×** |
| `UIFrameFindActive` | 无头 UI 完整单帧：`ui.NewTester` 完整绘制 `a.responseView`（1200×820，查找打开 `"NeedleToken"`，28 可见行） | 784,709 ns · 68,671 B · 2,668 | — | **173,276 ns · 3,736 B · 116** | **4.53×** | — |

### 4.2 Core 微基准（`./internal/core`）

命令：`go test -run '^$' -bench '^BenchmarkCoreJSONTree' -benchmem -count=5 ./internal/core`（退出码 `0`）

| 基准（4,986 节点，74,308 B） | 输出 | 基线 `ffa0437` 中位数 (ns/op · B/op · allocs) | 当前修订 中位数 (ns/op · B/op · allocs) | 倍率 |
| --- | --- | --- | --- | --- |
| `BenchmarkCoreJSONTreeParse5k` | 4,986 节点完整树 | 2,867,768 ns · 3,739,795 B · 102,470 | **734,373 ns · 1,323,873 B · 32,967** | **3.91×** |
| `BenchmarkCoreJSONTreeFlattenEmptyQuery5k` | 4,986 行 | 81,724 ns · 509,928 B · 16 | **30,626 ns · 122,880 B · 1** | **2.67×** |
| `BenchmarkCoreJSONTreeFlattenQuerySelective5k` | 28 行 / 13 命中 | 249,916 ns · 32,464 B · 1,276 | **235,870 ns · 31,072 B · 1,268** | **1.06×** |
| `BenchmarkCoreJSONTreeFlattenQueryBroad5k` | 314 行 / 156 命中 | 306,344 ns · 84,808 B · 1,295 | **272,810 ns · 64,024 B · 1,276** | **1.12×** |
| `BenchmarkCoreJSONTreeFlattenQueryNoMatch5k` | 0 行 / 0 命中 | 235,335 ns · 28,968 B · 1,261 | **226,323 ns · 28,968 B · 1,261** | **1.04×** |
| `BenchmarkCoreJSONTreeFlattenCollapsedPartial5k` | 2,646 行 | 60,066 ns · 239,592 B · 14 | **52,443 ns · 248,624 B · 12** | **1.15×** |
| `BenchmarkCoreJSONTreeFlattenCollapsedAll5k` | 6 行 | 162.7 ns · 360 B · 4 | **83.87 ns · 144 B · 1** | **1.94×** |

## 5. 历史证据保留（首轮提交 `5b5c654`，已退回并修订，不与第 2 轮混用）

首轮提交 `5b5c654` 曾引入手写 `containsLowerASCII`（现已回退）与冗余缓存版本字段（现已删除），以下仅作为历史对比证据保留，不代表当前代码行为（同机同 `-benchtime=1s -count=5` 中位数）：

- Core 查询（含已回退的 `containsLowerASCII`）：`FlattenQuerySelective5k` 102,965 ns (7 allocs)、`FlattenQueryBroad5k` 150,042 ns (15 allocs)、`FlattenQueryNoMatch5k` 77,606 ns (0 allocs)。因 `containsLowerASCII` 存在 O(n·m) 最坏复杂度且无查询长度闸门，第 2 轮已回退至标准库线性匹配；`QueryChangeFrame/Cached` 相应由 116,929 ns 回归至 258,513 ns（仍较 `ffa0437` 基线 515,317 ns 快 1.99×）。
- 热路径与无头单帧在两轮间基本一致：`HotFrameFindAndTree/Cached` 47.86 ns → 49.29 ns、`HotTreeOnlyEmptyQuery/Cached` 22.95 ns → 24.44 ns、`UIFrameFindActive` 173,884 ns → 173,276 ns。

## 6. 构建级验收命令与结果（当前修订版）

| 命令 | 退出码 | 结果摘要 |
| --- | --- | --- |
| `gofmt -l internal/core/network_json.go internal/core/network_json_bench_test.go internal/desktop/network_ui.go internal/desktop/response_view.go internal/desktop/response_json_tree_perf_test.go` | `0` | 无输出（全部符合 `gofmt`） |
| `git diff --check` | `0` | 无空白或冲突标记错误 |
| `go build ./...` | `0` | 全仓编译通过 |
| `go vet ./...` | `0` | 全仓静态检查通过 |
| `go test -run '^$' ./...` | `0` | 全仓测试包编译并链接通过，0 个普通测试被选中运行 |
| `go test -run '^$' -bench '^BenchmarkCoreJSONTree' -benchmem -count=5 ./internal/core` | `0` | 7 组 Core 基准 ×5 轮（`-benchtime=1s`）通过 |
| `go test -run '^$' -bench '^BenchmarkResponseJSONTree' -benchmem -count=5 ./internal/desktop` | `0` | 8 组（15 项含子基准）桌面基准 ×5 轮（`-benchtime=1s`）通过 |

### 未执行与待验证项

- **普通单元测试与回归套件未执行**（遵循 SPEC §5 本轮构建级 YOLO 约束）：包括 `TestResponseJSONTreeCacheEquivalenceAndInvalidation`、既有 `internal/core/network_test.go`、`internal/desktop/response_view_test.go`、`internal/desktop/response_json_tree_fix04_test.go`、`internal/doccheck` 及 `-race` 套件，均需在后续集成/测试阶段运行。
- **真实窗口交互验收未执行**：真实窗口滚屏、快捷键、复制按钮、高 DPI 及真实用户响应切换未做人工实机验收。

## 7. 剩余时间成本与下一优化切片

1. **展开态全量 Widget 渲染（最大剩余 UI 瓶颈）**：`responseJSONTreeView` (`internal/desktop/response_view.go:875`) 当前对 `rows` 全量逐行创建 `ui.Row` / `ui.ButtonBase` / 多个 `ui.Text` / 两个 `ui.Button`。即使派生耗时降至 ~24 ns，全展开 4,986 行仍会每帧构造数万个 MyGo UI 节点。**下一优化切片**：基于 `rows` 固定行高实现视口虚拟滚动（仅渲染可见窗口 ± overscan 行），将展开态整帧时间与节点数从 O(N) 降为 O(visible rows)。
2. **冷路径 JSON 解析分配（~734 µs / 32,967 allocs）**：`ParseJSONTree` (`internal/core/network_json.go:73`) 使用 `encoding/json.NewDecoder.Token()` 每次将 token 装箱为 `any`，且预先为每个容器 eager 构造完整 `RawValue` 字符串（仅点击 `Copy Value` 时才使用）。**下一优化切片**：手写单遍字节扫描器解析 JSON 树节点（消除 `json.Token` 接口装箱）并将容器 `RawValue` 改为按需或记录源码字节区间 `[start, end)`（前提是核对 `RawValue` 公开字段契约）。
3. **查询变更扫描成本（~236–273 µs / 1,268 allocs）**：回退标准库 `strings.Contains(strings.ToLower(...), q)` 后，每次按键更换查询仍需对含大写字符的节点调用 `strings.ToLower` 分配新串并扫描全部 4,986 节点。**下一优化切片**：若高频实时搜索成为瓶颈，应在保持 O(n+m) 线性子串匹配（如复用每棵树的预小写化索引缓冲 + `strings.Contains`，或输入防抖 + 前缀收窄过滤）的前提下优化，绝不用手写 O(n·m) 逐起点循环替代标准库匹配。
4. **热命中微开销（~24 ns/call）**：当前热路径几乎全部耗时来自 `tabNetStateFor` (`internal/desktop/network_ui.go:553`) 的 `tabNetMu.Lock/Unlock` + `weak.Make(tab)` 哈希查询，已远低于帧预算，无需引入破坏弱引用生命周期的全局表。
