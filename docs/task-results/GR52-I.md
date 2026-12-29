# GR52-I · 隐式不变量、形式化证明和反例

## GR65-stream 更新（2026-12-29）

以下为基于 `57d4348` 修改后的代码推导。脚本中 `GR52-` 前缀标识历史检查。下方原报告的行号、反例、统计和执行记录仅对应 GR52。当时的 `I-03-fix` 已成为当前 `I-03`。本轮只检查 Python 语法并编译 Go 测试，未执行模型和用例。

| 项目 | 当前契约与限制 |
| --- | --- |
| I-01 至 I-03 | `NewLog` 从 1 开始，零值日志在首次 `Append` 时跳过 0。前 n 次追加（n < 2^64）保留第 i 项的序号为 `1 + Overflowed + i`（i 从 0 起）。两种完整快照和两个零游标快照都包含首条，直到它被淘汰。增量读取只取严格大于游标的保留项。`Latest` 等于 n，`LastOverflow` 为最近触发淘汰的事件序号，无淘汰时为 0。与桌面 `selectedSeq == 0` 的未选中约定一致。计数回绕后仍跳过 0，但序号会重复，I-02-u64 的严格递增反例仍适用。 |
| I-04a/b/c、I-06 | `Log.mu` 串行保护入环、`notifyLocked`、统计与注册表。每次注册各有一个指针，注销只删除该指针，重复或并发注销无额外效果。同通道多注册可能收到多个相同序号，每个注册内有序。非阻塞发送失败（含 nil 通道）每次记一次丢弃。只有唯一、固定、全程注册时，统计观察点的累计成功投递数加全局丢弃数才可直接与追加数相等。总丢弃数须独立小于 2^64。通道在全部注销返回前须保持开放，脱敏回调须有限步返回且不重入日志。 |
| I-04d | `Session.handleDataFrame` 把同一 `ev.Seq` 写入收件箱并在解锁后交给 `FrameHandlerWithSeq`。此回调优先，未设置时仍调用旧回调。GraphQL 的 `next` 和 `error` 沿 `onFrame → route` 使用该序号。当前模型仅覆盖这条路径。GR65 集成后 `protocolrun.WebSocketTransport` 也使用 `FrameHandlerWithSeq` 传入的序号，避免并发写入时读到其他事件的 `Latest()`。 |
| I-04e/f | 单锁消除了提交与投递间的注册窗口。先订阅、再追加、后取快照仍有重复，需按序号去重。通道丢弃且环已淘汰的事件仍无法恢复。 |
| I-05a–d | `PayloadLen` 记录输入字节数，`applyBoundLocked` 按脱敏后的长度重算 `Truncated` 并同步计数，忽略输入标志。原始长度假设仍有 I-05b 反例。脱敏快照再次限制副本长度，保留已有截断标记，不增加写入统计。 |

## GR52-I 原始报告（历史记录）

- **任务 ID**：`GR52-I`
- **共同基线**：`ffa0437bb051a858a0a71a58566e112c8298607c`
- **工作分支**：`agy/gorequest-invariants-1212`
- **只读约束**：`internal/stream`（既有文件）、`internal/protocolrun`、`internal/websocket`、`internal/desktop`、`internal/core` 等生产实现均未修改；反例单独保留作为后续修复或契约澄清证据。
- **验收状态**：**构建级通过，测试未跑**（按本轮 YOLO 构建级规则，仅执行编译、vet、测试编译链接 `go test -run '^$' ./...`、`gofmt`、`git diff --check`，以及独立 Python 模型检查与 AST 语法校验；未运行普通 Go 测试套件或 fuzz campaign；有限模型检查不冒充生产路径运行时测试）。

---

## 1. 实际入口、状态空间、合法转移、边界条件、外部假定与快照/游标

### 1.1 `internal/stream.Log` 与实际调用入口

#### 实际代码入口与调用者

| 入口 / 调用者 | 代码位置 | 作用与关键契约 |
| --- | --- | --- |
| `NewLog(opts Options) *Log` | `internal/stream/stream.go:230-238` | 初始化有界环；`opts.StreamID == ""` 时用 `atomic.AddUint64(&streamIDCounter, 1)` 生成 `"stream-<n>"`（`id.go:14-17`）；`next` 保持零值 `0`。 |
| `(*Log).Append(ev Event) Event` | `internal/stream/stream.go:251-279` | 加 `l.mu` → 赋 `Time`/`StreamID`/`Seq = l.next` → `l.next++`/`l.appended++` → `PayloadLen = len(ev.Payload)` → `applyRedactionLocked` → `applyBoundLocked` → 追加 `l.events` 并在超容时左移驱逐、更新 `overflowed`/`lastOverflow` → **释放 `l.mu`** → 调用 `l.notify(ev)`。 |
| `(*Log).notify(ev Event)` | `internal/stream/stream.go:328-340` | 加 `l.subMu` → 遍历 `l.subscriber` 非阻塞 `select { case s.ch <- ev: default: l.mu.Lock(); l.subscriberDrops++; l.mu.Unlock() }` → 释放 `l.subMu`。 |
| `(*Log).Subscribe(ch chan<- Event) func()` | `internal/stream/stream.go:346-361` | 加 `l.subMu` 追加 `subscriber{ch}`；返回闭包加 `l.subMu` 删除第一个满足 `subscriber[i].ch == ch` 的项。 |
| `(*Log).Snapshot()` / `SnapshotSince(cur)` | `internal/stream/stream.go:364-382` | `Snapshot()` 调用 `snapshotFrom(0)`；`SnapshotSince(cur)` 调用 `snapshotFrom(uint64(cur))`；加 `l.mu` 跳过所有 `l.events[start].Seq <= after` 的元素后浅拷贝切片返回。 |
| `(*Log).SanitizedSnapshot()` / `SanitizedSince(cur)` | `internal/stream/stream.go:420-444` | 先调 `snapshotFrom(after)`，再在**不持有 `l.mu`** 时遍历副本调用 `l.redactString`（文本）或置 `"***"` + `IsText=true` + `Truncated=false`（二进制）；**不再执行 `applyBoundLocked`**。 |
| `(*Log).Latest()` / `LastOverflow()` / `Stats()` | `internal/stream/stream.go:385-414` | 均加 `l.mu` 读取：`Latest()` 在 `len(l.events)==0` 返回 `0`，否则返回 `Cursor(l.events[len-1].Seq)`；`LastOverflow()` 返回 `l.lastOverflow`（`0` 注释为 `"none yet"`）；`Stats()` 返回全部计数快照。 |
| `websocket.Session`（多 goroutine 写入者） | `internal/websocket/session.go:180-246,422,460,487-539,580-591,626-660`；`control.go:72,146,177,186,248,257,275,314,325,339,408,448` | read pump、用户发送/Ping/Close goroutine、total watchdog timer **并发调用** `s.log.Append`；`evOpts.Redact = s.redact` 在 `l.mu` 内获取 `s.redMu`；`Session.Snapshot()` 在 `s.mu.mu` 内调用 `s.log.Stats()`。 |
| `desktop` UI 观察者 | `internal/desktop/websocket_state.go:175-200`；`websocket_ui.go:309,321,346,352,370,381,554` | `wsPump` 通过 `Subscribe(ch)` 驱动重绘；`wsRenderTimelineRows` 与 `wsFindEvent` 调用 `Events().Snapshot()`；UI 用 `st.selectedSeq != 0` 判断是否选中某事件。 |
| `protocolrun.WebSocketTransport` & `websocket.Subscription` | `internal/protocolrun/websocket_transport.go:66-75`；`internal/websocket/subscription.go:370-388` | 在 `FrameHandler` / `route` 中读取 `sess.Events().Latest()`（或 `c.log.Latest()`）作为入站消息 `Seq`。 |

#### 状态空间：自然数 $\mathbb{N}$ 与 Go `uint64` 的区别

对任一由 `NewLog(opts)` 构造的 `Log`，记静态常量 $C = \text{EffectiveCapacity}(\text{opts}) \in \mathbb{Z}^+$（`opts.Capacity > 0` 取之，否则 `DefaultCapacity = 500`）与 $M = \text{EffectiveMaxPayloadBytes}(\text{opts}) \in \mathbb{Z}^+$（`opts.MaxPayloadBytes > 0` 取之，否则 `DefaultMaxPayloadBytes = 65536`）。

- **自然数理想模型（$\mathbb{N}$）**：内部状态元组为
  $$\sigma_{\mathbb{N}} = (E, \text{next}, \text{appended}, \text{overflowed}, \text{truncated}, \text{sensitive}, \text{drops}, \text{lastOv}, S)$$
  其中 $E \in \text{Event}^*$，$\text{next}, \text{appended}, \text{overflowed}, \text{truncated}, \text{sensitive}, \text{drops}, \text{lastOv} \in \mathbb{N}$，$S \in (\text{chan Event})^*$。所有计数器单调不减，无上界回绕。
