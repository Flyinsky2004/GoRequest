# GR52-P · JSON 响应树性能交付报告

## 1. 任务概况与验证口径

- **共同基线**：`ffa0437bb051a858a0a71a58566e112c8298607c`（分支 `agy/gorequest-perf-1212`）
- **平台与工具链**：`go version go1.27.4 darwin/arm64` · `Darwin 27.2.0 arm64` · `Apple M4`
- **构建级验收状态**：**构建级通过，测试未跑**（严格按 SPEC §5 执行 `go build ./...`、`go vet ./...`、`git diff --check`、`gofmt -l` 与 `go test -run '^$' ./...` 编译链接验证；未运行普通测试套件或 fuzz campaign；专项基准按 §5 使用 `-run '^$' -bench ... -benchmem -count=5` 单独执行）。
- **结论边界**：
  - 在接近 `core.MaxJSONTreeNodes = 5000` 的固定合成响应（**4,986 节点**，未截断，深度 0..5，73,372 B）上，桌面 JSON 响应树**共享派生热路径**（同一树、同一查询、同一折叠状态）达到 **1,725×–10,480×** 加速（相对 `ffa0437` 基线）与 **0 B/op、0 allocs/op**（相对同树未缓存路径亦达到 **1,091×–4,524×**）。
  - **非热路径**（换查询、单点折叠、全折/全展、换响应冷解析）达到 **1.57×–4.41×** 加速与 **-37% 至 -99.7%** 分配削减。
  - **无头真实 UI 单帧**（`a.responseView` 查找打开、28 可见过滤行）达到 **4.51×** 加速（784.7 µs → 173.9 µs）与 **-95.7%** 分配削减（2,668 → 116 allocs/op）。
  - **绝不声称整个桌面应用快 100 倍**：整帧渲染（尤其是 4,986 行全展开时的 MyGo widget 布局与绘制）、网络 I/O 与非树视图不在本切片 100× 范围内，见第 6 节剩余成本分析。

## 2. 改动文件与源码定位

| 文件 | 变更内容 | 关键源码位置 |
| --- | --- | --- |
| `internal/desktop/network_ui.go` | 仅扩展 `tabNetworkState` 中响应树缓存/版本字段（沿用现有 `weak.Pointer[Tab]` + `runtime.AddCleanup`，无新增全局强引用表） | `tabNetworkState` (`L444-L465`)、`tabNetByWeak` (`L473`)、`tabNetStateFor` (`L558-L578`) |
| `internal/desktop/response_view.go` | 新增唯一共享缓存入口 `flattenedJSONTreeFor`；将 `responseFindBar` 与 `responseJSONTreeView` 两个真实调用点接入该入口；通过 `resetJSONTree` / `expandAllJSONTree` / `collapseAllJSONTree` / `setJSONTreeCollapsed` 精确递增版本号与失效缓存；在错误/空响应/非树分支通过 `clearStaleJSONTreeFor` 及时释放旧节点 | `responseView` (`L185`, `L281`, `L288`, `L301-L307`)、`responseFindBar` (`L366`, `L402`)、`responseBodyArea` (`L625-L657`)、`resetJSONTree` (`L694`)、`expandAllJSONTree` (`L726`)、`collapseAllJSONTree` (`L735`)、`setJSONTreeCollapsed` (`L748`)、`clearStaleJSONTreeFor` (`L775`)、`ensureJSONTreeFor` (`L792`)、`flattenedJSONTreeFor` (`L822`)、`responseJSONTreeView` (`L865`, `L867`, `L876`, `L879`, `L889`, `L922`)、`collapseAllContainers` (`L952`) |
| `internal/core/network_json.go` | 保留 `ParseJSONTree` / `FlattenJSONTree` 公开签名与全部语义（含 nil、错误、capped、重复对象键按 `n.Path` 语义、顺序/深度、自动展开与折叠）：`formatSubtreeJSON` 改为自底向上复用子节点已格式化的 JSON 并预估 Builder 容量 + 纯 ASCII 引号快速路径；`FlattenJSONTree` 增加空查询无折叠单次预分配快路径、合并 `matchedPaths`/`ancestorVisible` 为单一 `vis map[string]int`、以及零分配 ASCII 大小写无关子串匹配（遇非 ASCII 回退 `strings.ToLower` 保证 `U+212A` 等 Unicode 映射等价） | `ParseJSONTree` (`L62`)、`isPlainJSONASCII`/`marshalJSONString`/`writeJSONString` (`L292-L324`)、`formatSubtreeJSON` (`L336-L384`)、`FlattenJSONTree` (`L392-L429`)、`containsLowerASCII` (`L488-L539`)、`scanJSONMatches` (`L553-L590`)、`appendFilteredJSONRows` (`L592-L627`) |
| `internal/desktop/response_json_tree_perf_test.go` | 新增 4,986 节点固定合成 fixture、8 组桌面基准（含 `Uncached`/`Cached` 成对子基准与真实无头 `a.responseView` 单帧基准，计时前逐行校验输出等价并用包级 sink 防编译器消除）及失效/等价单元测试 `TestResponseJSONTreeCacheEquivalenceAndInvalidation` | 新建 |
| `internal/core/network_json_bench_test.go` | 新增同结构 4,986 节点 Core 侧 `ParseJSONTree` 与 6 组 `FlattenJSONTree` 基准 | 新建 |

