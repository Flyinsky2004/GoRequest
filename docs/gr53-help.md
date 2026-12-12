# 抓包帮助（草案） / Capture Help (Draft)

> 状态：设计目标与使用说明草案，依据当前已提交的抓包契约和本轮 Helper 目标流程核对修订，仍属待验收文档；macOS 13+ 的 Helper 安装与系统批准流程尚未实机验证，不表示功能已发布、已实测或已通过验收。
> Status: draft design intent and usage notes, checked against the committed capture contracts and the helper target flow described here; still pending acceptance. The macOS 13+ helper install and approval flow has not been verified on device, and this is not a shipped, measured, or accepted feature.

本页说明 GoRequest 项目窗口中的抓包入口。菜单、字段和按钮名称以实际版本为准；未确认的控件只描述操作意图。抓包前请按顺序阅读。
This page describes the capture entry in a GoRequest project window. Menu, field, and button names follow the actual build; unconfirmed controls are described by intent only. Read the sections in order before capturing.

## 一、第一次使用

1. 在主界面左上角切换到「抓包」页（与「请求」并列）；项目菜单中的抓包入口仍然保留。抓包会话不随切页停止，切回「请求」时仍能看到运行提示。
2. 显式选择一种接入方式和一种出口，再开始；应用校验并冻结配置，更换出口前必须先停止。
3. 两类接入方式：本机显式 HTTP 代理；仅针对一个用户指定 IPv4 主机的 TUN 会话。三类出口：直连、HTTP 上游代理、SOCKS5。
4. 桌面应用以普通用户权限运行；TUN 授权由固定平台组件完成，不要把整个桌面应用提升为管理员：
   - macOS 13+：在 TUN 区显式点击「安装 Helper」，再在系统设置的「登录项与扩展」中批准；应用不要求管理员密码，进入抓包页也不会自动弹出权限框。
   - macOS 12：仅支持原有的管理员预部署方式，没有安装按钮。
   - Windows：沿用原签名组件与 UAC 同意流程，没有 Helper 安装步骤。
5. TUN 区会区分未安装、待批准、已批准、签名不符、旧系统与不可用；已批准只表示系统允许使用该服务，不表示网卡已经启动。
6. 当前公开发行包（macOS ad-hoc 签名、Windows 未签名）不满足 TUN 信任条件，TUN 区会显示签名不符并说明原因，只能使用代理入口；只有位于 /Applications 的完整受信 App 才能安装并请求批准。构建级检查不代表实机验证。

## 二、两类接入方式

- 本机显式 HTTP 代理：只监听 127.0.0.1 的 1–65535 端口，客户端须显式指向该地址；应用不修改系统代理。
- 支持普通 HTTP 与 HTTP CONNECT；监听地址和端口只在本次会话有效，停止后释放。
- 单目标 TUN 会话：只接入一个用户指定的 IPv4 单播主机，拒绝回环、链路本地、0/8、240/4 及本机地址；开始前显示范围。
- TUN 需要受信部署：macOS 13+ 使用 /Applications 完整 App 内随附的 Helper（桌面标识 local.gorequest.desktop，Helper 与 LaunchDaemon 标识 local.gorequest.desktop.tun-mac），桌面与 Helper 须同一 Apple 团队签名，由用户显式安装并在系统设置批准后按需启动；macOS 12 沿用管理员预部署的固定 helper。Windows 桌面与 helper 须同一受信叶证书，wintun.dll 须为同架构官方签名文件并经 UAC 同意。
- 目标须已有经原网络接口（macOS 为 enN）的可用路由；已有主机路由或网关冲突时拒绝启动并保留原配置；现有 Wintun 冲突按实现检测并可能拒绝，均不覆盖或接管用户配置。抓包自身与出口流量不进入会话。

## 三、三类出口

- 直连：本机网络直接连接目标，不经上游；TUN 的 UDP 只在直连下支持。
- HTTP 上游与 SOCKS5 上游均为无认证 host:port；HTTP 上游承载普通 HTTP 与 CONNECT，SOCKS5 承载 TCP，均不承载 UDP。
- 选定出口不可达或被拒绝时请求失败并记录固定错误类别；不会静默改走直连或其他出口。

## 四、作用域与系统状态

- 抓包只影响所选接入方式与出口；系统代理、DNS 与默认路由保持用户原样。
- Helper 安装与批准只影响 TUN 服务是否可用，不修改系统代理、DNS 或默认路由；拒绝或撤销批准不会提升应用权限。
- TUN 只接入指定主机；停止或关闭窗口时只释放本次创建的设备与路由，清理失败会显示固定错误并提示核查，不宣称已恢复。
- 目标已有主机路由、网关或地址冲突时中止；现有 Wintun 冲突按实现检测并可能拒绝；macOS 目标不经 enN 时也会拒绝。均不覆盖或接管用户配置。