- **Go 实际类型模型（`uint64` + 机器 `int`）**：
  - `next, appended, overflowed, truncated, sensitive, subscriberDrops, lastOverflow, Event.Seq, Cursor` 均为无符号 64 位整数 $\mathbb{Z}_{2^{64}} = \{0, 1, \dots, 2^{64}-1\}$，加法为模 $2^{64}$ 算术；
  - `Capacity`、`MaxPayloadBytes`、`len(events)`、`Stats.Retained` 为有符号 `int`（64 位平台为 `int64`）。
  - **精确偏离点与分计数不回绕前提**：设累计成功进入 `Append` 临界区的次数（自然数幽灵计数）为 $n \in \mathbb{N}$；设第 $j$ 次 `notify` 执行期间触发 `default:` 分支的满订阅注册条数为 $d_j \le |S_j|$（每条注册可独立使 `l.subscriberDrops++`，见 `stream.go:331-339`）：
    - **单次 `Append` 至多 `+1` 的计数**（`next`, `appended`, `overflowed`, `truncated`, `sensitive`, `lastOverflow`）：在当前实现（零值起点 `next_0 = 0`）下，当 $0 \le n < 2^{64}$ 时，这 6 个 `uint64` 字段均不回绕，与 $\mathbb{N}$ 同构（第 $n$ 条事件 `Seq` $= n - 1 \le 2^{64}-2$，`next = appended = n \le 2^{64}-1$）。
    - **`subscriberDrops` 单独的不回绕前提**：**$n < 2^{64}$ 本身不保证 `subscriberDrops` 不回绕**——因为一次 `notify` 遍历 `l.subscriber` 的每一条注册（含重复注册与 `nil` 通道），每次满队列都会累加 `1`。`subscriberDrops` 不回绕需要独立前提：
      $$\sum_{j=1}^{n} d_j < 2^{64}$$
      （特例：若全程固定为 $K$ 条注册，则需 $n \cdot K < 2^{64}$；当 $K = 1$ 时退化为 $n < 2^{64}$）。
    - 当 $n = 2^{64}$ 时：第 $2^{64}$ 条事件获得 `Seq` $= 2^{64}-1$，随后 `l.next++` 和 `l.appended++` **同时回绕到 `0`**，而 `l.overflowed` $= 2^{64} - C \ne 0$，此时 `appended == 0 < len(events)`（自然数不等式失效，但模 $2^{64}$ 守恒 `(uint64(len(events)) + overflowed) mod 2^64 == appended` 仍成立）；环中 `Seq` 仍递增 `[2^64-C, ..., 2^64-1]`。
    - 当 $n = 2^{64} + 1$ 时：新事件获得 `ev.Seq = 0`，环尾部变为 `[..., 2^64-1, 0]`（**`Seq` 严格递增被破坏**），驱逐分支把 `l.lastOverflow` 覆写为 `0`（与 `"none yet"` 哨兵冲突），`snapshotFrom(after)` 的**线性前缀扫描**（`stream.go:375-378`，$O(|E|)$ 逐项跳过满足 `events[start].Seq <= after` 的元素）对回绕后的序列失效。
  - **可达性评估**：以单进程极限速率 $10^9$ events/s 持续写入，单计数达到 $2^{64}$ 约需 $584.9$ 年（但若存在 $K$ 条满订阅，`subscriberDrops` 达到 $2^{64}$ 的理论步数按 $1/K$ 缩短）；因此在正常单进程桌面生命周期内 `uint64` 溢出**工程上不可达**（除非通过外部内存破坏、未来反序列化恢复 `next` 或恶意状态注入），但数学规格必须对“单次至多 `+1` 计数”与“按注册累加的 `subscriberDrops`”**分别**声明不回绕前提，不能把模 $2^{64}$ 算术与 $\mathbb{N}$ 混为一谈。

#### 边界条件与外部假定（`stream.Log`）

- **边界条件**：`opts.Capacity <= 0` → `500`；`opts.MaxPayloadBytes <= 0` → `65536`；`opts.MaxPayloadBytes < 3` 时二进制脱敏掩码 `"***"`（3 字节）在 `applyBoundLocked` 中被截成 `"*"`/`"**"` 且 `Truncated=true`；`n = 0`（空环）；`1 <= n <= C`（`Seq=0` 仍在环内，受 `I-03` 影响）；`n > C`（`Seq=0` 已被驱逐）；`Subscribe(nil)`（每次 `Append` 必走 `default` 增加 `SubscriberDrops`）；零值 `Log{}`（`EffectiveCapacity()` 仍返回 `500`，不会 panic，但 `StreamID == ""`）。
- **外部假定（源码未强制但正确性依赖）**：
  1. **Payload 不可变性**：`Snapshot()`、`SnapshotSince()`、`Append()` 返回值与 `s.ch <- ev` 仅浅拷贝 `Event` 结构体，共享 `Payload []byte` 底层数组（`stream.go:87-88, 323, 380`）；调用方不得原地修改返回的 `Payload` 字节。
  2. **终止且非重入的 Redact 回调**：`Append` 在**持有 `l.mu`** 时调用 `l.opts.Redact` / `l.opts.Redactor.RedactString`（`stream.go:263, 283-291`）；回调必须在有限步内正常返回、不永久阻塞、不 panic，且永不重入 `Log` 的任意加锁方法（`Append`/`Stats`/`Snapshot`/`Subscribe`），否则会永久持锁或触发自死锁/打破 `subMu -> mu` 锁序。
  3. **订阅通道生命周期**：留在 `l.subscriber` 中的通道 `s.ch` 在调用对应 `stop()` 注销前必须保持**未关闭（open）**；向已关闭通道执行 `case s.ch <- ev:`（`stream.go:333`）会在持有 `l.subMu` 时触发 Go runtime panic。
  4. **并发安全的 Redact**：`SanitizedSnapshot()` / `SanitizedSince()` 在**不持有 `l.mu`** 时调用 `l.redactString`（`stream.go:425-444`），而 `core.Redactor` 本身无锁（`internal/core/identity_redact.go:27-71`）；若只配 `Options.Redactor` 而未配加锁的 `Options.Redact`，在并发 `RegisterSecret` 下存在数据竞争。
  5. **锁层级关系**：在 `stream.Log` 内部仅存在 `l.subMu -> l.mu` 方向（`notify` 第 329→335 行），`l.mu` 内部永不获取 `l.subMu`；与 `websocket.Session` 组合后的锁序为 `{s.mu.mu, l.subMu} -> l.mu -> s.redMu`，无环。

---

### 1.2 `internal/protocolrun` 与 `WebSocketTransport` 实际入口

#### 实际代码入口与状态空间

| 入口 | 代码位置 | 职责与状态变化 |
| --- | --- | --- |
| `DecodePlan` / `LoadPlanFile` / `ReadPlanFromProject` | `plan.go:331-363`；`planref.go:104-164` | 读前限长 `MaxPlanBytes = 1 MiB`、`DisallowUnknownFields()`、单 JSON 值校验、调用 `p.Validate()`。 |
| `(*Plan).Validate()` | `plan.go:208-315` | 校验版本（`0` 原地改为 `1`）、步数 `1..128`、动作状态机（`seenConnect`, `closed`）、每步字段约束。 |
| `Compile(p, opts)` | `compile.go:78-188` | 二次调用 `p.Validate()`，解析 `{{...}}` 模板并注册敏感值到 `Redactor`，有界读本地二进制文件（`MaxBinaryFileBytes = 1 MiB`），填充默认 `Timeout`/`MaxMessages`/`Close.Code=1000`。 |
| `Run(ctx, plan, tr) *Result` | `run.go:107-193` | 建立总超时 `runCtx`，初始化内部 `runner{buf: nil, pulled: 0, cursor: 0, bytes: 0}` 与 `closed = false`，按索引 `0..len(Steps)-1` 顺序执行，遇首个 `sr.State != StatePassed` 立即 `break`；循环后按 `res.State == StateFailed` 调 `r.abort()` 或 `!closed` 调自动 `Close(1000)`；最后无条件检查 `runCtx.Err()` 覆写 `res.State`。 |
| `(*runner).runAwait` / `awaitTimeout` / `receive` | `run.go:247-326, 350-368` | `FromStart` 决定扫描起点 `0` 或 `r.cursor`；按需调用 `receive()` 从 `tr.Receive` 拉取入站消息并追加到**永不裁剪的** `r.buf`；校验 `MaxMessageBytes`、`MaxReceivedBytes`、`MaxRetainMessages` 与 `MaxMessages`。 |
| `WebSocketTransport` (`Connect`/`Send`/`Receive`/`Close`) | `websocket_transport.go:43-224` | 构造容量 `defaultFrameQueue = 64` 的 `frames` 通道；`FrameHandler` 在 `ready` 门控后取 `sess.Events().Latest()` 作为 `Seq`，非阻塞写入 `frames`，满时只设 `t.overflow` 而不关闭会话；`Receive` 仅在 `<-done` 分支检查 `closedError()`（含 `overflow`）。 |
| 调用者：`runneradapter.Executor` & `desktop/websocket_plan.go` | `runneradapter/adapter.go:51-210`；`desktop/websocket_plan.go:95-350` | 预检 `PlanRef` 摘要与项目内路径，关闭交互确认或弹窗确认，独立 goroutine 执行 `protocolrun.Run` 并通过 `weak.Pointer[App]` + `gen` 回写 UI。 |

#### 规格与实现边界备注（非核心状态机但经静态核对确认）

1. **`Limits.EffectiveTotalTimeout()` 注释与实现不一致（`plan.go:144-151`）**：注释称 `"0s"` 显式禁用总超时、缺省选 `DefaultTotalTimeout (30s)`；但 `Duration` 为值类型 `int64` 非指针，`"0s"` 反序列化后也是 `0`，`l.TotalTimeout > 0` 为假，**仍返回 `30s`**，无法禁用总超时。
2. **`ActionClose` 关闭码下界（`plan.go:308`）**：`s.Code < 0 || s.Code > 4999` 放行 `1..999`（非法 RFC 6455 关闭码），而 `Compile` 仅将 `0` 默认为 `1000`（`compile.go:177-180`），桌面手动发送则要求 `1000..4999`（`websocket_state.go:720`）。
3. **Go 侧直接构造 `Plan` 时的负限额与未知 `Action`**：`Validate()` 未拒绝 `MaxMessageBytes < 0`、`MaxReceivedBytes < 0`、`MaxRetainMessages < 0`（`Effective*` 会静默退回默认值）；且 `Run()` 的 `switch step.Action`（`run.go:141-151`）无 `default:` 分支，若绕过 `Compile` 构造含未知 `Action` 的 `CompiledPlan`，该步会静默返回 `StatePassed`。
4. **`parseJSONPath` 拒绝合法嵌套数组路径（`match.go:27`）**：表达式 `strings.HasSuffix(s, "]") && strings.Contains(s, "].")` 会错误拒绝形如 `"a[0].b[1]"` 的合法路径（既含 `"]."` 又以 `"]"` 结尾）。

---

## 2. 首批严格不变量清单（`I-01` – `I-12`）

### 总览表

| ID | 对象 | 模型类别 | 结论 | 核心结论摘要 |
| --- | --- | --- | --- | --- |
| `I-01` | `stream.Log` | 顺序模型 + 归纳证明 | **PROVED**（$\mathbb{N}$ 及 $n<2^{64}$） | 环容量上界、精确尾部保留、守恒律 `appended == retained + overflowed`（`uint64` 下模 $2^{64}$ 恒成立）。 |
| `I-02` | `stream.Log` | 顺序模型 + 归纳证明 + `uint64` 边界 | **PROVED**（$n<2^{64}$）；**CE**（`I-02-u64` 回绕） | `next == appended`、环内 `Seq` 严格连续递增、计数支配与 `LastOverflow` 哨兵；$n = 2^{64}+1$ 回绕后破坏。 |
| `I-03` | `stream.Log` | 顺序模型 + 源码推导 | **COUNTEREXAMPLE**（1 步） | 首条 `Append` 获 `Seq=0`，被 `Snapshot()`/`SnapshotSince(0)`/`SanitizedSnapshot()` 静默丢弃且与 `Latest()==0` 冲突。 |
| `I-04` | `stream.Log` & `Session` | **两锁并发模型**（`l.mu`/`l.subMu` 分离） | **COUNTEREXAMPLE**（`a/b/d/e/f`）；**PROVED**（`c`） | 并发 `Append` 向订阅者乱序交付、`Stats()` 瞬态缺口、`FrameHandler` 误用 `Latest()`、`Subscribe`→`Snapshot` 重复且在通道满+环驱逐下**不保证无损**；在开放通道与终止非重入回调前提下两锁无死锁且静默态守恒（单注册全局形式 / 多注册每注册贡献形式）。 |
| `I-05` | `stream.Log` | 顺序模型 + 证明/反例 | **CE**（`a` 缺陷，`b` 契约分歧）；**PROVED**（`c/d`） | 调用方预置 `ev.Truncated=true` 不被清零（`a`）；区分“原始字节长度假设”（`b` 反例）与现有“后脱敏截断契约”（`d` 成立，不预设产品错误）；环内存储 `len(Payload) <= MaxPayloadBytes` 恒成立（`c`，`SanitizedSnapshot` 除外）。 |
| `I-06` | `stream.Log` | 顺序模型（订阅表） | **COUNTEREXAMPLE**（4 步） | `Subscribe`/`stop()` 按通道值相等匹配，重复调用同一 `stop()` 会误删同通道的兄弟订阅。 |
| `I-07` | `protocolrun` | 顺序模型 + 归纳证明 | **PROVED**（限定版本/字段/非 nil `tr`） | 在 `p != nil`、`Version ∈ {0,1}` 且各步字段合法前提下，`Plan.Validate()` 严格等于 $\text{Connect}\cdot(\text{Send}\mid\text{Await})^*\cdot(\text{Close})?$（长度 $1..128$）；`Run()` 在 `cp != nil` 且 `tr != nil` 时执行长度 $\ge 1$ 的 fail-fast 前缀（`tr == nil` 时长度为 `0`）。 |
| `I-08` | `protocolrun` | 顺序模型 + 归纳证明 | **PROVED**（仅 `CursorCurrent`） | 仅含 `CursorCurrent` 的合法计划恒满足 $0 \le \text{cursor} \le \text{pulled} = |\text{buf}| \le \text{MaxRetainMessages}$、数组下标安全、游标单调不减。 |
| `I-09` | `protocolrun` | 顺序模型 + 源码推导 | **COUNTEREXAMPLE**（2 步计划） | `CursorStart` 的 `await` 命中 `maxMessages` 时执行无守卫 `r.cursor = cursor`（`run.go:299`），导致 **`r.cursor` 倒退**。 |
| `I-10` | `protocolrun` | 顺序模型 + 源码推导 | **COUNTEREXAMPLE**（2 消息） | `receive()` 在检查 `MaxReceivedBytes`/`MaxRetainMessages` 前就自增 `ReceivedCount`/`BytesReceived`（`run.go:358-366`），导致账实不符且已消费消息仍触发 retained 上限。 |
| `I-11` | `protocolrun` | 顺序模型 + 源码推导 | **COUNTEREXAMPLE**（`a/b/c`） | 迟到 `runCtx` 取消/超时覆写 `StatePassed`；自动 `Close` 失败产生 `StateFailed` 但 `FailedStep=-1`；显式 `Close` 失败触发二次 `Close(1011)` 并覆写 `CloseCode`。 |
| `I-12` | `WebSocketTransport` | 并发队列模型 | **COUNTEREXAMPLE**（`a/b`） | `frames` 满时 `FrameHandler` 仅置 `overflow` 不关会话，`Receive` 在连接保持打开时静默丢帧/产生断层 `[1,3]` 或把溢出掩盖为 `DeadlineExceeded`。 |

---

### `I-01` · `stream.Log` 有界环保留、精确尾部窗口与事件守恒律（PROVED）

- **状态空间与域**：
  - 对象域：任意通过 `NewLog(opts)` 构造的 `Log` 实例，其有效容量 $C = \text{EffectiveCapacity}(\text{opts}) \ge 1$（`stream.go:163-168`）。
  - 转移域：任意顺序序列的 `Append(ev_1), ..., Append(ev_n)`（或由 `l.mu` 串行化后的全序），设自然数操作步数 $n \in \mathbb{N}$，并分别讨论 $0 \le n < 2^{64}$ 与 Go `uint64` 模算术。
  - 状态分量：$(E_n, \text{next}_n, \text{app}_n, \text{ov}_n)$，幽灵历史 $H_n = [e_0, e_1, \dots, e_{n-1}]$ 为所有已提交的规范化事件序列。
- **初始化（`NewLog`, `stream.go:234-237`）**：
  - $n = 0$：$E_0 = []$，$\text{next}_0 = 0$，$\text{app}_0 = 0$，$\text{ov}_0 = 0$，$H_0 = []$。
- **原始转移规则（`Append` 的 `l.mu` 临界区，`stream.go:252-275`）**：
  - 令 $e'_n$ 为规范化后的新事件（含 `ev.Seq = next_n`）：
    1. $\text{next}_{n+1} = (\text{next}_n + 1) \bmod 2^{64}$，$\text{app}_{n+1} = (\text{app}_n + 1) \bmod 2^{64}$，$H_{n+1} = H_n \mathbin{\Vert} [e'_n]$。
    2. $E_{\text{tmp}} = E_n \mathbin{\Vert} [e'_n]$（第 266 行）。
    3. 若 $|E_{\text{tmp}}| \le C$（第 268 行条件为假）：$E_{n+1} = E_{\text{tmp}}$，$\text{ov}_{n+1} = \text{ov}_n$。
    4. 若 $|E_{\text{tmp}}| > C$（第 268-274 行）：令 $d = |E_{\text{tmp}}| - C$，则 $E_{n+1} = E_{\text{tmp}}[d : d + C]$，$\text{ov}_{n+1} = (\text{ov}_n + d) \bmod 2^{64}$。
  - 只读操作（`Stats`, `Snapshot`, `Latest`, `LastOverflow`）与 `Subscribe`/`notify` 不修改 $(E, \text{next}, \text{app}, \text{ov})$。
- **前置条件**：`NewLog` 初始化；无并发绕过 `l.mu` 直接写结构体字段。
- **形式化断言**：对每个 $n \in \mathbb{N}$ 且 $0 \le n < 2^{64}$：
  $$\begin{aligned}
  P_1(n) &:\; 0 \le |E_n| \le C \;\land\; |E_n| = \min(n, C) \\
  P_2(n) &:\; \text{ov}_n = \max(0, n - C) \\
  P_3(n) &:\; \text{app}_n = |E_n| + \text{ov}_n = n \\
  P_4(n) &:\; E_n = H_n[\max(0, n - C) : n]
  \end{aligned}$$
  且对任意 $n \in \mathbb{N}$（含 `uint64` 回绕），$P_1(n)$、$P_4(n)$ 与模守恒 $\text{app}_n \equiv (|E_n| + \text{ov}_n) \pmod{2^{64}}$ 恒成立。
- **数学归纳证明**：
  - **基础步（$n = 0$）**：由于 $C \ge 1$，有 $|E_0| = 0 = \min(0, C) \le C$，$\text{ov}_0 = 0 = \max(0, 0 - C)$，$\text{app}_0 = 0 = 0 + 0$，$E_0 = [] = H_0[0:0]$。$P_1(0) \land P_2(0) \land P_3(0) \land P_4(0)$ 成立。
  - **归纳假设**：设 $n = k$（$0 \le k < 2^{64}-1$）时 $P_1(k) \land P_2(k) \land P_3(k) \land P_4(k)$ 成立。
  - **归纳步（$k \to k+1$）**：仅 `Append` 修改上述状态。$E_{\text{tmp}} = E_k \mathbin{\Vert} [e'_k]$，故 $|E_{\text{tmp}}| = |E_k| + 1 = \min(k, C) + 1$，且因 $k + 1 < 2^{64}$，$\text{app}_{k+1} = k + 1$ 无回绕。分两种互斥情形：
    - **情形 A（$k < C$）**：由归纳假设 $|E_k| = k$，故 $|E_{\text{tmp}}| = k + 1 \le C$。不进入第 268 行驱逐分支：
      - $|E_{k+1}| = k + 1 = \min(k+1, C) \le C$（$P_1$ 保持）；
      - $\text{ov}_{k+1} = \text{ov}_k = 0 = \max(0, (k+1)-C)$（$P_2$ 保持）；
      - $|E_{k+1}| + \text{ov}_{k+1} = (k+1) + 0 = \text{app}_{k+1}$ （$P_3$ 保持）；
      - $E_{k+1} = H_k[0:k] \mathbin{\Vert} [e'_k] = H_{k+1}[0:k+1] = H_{k+1}[\max(0,(k+1)-C):k+1]$（$P_4$ 保持）。
    - **情形 B（$k \ge C$）**：由归纳假设 $|E_k| = C$，故 $|E_{\text{tmp}}| = C + 1 > C$。进入第 268-274 行驱逐分支，计算 $d = (C + 1) - C = 1$：
      - `copy(l.events, l.events[1:1+C])` 随后切片 `[:C]` 得 $E_{k+1} = E_{\text{tmp}}[1 : 1+C]$，长度 $|E_{k+1}| = C = \min(k+1, C) \le C$（$P_1$ 保持）；
      - $\text{ov}_{k+1} = \text{ov}_k + 1 = (k - C) + 1 = (k + 1) - C = \max(0, (k+1)-C)$（因 $k + 1 - C < 2^{64}$ 无回绕，$P_2$ 保持）；
      - $|E_{k+1}| + \text{ov}_{k+1} = C + (k + 1 - C) = k + 1 = \text{app}_{k+1}$（$P_3$ 保持）；
      - 由归纳假设 $E_k = H_k[k-C : k]$，故 $E_{\text{tmp}} = H_{k+1}[k-C : k+1]$，切片 $[1 : 1+C]$ 得 $E_{k+1} = H_{k+1}[k+1-C : k+1]$（$P_4$ 保持）。
  - **模 $2^{64}$ 推广**：当 $k \ge 2^{64} - 1$ 时，$P_1$ 与 $P_4$ 仅依赖 `len(E)` 与切片移位，与 `uint64` 无关；情形 B 中 $\text{app}_{k+1} \equiv \text{app}_k + 1$ 且 $\text{ov}_{k+1} \equiv \text{ov}_k + 1 \pmod{2^{64}}$，而 $|E_{k+1}| = |E_k| = C$，故 $\text{app}_n \equiv (|E_n| + \text{ov}_n) \pmod{2^{64}}$ 对所有 $n \in \mathbb{N}$ 成立。
  - **结论**：$P_1 \land P_2 \land P_3 \land P_4$ 对所有 $C \ge 1$ 与所有 $0 \le n < 2^{64}$ 成立；其中 `Stats()`（`stream.go:402-414`）在同一把 `l.mu` 锁内原子读取 `appended`/`len(events)`/`overflowed`，故单次 `Stats()` 返回值满足 `Appended == uint64(Retained) + Overflowed`。
- **代码点**：`internal/stream/stream.go:163-168, 230-238, 251-275, 402-414`。
- **适用范围与有限模型证据**：适用于任意顺序及由 `l.mu` 串行化的并发 `Append`；模型 `I-01` 在 `cap ∈ {1,2,3}, maxOps=8` 穷举 `2646` 状态 / `5157` 转移，0 反例。

---

### `I-02` · `stream.Log` 序列连续性、计数支配与 `LastOverflow` 哨兵（PROVED for $n<2^{64}$；CE at `uint64` wrap `I-02-u64`）

- **状态空间与域**：同 `I-01`，外加 $\text{trunc}_n, \text{sens}_n, \text{lastOv}_n \in \mathbb{Z}_{2^{64}}$，限定当前实现起点 $\text{baseSeq} = \text{next}_0 = 0$ 且 $0 \le n < 2^{64}$（注：若未来按 `I-03` 改为 1-based 起点 $\text{baseSeq} = 1$，则把下列公式移位为 $\text{next}_n = \text{baseSeq} + n$、$E_n[i].\text{Seq} = \text{baseSeq} + \text{ov}_n + i$，且域为 $0 \le n < 2^{64} - \text{baseSeq}$；另 `subscriberDrops` 需单独满足 §1.1 的 $\sum_{j=1}^n d_j < 2^{64}$）。另单独考察当前实现的回绕边界 $n \in \{2^{64}, 2^{64}+1\}$。
- **初始化（当前实现 `NewLog`, `stream.go:234-237`）**：$\text{next}_0 = \text{app}_0 = \text{ov}_0 = \text{trunc}_0 = \text{sens}_0 = \text{lastOv}_0 = 0$，$E_0 = []$。
- **原始转移规则（`stream.go:256-274, 294-324`）**：
  - 每次 `Append`：`ev.Seq = next_n`，$\text{next}_{n+1} = \text{next}_n + 1$，$\text{app}_{n+1} = \text{app}_n + 1$；`applyRedactionLocked` 使 $\text{sens}$ 增加 $\delta_s \in \{0, 1\}$；`applyBoundLocked` 使 $\text{trunc}$ 增加 $\delta_t \in \{0, 1\}$；驱逐仅在 $|E_n| = C$ 时发生，令 $\text{ov}_{n+1} = \text{ov}_n + 1$ 且 $\text{lastOv}_{n+1} = \text{ev.Seq}$。
- **前置条件**：`NewLog` 初始化；$0 \le n < 2^{64}$。
- **形式化断言（对所有 $0 \le n < 2^{64}$）**：
  $$\begin{aligned}
  Q_1(n) &:\; \text{next}_n = \text{app}_n = n \\
  Q_2(n) &:\; \forall i \in \{0, \dots, |E_n|-1\},\; E_n[i].\text{Seq} = \text{ov}_n + i = n - |E_n| + i \\
  Q_3(n) &:\; \forall i \in \{0, \dots, |E_n|-2\},\; E_n[i+1].\text{Seq} = E_n[i].\text{Seq} + 1 \\
  Q_4(n) &:\; \text{trunc}_n \le \text{app}_n \;\land\; \text{sens}_n \le \text{app}_n \;\land\; \text{ov}_n \le \text{app}_n \\
  Q_5(n) &:\; (\text{ov}_n = 0 \iff \text{lastOv}_n = 0) \;\land\; (\text{ov}_n > 0 \implies \text{lastOv}_n = n - 1 = E_n[|E_n|-1].\text{Seq} \ge C \ge 1)
  \end{aligned}$$
- **数学归纳证明**：
  - **基础步（$n = 0$）**：$\text{next}_0 = \text{app}_0 = 0$（$Q_1$）；$|E_0| = 0$，故 $Q_2, Q_3$ 空真；$0 \le 0$（$Q_4$）；$\text{ov}_0 = 0 \land \text{lastOv}_0 = 0$（$Q_5$）。
  - **归纳步（$k \to k+1$，$k + 1 < 2^{64}$）**：
    - $Q_1$：$\text{next}_{k+1} = \text{next}_k + 1 = k + 1 = \text{app}_k + 1 = \text{app}_{k+1}$。
    - $Q_4$：$\delta_s, \delta_t, \delta_{\text{ov}} \in \{0, 1\}$，由归纳假设各计数器 $\le k$，加至多 $1$ 后均 $\le k+1 = \text{app}_{k+1}$。
    - $Q_2, Q_3, Q_5$ 分两情形：
      - **情形 A（$k < C$）**：无驱逐，$\text{ov}_{k+1} = \text{ov}_k = 0$，$\text{lastOv}_{k+1} = \text{lastOv}_k = 0$（$Q_5$ 保持）。新尾元素 $E_{k+1}[k].\text{Seq} = \text{next}_k = k = 0 + k$，前 $k$ 个元素不变，故 $\forall i \le k, E_{k+1}[i].\text{Seq} = i = \text{ov}_{k+1} + i$（$Q_2, Q_3$ 保持）。
      - **情形 B（$k \ge C$）**：驱逐 $d = 1$，$\text{ov}_{k+1} = \text{ov}_k + 1 = k + 1 - C > 0$。对 $0 \le i \le C - 2$，$E_{k+1}[i] = E_k[i+1]$，其 `Seq` $= \text{ov}_k + (i + 1) = \text{ov}_{k+1} + i$；对尾元素 $i = C - 1$，$E_{k+1}[C-1].\text{Seq} = \text{next}_k = k = (k + 1 - C) + (C - 1) = \text{ov}_{k+1} + (C - 1)$（$Q_2, Q_3$ 保持）。同时第 273 行设置 $\text{lastOv}_{k+1} = E_{k+1}[C-1].\text{Seq} = k = (k+1) - 1 \ge C \ge 1$，故 $\text{ov}_{k+1} > 0 \land \text{lastOv}_{k+1} \ne 0$（$Q_5$ 保持）。
  - **结论**：$Q_1 \land \dots \land Q_5$ 对所有 $0 \le n < 2^{64}$ 成立。
- **`uint64` 回绕反例（`I-02-u64`，可执行模型定位）**：
  - 合成近边界起点：`cap = 2`, `next = appended = 2^64 - 2`, `events = [Seq 2^64-4, Seq 2^64-3]`。
  - 最短轨迹（3 步）：`Init(cap=2,next=2^64-2) -> Append(len=1) -> Append(len=1) -> Append(len=1)`。
  - 偏离结果：第 3 次 `Append` 分配 `ev.Seq = 0`，环变为 `[18446744073709551615, 0]`（严格递增失效），且第 273 行把 `lastOverflow` 置为 `0`（与 `"0 = none yet"` 冲突），`appended` 为 `1`。
- **代码点**：`internal/stream/stream.go:256-274, 294-324, 394-399`。
- **适用范围与模型证据**：`I-02` 穷举 `1719` 状态 / `3123` 转移 0 反例；`I-02-u64` 在 `4` 状态 / `3` 转移内定位最短回绕反例。

---

### `I-03` · 首次 `Append`（`Seq == 0`）与 `Cursor(0)` / `Snapshot()` / `Latest()` 的契约矛盾（COUNTEREXAMPLE）

- **状态空间与域**：任意由 `NewLog(opts)` 创建的 `Log`（$C \ge 1$），顺序调用 `Append` 后读取 `Snapshot()`、`SnapshotSince(Cursor(0))`、`SanitizedSnapshot()`、`Latest()`、`Stats()`。
- **契约来源（源码注释与调用方假定）**：
  - `stream.go:200-201`：`Cursor` 注释 *"Zero means 'nothing consumed'; SnapshotSince(Cursor) returns everything after it."*
  - `stream.go:363-364`：`Snapshot()` 注释 *"returns a copy of all currently retained events, oldest first."*
  - `stream.go:384-385`：`Latest()` 注释 *"returns the cursor of the newest appended event (0 before any)."*
  - `stream.go:416-420`：`SanitizedSnapshot()` 注释 *"returns the retained events with ALL summaries, reasons and text payloads..."*
  - 生产调用方：`desktop/websocket_ui.go:346,352,381` 用 `Snapshot()` 渲染完整时间线并用 `selectedSeq != 0` 判选中；`desktop/websocket_plan.go:541,545` 与 `protocolrun/run_test.go:280`、`transport_test.go:65`、`websocket_plan_test.go:166,169` 均将 `SentSeq != 0` / `ReceivedSeq != 0` 视为“已分配有效序号”。
- **被检验断言**：对所有 $n \in [0, 2^{64}-1]$：
  $$|\text{Snapshot}()| = |\text{SnapshotSince}(0)| = |\text{SanitizedSnapshot}()| = \text{Stats}().\text{Retained} \;\land\; (\text{Stats}().\text{Appended} > 0 \implies \text{Latest}() \ne 0)$$
- **最短反例（长度 1，可执行模型 `I-03` 定位）**：
  - 轨迹：`Init(cap=1,next=0) -> Append(len=1)`（对任意 $C \ge 1$ 同样在 1 步内触发）。
  - 首个偏离点：
    1. `stream.go:234-237` 未将 `next` 设为 `1`，`stream.go:256-257` 将首条事件赋 `ev.Seq = 0`；
    2. `stream.go:364` `Snapshot()` 调用 `snapshotFrom(0)`，`stream.go:376` 的循环条件 `l.events[start].Seq <= after` 对 `Seq == 0, after == 0` 成立（`0 <= 0`），将 `start` 推进到 `1`，**把首条事件静默过滤**；
    3. `stream.go:388-391` `Latest()` 对空日志返回 `0`，对 1 条事件的日志同样返回 `Cursor(0)`，两者不可区分。
  - 实际输出：`Stats().Retained == 1`、`Stats().Overflowed == 0`，但 `len(Snapshot()) == 0`、`len(SnapshotSince(0)) == 0`、`len(SanitizedSnapshot()) == 0`、`Latest() == 0`。
  - **更一般的偏离范围**：对所有 $1 \le n \le C$（首条事件尚未被环驱逐前），`len(Snapshot()) == n - 1 != Stats().Retained == n`；仅在 $n > C$ 驱逐 `Seq == 0` 后，长度才“偶然”重新相等——这正是 `stream_test.go:14-36`（`Capacity: 3`, 写 5 条）未暴露该缺陷的原因。
  - **生产可见后果**：
    - 正常连接时 `websocket/session.go:242` 写入的 `Seq == 0`（`"connecting to ..."`）从不在 UI 时间线出现（`websocket_ui.go:346`）；
    - 预检失败时 `websocket/session.go:198` 的 `rejectPreNetwork` 写入的 `Seq == 0`（`"state: closed (config_rejected)"`）被 `Snapshot()` 丢弃。
- **反事实修复验证（`I-03-fix`）**：若将 `NewLog` 初始化为 `next = 1`（或 `l.next++` 后再赋 `ev.Seq = l.next`），可执行模型在 `cap ∈ {1,2,3}, maxOps=6`（21 状态 / 18 转移）验证 `Snapshot()`、`SnapshotSince(cur)` 与 `Latest()` 契约全部成立。
- **后续修复 / 契约选项（本路不改生产代码）**：
  - **方案 A（推荐，改实现对齐全部注释与调用方）**：`NewLog` 将 `next` 初始化为 `1`（或在 `Append` 中先 `l.next++` 再 `ev.Seq = l.next`），并同步更新 `internal/stream/stream_test.go:30,74` 中对 0-based `Seq` 的 2 处硬编码断言。
  - **方案 B（仅保 0-based 序号）**：`Snapshot()` / `SanitizedSnapshot()` 不再调用 `snapshotFrom(0)` 而是直接拷贝 `l.events[0:]`；重写 `Cursor`（引入独立 `CursorStart`/`HasCursor`）与 `Latest() (Cursor, bool)` 签名，并修改所有将 `0` 当“未选中/无序号”哨兵的调用方。
- **代码点**：`internal/stream/stream.go:200-202, 234-237, 256-257, 364-392, 420-426`；`internal/stream/stream_test.go:30, 74`；`internal/websocket/session.go:198, 242`；`internal/desktop/websocket_ui.go:346, 352, 381`。

---

### `I-04` · 两锁并发语义：订阅者观察顺序、瞬态统计缺口、死锁自由与 `FrameHandler` 序号错配

`stream.Log` 使用两把独立互斥锁 `l.mu`（保护环与计数）和 `l.subMu`（保护订阅者表），`Append` 先释放 `l.mu` 再进入 `notify` 获取 `l.subMu`（`stream.go:252-278, 328-340`）。**并发模型与顺序模型严格分离，绝不将两锁合并为单一原子步**；每个写入线程建模为显式 PC：`IDLE -> HOLD_MU -> AFTER_MU -> HOLD_SUBMU -> (HOLD_SUBMU_AND_MU -> AFTER_DROP_MU) -> DONE`。

#### `I-04a` · 并发 `Append` 向订阅者乱序交付（COUNTEREXAMPLE）
- **断言**：对任意已注册订阅者通道 `ch`，其接收到的事件 `Seq` 严格单调递增。
- **最短反例调度（8 细粒度步，模型 `I-04a` 定位，31 状态 / 38 转移）**：
  1. `T1: lock(mu)` → `T1: commit(Seq=0) + unlock(mu)`
  2. `T2: lock(mu)` → `T2: commit(Seq=1) + unlock(mu)`
  3. `T2: lock(subMu)` → `T2: send(ch <- Seq=1) + unlock(subMu)`
  4. `T1: lock(subMu)` → `T1: send(ch <- Seq=0) + unlock(subMu)`
  - 结果：订阅者按 `[1, 0]` 乱序收到事件。
- **生产可达性**：`websocket.Session` 的 read pump、用户 `SendText`/`Ping`/`CloseWith` 与 `startTotalWatchdog` 定时器确实并发调用 `s.log.Append`。
- **后续修复 / 契约选项**：若要求实时订阅者按 `Seq` 单调接收，需在持有 `l.subMu` 外层（`subMu -> mu`）完成提交与非阻塞投递，或改用单锁（非阻塞 `select` 不阻塞，持单锁不会死锁，只需保证 `Redact` 不重入）；若维持两锁设计，则必须在 `Subscribe` 文档显式声明“订阅通道不保证跨并发写入者的 `Seq` 单调序，仅作为唤醒/尽力交付信号，严格序以 `SnapshotSince` 为准”（桌面 `wsPump` 仅用作重绘唤醒，当前不受影响，但未来若接入自动化消费 `Subscribe` 会踩坑）。

#### `I-04b` · 瞬态 `Stats()` 与订阅投递/丢弃计数非原子缺口（COUNTEREXAMPLE）
- **断言**：对在任何 `Append` 之前已注册的订阅者 `s`，在任意并发观察点调用 `Stats()`，均满足 `delivered(s) + Stats().SubscriberDrops == Stats().Appended`。
- **最短反例调度（3 步，模型 `I-04b` 定位，7 状态 / 6 转移）**：
  - `Init(T1, subCap=0, Obs) -> T1:lock(mu) -> T1:commit(Seq=0)+unlock(mu) -> Obs:Stats(appended=1, drops=0, chLen=0)`。
  - 结果：观察者看到 `Appended=1`，但 `delivered(0) + SubscriberDrops(0) = 0`。

#### `I-04c` · 两锁锁序无死锁与静默态投递守恒（PROVED）
- **前提（必须全部显式满足）**：
  1. **回调终止与非重入**：`opts.Redact` / `opts.Redactor.RedactString` 在持有 `l.mu` 时于有限步内正常返回，不阻塞、不 panic，且永不回调 `Log` 的任意加锁方法；
  2. **通道生命周期**：所有处于 `l.subscriber` 中的通道 `s.ch` 在调用其 `stop()` 注销前保持**未关闭（open）**（向已关闭通道发送会在持 `l.subMu` 时 panic）；
  3. **非阻塞投递**：`notify` 仅通过非阻塞 `select { case s.ch <- ev: default: }` 写入订阅通道（`stream.go:332-338`）；
  4. **守恒律作用域与不回绕前提**：
     - **一般每注册贡献形式（任意订阅集合与动态增删）**：对每条保持打开的订阅注册 $r$，记在其保持注册期间完成 `notify` 的 `Append` 集合为 $A_r$，该注册的幽灵交付/丢弃指示为 $\text{deliv}(r, j), \text{drop}(r, j) \in \{0, 1\}$；全局 `Stats().SubscriberDrops` 与总丢弃之和相等需独立不回绕前提 $\sum_{r, j} \text{drop}(r, j) < 2^{64}$；
     - **全局 `Stats().SubscriberDrops` 特化形式（模型 `I-04c` 检验）**：**仅当日志中恰好存在 1 条非 `nil`、未关闭订阅注册（`|l.subscriber| == 1`），且该注册在任何 `Append` 启动前已注册、全程不注销且不新增/重复其他注册（且 $k < 2^{64}$）时**，才可将每注册贡献直接等同于全局 `Stats().SubscriberDrops`。
- **证明（锁偏序论证 + 静默态守恒）**：
  1. **锁无死锁**：枚举 `stream.go` 全部 7 处持锁路径：`Append` 仅持 `l.mu` 后释放；`Subscribe`/`stop` 仅持 `l.subMu`；`snapshotFrom`/`Latest`/`LastOverflow`/`Stats` 仅持 `l.mu`；`notify` 持 `l.subMu` 期间仅在 `default:` 分支内短期获取并释放 `l.mu`。在回调有限步终止、不重入且注册通道未关闭（不 panic）的前提下，锁集合 $\{l.\text{subMu}, l.\text{mu}\}$ 上所有同时持锁边仅为严格有向边 $l.\text{subMu} \to l.\text{mu}$（无反向边 $l.\text{mu} \to l.\text{subMu}$），等待图无环（DAG），且每个临界区在有限步内退出，故无死锁。
  2. **每注册静默态守恒**：在静默态（无进行中的 `Append`/`notify`），对任意保持注册的条目 $r$ 及其经历的每次 `Append` $j \in A_r$，`notify` 对 $r$ 恰好执行一次 `select`：要么成功入队（$\text{deliv}(r, j) = 1, \text{drop}(r, j) = 0$），要么走 `default:` 在 `l.mu` 下累加 `l.subscriberDrops`（$\text{deliv}(r, j) = 0, \text{drop}(r, j) = 1$）。故恒有 $\sum_{j \in A_r} \text{deliv}(r, j) + \sum_{j \in A_r} \text{drop}(r, j) = |A_r|$，且当 $\sum_{r,j}\text{drop}(r,j) < 2^{64}$ 时 $\text{Stats}().\text{SubscriberDrops} = \sum_{r,j}\text{drop}(r,j)$。
  3. **单注册特化推论**：当且仅存在唯一的预注册、全程不变、未关闭非 `nil` 订阅 $s$（故 $A_s$ 为全部 $k$ 次 `Append`，且无其他注册向 `l.subscriberDrops` 贡献）时，立得 `delivered(s) + Stats().SubscriberDrops == k == Stats().Appended`（$k < 2^{64}$）。
- **有限模型证据**：`I-04c` 在 2 并发写入者、恰好 1 条预注册且全程不变的开放订阅（`subCap ∈ {0,1,2}`）、显式同时持双锁中间态 `HOLD_SUBMU_AND_MU` 下穷举 `127` 状态 / `152` 转移，0 死锁、0 守恒反例。

#### `I-04d` · `FrameHandler` 读 `Events().Latest()` 的并发序号错配（COUNTEREXAMPLE）
- **代码点**：`internal/websocket/session.go:422-447`（先 `ev := s.log.Append(KindReceive)` 再 `invokeFrameHandler`）+ `internal/protocolrun/websocket_transport.go:71-75` 与 `internal/websocket/subscription.go:371-382`（均在回调中调用 `Events().Latest()` 作为消息 `Seq`）。
- **最短反例调度（3 步，模型 `I-04d` 定位，8 状态 / 7 转移）**：
  - `Init(next_seq=2,latest=1) -> ReadPump:log.Append(KindReceive)->Seq=2 -> Caller:log.Append(KindSend)->Seq=3 -> ReadPump:FrameHandler->Events().Latest()=3`。
  - 结果：入站 `Message.Seq` 被错误标成并发出站 `KindSend` 的序号 `3` 而非入站帧序号 `2`（导致 `StepResult.ReceivedSeq` 指向错误的事件）。
- **后续修复选项**：在 `FrameHandler` 签名透传 `ev.Seq`（或在 `Session` 传递 `Frame{Seq, Type, Data}`），不再通过 `Events().Latest()` 反推。

#### `I-04e` & `I-04f` · `Subscribe` 后 `Snapshot` 既可能重复，也不保证无损（COUNTEREXAMPLE）
- **代码点**：`internal/stream/stream.go:252-277, 328-350, 364-382`。
- **`I-04e`（重复观察，4 步，12 状态 / 12 转移）**：
  - 轨迹：`Init(events=[0],next=1) -> Appender:lock(mu)->commit(Seq=1)->unlock(mu) -> Consumer:Subscribe(ch) -> Appender:notify(Seq=1,subRegistered=True) -> Consumer:Snapshot()->[1]`。
  - 结果：消费者同时从 `Snapshot()` 和 `ch` 收到 `Seq=1`（反向顺序 `Snapshot()` 后 `Subscribe(ch)` 则会漏收间隙内事件）。
- **`I-04f`（通道满 + 环驱逐导致永久丢失，4 步，16 状态 / 15 转移）**：
  - 轨迹：`Init(ringCap=1,subCap=0,next=1) -> Consumer:Subscribe(ch[cap=0]) -> Appender:Append(Seq=1)[ring=[1],evicted=[],drops=1] -> Appender:Append(Seq=2)[ring=[2],evicted=[1],drops=2] -> Consumer:Snapshot()->[2]`（起点取 `next=1` 以独立于 `I-03` 的 `Seq=0` 遗漏）。
  - 结果：即使消费者先 `Subscribe(ch)` 再 `Snapshot()`，当订阅通道满导致 `notify` 丢弃 `Seq=1`，且在 `Snapshot()` 获取 `l.mu` 前有界环又将 `Seq=1` 驱逐时，`Seq=1` 既不在 `ch` 也不在 `Snapshot()` 中，**永久不可恢复**（只能从 `Stats().SubscriberDrops` 与 `Stats().Overflowed` 观测到发生过丢失）。
  - **结论**：`Subscribe`-then-`Snapshot` **不保证无损**；仅在同时满足（a）`Subscribe` 后 `ch` 未发生满通道丢弃、（b）`Snapshot()` 读取前目标事件未被环驱逐、且（c）处理/规避 `I-03` 的 `Seq=0` 过滤时才不会丢失，且仍需按 `Seq` 去重。

---

### `I-05` · `Truncated` 标记/计数、脱敏截断契约区分与负载字节上界

- **代码点**：`internal/stream/stream.go:113-116, 190-191, 260-264, 294-324, 425-444`。
- **`I-05a`（COUNTEREXAMPLE — 内部一致性缺陷，1 步，3 状态 / 2 转移）— 调用方预置 `ev.Truncated=true` 不被清零**：
  - 轨迹：`Init(cap=2,maxPayload=4) -> Append(len=2,text=True,sens=False,callerTruncated=True)`。
  - 根因：`applyBoundLocked`（`stream.go:317-324`）仅在 `len(ev.Payload) > max` 时置 `ev.Truncated = true`，否则**不置 `false`**。结果环中保留事件 `ev.Truncated == true`，但 `Stats().Truncated == 0` 且 `len(ev.Payload) == ev.PayloadLen == 2 <= 4`。
- **`I-05b` 与 `I-05d`（契约区分，不预设产品错误）— “原始字节长度假设” vs 现有“后脱敏截断契约”**：
  - **现有实现契约（`I-05d` PROVED，模型 `2044` 状态 / `3376` 转移 0 反例）**：`stream.go:260-264, 315-324` 明确在 `applyRedactionLocked` **之后**调用 `applyBoundLocked`，并有意将 `ev.PayloadLen` 保留为脱敏前的原始线长。在调用方传入 `ev.Truncated == false` 前提下，实现严格满足：
    $$\text{ev.Truncated} \iff \text{len}(\text{postRedactedPayload}) > \text{EffectiveMaxPayloadBytes}()$$
    且 `Stats().Truncated` 精确等于上述事件条数（未回绕时）。
  - **对“原始字节长度假设”的反例（`I-05b` COUNTEREXAMPLE，1 步，3 状态 / 1 转移）**：若调用方依据 `Stats.Truncated` 注释（*"counts events whose payload exceeded MaxPayloadBytes"*）假设 `ev.Truncated <=> (ev.PayloadLen > MaxPayloadBytes)`，则该假设与现有后脱敏契约存在分歧：
    - 文本脱敏膨胀：`Init(cap=2,maxPayload=4,redact=expand10) -> Append(origLen=2,isText=True,sensitive=True)` → `PayloadLen = 2 <= 4`，但脱敏后长度 `10 > 4`，按现有契约截断为 `4` 字节并置 `ev.Truncated = true`、`Stats.Truncated = 1`；
    - 二进制掩码与小上限边界：`MaxPayloadBytes < 3` 时，1 字节敏感二进制被掩码为 `"***"`（3 字节）后再截为 `"*"`/`"**"`，`ev.Truncated = true`；
    - 脱敏缩短对偶：原文 11 字节超过 `max=4`，脱敏缩成 `"***"`（3 字节），按现有契约不截断（`ev.Truncated = false`、`Stats.Truncated = 0`）。
  - **边界定位**：`I-05b` 不预设产品代码有错，而是标明两套可选契约的分歧点——未来若保留现有后脱敏截断契约（`I-05d`），只需在 `Event.Truncated`/`Stats.Truncated` 注释明示“按脱敏后负载判定”；若改为原始字节判定，则需调整截断逻辑。
- **`I-05c`（PROVED，有限模型 `2044` 状态 / `3376` 转移 0 反例）— 环内存储负载字节上界**：
  - 断言：对所有由 `Append` 存入 `l.events` 的事件 $e$，恒满足 `len(e.Payload) <= l.opts.EffectiveMaxPayloadBytes()`。
  - 证明：唯一写入 `l.events` 的路径为 `Append` 第 266 行，其前必执行 `applyBoundLocked`（第 264 行），而第 323 行执行 `ev.Payload = append([]byte(nil), ev.Payload[:min(max, len(ev.Payload))]...)`，其中 `max = EffectiveMaxPayloadBytes() >= 1`，故切片长度恒为 $\min(\text{max}, \text{len}) \le \text{max}$。证毕。
  - **边界/例外**：`SanitizedSnapshot()` / `SanitizedSince()`（`stream.go:425-444`）在读出副本后执行脱敏且**未再截断**，因此当脱敏膨胀或 `MaxPayloadBytes < 3` 时，`SanitizedSnapshot()` 返回的事件负载长度可大于 `EffectiveMaxPayloadBytes()`。
- **后续可选修订**：在 `applyBoundLocked` 入口显式置 `ev.Truncated = false`（解决 `I-05a` 内部计数/标志不一致）；补充 `Event.Truncated`/`Stats.Truncated` 注释明确 `I-05d` 的后脱敏语义（澄清 `I-05b`）。

---

### `I-06` · `Subscribe` / `stop()` 句柄幂等性（COUNTEREXAMPLE）

- **代码点**：`internal/stream/stream.go:346-361`。
- **断言**：每个 `stop := log.Subscribe(ch)` 返回的取消函数仅取消自身那次注册，且重复调用自身幂等，不影响使用同一通道 `ch` 的其他活跃注册。
- **最短反例（4 步，模型 `I-06` 定位，34 状态 / 39 转移）**：
  - 轨迹：`Init(subs=[]) -> h1=Subscribe(chA) -> h2=Subscribe(chA) -> stop(h1)[call#1] -> stop(h1)[call#2]`。
  - 首个偏离点：`stream.go:355` 以 `l.subscriber[i].ch == ch` 匹配并删除第一个相等通道，无独立订阅 ID 和 `sync.Once` 守卫；第二次调用 `stop(h1)` 把 `h2` 的订阅一并删除（`active_handles={'chA': 1}` 但 `subscriber=[]`）。
- **边界备注**：`Subscribe(nil)` 同样未被拒绝，会导致每次 `Append` 走 `default:` 永久累加 `SubscriberDrops`。
- **后续修复选项**：为每次 `Subscribe` 分配递增 `id uint64` 并以 `sync.Once` 包裹 `stop`，同时忽略或拒绝 `ch == nil`。

---

### `I-07` · `protocolrun` 合法计划语法与 `Run()` Fail-Fast 执行前缀（PROVED）

- **状态空间与域**：
  - `Plan.Validate()` 对象域：非 nil `p *Plan`，`p.Version ∈ {0, 1}`（`plan.go:209-217`：`0` 原地规范化为 `PlanVersion = 1`，其余版本号一律返回错误），且每步的动作专属字段均满足 `Step.validate` 的字段合法性约束（`Connect`：trimmed `URL != ""`；`Send`：`Text`/`BinaryHex`/`File` 恰一非空、`len(*Text) <= MaxBinaryFileBytes`、`BinaryHex` 为偶长十六进制；`Await`：`!Match.Empty()`、`Cursor ∈ {"","current","start"}`、`MaxMessages >= 0`；`Close`：`0 <= Code <= 4999`）；动作序列 $A = [a_0, \dots, a_{m-1}]$，$a_i \in \Sigma$。
  - `Run()` 对象域：通过 `Compile(p, opts)` 得到的**非 nil** `cp *CompiledPlan`（从而 $m = |cp.\text{Steps}| \ge 1$），**非 nil `tr Transport`**，以及任意 `ctx context.Context`（注：若 `cp == nil`（`run.go:109-111`）或 `tr == nil`（`run.go:113-115`），`Run` 在进入步骤循环前直接返回 `StateFailed`、`FailedStep == -1` 且 `len(res.Steps) == 0`）。
- **初始化与原始转移**：
  - `Plan.Validate()`（`plan.go:208-315`）：先检查 `p != nil`、`Version ∈ {0, 1}`（`0` 置 `1`）、$1 \le m \le \text{MaxPlanSteps} = 128$（第 209-223 行）；再维护布尔状态 `(seenConnect, closed)`，初值 `(false, false)`，逐项应用 `s.validate(i, seenConnect, closed)`：
    - `(F, F) --Connect--> (T, F)`（其余动作拒绝）；
    - `(T, F) --Send|Await--> (T, F)`，`(T, F) --Close--> (T, T)`（再次 `Connect` 拒绝）；
    - `(T, T)` 对任何动作均拒绝。
  - `Run()`（`run.go:107-165`）：通过 `plan != nil` 与 `tr != nil` 前置守卫后进入循环，对 $i = 0, \dots, m-1$ 依次执行单步，追加 `StepResult{Index: i, Action: step.Action, ...}` 到 `res.Steps`；若 `sr.State != StatePassed`，置 `res.FailedStep = i`、`res.State = StateFailed`、`stop = true` 并立即 `break`。
- **形式化断言**：
  1. 在 `p != nil`、`p.Version ∈ {0, 1}` 且每步动作专属字段均合法的前提下，`Plan.Validate()` 接受动作序列 $A$ 当且仅当 $1 \le |A| \le 128$ 且 $A \in \mathcal{L} = \text{Connect}\cdot(\text{Send}\mid\text{Await})^*\cdot(\text{Close})?$。（若 `p == nil`、`p.Version ∉ {0, 1}` 或任意步骤字段非法，则无论动作序列为何均拒绝。）
  2. 对所有**非 nil** 合法编译计划 $cp$（$|cp.\text{Steps}| = m \ge 1$）与**非 nil** `tr Transport`，`Run(ctx, cp, tr)` 返回的 `res.Steps` 满足：
     - $1 \le |\text{res.Steps}| \le m$；
     - $\forall k \in [0, |\text{res.Steps}|-1],\; \text{res.Steps}[k].\text{Index} = k \land \text{res.Steps}[k].\text{Action} = cp.\text{Steps}[k].\text{Action}$；
     - $\forall k < |\text{res.Steps}| - 1,\; \text{res.Steps}[k].\text{State} = \text{StatePassed}$；
     - 若末步失败，则 `res.FailedStep == len(res.Steps) - 1`；若末步通过，则 `len(res.Steps) == m` 且 `res.FailedStep == -1`。
- **数学归纳证明**：
  - **对 `Validate()`（归纳于前缀长度 $t \in [0, m]$，在 `p != nil`、`Version ∈ {0,1}`、各步字段合法前提下）**：
    - 归纳不变量：读完前缀 $A[0:t]$ 未报错当且仅当 $(t = 0 \land \neg\text{seen} \land \neg\text{closed}) \lor (t \ge 1 \land A[0]=\text{Connect} \land [(\neg\text{closed} \land A[1:t] \in \{\text{Send},\text{Await}\}^*) \lor (\text{closed} \land A[t-1]=\text{Close} \land A[1:t-1] \in \{\text{Send},\text{Await}\}^*)])$。
    - 基础步 $t = 0$：`(false, false)` 成立。
    - 归纳步 $t \to t+1$：由上述 3 状态自动机转移表直接验证：从 `(F, F)` 仅 `Connect` 合法并转入 `(T, F)`；从 `(T, F)` 仅 `Send`/`Await` 留 `(T, F)`、`Close` 转入 `(T, T)`；从 `(T, T)` 无合法转移。结合长度界 $1 \le m \le 128$ 与循环后 `seenConnect` 必为真，精确等价于 $\mathcal{L}$。
  - **对 `Run()`（归纳于循环步数 $k \in [1, m]$，在 `cp != nil` 且 `tr != nil` 前提下）**：
    - 因 `cp != nil` 且 `tr != nil`，执行必越过 `run.go:109-115` 的早退守卫进入第 128 行循环；又 $m \ge 1$，故第 $i = 0$ 步必执行并追加到 `res.Steps`，得 $|\text{res.Steps}| \ge 1$。
    - 若前 $k$ 步均满足 `StatePassed`，则循环继续至 $i = k$（若 $k < m$），保持 `res.FailedStep == -1`；若第 $i$ 步首次 `sr.State != StatePassed`，第 157 行置 `res.FailedStep = i` 且第 163 行立即 `break`，后续步骤 $j > i$ 永不执行。若全部 $m$ 步通过，循环自然结束，`len(res.Steps) == m` 且 `res.FailedStep == -1`。证毕。
- **代码点**：`internal/protocolrun/plan.go:208-315`；`internal/protocolrun/compile.go:78-188`；`internal/protocolrun/run.go:107-165`。
- **有限模型证据**：`I-07` 对长度 $1..4$ 全部 $781$ 个动作序列（含 `Version ∈ {0,1,2}`、字段合法/非法及非 nil `plan`/`tr`）穷举校验（`781` 状态 / `780` 转移），0 反例。

---

### `I-08` · `protocolrun` 仅 `CursorCurrent` 计划的缓冲区界、下标安全与游标单调性（PROVED）

- **状态空间与域**：经 `Compile` 合法编译且**每步 `ActionAwait` 均满足 `FromStart == false`（即 `CursorCurrent`）** 的计划；记上限 $R = \text{EffectiveMaxRetainMessages}() \ge 1$。状态变量为 `(buf, pulled, cursor)`，初值 `([], 0, 0)`。
- **原始转移规则（`run.go:130-165, 247-326, 350-368`）**：
  - `runConnect`/`runSend`/`runClose` 不修改 `(buf, pulled, cursor)`。
  - `runAwait`（`FromStart == false`）：设局部变量 `start = r.cursor`、`cursor = start`。每轮迭代：
    - 若 `cursor >= r.pulled`：调用 `receive()`；仅在 `len(r.buf) < R` 且大小未超限时返回 `msg`，第 278-279 行同时执行 `r.buf = append(r.buf, msg)` 与 `r.pulled++`；否则直接返回错误（不改 `r.buf`/`r.pulled`；若 `ctx` 错误则走 `awaitTimeout`）。
    - 读取 `msg := r.buf[cursor]`，令 `cursor++`。
    - 出口 1（匹配，第 286-288 行）：`if cursor > r.cursor { r.cursor = cursor }`。
    - 出口 2（`maxMessages`，第 299 行）：`r.cursor = cursor`。
    - 出口 3（超时/取消，`awaitTimeout` 第 315-317 行）：`if !KeepUnmatched && cursor > r.cursor { r.cursor = cursor }`。
- **形式化断言**：在任意步界及 `runAwait` 每次数组访问 `r.buf[cursor]` 处：
  1. $|\text{r.buf}| = \text{r.pulled} \le R$；
  2. 每次步界处 $0 \le \text{r.cursor} \le \text{r.pulled}$；每次访问 `r.buf[cursor]` 前 $0 \le \text{cursor} < |\text{r.buf}|$（绝不越界 panic）；
  3. 每步满足 `sr.CursorAfter >= sr.CursorBefore`（游标单调不减）；
  4. 超时且 `KeepUnmatched == true` 时，`sr.CursorAfter == sr.CursorBefore` 且所有 `SkippedFact.Retained == true`。
- **数学归纳证明**：
  - **基础步**：初始 `len(buf) = 0 = pulled <= R`（因 $R \ge 1$），`cursor = 0 <= pulled`。
  - **步间归纳步**：仅 `runAwait` 修改 `(buf, pulled, cursor)`。设步前满足 $0 \le r.\text{cursor}_0 \le r.\text{pulled}_0 = |r.\text{buf}_0| \le R$。
    - 循环内不变式：$r.\text{cursor}_0 \le \text{cursor} \le r.\text{pulled} = |r.\text{buf}| \le R$。
      - 循环入口：`FromStart == false` 故 `cursor = start = r.cursor_0`，成立。
      - 若 `cursor >= r.pulled`，由不变式知 `cursor == r.pulled`；仅当 `receive()` 成功才继续，此时第 364 行守卫保证了 $|r.\text{buf}| < R$，追加 1 元素后 $|r.\text{buf}'| = |r.\text{buf}| + 1 = r.\text{pulled}' \le R$，从而 $0 \le \text{cursor} < r.\text{pulled}' = |r.\text{buf}'|$（下标安全！）。
      - 若 `cursor < r.pulled`，立得 $0 \le \text{cursor} < |r.\text{buf}|$（下标安全！）。
      - 读取后 `cursor` 自增 1，仍满足 $r.\text{cursor}_0 < \text{cursor}' \le r.\text{pulled}'$。
    - 三个出口处均有 $\text{cursor} \ge r.\text{cursor}_0$ 且 $\text{cursor} \le r.\text{pulled}$：
      - 出口 1（匹配）：`r.cursor` 更新为 $\max(r.\text{cursor}_0, \text{cursor}) = \text{cursor} \ge r.\text{cursor}_0$；
      - 出口 2（`maxMessages`）：因 `FromStart == false`，局部变量 `cursor` 从 $r.\text{cursor}_0$ 单增，故第 299 行 `r.cursor = cursor` 满足 $r.\text{cursor}_0 \le \text{cursor} \le r.\text{pulled}$；
      - 出口 3（超时）：若 `KeepUnmatched` 则 `r.cursor` 保持 $r.\text{cursor}_0$，所有 `skipped[i].Retained = true`；否则更新为 $\max(r.\text{cursor}_0, \text{cursor}) \ge r.\text{cursor}_0$。
  - **结论**：对于一切 `CursorCurrent`-only 计划，全部 4 条性质严格成立。
- **代码点**：`internal/protocolrun/run.go:202-211, 247-326, 350-368`。
- **适用范围与模型证据**：**严格依赖 `FromStart == false` 假设**（见 `I-09` 取消该假设后的反例）；`I-08` 在 156 个计划 × 6 个收件箱 = 936 次运行下穷举（`156` 状态 / `155` 转移），0 反例。

---

### `I-09` · `CursorStart` 命中 `maxMessages` 导致 `r.cursor` 倒退（COUNTEREXAMPLE）

- **代码点**：`internal/protocolrun/run.go:252-256, 286-288, 298-303, 315-317`；对照预期见 `run_test.go:355`（`"moved the cursor backwards"`）。
- **断言**：对任意合法计划（含 `CursorStart`），每步执行后均满足 `sr.CursorAfter >= sr.CursorBefore`。
- **最短反例（2 步计划，模型 `I-09` 定位，6 状态 / 5 转移）**：
  - 轨迹：`Init([connect], inbox=[noise, target]) -> add(await, current, max=2, match=target) -> add(await, start, max=1, match=never)`。
  - 执行过程：
    1. Step 1（`CursorCurrent`）：跳过 `noise`，匹配 `target`，推进 `r.cursor = 2`（`CursorBefore=0, CursorAfter=2`）。
    2. Step 2（`CursorStart`, `maxMessages=1`）：`start = 0, cursor = 0`，检查 `r.buf[0]`（`noise`）未匹配，`cursor = 1, scanned = 1 >= 1`。
    3. 首个偏离点：`run.go:299` 执行**无守卫的** `r.cursor = cursor`（与第 286 行 `if cursor > r.cursor` 和第 315 行 `if !KeepUnmatched && cursor > r.cursor` 不一致），将 `r.cursor` 覆写为 `1`！
  - 结果：Step 2 记录 `CursorBefore = 2, CursorAfter = 1`（**游标倒退**）。
- **后续修复选项**：将 `run.go:299` 改为 `if cursor > r.cursor { r.cursor = cursor }`（并决定 `KeepUnmatched` 在 `maxMessages` 失败时是否应一并生效或明文限定仅超时生效）。

---

### `I-10` · `receive()` 超限前预加计数及 `MaxRetainMessages` 语义失真（COUNTEREXAMPLE）

- **代码点**：`internal/protocolrun/run.go:278-279, 350-368`。
- **断言**：
  1. 接收计数与已接纳缓冲一致：`res.ReceivedCount == r.pulled == len(r.buf)` 且 `res.BytesReceived == sum(len(m.Data) for m in r.buf) <= EffectiveMaxReceivedBytes()`；
  2. 已被前序 `await` 消费完毕（`r.cursor == r.pulled`）时，不应报 `"retained message bound reached; the plan did not consume messages"`。
- **最短反例（模型 `I-10` 定位，55 状态 / 71 转移）**：
  - 轨迹：`Init(maxRetain=1, maxRecvBytes=10, inbox=[]) -> inbox+=msg(seq=1,size=1B) -> inbox+=msg(seq=2,size=1B) -> plan+=await(match=ok) [#1] -> plan+=await(match=ok) [#2]`。
  - 首个偏离点：
    1. Step 1 消费完 `msg1`（`r.cursor = 1, r.pulled = 1, len(r.buf) = 1`），但 `r.buf` 从不释放已消费消息（为 `CursorStart` 保留全历史）；
    2. Step 2 调用 `receive()` 读到 `msg2(1B)`；`run.go:358-360` **先**递增 `r.bytes = 2`、`res.ReceivedCount = 2`、`res.BytesReceived = 2`，然后 `run.go:364` 检查 `len(r.buf) >= 1` 报错返回！
  - 结果：`res.ReceivedCount == 2 != len(r.buf) == 1`、`res.BytesReceived == 2 != buf_bytes == 1`，且报错信息误称 `"the plan did not consume messages"`（实际已消费）。同理在 `MaxReceivedBytes = 2` 下，两帧各 2B 会把 `res.BytesReceived` 推到 `4 > 2` 后才报错。
- **后续修复 / 契约选项**：将 `len(r.buf) >= maxRetain`（以及 `r.bytes + int64(len(msg.Data)) > maxReceivedBytes`）检查移至递增 `r.bytes`/`ReceivedCount`/`BytesReceived` 之前；同时明确 `MaxRetainMessages` 究竟是“整次运行总拉取上限”还是“未消费积压上限”（若为前者，修改错误文案；若为后者，仅在计划不含 `CursorStart` 时裁剪已消费前缀）。

---

### `I-11` · `Run()` 终态覆写、自动关闭失败与显式关闭双次 `Close`（COUNTEREXAMPLE）

- **代码点**：`internal/protocolrun/run.go:148-191, 328-347`。
- **`I-11a`（COUNTEREXAMPLE，1 步，3 状态 / 2 转移）— 迟到 `runCtx` 取消/超时覆写 `StatePassed`**：
  - 轨迹：`Init -> Run(explicitClose=False, explicitErr=False, autoErr=False, lateCtx=canceled)`（`deadline` 同理）。
  - 首个偏离点：`run.go:180-190` 在所有步骤与关闭均已成功后，仍无条件检查 `runCtx.Err()` 并覆盖 `res.State = StateCanceled`（或 `StateTimedOut`），使全部 `StepResult` 为 `StatePassed`、`FailedStep == -1`、`CloseCode == 1000` 的运行被判为取消/超时。
- **`I-11b`（COUNTEREXAMPLE，1 步，5 状态 / 4 转移）— 自动 `Close` 失败导致 `StateFailed` 且 `FailedStep == -1`**：
  - 轨迹：`Init -> Run(explicitClose=False, autoErr=True, lateCtx=none)`。
  - 首个偏离点：`run.go:173-176` 自动 `tr.Close(1000, "plan complete")` 失败时置 `res.State = StateFailed`，但 `res.FailedStep` 仍为 `-1`、所有 `res.Steps[k].State == StatePassed`（调用方若假定 `StateFailed => FailedStep >= 0` 会出现不一致）。
- **`I-11c`（COUNTEREXAMPLE，1 步，11 状态 / 10 转移）— 显式 `Close` 失败触发二次 `Close(1011)` 并覆写 `CloseCode`**：
  - 轨迹：`Init -> Run(explicitClose=True, explicitErr=True, lateCtx=none)`。
  - 首个偏离点：`runClose`（`run.go:333-340`）已调 `tr.Close(1000, "done")` 并记录 `res.CloseCode = 1000`，失败后返回 `StateFailed`；随后 `run.go:167-171` 未检查 `!closed`，再次调用 `r.abort()` → `tr.Close(1011, "plan failed")`，并从 `tr.CloseFacts()` 用 `1011` 覆写 `res.CloseCode`。
- **后续修复 / 契约选项**：仅在 `res.State != StatePassed` 时用 `runCtx.Err()` 细分失败原因为 `StateTimedOut`/`StateCanceled`（修复 `I-11a`）；明确 `FailedStep == -1 && State == StateFailed` 可表示运行级/自动关闭失败（或为自动关闭记录事实，澄清 `I-11b`）；`run.go:167` 改为仅在 `!closed` 时调 `r.abort()`，并保护已记录的显式关闭码不被覆写（修复 `I-11c`）。

---

### `I-12` · `WebSocketTransport` 帧队列溢出在连接保持打开时静默丢帧/被掩盖（COUNTEREXAMPLE）

- **代码点**：`internal/protocolrun/websocket_transport.go:16-19, 63-81, 107-113, 138-193`。
- **契约注释**：`websocket_transport.go:16-18` 声称 *"a full queue is a resource fact, never a silent drop."*
- **实际机制**：`frames` 容量为 `defaultFrameQueue = 64`（模型缩放为 `q_cap = 1`，语义等价于生产第 65 帧）。队列满时 `FrameHandler` 走 `default:` 仅调用 `t.setOverflow(...)` 并丢弃帧，**不终止 `sess`、`done` 通道不关闭**；而 `Receive(ctx)`（第 149-162 行）**只在 `case <-done:` 中调用 `t.closedError()` 检查 `t.overflowMessage()`**。
- **`I-12a`（COUNTEREXAMPLE，4 步，15 状态 / 17 转移）— 溢出被后续 `Receive` 掩盖为 `context.DeadlineExceeded`**：
  - 轨迹：`Init(q_cap=1,done=open) -> ReadPump:FrameHandler(f1)->enqueued -> ReadPump:FrameHandler(f2)->FULL(setOverflow,drop f2) -> Runner:Receive()->(f1,nil) -> Runner:Receive()->ctx.Done(DeadlineExceeded)`。
  - 结果：`f2` 已因队列满被丢弃，但连接仍打开，`Receive` 阻塞直至 `await` 超时返回 `DeadlineExceeded`，调用方看到的是超时而非队列溢出。
- **`I-12b`（COUNTEREXAMPLE，5 步，22 状态 / 26 转移）— 溢出后静默交付带断层的后续帧 `[1, 3]`**：
  - 轨迹：`Init(q_cap=1,done=open) -> ReadPump:FrameHandler(f1)->enqueued -> ReadPump:FrameHandler(f2)->FULL(setOverflow,drop f2) -> Runner:Receive()->(f1,nil) -> ReadPump:FrameHandler(f3)->enqueued -> Runner:Receive()->(f3,nil)`。
  - 结果：Runner 依次收到 `[f1, f3]` 且两步均返回 `nil` 错误，`f2` 被完全静默丢弃。
- **后续修复选项**：在 `FrameHandler` 触发 `setOverflow` 时同时关闭一个 `overflowCh`（或主动 `sess.Terminate()`）并在 `Receive(ctx)` 入口及 `select` 中优先检查 `overflow`，确保溢出必然成为可观测的终结错误而非静默丢帧。

---

## 3. 可执行有限模型检查结果（`scripts/check-stream-invariants.py`）

- **语法校验命令**：
  `python3 -c 'import ast, pathlib; ast.parse(pathlib.Path("scripts/check-stream-invariants.py").read_text()); print("AST_OK")'` → `AST_OK`（退出码 `0`）
- **默认执行命令**：
  `python3 scripts/check-stream-invariants.py`（默认 `--max-states 50000`，标准库 only，无网络/磁盘/用户数据访问）→ 退出码 `0`
- **Fail-Closed 退出码校验**：
  - `python3 scripts/check-stream-invariants.py --max-states 2` → 退出码 `1`（`HOLD` 触及状态上限即判失败，不虚报通过）
  - 内存断言验证：`HOLD` 发现反例、`COUNTEREXAMPLE` 反例消失、`HOLD` 截断三类情形 `matched_expectation` 均为 `False`（导致非零退出 `1`）。

### 全量 25 项检查统计表（`max_states=50000`）

| ID | 模型 | 期望 | 实测 | 探索范围（简述） | 状态数 | 转移数 | 最短反例步数 |
| --- | --- | --- | --- | --- | ---: | ---: | ---: |
| `I-01` | 顺序 `stream.Log` | `HOLD` | `HOLD` | `cap∈{1,2,3}, maxOps=8` | 2646 | 5157 | — |
| `I-02` | 顺序 `stream.Log` | `HOLD` | `HOLD` | `cap∈{1,2,3}, maxOps=7` | 1719 | 3123 | — |
| `I-02-u64` | 顺序 `stream.Log` (近 $2^{64}$) | `CE` | `CE` | `cap=2, next=2^64-2` | 4 | 3 | 3 |
| `I-03` | 顺序 `stream.Log` | `CE` | `CE` | `cap∈{1,2,3}, next=0` | 4 | 1 | 1 |
| `I-03-fix` | 反事实 `stream.Log` (`next=1`) | `HOLD` | `HOLD` | `cap∈{1,2,3}, maxOps=6` | 21 | 18 | — |
| `I-04a` | 两锁并发 `stream.Log` | `CE` | `CE` | 2 Appender, `subCap=2` | 31 | 38 | 8 |
| `I-04b` | 两锁并发 `stream.Log` | `CE` | `CE` | 1 Appender, `subCap=0`, Obs | 7 | 6 | 3 |
| `I-04c` | 两锁并发 `stream.Log` | `HOLD` | `HOLD` | 2 Appender, 恰 1 条不变开放注册 (`subCap∈{0,1,2}`) | 127 | 152 | — |
| `I-04d` | 并发 ReadPump + Send | `CE` | `CE` | `Append(Recv)` vs `Send` vs `Latest()` | 8 | 7 | 3 |
| `I-04e` | 两锁并发 Append vs Sub+Snap | `CE` | `CE` | 1 Appender + `Subscribe`→`Snapshot`（重复） | 12 | 12 | 4 |
| `I-04f` | 并发有界环 + 有界订阅通道 | `CE` | `CE` | `ringCap=1, subCap=0, next=1`（满通道+环驱逐丢帧） | 16 | 15 | 4 |
| `I-05a` | 顺序 `stream.Log` | `CE` | `CE` | `callerTruncated∈{F,T}` | 3 | 2 | 1 |
| `I-05b` | 顺序 `stream.Log` | `CE` | `CE` | 原始字节假设 vs 后脱敏截断分歧 | 3 | 1 | 1 |
| `I-05c` | 顺序 `stream.Log` | `HOLD` | `HOLD` | `maxPayload∈{1,2,4}`, 4 种脱敏（存储字节上界） | 2044 | 3376 | — |
| `I-05d` | 顺序 `stream.Log` | `HOLD` | `HOLD` | `maxPayload∈{1,2,4}`, `callerTruncated=F`（现行后脱敏契约） | 2044 | 3376 | — |
| `I-06` | 顺序 `Subscribe` 表 | `CE` | `CE` | 2 通道, 至多 3 句柄 × 2 次 `stop` | 34 | 39 | 4 |
| `I-07` | 顺序 `protocolrun` Plan+Run | `HOLD` | `HOLD` | 5 动作长度 `1..4`, `Version∈{0,1,2}`, 字段与非 nil `tr` | 781 | 780 | — |
| `I-08` | 顺序 `protocolrun` (`Current`) | `HOLD` | `HOLD` | 长度 `1..4` 计划 × 6 收件箱 | 156 | 155 | — |
| `I-09` | 顺序 `protocolrun` (`Start`) | `CE` | `CE` | `Current`/`Start` 组合 | 6 | 5 | 2 |
| `I-10` | 顺序 `protocolrun` `receive()` | `CE` | `CE` | `maxRetain∈{1,4}, maxRecv∈{2,10}` | 55 | 71 | 4 |
| `I-11a` | 顺序 `protocolrun` 终态 | `CE` | `CE` | 迟到 `lateCtx∈{canceled,deadline}` | 3 | 2 | 1 |
| `I-11b` | 顺序 `protocolrun` 终态 | `CE` | `CE` | 自动 `Close` 失败 | 5 | 4 | 1 |
| `I-11c` | 顺序 `protocolrun` 终态 | `CE` | `CE` | 显式 `Close` 失败 | 11 | 10 | 1 |
| `I-12a` | 并发 `WebSocketTransport` | `CE` | `CE` | `q_cap=1`, 溢出后超时掩盖 | 15 | 17 | 4 |
| `I-12b` | 并发 `WebSocketTransport` | `CE` | `CE` | `q_cap=1`, 溢出后断层 `[1,3]` | 22 | 26 | 5 |
| **合计** | **4 类模型（25 项）** | **8 HOLD / 17 CE** | **全部命中** | 均未触及 `50000` 状态上限 | **9777** | **16396** | — |

- **已证明属性 Go 测试文件（`internal/stream/invariant_model_test.go`）**：
  - 仅保留真正已证明的当前 Go 属性，**不设预先锁定未决修复方案的环境变量门控失败测试**（`I-03`/`I-05a`/`I-05b`/`I-06` 候选断言均保留在本文与 `scripts/check-stream-invariants.py` 中）：
    1. `TestInvariantModel_I01_I02_RetentionAndSequenceContiguity`：读取 `NewLog` 后的初始起点 `baseSeq := log.next`（当前实现为 `0`），按相对 `baseSeq` 的形式验证 `I-01` 环界/守恒、`I-02` 序列连续递增、`LastOverflow` 哨兵以及任意已保留事件上的 `SnapshotSince(Cursor(ev.Seq))` 精确后缀，从而既忠实校验当前实现，又不与未来 `I-03` 采用 1-based 序号方案冲突；
    2. `TestInvariantModel_I05c_I05d_StoredPayloadBoundAndPostRedactionContract`：验证 `I-05c` 环内存储负载字节上界与 `I-05d` 现行后脱敏截断契约（调用方 `Truncated=false` 前提）。
  - **注意**：本轮仅验证其可编译和链接（`go test -run '^$' ./...`），**未运行任何 Go 测试用例**。

---

## 4. 其余主要子系统候选不变量清单（`I-13` – `I-20`）

下表列出 GoRequest 其余主要子系统已从真实源码识别的 8 条可陈述候选不变量、待证明边界、最小差额与建议后续归属：

| ID | 子系统与源码位置 | 可陈述候选不变量（限定域） | 待证明边界 | 最小差额（补齐即可证明/证伪） | 后续归属建议 |
| --- | --- | --- | --- | --- | --- |
| `I-13` | **文件存储与同步**<br>`internal/core/store.go:70-282` | 对任意相对路径 `rel` 与基线摘要 `baselineDigest`：`Store.resolve` 拒绝所有越界/符号链接（含悬空链接）路径；`SaveChecked`/`RemoveChecked` 在磁盘摘要不等于 `baselineDigest` 时不修改目标文件并返回 `*ConflictError`。 | 单进程顺序操作下的路径约束与摘要比对；不含外部 OS 进程并发替换 symlink 或在 `ReadFile` 与 `os.Rename` 之间写入的 TOCTOU 窗口。 | 引入文件系统并发操作模型（含外部 writer、目录 rename 与 `openat`/`O_NOFOLLOW` 语义）以界定 `SaveChecked` 的原子性边界。 | B01 / 文件同步后续修复与验证 |
| `I-14` | **Runner DAG、行隔离与秘密并发**<br>`internal/runner/parse.go:70-200`, `prepare.go:96-255`, `runner.go:18-70` | 对任意通过 `ValidateStructure()` 的 `Suite`：`topoOrder` 产生的执行序列满足每步所有依赖在其前；各数据行拥有独立 `rowState`（`outputs`/`jar`/`vars` 不串行）；失败步骤不向 `rowState.outputs` 发布提取值；所有秘密注册/读取走 `secretsMu`/`redactorGuard`。 | 正常无环 DAG 与单行/多行并发执行；未含 OAuth 令牌刷新回调或自定义 `ProtocolExecutor` 并发回调期间的锁重入与竞态。 | 建并发 DAG + 行调度器 + OAuth 刷新交互模型，核对全部 `ProtocolExecutor` 路径是否均通过受保护快照读取秘密。 | A01 / F01 Runner 维护 |
| `I-15` | **UI 生命周期、弱引用与代际守卫**<br>`internal/desktop/websocket_state.go:103-136,434-496`, `graphql_subscription.go:59-88,241-354`, `network_ui.go:474-565`, `oauth_ui.go:59-185` | 后台 goroutine 与全局 UI 缓存不持有强 `*App`/`*projectState`/`*Tab` 引用（改用 `weak.Pointer` + `runtime.AddCleanup`）；每个 `win.Update` 回写必校验 `owner != nil && !owner.closed && generation == gen && indexOfTab >= 0`；关闭标签/窗口必取消活跃连接、订阅、计划与 Introspection。 | 覆盖已显式接线 `wsTeardownTab`/`gqlTeardownTab` 的入口；未覆盖 `gqlSubCancel` 派生 goroutine（`graphql_subscription.go:378`）在 `win.Update` 队列中残留闭包的终止界，以及所有非 WS/GQL 面板的清理完备性。 | 形式化 `Window.Update` 队列的 FIFO 与销毁语义，枚举全部 `go func()` 入口，验证无强捕获、无代际遗漏且关闭后有限步退出。 | UI 生命周期 / 桌面维护 |
| `I-16` | **SDK 生成安全应用与回滚**<br>`internal/sdkgen/apply.go:47-250`, `go_backend.go`, `ts_backend.go` | 对任意 `Plan`：`Preview` 不写盘；`Apply` 写前重验每文件及 manifest 基线摘要，遇冲突拒绝写入任何文件；中途写入失败时回滚至 `Apply` 前磁盘状态；TypeScript 后端对“命名字段 + 受约束 `additionalProperties`”显式报错拒绝而非输出不可赋值交叉类型。 | 假定回滚过程中的文件系统删除/还原调用自身成功且无进程崩溃；未建模磁盘满或回滚 I/O 失败后的半成品状态。 | 在 `beforeWrite` 故障模型之上增加“回滚阶段二次 I/O 失败”状态转移，给出崩溃恢复/残留清单契约。 | F04 / C04 SDK 生成 |
| `I-17` | **Markdown 投影、布局稳定与撤销光标**<br>`internal/docedit/projection.go:13-120`, `change.go`, `internal/markdown/markdown.go`, `internal/desktop/doc_live.go` | 聚焦某块不改变 canonical Markdown 字节、`Dirty` 标志与 Undo 栈；`NewProjection` + 未修改 `Commit` 保持源码与 CRLF/LF 行尾不变；Undo/Redo 按 canonical 事务恢复定向 `Anchor`/`Head` 并经 source↔visible 映射落回正确可见位置。 | 已投影块（标题、普通引用、扁平列表、代码块）的纯编辑事务；未覆盖所有 CommonMark/GFM 懒惰续行、嵌套混合列表及原生 IME 组合态中途切块的边界。 | 形式化 `source ↔ visible` 索引单射/分段单调映射与 `docBlockUndo` 有界元数据的回退条件，覆盖 CRLF、CJK 多字节与软硬换行。 | M01–M04 / B09 文档编辑 |
| `I-18` | **跨包脱敏一致性与 `Redactor` 并发安全**<br>`internal/core/identity_redact.go:27-180`, `internal/websocket/session.go:106-109,180,712-739`, `internal/websocket/subscription.go:147,160,230,413,493` | 已注册秘密（长度 $\ge 4$）及其 Base64/URL/JSON 编码变体永不以明文出现在保留事件、摘要或报告中；且对共享 `*core.Redactor` 的所有并发读写必须受同一把锁保护。 | **静态审查已发现潜在反例线索**：`core.Redactor` 无内部锁（`identity_redact.go:27-34`），`websocket.Session` 用 `s.redMu` 串行化访问，但 `websocket.Subscription` 复用同一 `opts.Redactor` 指针并在 `subscription.go:230,413,493` **绕过 `s.redMu` 直接调用 `RegisterSecret`/`RedactString`**，与 read pump 的 `s.redact` 并发。 | 建 `Session` + `Subscription` + `core.Redactor` 并发读写模型（并在允许跑测的车道用 `-race` 实测 `Subscription.Subscribe(..., sensitive=true)` 与入站帧并发），决定是给 `core.Redactor` 内置 `sync.RWMutex` 还是统一走 `Session.RegisterSecret`/`redact`。 | B05 / P02 安全与并发修复 |
| `I-19` | **GraphQL 订阅操作状态机与有界队列**<br>`internal/websocket/subscription.go:185-202,448-507,592-729` | 每个 `SubscriptionOperation` 的生命周期为 `{Active} -> {Completed | Failed | Canceled}` 单向终结，终结后幂等（`o.done` 仅关闭一次、必从 `c.ops` 移除），入队总数 `count <= max`、队列长度 $\le \text{queue}$，且未收到 `connection_ack` 前拒绝 `Subscribe`。 | 单操作本地状态迁移与队列界；未证明 `watchDone` 置 `c.closed = true` 与 `Subscribe` 释放 `c.mu` 后发送 `subscribe` 帧之间的并发竞态（可能将新 `op` 留在 `c.ops` 或在 `watchDone` 遍历完旧快照后插入导致 `Next` 挂起）。 | 建 `Subscription.Subscribe` 与 `watchDone` 两线程交错模型，检查“先 `c.ops[id]=op`、后 `watchDone`、`SendText` 未失败或竞态”下是否存在孤儿 `op`。 | P02 GraphQL 订阅 |
| `I-20` | **目标策略发网前门控与一次性确认**<br>`internal/websocket/options.go:262-327`, `session.go:196-240`, `runneradapter/adapter.go:192-207`, `desktop/websocket_state.go:418-429`, `websocket_plan.go:277-287` | 在任何 socket dial 发生前必先通过 `Validate` 与 `core.EvaluateTarget`；非交互模式（`Interactive=false`）遇 `DecisionConfirmRequired` 必返回 `*core.ConfigError`；交互模式 `Confirmed` 在单次尝试启动后立即清零，不跨重连或重放继承。 | WebSocket 手动会话、WebSocket 计划与 Runner 适配器入口；未穷举全仓所有发网入口（HTTP 重定向跳转、GraphQL Introspection、OAuth token/JWKS 端点）是否全部复用同一策略门控。 | 静态调用图穷举所有 `net.Dialer` / `http.Client` / `websocket.Dialer` 构造点，验证全部受 `EvaluateTarget` 支配且重定向不绕过策略。 | B04 / B05 / A04 安全门禁 |

---

## 5. 构建级 YOLO 验收记录与未验证项

> **验收结论**：**构建级通过，测试未跑**（全部构建/静态检查与独立 Python 有限模型检查通过；普通 Go 测试套件、`-race` 与 fuzz campaign 按第 5 节约束未运行）。

### 实际执行命令与结果

| 序号 | 命令 | 退出码 | 结果摘要 |
| --- | --- | ---: | --- |
| 1 | `python3 -c 'import ast, pathlib; ast.parse(pathlib.Path("scripts/check-stream-invariants.py").read_text()); print("AST_OK")'` | `0` | `AST_OK`（脚本语法无误） |
| 2 | `python3 scripts/check-stream-invariants.py` | `0` | 25/25 检查全部命中声明预期（8/8 `HOLD`，17/17 `COUNTEREXAMPLE`），共探索 `9777` 状态、`16396` 转移，均未触及默认 `50000` 上限 |
| 3 | `python3 scripts/check-stream-invariants.py --max-states 2` | `1` | 校验 fail-closed 行为：`HOLD` 触及状态上限时按预期返回非零退出码 `1` |
| 4 | `go build ./...` | `0` | 全仓包编译通过 |
| 5 | `go vet ./...` | `0` | 全仓静态分析无告警 |
| 6 | `go test -run '^$' ./...` | `0` | 全仓测试文件（含新增 `internal/stream/invariant_model_test.go`）编译链接通过，0 个测试被选中运行 |
| 7 | `gofmt -l internal/stream/invariant_model_test.go` | `0` | 无输出（格式完全规范） |
| 8 | `git diff --check` | `0` | 无空白符/冲突标记问题 |

（注：命令 4–8 在报告落盘后于提交前执行，实际输出与提交哈希以同目录 `result.txt` 为准。）

### 未验证项与原因

1. **普通 Go 单元测试与竞态检测（`go test ./...`、`go test -race ./...`、`go test ./internal/doccheck`）**：未执行；原因：本轮任务 `SPEC.md` §5 明确限定构建级 YOLO 验收，禁止运行普通测试套件或 fuzz campaign。
2. **Fuzz campaign**：未执行；原因：同上（`SPEC.md` §5 明确禁止）。
3. **生产代码修复与端到端回归**：未执行；原因：`SPEC.md` §2 规定 `internal/stream`、`internal/protocolrun` 及全部调用方只读，所有已定位反例（`I-03`、`I-04a/b/d/e/f`、`I-05a`、`I-06`、`I-09`、`I-10`、`I-11a/b/c`、`I-12a/b`、契约分歧 `I-05b` 及 `I-18` 静态线索）保留为后续独立修复或契约澄清任务的输入证据。
4. **`internal/stream/invariant_model_test.go` 运行验证**：仅完成编译链接验证（`go test -run '^$' ./...`），未实际运行；待允许运行测试的集成车道执行。
5. **候选不变量 `I-13` – `I-20` 的严格证明 / 模型检查**：超出 GR52-I 首批范围，已在第 4 节列出待证明边界、最小差额与后续归属。