## 3. 生命周期、所有权与失效核对（源码审计）

1. **Tab 移除与无强引用**：`ps.removeTab(tab)`（`internal/desktop/tab_actions.go:48-89`）从 `ps.tabs` 移除后，`tabNetByWeak`（`internal/desktop/network_ui.go:473, 558-578`）仅持有 `weak.Pointer[Tab]` 并通过 `runtime.AddCleanup` 回收条目。`tabNetworkState` 新增的 `builtResp` 亦为 `weak.Pointer[core.ExecResult]`，不强引用 `Tab`、`App`、`projectState` 或已被替换的 `ExecResult`。
2. **Response 生命周期与 Reset / Replacement**：
   - 正常发送完成：`internal/desktop/app.go:415-417` 与 `finishStreamSend` (`L474-L476`) 在 `win.Update`（UI 线程）替换 `tab.Resp` 并 `tab.respVersion++`。
   - SSE 流增量刷新：`internal/desktop/sse_stream.go:201-214, 243-263` 在 UI 线程更新 `tab.Resp.Body` 并 `tab.respVersion++`。
   - 发送失败/取消：`internal/desktop/app.go:404-405` 设置 `tab.Resp = nil; tab.RespErr = ...`（**注意该路径不递增 `respVersion`**）；某些调用/测试也可能替换 `tab.Resp` 指针而不递增 `respVersion`。
   - `ensureJSONTreeFor`（`response_view.go:792`）同时校验 `ts.hasBuiltTree && ts.builtRespVer == tab.respVersion && ts.builtResp.Value() == tab.Resp`，且 `tab == nil || tab.Resp == nil` 立即 `resetJSONTree()`；`responseView` 与 `responseBodyArea` 在错误/空/二进制/超阈值/非 JSON/非 Body 分支调用 `clearStaleJSONTreeFor(tab)`（`L775`），避免在离开树视图或换响应后滞留 5,000 个旧节点，同时在同一 JSON 响应下切换 Pretty/Raw/Tree 保持缓存温热。