## 五、显式配置与冻结

- 接入方式与出口在开始前冻结，运行中不热切换；更换出口先停止旧会话。
- 出口上游地址必须与监听地址不同；代理模式下也不得指向监听端口上的域名或环回别名；TUN 上游须为与目标不同的 IPv4 字面量。
- 上游只接受 host:port，不接受 URL、用户信息、区域标识或尾点；首版不提供上游认证。

## 六、记录、隐私与状态

- 列表记录已结束的流（含被拒绝的尝试），按完成顺序保留最近 512 条；活动流数量单独统计，每会话最多 128 条活动流，超限记为繁忙。
- 目标只记录 host:port（最多 128 个 ASCII 字节），不保存 URL、路径、查询值、请求头、正文或凭证；记录仅在内存中有界保留。
- HTTP 记录附带响应状态码；CONNECT 只记录隧道结果（成功或固定错误类别），没有业务状态码；TUN TCP/UDP 记录结果与双向字节，也没有业务状态码。
- HTTPS 只保留隧道元数据，不安装根证书、不解密正文；业务结果需在目标侧核对。
- 错误使用固定的本地化类别（权限、冲突、组件、服务、清理、超时等），不展示底层进程或系统错误文本；清空记录后不保留可恢复副本。

## 七、停止与恢复原状

- 停止或关闭窗口时先取消会话；停止最多等待 5 秒，超时表示仍在清理，需继续观察，清理失败会提示核查路由且不宣称恢复。
- 可在系统设置的「登录项与扩展」中撤销 Helper 批准；撤销后 TUN 不可用，本机代理不受影响。应用不代替用户修改系统设置。
- 正常停止只释放本次创建的设备与路由，系统代理、DNS 与默认路由保持启动前状态。
- 异常退出依赖平台设备生命周期回收 utun/Wintun 设备及其路由；应用不提供重新打开即恢复的入口或恢复操作，下次启动重新校验冲突。
- 本文不提供修改系统默认路由、系统代理或绕过签名校验的命令，也不指导配置免密提权。

## 八、常见故障

| 现象 | 含义与处理 |
| --- | --- |
| 客户端列表为空 | 客户端未指向 127.0.0.1 监听地址，或流尚未结束；配置代理后再试 |
| 监听失败 | 127.0.0.1 端口被占用或无效；会话不启动，不自动结束其他进程 |
| 权限拒绝或被撤销 | macOS 系统未批准或批准已撤销，或 Windows UAC 被取消；TUN 不可用，代理仍可用 |
| Helper 显示未安装 | 在 TUN 区点击「安装 Helper」并发起系统批准后重试；未安装前 TUN 不可用，代理仍可用 |
| Helper 显示待批准 | 安装已提交，需在系统设置的「登录项与扩展」批准；可用「打开登录项」跳转，返回应用后刷新 |
| Helper 显示已批准但服务不可用 | 已批准只表示系统允许使用服务；组件缺失、服务退出或探测失败会显示固定错误类别，代理仍可用 |
| Helper 显示签名不符 | App 或 Helper 的签名、团队或证书不满足信任条件；不提供绕过校验，改用代理或换用受信版本 |
| Helper 显示位置不符 | 仅 /Applications 下的完整 App 可安装 Helper；移动到该位置后重试 |
| Helper 显示包不完整 | App 缺少 Helper 或系统描述文件；显示组件缺失固定错误，不提权、不显示原始路径 |
| Helper 显示旧系统 | macOS 12 只支持管理员预部署；未部署时 TUN 不可用，代理仍可用 |
| Helper 显示不可用 | 探测失败，或当前平台没有该安装步骤（如 Windows 使用 UAC 原流程）；代理仍可用 |
| 组件缺失或不兼容 | 签名团队、helper 路径、叶证书、Wintun 架构或签名校验失败；不要绕过校验 |
| 路由或 Wintun 冲突 | macOS 目标不经 enN、已有主机路由或网关冲突时拒绝；存在 Wintun 冲突时可能拒绝；均保留原配置 |
| 上游不可达或被拒绝 | 请求失败并记录错误类别，不会改走直连或其他出口 |
| UDP 被阻断 | 代理出口的首版限制；改用 TUN 直连或接受标记 |
| CONNECT 成功但业务失败 | 记录只有隧道结果；业务状态在目标侧核对 |

## 九、能力边界

