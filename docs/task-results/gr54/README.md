# GR54 抓包实机验收

2026-12-12，在 macOS 27.2.1（26B131）Apple Silicon 上用 Go 1.27.4、MyGo 0.7.4 核验。基线 `ea324df`，修复见 `32ce127`。对应[跨平台验收矩阵](../../gr53-acceptance.md)。

## 安装包与窗口

按发布流程分别暂存 arm64、amd64 helper，构建 0.1.0 临时签名 DMG，执行发行清单校验、hdiutil verify、只读挂载、复制、卸载及 codesign 深度严格校验。两个包均通过。用独立 HOME 和示例项目启动包内程序，按进程确认可见的 1320 × 860 窗口，正常退出，退出码均为 0。启动器输出过 sandbox_extension_issue_file_to_process 权限警告，原因待查，未阻止窗口显示。amd64 由 Rosetta 运行，未在 Intel 硬件上验证。未替换已安装应用，未验证浏览器下载隔离、Finder 首开或公证。

下面的交互验证使用 arm64 应用副本，以临时 Go overlay 在 MyGo 窗口线程调用真实抓包控制器。没有替换会话、平台后端或代理实现。图像来自窗口自身的 CapturePage，未使用鼠标或系统录屏。自动化驱动没有加入安装包。

## 代理实测

以本机回环上的 HTTP 与 TLS 目标各接收一次 POST，两个请求均收到预期的 201 和正文。TLS 客户端只信任测试服务证书。上游均为本地模拟服务。表内计数为每轮增量。

| 窗口快照 | 目标请求 | HTTP 上游 | SOCKS5 上游 | HTTP 上下行正文 | CONNECT 上下行 |
| --- | ---: | ---: | ---: | --- | --- |
| [直连](direct.png) | 2 | 0 | 0 | 8 / 8 B | 1768 / 2647 B |
| [HTTP 代理](http.png) | 2 | 2 | 0 | 8 / 8 B | 1768 / 2647 B |
| [SOCKS5](socks5.png) | 2 | 0 | 2 | 8 / 8 B | 1768 / 2647 B |

每轮界面有两条已结束记录，目标仅含主机与端口。HTTP 显示 201，CONNECT 只显示隧道结果。清空后记录数归零，停止后同一端口立即可绑定。第四次启动时保持一条 CONNECT 活动连接并关闭项目窗口，会话结束，两端读到 EOF，端口可复用。测试前后系统代理、DNS、默认路由的网关与接口、utun 名称列表摘要一致。

额外观察到客户端请求强制关闭时，HTTPS 响应可以完整返回，而隧道读取报告 ECONNRESET。此时保留传输失败记录。双向复制成功、仅重复关闭写端返回 ENOTCONN 的误报已修复。两者分别由 `TestRelayDisconnectAfterEOF` 覆盖。

## macOS TUN

[原生窗口的失败提示](tun.png)来自指定文档示例地址 192.0.2.12 后的真实启动请求。应用副本在受保护路径检查处返回 ErrComponent，释放会话后可切回本机代理。单独检查两个 DMG 的助手，均为 ad-hoc 且无 TeamIdentifier，均不满足后端要求的 Apple 签名与标识。本机可用代码签名身份数为 0。

当前版本没有注册可在系统设置里审批的后台服务。需要同一 Apple 团队签名的桌面和助手、管理员保护的安装位置、针对固定助手的预授权，以及通过 enN 的可用目标路由。未弹出密码框，未进入管理员拒绝分支，未创建 utun、安装路由或实际转发 TUN TCP/UDP。受信启动、回收、异常退出及 VPN 共存仍待验。

## 可重复检查

- Claude Code 在基线上执行 `go test -count=1 -v ./cmd/gorequest-tun-mac ./internal/doccheck` 和 `go test -count=1 -run TestMac -v ./internal/capture`，8 项通过。平台测试使用内存路由消息及 socketpair。
- 首轮实跑暴露 HTTP 逐跳响应头过滤、CONNECT 半关闭回包、窗口测试并发读取和 TLS 关闭误报。修复后 `go test -p 4 -count=1 -timeout=180s ./...` 与 `go vet -p 4 ./...` 通过。
- `go test -p 3 -race -count=4 -timeout=180s -run '^(TestGR53|TestProxy|TestStack|TestMac|TestCapture|TestRelay)' ./internal/desktop ./internal/capture ./cmd/gorequest-tun-mac` 通过。
- 两架构分别以 `CGO_ENABLED=0 GOARCH=arm64` 和 `CGO_ENABLED=0 GOARCH=amd64` 执行 `go test -count=60 -run '^TestProxyTLSViaConnect$' ./internal/capture`，三出口均通过。Rosetta 下 capture 和 mac helper 整包通过。Windows 两架构仅交叉构建。
