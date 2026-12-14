# GR61 动效复用与手验步骤

抓包详情不再维护自己的入场/切换动画，直接复用请求工作区已有的两个动效 API。

## 复用 API

| API | 位置 | 用途 | 现有调用方 |
| --- | --- | --- | --- |
| `uikit.RowTransition(order)` | `internal/desktop/uikit/motion_rows.go` | 列表行入场：`SpringExpand` 弹簧 + 4 DIP 上浮淡入，`order` 控制每行 20ms 错峰 | 请求树 `requestRow`/`folderNode`/`docRow`；抓包包列表 `gr59RenderCapturePacketRow` |
| `uikit.TabContent(c, selected, children)` | `internal/desktop/uikit/tabs.go` | 页签内容切换：200ms 淡入 + 4 DIP 上移，仅在 `selected` 变化时播放，只构建当前页 | 请求区 `workspace.go`；抓包详情主页签（Overview/Hex/HTTP）与二级 Hex 模式 |

约束与实现要点：

- `TabContent` 的子内容必须把可编辑/选择状态放在视图外（抓包详情放在 `gr53CaptureController`），这样切走再切回不丢状态；只有选中页被构建，快速切换不会叠页。
- 抓包详情的页面 `Scroll` 使用固定 `Key`（`gr59-inspect-page`），页签工具行（Hex 模式切换、复制图标、在请求页打开）在滚动区外按需出现，因此切页保留滚动位置，主要操作也不会被长内容滚出可视区。
- 包列表行以稳定包序号 `Seq` 作为 `Key`，刷新计数或重新渲染同一列表不会重播整表入场；新包只入场一次。错峰序号由 `gr61StaggerOrder` 截断到 `gr61InspectStaggerMax`（10），整表最多约 200ms。
- 行 hover/press/选中背景使用 `uikit.AnimHoverRow`（100ms）做颜色过渡。
- 全部动画来自 `ui.AnimateTo`/`ui.ElementTransition`，因此自动遵守 `ui.Preferences.ReduceMotion`；动画结束后不再请求帧。

## 复制图标契约

- 值/区块标题旁的复制图标由 `gr61CopyIconButton`（`internal/desktop/gr61_inspect_copy.go`）绘制：26×26 点击区、14px `uikit.IconCopy`、无障碍名称与 tooltip 同一文本，禁用先于 `ActionCursor`。
- 每个动作的 label 必须能区分语义：记录、目标、请求、响应、Hex、文本直接使用对应 `m.InspectCopy*`；字段和重复 header 用 `m.InspectCopyValue + " " + 字段名/header 名`。
- 点击后才构造待复制文本，复制内容始终取自完整捕获数据或原格式化函数，不从截断展示文本反取。
- 短值图标紧跟值后 4–8 DIP；长值截断而图标不收缩。

## 手验步骤（本轮未执行）

1. 亮色与暗色下打开抓包页，选中一条有包的流，分别用「停靠下方」和「在大窗口查看」打开详情。
2. 确认主页签选中项文字清晰可读（亮色为深色字），切换 Overview/Hex/HTTP 时内容淡入上移，胶囊滑动期间两个页签文字都可见。
3. 切到 Hex，滚动长 dump 后再切回 Overview，再切回 Hex：模式切换、两个复制图标与「在请求页打开」始终停留在滚动区外；滚动位置不被强制重置。
4. 悬停/按住包列表行观察背景过渡；新包到达时只有新行入场，同一包刷新不重播。
5. 依次点击记录、目标、字段、每个 header、请求、响应、Hex、文本复制图标，粘贴核对完整原文；构造同名重复 header 时按出现次序复制各自的值。
6. 窄窗（<840 DIP）重复 2–5，确认图标缩放与点击区正常。
7. 系统开启「减少动态效果」后重复 2–4：切换立即到位，不再请求动画帧。