- 首版不提供：全局接管、按应用分流、IPv6 TUN、HTTPS 解密、SOCKS5 UDP、上游认证。
- 公开发行包只保证代理入口可用；TUN 需要受信签名的桌面、helper 与官方组件。macOS 13+ 还需把完整 App 放在 /Applications 并完成用户安装与系统批准；macOS 12 仅支持管理员预部署。上述条件不可通过绕过校验或免密提权获得。
- 平台、架构与打包范围以 [README](../README.md) 和 [发布工作流](../.github/workflows/release.yml) 为准。

---

# Capture Help (Draft)

Status: draft design intent and usage notes, checked against the committed capture contracts and the helper target flow described here; still pending acceptance. The macOS 13+ helper install and approval flow has not been verified on device, and this is not a shipped, measured, or accepted feature.

This page describes the capture entry in a GoRequest project window. Menu, field, and button names follow the actual build; unconfirmed controls are described by intent only. Read the sections in order before capturing.

## 1. First use

1. Switch to the Capture tab at the top left of the main window (next to Requests); the capture entry in the project menu remains. A capture session does not stop when switching tabs, and the running indicator is still visible back on Requests.
2. Choose one access mode and one exit explicitly, then start; the app validates and freezes the configuration, and stopping before changing the exit is required.
3. Two access modes: a local explicit HTTP proxy, or a TUN session limited to one IPv4 host chosen by the user. Three exits: direct, HTTP upstream proxy, and SOCKS5.
4. The desktop app runs with normal user privileges; TUN authorization uses the fixed platform component, never elevate the whole desktop app:
   - macOS 13+: click Install Helper in the TUN area, then approve it in System Settings > Login Items & Extensions; the app never asks for an administrator password and does not prompt automatically when the page opens.
   - macOS 12: only the existing administrator pre-deployment is supported; there is no install button.
   - Windows: keeps the original signed components and UAC consent flow; there is no helper install step.
5. The TUN area distinguishes not installed, needs approval, approved, signature mismatch, legacy system, and unavailable; approved only means the system allows the service, not that the device has started.
6. Current public packages (ad-hoc signed on macOS, unsigned on Windows) do not meet the TUN trust conditions; the TUN area shows the signature mismatch and its reason, and only the proxy entry is usable. Only a complete trusted app under /Applications can install the helper and request approval. Build-level checks are not on-device verification.

## 2. Two access modes

- Local explicit HTTP proxy: listens only on 127.0.0.1, ports 1–65535; clients must point at that address; the app does not change system proxy settings.
- Plain HTTP and HTTP CONNECT are supported; the listen address and port apply to this session only and are released on stop.
- Single-target TUN: one IPv4 unicast host chosen by the user; loopback, link-local, 0/8, 240/4 and local addresses are rejected; the scope is shown before start.
- TUN needs a trusted deployment: on macOS 13+ the helper ships inside the complete app under /Applications (desktop identifier local.gorequest.desktop; helper and LaunchDaemon identifier local.gorequest.desktop.tun-mac), desktop and helper must share one Apple team, and the service starts on demand only after the user installs it explicitly and approves it in System Settings; macOS 12 keeps the administrator-provisioned fixed helper. On Windows the desktop and helper must share one trusted leaf certificate, and wintun.dll must be the official signed DLL for the same architecture with UAC consent.
- The target must already have a route through the original network interface (enN on macOS); existing host-route or gateway conflicts cause refusal and keep the user's configuration; an existing Wintun conflict is detected by the implementation and may also refuse. User configuration is never overwritten or taken over. Capture's own traffic and exit traffic stay out of the session.

## 3. Three exits

- Direct: connect from the local network without an upstream; TUN UDP is supported only with this exit.
- Both HTTP and SOCKS5 upstreams are unauthenticated host:port; HTTP upstream carries plain HTTP and CONNECT, SOCKS5 carries TCP, and neither carries UDP.
- If the selected exit is unreachable or refuses, the request fails with a fixed error category; it never silently switches to direct or another exit.

## 4. Scope and system state

- Capture affects only the selected access mode and exit; system proxy, DNS, and the default route stay as the user set them.
- Helper installation and approval affect only whether the TUN service is usable; they do not change system proxy, DNS, or the default route, and refusing or revoking approval never elevates the app.
- TUN captures only the specified host; stop or window close releases only devices and routes created by this session. Cleanup failure shows a fixed error and asks for a route check without claiming restoration.
- Existing host-route, gateway, or address conflicts cause an abort; an existing Wintun conflict is detected by the implementation and may also refuse; on macOS a target not routed through enN is refused as well. User configuration is never overwritten or taken over.

## 5. Explicit configuration and freezing

