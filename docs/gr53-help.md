# 抓包帮助（草案） / Capture Help (Draft)

> 状态：设计目标与使用说明草案，用于 GR53 抓包与出口能力的待验收文档。本文不表示相关功能已发布、已实测或已通过验收。
> Status: draft design intent and usage notes for the pending GR53 capture and exit work. Nothing here claims a shipped, measured, or accepted feature.

本页说明 GoRequest 项目窗口中的抓包入口。菜单、字段和按钮名称以实际版本为准；未确认的控件只描述操作意图。抓包前请按下面的顺序阅读。
This page describes the capture entry in a GoRequest project window. Menu, field, and button names follow the actual build; unconfirmed controls are described by intent only. Read the sections in order before capturing.

## 一、第一次使用

1. 在项目窗口打开抓包面板，显式选择一种接入方式和一种出口，再开始。应用先校验并冻结配置；更换出口前必须先停止。
2. 两类接入方式：本机显式 HTTP 代理；仅针对一个用户指定 IPv4 主机的 TUN 会话。三类出口：直连、HTTP 上游代理、SOCKS5 出口。
3. 桌面应用以普通用户权限运行；不要为抓包把整个桌面应用或系统会话提升为管理员。
4. 本页按设计目标书写。构建级检查不等于平台实机、权限弹窗、VPN 共存或异常退出恢复已经验证。

## 二、两类接入方式

- 本机显式 HTTP 代理：会话只在本机回环地址监听，局域网其他设备不能连接；客户端应用必须显式把 HTTP 代理指向该监听地址，应用不会修改系统代理设置。
- 本机显式 HTTP 代理支持普通 HTTP 请求和 HTTP CONNECT 隧道；CONNECT 让 TLS 连接穿过代理；监听地址与端口只对本次会话生效，停止后释放。
- 单目标 TUN 会话：只接入用户指定的一个 IPv4 主机；开始前显示本次范围，包括该主机与选定出口。
- 进入 TUN 的 TCP 流量由选定出口转发，首版不支持 IPv6 TUN、全局接管或按应用分流；抓包自身与出口流量不进入会话，启动依赖平台组件与授权，拒绝或缺失时抓包不启动，代理入口仍可用。

## 三、三类出口

- 直连：由本机网络直接连接目标，不经过上游；TUN 的 UDP 仅在直连下支持。
- HTTP 上游：普通 HTTP 与 CONNECT 都交给指定上游；上游不可达或拒绝时请求失败并标记出口原因。
- SOCKS5：首版承载 TCP；UDP 不经 SOCKS5 转发，代理出口下的 UDP 被显式阻断并标记。
- 选定出口不可用时请求明确失败；不会静默改为直连，也不会改走其他出口。

## 四、作用域与系统状态

- 抓包只影响所选接入方式与出口；系统代理、DNS 与默认路由保持用户原样。
- TUN 只接入指定主机；停止或关闭窗口时回收本次创建的设备与路由。
- 目标已有冲突路由时，保留用户原配置并中止，不覆盖既有条目；与 VPN 无法安全共存时同样中止并说明原因。

## 五、显式配置与冻结

- 接入方式与出口在开始前显式选择并冻结，运行中不热切换。
- 更换出口先停止当前会话，再重新选择并启动。
- 出口上游地址必须与抓包监听地址不同；相同时拒绝启动，避免流量绕回自身。

## 六、协议行为、HTTPS 可见范围与状态区分

- 本机 HTTP 代理：可见方法、目标、状态、时长与双向字节；正文默认不保存。
- HTTP CONNECT：记录隧道建立结果、目标主机与端口、时长和字节数。
- HTTPS：不安装系统根证书，不解密正文；方法、路径、头和正文不可见，只保留隧道元数据。
- TUN：TCP 与 UDP 可见连接元数据；TLS 内容保持端到端加密。
- UDP：首版只在 TUN 直连下支持；HTTP 上游与 SOCKS5 出口下显式阻断并标记。
- 隧道状态码描述抓包路径能否建连，例如拒绝、上游不可达、授权失败或 UDP 被阻断。
- 业务状态码是目标服务返回的 HTTP 状态；两者分列显示，不互相代替。
- CONNECT 成功只代表隧道建立；HTTPS 的业务状态在抓包中不可见，不能用隧道状态推断业务结果。