3. **输入所有权与精确失效**：
   - `ts.collapsedPaths` 为 `desktop` 包私有字段，所有写操作收敛于 `resetJSONTree`、`expandAllJSONTree`、`collapseAllJSONTree`、`setJSONTreeCollapsed`，每次实际状态变化均递增单调 `collapseVersion` 并清除 `flatValid`；不存在借外部可变 map 指针、不安全字符串指针或高成本哈希的假命中。
   - 查询按 Go `string` 值比较：热命中先比较原始 `query == ts.flatRawQuery`（0 alloc）；不一致时按 `strings.ToLower(strings.TrimSpace(query))` 比较 `flatNormQuery`（使空白-only 与空串、大小写变更语义完全对齐 `core.FlattenJSONTree`），查询内容变化或清空即精确失效重建。
   - 无效 JSON：`ParseJSONTree` 返回 `root == nil, err != nil` 时记录 `hasBuiltTree = true` 与 `jsonTreeErr`，`flattenedJSONTreeFor` 返回 `(ts, nil, 0, false)`，`responseJSONTreeView` 按原逻辑回退到 `editor.View`，且后续帧不再重复解析无效 JSON。
4. **UI 线程**：所有 `responseView` / `responseFindBar` / `responseJSONTreeView` / `tab.Resp` 写入均在 UI 线程（`a.View` 与 `win.Update`）执行；跨路径唯一触及 `tabNetworkState` 的 `buildExecuteOptionsForTab` 仅通过受 `tabNetMu` 保护的 `tabNetStateFor` 读取 `policyConfirmed`。

## 4. 固定工作负载与实测基准结果

- **合成 Fixture**：311 条嵌套订单对象数组 + 元信息，共 **4,986 节点**（99.7% `core.MaxJSONTreeNodes`，未截断，含 1,247 容器节点、深度 0..5、混合大小写字符串/数字/布尔/null）；桌面变体 `"a"`/`"b"` 为 **73,372 B**，Core 变体 `"core"` 为 **74,308 B**。
- **统计口径**：同一机器、同一 Go 1.27.4 工具链、顺序单跑无并发争用，每项 `-benchmem -count=5` 取 5 次运行的**中位数**。
  - **基线（`ffa0437`）**：在修改任何生产源码前，于基线 `ffa0437` 运行相同 fixture 与相同调用边界测得。
  - **同树未缓存（`Uncached`）**：在最终提交中直接调用 `ensureJSONTreeFor` + `core.FlattenJSONTree`（包含 Core 优化、不含桌面扁平缓存），用于隔离桌面缓存自身收益。
  - **候选（`Cached` / 最终代码）**：调用生产真实入口 `a.flattenedJSONTreeFor(tab)`（及 `BenchmarkResponseJSONTreeUIFrameFindActive` 调用完整 `a.responseView`）。

### 4.1 桌面入口基准（`./internal/desktop`）

命令：`go test -run '^$' -bench '^BenchmarkResponseJSONTree' -benchmem -count=5 ./internal/desktop`（退出码 `0`）