- The access mode and exit are frozen before start and do not change while running; stop the old session before changing an exit.
- The upstream address must differ from the listen address; in proxy mode it must not resolve to the listen port through a domain or loopback alias; TUN upstream must be an IPv4 literal different from the target.
- Upstreams accept only host:port, never URLs, userinfo, zone identifiers, or trailing dots; the first release provides no upstream authentication.

## 6. Records, privacy, and status

- The list records ended flows and refused attempts, keeping the latest 512 in completion order; the active flow count is tracked separately, with at most 128 active flows per session and excess requests marked busy.
- Targets are recorded only as host:port (up to 128 ASCII bytes); URLs, paths, query values, headers, bodies, and credentials are not saved; records stay bounded in memory.
- HTTP records include the response status code; CONNECT records only the tunnel result (success or a fixed error category) and carries no business status code; TUN TCP/UDP records carry the result and byte counts, also with no business status code.
- HTTPS keeps tunnel metadata only: no root CA is installed and bodies are not decrypted; check business results on the target side.
- Errors use fixed localized categories (permission, conflict, component, service, cleanup, timeout, and so on) and never expose raw process or system text; clearing leaves no recoverable copy.

## 7. Stopping and restoring

- Stop or window close cancels the session first; Stop waits up to 5 seconds, and a timeout means cleanup is still pending, so keep observing. Cleanup failure asks for a route check and does not claim restoration.
- Helper approval can be revoked in System Settings > Login Items & Extensions; after revocation TUN is unavailable and the local proxy is unaffected. The app does not change system settings on the user's behalf.
- A normal stop releases only devices and routes created by this session; system proxy, DNS, and the default route stay at their pre-start state.
- An abnormal exit relies on the platform device lifecycle to reclaim the utun/Wintun device and its routes; the app provides no reopen-based recovery entry or restore action, and the next start revalidates conflicts.
- This page gives no commands to change the system default route or proxy or to bypass signature verification, and gives no instructions for configuring passwordless privilege escalation.

## 8. Common failures

| Symptom | Meaning and handling |
| --- | --- |
| Empty client list | The client does not point at the 127.0.0.1 listen address, or the flow has not ended; configure the proxy and retry |
| Listen failure | The 127.0.0.1 port is occupied or invalid; the session does not start and never kills other processes |
| Permission denied or revoked | macOS approval is missing or was revoked, or Windows UAC was cancelled; TUN is unavailable and the proxy stays usable |
| Helper shows not installed | Click Install Helper in the TUN area and complete system approval, then retry; TUN stays unavailable until installed and the proxy stays usable |
| Helper shows needs approval | Installation was submitted; approve it in System Settings > Login Items & Extensions. Open Login Items jumps there and the app refreshes on return |
| Helper shows approved but the service is unavailable | Approved only means the system allows the service; a missing component, a terminated service, or a detection failure shows a fixed error category and the proxy stays usable |
| Helper shows signature mismatch | The app or helper signature, team, or certificate does not meet the trust conditions; verification is never bypassed; use the proxy or a trusted version |
| Helper shows misplaced | Only a complete app under /Applications can install the helper; move it there and retry |
| Helper shows missing | The app lacks the helper or its system description; a fixed component error is shown without elevation or raw paths |
| Helper shows legacy | macOS 12 supports administrator pre-deployment only; TUN is unavailable until deployed and the proxy stays usable |
| Helper shows unavailable | Detection failed, or this platform has no install step (Windows keeps its UAC flow); the proxy stays usable |
| Missing or incompatible component | Team, helper path, leaf certificate, Wintun architecture, or signature verification failed; do not bypass verification |
| Route or Wintun conflict | The macOS target not using enN, a host route or gateway conflict is refused; a Wintun conflict may also be refused; the original configuration is kept |
| Upstream unreachable or refusing | The request fails with an error category and never falls back to direct or another exit |
| UDP blocked | First-release limit of proxy exits; use TUN with direct or accept the mark |
| CONNECT succeeded, business failed | The record holds only the tunnel result; check business status on the target side |

## 9. Limits

- Not in the first release: global takeover, per-app split, IPv6 TUN, HTTPS decryption, SOCKS5 UDP, and upstream authentication.
- Public packages guarantee only the proxy entry; TUN needs trusted signing for the desktop, helper, and official components. macOS 13+ additionally requires the complete app under /Applications plus user installation and system approval; macOS 12 supports administrator pre-deployment only. None of these conditions can be obtained by bypassing verification or passwordless elevation.
- Platforms, architectures, and packages follow [README](../README.md) and the [release workflow](../.github/workflows/release.yml).