## 七、隐私与记录

- 记录接入方式、目标、选定出口、实际结果、时长与双向字节，支持筛选和清空。
- 记录在内存中有界；默认不保存查询值、敏感头、凭证和正文；清空后不保留可恢复副本。
- 不引入 HTTPS 解密、系统根证书或凭据采集；帮助与验收只使用合成样例，不记录本机账号或真实流量。

## 八、停止与恢复原状

- 停止抓包或关闭窗口时，取消所有活动连接，回收平台设备与本次创建的路由。
- 停止后系统代理、DNS 与默认路由应保持启动前状态；本文不提供修改系统默认路由或系统代理的命令。
- 异常退出后，重新打开应用时检查并恢复上次会话创建的资源；具体入口以实际界面为准。
- 恢复失败时不要手工修改系统路由，保留错误信息并按界面提示处理或反馈。

## 九、常见故障

| 现象 | 含义与处理 |
| --- | --- |
| 客户端列表为空 | 客户端没有显式指向监听地址；配置 HTTP 代理后再试 |
| 监听失败 | 端口被占用；停止占用或更换端口，应用不自动结束其他进程 |
| 拒绝权限或授权失败 | TUN 不启动，代理入口仍可用；按平台组件授权流程重试 |
| 组件缺失或架构不符 | 显示原因；使用应用随附或官方签名组件，代理入口仍可用 |
| 上游不可达或被拒绝 | 请求明确失败，不会改走直连；检查上游地址与网络 |
| 目标已有路由或 VPN 冲突 | 保留原配置并中止；解除冲突后重试 |
| UDP 被阻断 | 代理出口的首版限制；改用 TUN 直连或接受标记 |
| 隧道成功但业务失败 | 抓包只记录隧道；业务状态在目标侧核对 |

## 十、能力边界

- 首版不提供：全局接管、按应用分流、IPv6 TUN、HTTPS 解密、SOCKS5 UDP。
- TUN 不可用时本机显式 HTTP 代理仍可用；代理入口需要客户端显式配置。
- 平台、架构与打包范围以 [README](../README.md) 和 [发布工作流](../.github/workflows/release.yml) 为准。

---

# Capture Help (Draft)

Status: draft design intent and usage notes for the pending GR53 capture and exit work. Nothing here claims a shipped, measured, or accepted feature.

This page describes the capture entry in a GoRequest project window. Menu, field, and button names follow the actual build; unconfirmed controls are described by intent only. Read the sections in order before capturing.

## 1. First use

1. Open the capture panel in a project window, choose one access mode and one exit explicitly, then start. The app validates and freezes the configuration; stop before changing the exit.
2. Two access modes: a local explicit HTTP proxy, or a TUN session limited to one IPv4 host chosen by the user. Three exits: direct, HTTP upstream proxy, and SOCKS5 exit.
3. The desktop app runs with normal user privileges; never elevate the whole app or the system session to capture traffic.
4. This page states design intent. Build-level checks do not verify on-device traffic, permission prompts, VPN coexistence, or recovery after an abnormal exit.

## 2. Two access modes

- Local explicit HTTP proxy: the session listens on the local loopback address only; other devices on the LAN cannot connect. Client apps must explicitly point their HTTP proxy at the listen address; the app never changes system proxy settings.
- Plain HTTP and HTTP CONNECT are supported; CONNECT lets TLS connections traverse the proxy. The listen address and port apply to this session only and are released on stop.
- Single-target TUN session: only the one IPv4 host chosen by the user is captured; the scope is shown before start.
- TCP traffic entering TUN is forwarded through the selected exit, and the first release has no IPv6 TUN, global takeover, or per-app split; the capture process's own traffic and the selected exit's traffic stay out of the session. Starting needs the platform component and authorization; if denied or missing, capture does not start and the proxy entry remains usable.