| 场景（4,986 节点，73,372 B） | 实测范围与输出 | 基线 `ffa0437` 中位数 (ns/op · B/op · allocs) | 同树 `Uncached` 中位数 | 候选 `Cached` 中位数 | 相对 `ffa0437` 倍率 | 相对 `Uncached` 倍率 |
| --- | --- | --- | --- | --- | --- | --- |
| `HotFrameFindAndTree` | 热路径：单帧 `responseFindBar` + `responseJSONTreeView`（2 次调用，查询 `"NeedleToken"`，28 行 / 13 命中） | 501,555 ns · 64,928 B · 2,552 | 216,542 ns · 4,208 B · 14 | **47.86 ns · 0 B · 0** | **10,479.6×** | **4,524.5×** |
| `HotTreeOnlyEmptyQuery` | 热路径：查找栏关闭、单帧 `responseJSONTreeView`（1 次调用，空查询，4,986 行） | 46,385 ns · 509,928 B · 16 | 25,036 ns · 122,880 B · 1 | **22.95 ns · 0 B · 0** | **2,021.1×** | **1,090.9×** |
| `HotTreeOnlyCollapsed` | 热路径：半折叠 156/311 项（1 次调用，空查询，2,646 行） | 39,808 ns · 239,592 B · 14 | 36,615 ns · 248,624 B · 12 | **23.08 ns · 0 B · 0** | **1,724.8×** | **1,586.4×** |
| `QueryChangeFrame` | 变查询：每帧切换 `"NeedleToken"` ↔ `"us-west-7"`（2 次调用：首调 miss + 次调 hit） | 515,317 ns · 78,864 B · 2,561 | 238,833 ns · 11,104 B · 17 | **116,929 ns · 5,552 B · 8** | **4.41×** | **2.04×** |
| `CollapseToggleFrame` | 折叠更新：每帧切换 `$.items[0]` 折叠态（1 次调用，空查询，4,986 ↔ 4,971 行） | 86,105 ns · 509,928 B · 16 | 47,360 ns · 320,920 B · 7 | **46,931 ns · 320,899 B · 7** | **1.83×** | **1.01×** |
| `CollapseAllExpandAllFrame` | 折叠更新：每帧交替 Collapse All / Expand All（1 次调用，6 ↔ 4,986 行） | 39,705 ns · 255,137 B · 10 | 25,186 ns · 61,512 B · 1 | **25,277 ns · 61,510 B · 1** | **1.57×** | **1.00×** |
| `ColdResponseReplaceFrame` | 冷路径：每帧替换 `tab.Resp` + `respVersion++`（`ParseJSONTree` + `FlattenJSONTree`） | 2,707,151 ns · 4,236,680 B · 102,475 | 694,220 ns · 1,427,418 B · 32,967 | **737,094 ns · 1,427,418 B · 32,967** | **3.67×** | **0.94×** |
| `UIFrameFindActive` | 无头 UI 单帧：`ui.NewTester` 完整绘制 `a.responseView`（1200×820，查找打开 `"NeedleToken"`，28 可见行） | 784,709 ns · 68,671 B · 2,668 | — | **173,884 ns · 3,736 B · 116** | **4.51×** | — |

> 注：`ColdResponseReplaceFrame/Cached` 相对 `Uncached` 的 ~6% 波动属于 `b.N≈1700` 下的 GC 抖动（B/op 与 allocs/op 均为精确相等的 1,427,418 B / 32,967 allocs；前一次连续运行中 Cached 为 700,695 ns vs Uncached 697,778 ns，差异 <0.5%）。

### 4.2 Core 微基准（`./internal/core`）

命令：`go test -run '^$' -bench '^BenchmarkCoreJSONTree' -benchmem -count=5 ./internal/core`（退出码 `0`）

| 基准（4,986 节点，74,308 B） | 输出 | 基线 `ffa0437` 中位数 (ns/op · B/op · allocs) | 候选 中位数 (ns/op · B/op · allocs) | 倍率 |
| --- | --- | --- | --- | --- |
| `BenchmarkCoreJSONTreeParse5k` | 4,986 节点完整树 | 2,867,768 ns · 3,739,795 B · 102,470 | **733,212 ns · 1,323,874 B · 32,967** | **3.91×** |
| `BenchmarkCoreJSONTreeFlattenEmptyQuery5k` | 4,986 行 | 81,724 ns · 509,928 B · 16 | **30,031 ns · 122,880 B · 1** | **2.72×** |
| `BenchmarkCoreJSONTreeFlattenQuerySelective5k` | 28 行 / 13 命中 | 249,916 ns · 32,464 B · 1,276 | **102,965 ns · 2,104 B · 7** | **2.43×** |
| `BenchmarkCoreJSONTreeFlattenQueryBroad5k` | 314 行 / 156 命中 | 306,344 ns · 84,808 B · 1,295 | **150,042 ns · 35,056 B · 15** | **2.04×** |
| `BenchmarkCoreJSONTreeFlattenQueryNoMatch5k` | 0 行 / 0 命中 | 235,335 ns · 28,968 B · 1,261 | **77,606 ns · 0 B · 0** | **3.03×** |
| `BenchmarkCoreJSONTreeFlattenCollapsedPartial5k` | 2,646 行 | 60,066 ns · 239,592 B · 14 | **49,288 ns · 248,624 B · 12** | **1.22×** |
| `BenchmarkCoreJSONTreeFlattenCollapsedAll5k` | 6 行 | 162.7 ns · 360 B · 4 | **78.15 ns · 144 B · 1** | **2.08×** |

