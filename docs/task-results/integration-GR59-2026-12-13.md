# GR59 集成报告（2026-12-13）

## 1. 背景与共同基线

用户要求在 GR58 抓包基础上补齐 Wireshark 式能力：应用层协议嗅探、逐包检查与 Hex/ASCII、PCAP 导出/打开、本地抓包历史。按 `/orchestrator` YOLO 预设执行（默认模型、构建级验收、跳过权限确认），共同基线为 `1691669`（冻结 `internal/capture/inspect_types.go`、`inspect_api.go` 及 Record/Session 只读扩展）。由 agy（Herdr `t1nc`）在专用 space `sp5ff33cca3d45e71c659b657df5f1bdf2` 启动六路 worktree；最难的协议嗅探引擎交 Codex，其余交 Claude Code。

## 2. 分支、提交与合并

| 任务 | 分支 / worktree | 功能提交 | 合并提交 | 范围 |
| --- | --- | --- | --- | --- |
| GR59-S | `codex/gr59-s` / `../.worktrees/gr59-s` | `e3ccd3a` | `e2157f4` | 协议嗅探（HTTP/TLS/SSH/DNS、QUIC Initial）、有界包存储与实时接线 |
| GR59-P | `claude/gr59-p` / `../.worktrees/gr59-p` | `8f007da`、`7a5090c` | `3e7fd24` | Wireshark 兼容 PCAP 编解码与离线流重组 |
| GR59-H | `claude/gr59-h` / `../.worktrees/gr59-h` | `d31061c` | `b860105` | 本地抓包历史存储 |
| GR59-F | `claude/gr59-f` / `../.worktrees/gr59-f` | `8291908` → `bb785a5` | `4284b87` | IPv4/TCP/UDP 头解析、Hex/ASCII、包过滤 |
| GR59-D | `claude/gr59-d` / `../.worktrees/gr59-d` | `c29bbff` | `97f31e0` | 中英文帮助与验收矩阵 |
| GR59-U | `claude/gr59-u` / `../.worktrees/gr59-u` | `7ebcb8e` → `651c9e5` | `9ba7d00` | 抓包详情/逐包/Hex 面板、导出/打开 PCAP、历史抽屉 |

`GR59-S/P/H/F` 由原编排会话 agy 在 2026-12-13 20:54–20:55 合入；随后 agy 撞上 5 小时第三方用量上限停摆。`GR59-D`、`GR59-U` 由接管会话继续合入。U 合并时 `LESSONS.md` 产生冲突：保留 main 已有三条教训，在末尾追加 U 的新教训及其 Seen 行。

## 3. 返工记录

- **GR59-F**：`8291908` 的 `parsePacketView` 只看版本半字节，代理模式明文 HTTP 载荷（`GET `、`HTTP/1.`）被误判为 IPv4。`bb785a5` 结合记录来源与 TCP/UDP 协议字节修正，并补回归与 LESSONS。
- **GR59-U**：`7ebcb8e` 创建的 request 草稿 Tab 没有 `Entry`，`requestFromTab`/`saveTab` 均拒绝，草稿不能发送或保存。`651c9e5` 改为持有仅内存的 `*core.RequestEntry`（空基线、不写盘、不进 `project.Requests`），并补测试与 LESSONS。

## 4. 合并期间发现并修复的集成缺陷

合入后在主树首次实际运行 `TestGR59CaptureInspectFlowPacketsAndHex`（U 交付时按构建级只编译、从未运行），失败：

- 现象：点击「在请求页打开」后仍停在 `/capture`，调试输出 `selected=true loc="/capture" tabs=0`，即按钮回调从未触发。
- 根因：按钮位于 `MaxHeight(210)` 的 HTTP 交换 Scroll 内容末尾；完整交换渲染后按钮滚出可视区，`ui.Tester.Click` 能按文本找到元素但点击落不到按钮上。
- 修复：将主操作固定在滚动区外的右对齐行，提交 `fix(capture): keep the Open in Requests action outside the exchange scroll`（本文件所在提交）；重跑 GR59 定向测试全部通过。
- LESSONS.md 已记录该类问题（滚动区主操作可见性 + 集成必须实际运行新增 UI 用例）。

## 5. 验证

合并及修复后在 main 实际执行并全部退出 0：

- `gofmt -l`（本次改动文件无输出；全仓另有 6 个历史未格式化文件，与本次变更无关）
- `go build -p 2 ./...`
- `go vet -p 2 ./...`
- `go test -p 2 -exec=/usr/bin/true -run '^$' ./...`（仅编译测试）
- `CGO_ENABLED=0` 交叉构建 `darwin/amd64`、`windows/amd64`、`windows/arm64`
- `go test -count=1 -run 'TestGR59' ./internal/capture ./internal/desktop`（定向用例实际运行通过）
- `go test ./internal/doccheck`

## 6. 未验证边界

- 未运行全量 `go test` / `-race`；未做真实窗口、系统文件对话框、真实 .pcap 与 Wireshark 往返、实机抓包验证。
- [gr53-acceptance.md](../gr53-acceptance.md) 中 GR59 的 I-01–I-06 保持「待验」，不因合入或构建通过而勾选。
- 未 push；未替换已安装 App、Helper 或系统路由配置。

## 7. 清理

各 agent 交付的 `result.txt` 已保存为 `docs/task-results/gr59/GR59-{S,P,H,F,D,U}.txt`，随后：

- 六个 worktree 删除未跟踪 `SPEC.md`/`result.txt` 后，以不带 `--force` 的 `git worktree remove` 移除；六个已合并分支以 `git branch -d` 删除。
- 关闭本轮派生专用 Herdr space `sp5ff33cca3d45e71c659b657df5f1bdf2`（终端 `t1nk`、`t1nm`、`t1nn`、`t1np`、`t1nq`、`t1nr`，返回 `ok:true`）；保留编排会话 agy（`t1nc`，因额度上限停摆）、本接管会话及其他用户终端。
- 当前仅剩主 worktree 与 `main` 分支；未操作远程。