## 3. Three exits

- Direct: connect to the target from the local network with no upstream; TUN UDP is supported only with this exit.
- HTTP upstream: plain HTTP and CONNECT go to the given upstream; if it is unreachable or refuses, the request fails and the exit reason is recorded.
- SOCKS5: the first release carries TCP; UDP is not forwarded through SOCKS5 and is explicitly blocked and marked under proxy exits.
- If the selected exit is unavailable, the request fails explicitly; it never silently switches to direct or another exit.

## 4. Scope and system state

- Capture affects only the selected access mode and exit; system proxy, DNS, and the default route stay as the user set them.
- TUN captures the specified host only; stop or window close releases the device and routes created by this session.
- If the target already has a conflicting route, the session keeps the user's configuration and aborts; it also aborts when VPN coexistence is unsafe, with a reason.

## 5. Explicit configuration and freezing

- The access mode and exit are chosen and frozen before start; they do not change while running.
- To change the exit, stop the current session first.
- The upstream exit address must differ from the capture listen address; if equal, the session refuses to start to avoid a loop.

## 6. Protocol behavior, HTTPS visibility, and status distinction

- Local HTTP proxy: method, target, status, duration, and bytes in both directions are visible; bodies are not saved by default.
- HTTP CONNECT: tunnel result, target host and port, duration, and byte counts are recorded.
- HTTPS: no system root CA is installed and bodies are not decrypted; method, path, headers, and body are invisible, leaving tunnel metadata only.
- TUN: TCP and UDP connection metadata is visible; TLS content stays end-to-end encrypted.
- UDP: first release supports it only through TUN with the direct exit; HTTP upstream and SOCKS5 exits block and mark it.
- Tunnel status codes tell whether the capture path could connect, such as refusal, unreachable upstream, authorization failure, or blocked UDP.
- Business status codes are the HTTP status returned by the target service; the two are displayed separately.
- A successful CONNECT means only that the tunnel was established; HTTPS business status is not visible to capture and must not be inferred from the tunnel.

## 7. Privacy and records

- Records cover access mode, target, selected exit, actual result, duration, and bytes in both directions, with filtering and clearing.
- Records are bounded in memory; query values, sensitive headers, credentials, and bodies are not saved by default; clearing leaves no recoverable copy.
- No HTTPS decryption, system root CA, or credential collection is introduced; help and acceptance use synthetic samples only, never local accounts or real traffic.

## 8. Stopping and restoring

- Stopping capture or closing the window cancels all active connections and releases platform devices and routes created by the session.
- After stop, system proxy, DNS, and the default route should match the pre-start state; this page gives no commands to change the system default route or proxy.
- After an abnormal exit, reopening the app checks and restores resources from the previous session; the exact entry follows the actual UI.
- If recovery fails, do not edit system routes by hand; keep the error and follow the UI or report it.

## 9. Common failures

| Symptom | Meaning and handling |
| --- | --- |
| Empty client list | The client does not point at the listen address; configure its HTTP proxy and retry |
| Listen failure | The port is in use; free it or change ports; the app does not kill other processes |
| Permission or authorization denied | TUN does not start and the proxy entry stays usable; retry the platform authorization flow |
| Missing component or arch mismatch | The reason is shown; use the bundled or officially signed component; the proxy entry stays usable |
| Upstream unreachable or refusing | The request fails explicitly and never falls back to direct; check address and network |
| Existing target route or VPN conflict | The original configuration is kept and the session aborts; resolve the conflict and retry |
| UDP blocked | First-release limit of proxy exits; use TUN with direct or accept the mark |
| Tunnel succeeded, business failed | Capture records the tunnel only; check business status on the target side |

## 10. Limits

- Not in the first release: global takeover, per-app split, IPv6 TUN, HTTPS decryption, and SOCKS5 UDP.
- When TUN is unavailable, the local explicit HTTP proxy remains usable; the proxy entry requires explicit client configuration.
- Platforms, architectures, and packages follow [README](../README.md) and the [release workflow](../.github/workflows/release.yml).