## 5. 构建级验收命令与结果

| 命令 | 退出码 | 结果摘要 |
| --- | --- | --- |
| `gofmt -l internal/core/network_json.go internal/core/network_json_bench_test.go internal/desktop/network_ui.go internal/desktop/response_view.go internal/desktop/response_json_tree_perf_test.go` | `0` | 无输出（全部符合 `gofmt`） |
| `git diff --check` | `0` | 无空白或冲突标记错误 |
| `go build ./...` | `0` | 全仓编译通过 |
| `go vet ./...` | `0` | 全仓静态检查通过 |
| `go test -run '^$' ./...` | `0` | 全仓测试包编译并链接通过，0 个普通测试被选中运行 |
| `go test -run '^$' -bench '^BenchmarkCoreJSONTree' -benchmem -count=5 ./internal/core` | `0` | 7 组 Core 基准 ×5 轮通过 |
| `go test -run '^$' -bench '^BenchmarkResponseJSONTree' -benchmem -count=5 ./internal/desktop` | `0` | 8 组（15 项含子基准）桌面基准 ×5 轮通过 |

### 未执行与待验证项

- **普通单元测试与回归套件未执行**（遵循 SPEC §5 本轮构建级 YOLO 约束）：包括 `TestResponseJSONTreeCacheEquivalenceAndInvalidation`、既有 `internal/core/network_test.go`、`internal/desktop/response_view_test.go`、`internal/desktop/response_json_tree_fix04_test.go`、`internal/doccheck` 及 `-race` 套件，均需在后续集成/测试阶段运行。
- **真实窗口交互验收未执行**：真实窗口滚屏、快捷键、复制按钮、高 DPI 及真实用户响应切换未做人工实机验收。

## 6. 剩余时间成本与下一优化切片

1. **展开态全量 Widget 渲染（最大剩余 UI 瓶颈）**：`responseJSONTreeView` (`internal/desktop/response_view.go:889`) 当前对 `rows` 全量逐行创建 `ui.Row` / `ui.ButtonBase` / 多个 `ui.Text` / 两个 `ui.Button`。即使派生耗时降至 23 ns，全展开 4,986 行仍会每帧构造数万个 MyGo UI 节点。**下一优化切片**：基于 `rows` 固定行高实现视口虚拟滚动（仅渲染可见窗口 ± overscan 行），将展开态整帧时间与节点数从 O(N) 降为 O(visible rows)。
2. **冷路径 JSON 解析分配（~733 µs / 32,967 allocs）**：`ParseJSONTree` (`internal/core/network_json.go:73`) 使用 `encoding/json.NewDecoder.Token()` 每次将 token 装箱为 `any`，且预先为每个容器 eager 构造完整 `RawValue` 字符串（仅点击 `Copy Value` 时才使用）。**下一优化切片**：手写单遍字节扫描器解析 JSON 树节点（消除 `json.Token` 接口装箱）并将容器 `RawValue` 改为按需或记录源码字节区间 `[start, end)`（前提是核对 `RawValue` 公开字段契约）。
3. **查询变更扫描成本（~103–150 µs）**：每次按键更换查询仍需 O(N) 扫描全部 4,986 节点的 Key/Value/Path，以及 `vis map[string]int` 哈希写入。**下一优化切片**：在确认查询高频打字场景有收益时，可对单响应树缓存扁平前序数组（含连续节点索引与无重复键快速标记），或在输入防抖/增量前缀收窄查询（新查询包含旧查询时仅扫旧命中集）上继续削减单次击键延迟。
4. **热命中微开销（~23 ns/call）**：当前热路径几乎全部耗时来自 `tabNetStateFor` (`internal/desktop/network_ui.go:558`) 的 `tabNetMu.Lock/Unlock` + `weak.Make(tab)` 哈希查询，已远低于帧预算，无需引入破坏弱引用生命周期的全局表。
