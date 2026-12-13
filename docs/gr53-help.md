# 抓包帮助（草案） / Capture Help (Draft)

> 状态：设计目标与使用说明草案，基础抓包契约依据 `ba9b2c6` 核对，GR59 的协议嗅探、逐包检查、PCAP 导出/打开与本地抓包历史依据 `1691669` 已冻结的契约补充，仍属待验收文档。macOS 13+ 的 Helper 安装与系统批准流程尚未实机验证。TUN「全部公网 IPv4」范围、活动流实时展示、「复制诊断信息」与 GR59 新增能力均未实测；GR60 的 Windows 配对签名包（无商业证书时经显式 UAC 授权启动 TUN）也未实测，验收状态见[抓包跨平台验收矩阵](gr53-acceptance.md)，不表示已实测或已通过验收。
> Status: draft design intent and usage notes; the base capture contracts were checked against `ba9b2c6`, and the GR59 protocol sniffing, packet inspection, PCAP export/open, and local capture history additions follow the contracts frozen at `1691669`; still pending acceptance. The macOS 13+ helper install and approval flow has not been verified on device. The All Public IPv4 TUN scope, live active-flow display, Copy Diagnostics, and the GR59 additions have not been measured; the GR60 paired Windows build (explicit UAC consent to start TUN without a commercial certificate) has not been measured either, and their acceptance status is tracked in the [capture acceptance matrix](gr53-acceptance.md) and does not imply they were measured or accepted.

本页说明 GoRequest 项目窗口中的抓包入口。菜单、字段和按钮名称以实际版本为准；未确认的控件只描述操作意图。抓包前请按顺序阅读。
This page describes the capture entry in a GoRequest project window. Menu, field, and button names follow the actual build; unconfirmed controls are described by intent only. Read the sections in order before capturing.

## 一、第一次使用

1. 在主界面左上角切换到「抓包」页（与「请求」并列）；项目菜单中的抓包入口仍然保留。抓包会话不随切页停止，切回「请求」时仍能看到运行提示。
2. 显式选择一种接入方式和一种出口，再开始；应用校验并冻结配置，更换出口前必须先停止。
3. 两类接入方式：本机显式 HTTP 代理；TUN 会话（仅 IPv4），范围可选「单个 IPv4」（默认）或「全部公网 IPv4」。三类出口：直连、HTTP 上游代理、SOCKS5。
4. 桌面应用以普通用户权限运行；TUN 授权由固定平台组件完成，不要把整个桌面应用提升为管理员：
   - macOS 13+ 请先把完整 App 放进 `/Applications` 并重新打开。进入 TUN 页面只检查状态。点击「安装 Helper」后，Apple 团队签名版按提示在「登录项与扩展」中批准。临时签名版会在系统安装器中打开本机生成的未签名安装包，仅在信任来源时向系统授权。关闭安装器后点击「刷新状态」。
   - macOS 12：仅支持原有的管理员预部署方式，没有安装按钮。
   - Windows：沿用原 UAC 同意流程，没有 Helper 安装步骤。正式双签版要求桌面与 Helper 使用同一受信叶证书；没有商业证书的 GR60 配对构建会让两个 EXE 各自携带本次构建生成的配对签名，UAC 会显示未知发布者。只有从可信渠道取得原版包并明确同意 UAC 后才会启动 TUN。配对签名只用于识别两个程序是否同批、是否被替换或篡改，不能证明发布者，也不等价于 Authenticode。
5. TUN 区会区分未安装、待批准、已批准、签名不符、旧系统与不可用；已批准只表示系统允许使用该服务，不表示网卡已经启动。
6. 临时签名版安装的系统服务只接受安装时的用户及对应的桌面和 Helper。更新或切换用户后需重新安装。系统拒绝安装时保留代理入口。Windows 上普通未签名构建仍只能使用代理；GR60 配对签名包可在 UAC 明确同意后启动 TUN，但不能证明发布者。

## 二、两类接入方式

- 本机显式 HTTP 代理：只监听 127.0.0.1 的 1–65535 端口，客户端须显式指向该地址；应用不修改系统代理。
- 本机代理模式默认看不到其他应用的流量：应用既不接管系统代理，也不安装全局拦截，只有显式把代理配置为 127.0.0.1:<端口> 的客户端才会进入列表；需要观察本机多个应用发往公网的 IPv4 请求时，改用 TUN 的「全部公网 IPv4」范围。
- 支持普通 HTTP 与 HTTP CONNECT；监听地址和端口只在本次会话有效，停止后释放。
- TUN「单个 IPv4」（默认）：只接入一个用户指定的 IPv4 单播主机，拒绝回环、链路本地、0/8、240/4 及本机地址；开始前显示范围。
- TUN「全部公网 IPv4」（显式可选）：通过一组无冲突的公网 IPv4 前缀，把本机发往公网的单播 IPv4 流量引导进 TUN，同时保留系统原 0.0.0.0/0 默认路由；回环、局域网、CGNAT、链路本地、组播/保留地址、局域网网关与上游代理地址不进入捕获，macOS 还会排除本机接口所在的公网子网。该范围只覆盖 IPv4，不含 IPv6，也不按应用分流；已有 /1 VPN 分流路由或前缀安装/校验冲突时会拒绝启动并保留原配置。
- macOS 13+ 的正式签名路径要求桌面和 Helper 属于同一 Apple 团队。临时签名路径要求两者启用强化运行时，通过系统安装器将代码哈希和当前用户绑定到独立服务。macOS 12 沿用管理员预部署的固定 Helper。Windows 正式双签路径要求桌面与 Helper 使用同一受信叶证书；无商业证书的 GR60 配对路径要求两个 EXE 均无 Authenticode 签名表，并各自携带可由构建内嵌公钥验证、角色与架构相符的配对签名；wintun.dll 在两种路径下都须为同架构官方签名文件并经 UAC 同意。任何 Authenticode 存在但无效、部分签名、证书不匹配或缺失配对公钥都按组件错误拒绝，不会从校验失败降级。
- 目标须已有经原网络接口（macOS 为 enN）的可用路由；「单个 IPv4」对已有主机路由或网关冲突拒绝启动；「全部公网 IPv4」还要求存在经物理网卡的原始默认路由且没有冲突的 /1 分流路由。现有 Wintun 冲突按实现检测并可能拒绝，均不覆盖或接管用户配置。抓包自身与出口流量不进入会话。

## 三、三类出口

- 直连：本机网络直接连接目标，不经上游；TUN 的 UDP 只在直连下支持，包括「全部公网 IPv4」范围。
- HTTP 上游与 SOCKS5 上游均为无认证 host:port；HTTP 上游承载普通 HTTP 与 CONNECT，SOCKS5 承载 TCP，均不承载 UDP。
- 全部公网 IPv4 + HTTP/SOCKS5 代理出口：应用把本机系统配置的公网 IPv4 DNS 解析器（最多 4 个）排除在 TUN 前缀之外，系统 IPv4 DNS 解析仍按原网络接口转发，避免 UDP/53 在 TUN 内被阻断导致域名解析失效；进入 TUN 的其他 UDP（包括发往绕过名单以外地址的 DNS）不转发，按固定 UDP 阻断类别记录。
- 选定出口不可达或被拒绝时请求失败并记录固定错误类别；不会静默改走直连或其他出口。

## 四、作用域与系统状态

- 抓包只影响所选接入方式、范围与出口；系统代理、DNS 配置与默认路由保持用户原样。
- Helper 安装与批准只影响 TUN 服务是否可用，不修改系统代理、DNS 或默认路由；拒绝或撤销批准不会提升应用权限。
- TUN 范围由所选范围决定：「单个 IPv4」只接入指定主机；「全部公网 IPv4」接入公网单播 IPv4，并排除回环、链路本地、局域网、CGNAT、组播/保留地址、局域网网关、上游与系统 DNS 绕过地址（macOS 另排除本机接口所在的公网子网）。
- 「全部公网 IPv4」使用更具体的公网前缀分流，不替换也不删除系统 0.0.0.0/0 默认路由；停止时只释放本次创建的 utun/Wintun 设备、临时地址与前缀路由，清理失败会显示固定错误并提示核查，不宣称已恢复。
- 目标已有主机路由、网关或地址冲突时中止；已有 /1 VPN 分流路由或前缀校验冲突同样拒绝；现有 Wintun 冲突按实现检测并可能拒绝；macOS 目标不经 enN 时也会拒绝。均不覆盖或接管用户配置。

## 五、显式配置与冻结

- 接入方式、TUN 范围与出口在开始前冻结，运行中不热切换；更换前先停止旧会话。
- 切换 TUN 范围不隐式启动会话：选「全部公网 IPv4」时不使用目标输入；选「单个 IPv4」时目标仍须通过原有校验。
- 出口上游地址必须与监听地址不同；代理模式下也不得指向监听端口上的域名或环回别名；TUN 上游须为 IPv4 字面量并始终排除在 TUN 范围之外，「单个 IPv4」范围下还须与目标不同。
- 上游只接受 host:port，不接受 URL、用户信息、区域标识或尾点；首版不提供上游认证。

## 六、记录、隐私与状态

- 记录区上部实时显示活动流：在途连接带「进行中」状态，实时刷新已持续时长与双向字节，按最新在前排列；结束后归入已结束记录，按完成顺序保留最近 512 条（含被拒绝的尝试）。每会话最多 128 条活动流，超限记为繁忙。
- 过滤框同时作用于活动流与已结束记录；存在活动流但尚无已结束记录时，不显示「暂无抓包记录」空态。
- 流记录保存目标 host:port（最多 128 个 ASCII 字节）、结果、字节计数与嗅探摘要（协议、SNI/Host、HTTP 方法/路径、DNS 查询名与类型等）；请求头、正文与包字节只进入下文的检查缓冲，不作为流记录保存。活动流与已结束记录都只在内存中有界保留。
- HTTP 记录附带响应状态码；CONNECT 只记录隧道结果（成功或固定错误类别），没有业务状态码；TUN TCP/UDP 记录结果与双向字节，也没有业务状态码。
- HTTPS 只保留隧道元数据与嗅探到的 TLS 版本/SNI/ALPN，不安装根证书、不解密正文；业务结果需在目标侧核对。
- 错误使用固定的本地化类别（权限、冲突、组件、服务、清理、超时等），不展示底层进程或系统错误文本；清空记录后不保留可恢复副本；停止或关闭窗口后不保留活动流。
- 应用层协议嗅探（不安装根证书、不解密密文）：TCP 支持明文 HTTP/1.x、TLS/HTTPS（版本、SNI、ALPN）、SSH 与 DNS-over-TCP；UDP 支持 DNS（域名与查询类型）与 QUIC/HTTP3。QUIC 使用 RFC 9001 规定的标准公开盐，仅只读解析 Initial 包提取 SNI 与 ALPN，加密的应用数据保持密文，不做解密。
- 逐包检查与内存上限：点选一条流可查看逐包列表、IPv4/TCP/UDP 头字段与 Hex/ASCII 载荷。包数据按有界环形缓冲仅驻内存：每会话最多 8192 包且不超过 32 MiB，单包最多截断到 4096 字节，单条流最多保留 256 包，明文 HTTP 请求与响应正文各最多保留 64 KiB。清空记录会同时清空包缓冲；超出上限时淘汰最旧的包。
- 明文 HTTP 预览与重放：仅对明文 HTTP（本机代理或 TUN 明文流）提供结构化请求/响应预览；只有在用户显式点击时才以未保存草稿形式打开到「请求」页。是否发送、是否保存由用户在既有请求流程中另行决定，应用不自动发送、不自动修改项目或写入项目文件。HTTPS/QUIC 载荷保持密文，不提供解密或重放。
- PCAP 导出、打开与本地历史：可将已捕获的包导出为标准 Wireshark 兼容的 `.pcap`（`LINKTYPE_RAW`）；也可打开本软件或 Wireshark 导出的 `.pcap`（兼容 `RAW`、`Ethernet`、`NULL`、`LOOP` 链路类型，单文件上限 64 MiB / 32768 包），进入独立的离线浏览模式，不影响后台实时会话。本地历史只在用户显式保存或导出时写入应用配置目录（`os.UserConfigDir()/GoRequest/capture-history`，不写入 Git 项目目录），最多保留 20 条、每条上限 32 MiB，支持重新打开、重命名与删除。以上能力均待实机验收。

## 七、诊断信息

- 抓包页提供「复制诊断信息」：无论会话未启动、运行中、已停止还是失败，都可一键复制最近一次会话的固定脱敏诊断；失败、停止、清空记录或切换模式/出口后不会抹除该诊断，直到下一次实际启动会话或新的同步校验失败。
- 诊断文本是固定的 key=value 列表，包括：平台、架构、系统版本与 Go 版本；模式/范围/出口；目标与上游是否已配置（仅布尔值）；Helper 状态与固定错误码；会话状态与阶段；打开、运行、首次错误、停止请求与结束的相对耗时，以及停止是否超时；首因阶段、错误码与细分码；独立清理状态与细分码；设备类型、MTU、打开状态、健康检查/重试、最近健康、最近错误阶段、包计数（读取、非 IPv4、过滤、写入、缓冲不足丢弃）；活动/开始/结束/拒绝的流计数与记录数/上限。
- 文本只含固定枚举或脱敏 token，不含真实地址、端口、主机名、路径、凭据、流量正文或原始系统错误；复制成功与失败都有明确提示，失败时不伪报成功。
- macOS 临时签名版本升级 Helper 协议（例如启用「全部公网 IPv4」）后，须用新构建重新安装并在系统设置重新批准 Helper；继续使用旧 Helper 会显示固定的组件/协议类别错误。

## 八、停止与恢复原状

- 停止或关闭窗口时先取消会话；停止最多等待 5 秒，超时表示仍在清理，需继续观察，清理失败会提示核查路由且不宣称恢复。
- 可在系统设置的「登录项与扩展」中撤销 Helper 批准；撤销后 TUN 不可用，本机代理不受影响。应用不代替用户修改系统设置。
- 正常停止只释放本次创建的设备与路由；「全部公网 IPv4」不替换系统默认路由，停止后无需手工恢复；系统代理、DNS 配置与默认路由保持启动前状态。
- 异常退出依赖平台设备生命周期回收 utun/Wintun 设备及其路由（包括「全部公网 IPv4」的前缀路由）；应用不提供重新打开即恢复的入口或恢复操作，下次启动重新校验冲突。
- 失败或异常终止后，先复制诊断信息保留首因，再核对系统路由与设备状态；诊断不含真实地址与流量内容。
- 本文不提供修改系统默认路由、系统代理或绕过签名校验的命令，也不指导配置免密提权。

## 九、常见故障

| 现象 | 含义与处理 |
| --- | --- |
| 客户端列表为空 | 先区分范围：本机代理只接收显式指向 127.0.0.1 监听地址的客户端，不接管其他应用；TUN「单个 IPv4」只接入指定主机；「全部公网 IPv4」需本机确有发往公网 IPv4 的流量。在途连接显示为活动流，结束后才进入已结束记录 |
| 抓包服务异常终止 | 会话显示失败或异常终止时，点击「复制诊断信息」保留首因阶段/错误码、清理状态与设备/包计数，再核对范围、路由与 Helper 状态；重启会话才更新诊断 |
| 升级后 TUN 立即失败（macOS 临时签名） | 新构建的 Helper 协议（如「全部公网 IPv4」）与已安装旧 Helper 不一致时显示固定组件/协议类别错误；用新构建重新安装并在系统设置重新批准 |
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
| Windows 配对签名不符 | 两个 EXE 不是同一批构建、其中一个被替换或篡改、角色/架构不符，或缺少构建内嵌公钥；TUN 显示固定的组件/签名错误，不会降级到配对路径；请从可信渠道重新取得原版包 |
| 路由或 Wintun 冲突 | macOS 目标不经 enN、已有主机路由、网关或 /1 VPN 分流路由冲突时拒绝；存在 Wintun 冲突时可能拒绝；均保留原配置 |
| 上游不可达或被拒绝 | 请求失败并记录错误类别，不会改走直连或其他出口 |
| UDP 被阻断 | HTTP/SOCKS5 出口不承载 TUN 内 UDP；「全部公网 IPv4」下系统 DNS 解析器已从 TUN 绕出，其余 UDP 以固定阻断类别记录；需要 UDP 时改用直连 |
| 只看得到 HTTPS/QUIC 的 SNI 与密文包 | 应用不安装根证书、不解密 TLS/QUIC；TLS 版本、SNI、ALPN 以及 QUIC Initial 中的 SNI/ALPN 来自握手元数据，业务正文需在目标侧核对 |
| 较早的包已不在列表中 | 每会话包缓冲最多 8192 包且不超过 32 MiB，单流最多 256 包，单包截断 4096 字节；超出后淘汰最旧的包，需要完整留档时先导出 `.pcap` |
| 打开 `.pcap` 被拒绝 | 只接受标准 libpcap 内容与 `RAW`/`Ethernet`/`NULL`/`LOOP` 链路类型；超过 64 MiB 或 32768 包、损坏或非 libpcap 的文件会被拒绝，不会部分导入，也不影响当前会话 |
| CONNECT 成功但业务失败 | 记录只有隧道结果；业务状态在目标侧核对 |

## 十、能力边界

- 首版不提供：全局接管、按应用分流、IPv6 TUN、HTTPS 解密、SOCKS5 UDP、上游认证；「全部公网 IPv4」只覆盖 IPv4，不是全局接管，也不按应用分流。
- 抓包检查只解析明文协议与握手元数据：不安装根证书、不解密 TLS/QUIC 应用数据，QUIC 仅以 RFC 9001 标准公开盐只读解析 Initial 包；逐包内容、明文 HTTP 预览与 PCAP/历史都仅在本地查看与保存。
- 系统安装器可能请求管理员授权。GoRequest 不接收密码。临时签名无法证明发布者身份，来源不明时请取消安装。GR60 配对签名同样无法证明发布者，也不能抵抗整包替换；只在可信渠道取得原版包并核对发布页校验和后再授权。
- 平台、架构与打包范围以 [README](../README.md) 和 [发布工作流](../.github/workflows/release.yml) 为准。

---

# Capture Help (Draft)

Status: draft design intent and usage notes; the base capture contracts were checked against `ba9b2c6`, and the GR59 protocol sniffing, packet inspection, PCAP export/open, and local capture history additions follow the contracts frozen at `1691669`; still pending acceptance. The macOS 13+ helper install and approval flow has not been verified on device. The All Public IPv4 TUN scope, live active-flow display, Copy Diagnostics, and the GR59 additions have not been measured; their acceptance status is tracked in the [capture acceptance matrix](gr53-acceptance.md) and does not imply they were measured or accepted.

This page describes the capture entry in a GoRequest project window. Menu, field, and button names follow the actual build; unconfirmed controls are described by intent only. Read the sections in order before capturing.

## 1. First use

1. Switch to the Capture tab at the top left of the main window (next to Requests); the capture entry in the project menu remains. A capture session does not stop when switching tabs, and the running indicator is still visible back on Requests.
2. Choose one access mode and one exit explicitly, then start; the app validates and freezes the configuration, and stopping before changing the exit is required.
3. Two access modes: a local explicit HTTP proxy, or a TUN session (IPv4 only) whose scope is either Single IPv4 (the default) or All Public IPv4. Three exits: direct, HTTP upstream proxy, and SOCKS5.
4. The desktop app runs with normal user privileges; TUN authorization uses the fixed platform component, never elevate the whole desktop app:
   - On macOS 13+, reopen the complete app from `/Applications`. Opening TUN only checks status. Click Install Helper. For an Apple team build, follow the prompts in Login Items & Extensions. For a local build, macOS Installer opens a locally generated unsigned package. Approve it only if you trust its source. Close Installer and click Refresh Status.
   - macOS 12: only the existing administrator pre-deployment is supported; there is no install button.
   - Windows: keeps the original UAC consent flow; there is no helper install step. Formal dual-signed builds require one trusted leaf certificate for the desktop and helper. A GR60 paired build without a commercial certificate gives each of the two EXEs a pairing signature generated for that run, and UAC shows an unknown publisher. TUN starts only after the user obtains the original package from a trusted channel and explicitly consents in UAC. The pairing signature only binds the two programs of one build and detects replacement or tampering; it proves nothing about the publisher and is not Authenticode.
5. The TUN area distinguishes not installed, needs approval, approved, signature mismatch, legacy system, and unavailable; approved only means the system allows the service, not that the device has started.
6. The local service accepts only the account and desktop and Helper builds approved at installation. Reinstall after changing builds or accounts. The proxy remains available if installation fails. On Windows, ordinary unsigned builds support proxy mode only; a GR60 paired build can start TUN after explicit UAC consent but cannot prove the publisher.

## 2. Two access modes

- Local explicit HTTP proxy: listens only on 127.0.0.1, ports 1–65535; clients must point at that address; the app does not change system proxy settings.
- Proxy mode shows no other apps' traffic by default: the app neither takes over the system proxy nor installs a global interceptor, so only clients explicitly configured for 127.0.0.1:<port> appear. To observe public IPv4 requests from multiple local apps, use the TUN All Public IPv4 scope.
- Plain HTTP and HTTP CONNECT are supported; the listen address and port apply to this session only and are released on stop.
- TUN Single IPv4 (default): one IPv4 unicast host chosen by the user; loopback, link-local, 0/8, 240/4 and local addresses are rejected; the scope is shown before start.
- TUN All Public IPv4 (explicit opt-in): disjoint public IPv4 prefixes steer the host's public unicast IPv4 traffic into the TUN session while the system 0.0.0.0/0 default route is preserved. Loopback, LAN, CGNAT, link-local, multicast/reserved addresses, the LAN gateway, and upstream proxy addresses stay out of capture; macOS also excludes local public subnets on host interfaces. This scope covers IPv4 only: no IPv6 and no per-app split. An existing /1 VPN split route, or a prefix install or verification conflict, causes refusal and keeps the user's configuration.
- On macOS 13+, team-signed builds require a shared Apple team. Local builds require hardened runtime for both components. Installer binds their code hashes and the requesting user to a separate service. macOS 12 requires administrator pre-deployment. On Windows the formal dual-signed path requires one trusted leaf certificate for the desktop and helper; the GR60 paired path without a commercial certificate requires both EXEs to carry no Authenticode table and a pairing signature verifiable with the key compiled into the build, with matching role and architecture. In both modes wintun.dll must be the official signed DLL for the same architecture and UAC consent is required. Any present but invalid Authenticode signature, partial signature, certificate mismatch or missing embedded pairing key is refused as a component error and never downgraded from a failed trust result.
- The target must already have a route through the original network interface (enN on macOS); Single IPv4 refuses host-route or gateway conflicts, and All Public IPv4 additionally requires an original default route through a physical interface with no conflicting /1 split route. An existing Wintun conflict is detected by the implementation and may also refuse. User configuration is never overwritten or taken over. Capture's own traffic and exit traffic stay out of the session.

## 3. Three exits

- Direct: connect from the local network without an upstream; TUN UDP is supported only with this exit, including under All Public IPv4.
- Both HTTP and SOCKS5 upstreams are unauthenticated host:port; HTTP upstream carries plain HTTP and CONNECT, SOCKS5 carries TCP, and neither carries UDP.
- All Public IPv4 with HTTP/SOCKS5: the app excludes the host's configured public IPv4 system DNS resolvers (up to four) from the TUN prefixes, so system IPv4 DNS resolution keeps using the original interface instead of being broken by UDP/53 blocking inside the TUN. Other UDP entering the TUN (including DNS to addresses outside the bypass list) is not forwarded and is recorded as the fixed UDP-blocked category.
- If the selected exit is unreachable or refuses, the request fails with a fixed error category; it never silently switches to direct or another exit.

## 4. Scope and system state

- Capture affects only the selected access mode, scope, and exit; system proxy, DNS configuration, and the default route stay as the user set them.
- Helper installation and approval affect only whether the TUN service is usable; they do not change system proxy, DNS, or the default route, and refusing or revoking approval never elevates the app.
- The TUN scope follows the selection: Single IPv4 captures only the specified host; All Public IPv4 captures public unicast IPv4 while excluding loopback, link-local, LAN, CGNAT, multicast/reserved addresses, the LAN gateway, upstream, and system-DNS bypass addresses (macOS also excludes local public subnets on host interfaces).
- All Public IPv4 uses more-specific public prefixes; it never replaces or deletes the system 0.0.0.0/0 default route. Stop releases only the utun/Wintun device, temporary addresses, and prefix routes created by this session; cleanup failure shows a fixed error and asks for a route check without claiming restoration.
- Existing host-route, gateway, or address conflicts cause an abort; an existing /1 VPN split route or prefix verification conflict is refused as well; an existing Wintun conflict is detected by the implementation and may also refuse; on macOS a target not routed through enN is refused as well. User configuration is never overwritten or taken over.

## 5. Explicit configuration and freezing

- The access mode, TUN scope, and exit are frozen before start and do not change while running; stop the old session before changing any of them.
- Switching the TUN scope never starts a session implicitly: All Public IPv4 does not use the target input, while Single IPv4 still validates the target.
- The upstream address must differ from the listen address; in proxy mode it must not resolve to the listen port through a domain or loopback alias; TUN upstream must be an IPv4 literal and is always excluded from the TUN scope, and under Single IPv4 it must also differ from the target.
- Upstreams accept only host:port, never URLs, userinfo, zone identifiers, or trailing dots; the first release provides no upstream authentication.

## 6. Records, privacy, and status

- The results area shows active flows first: in-flight connections carry an Active status and refresh their live duration and both byte counts, newest first. On finish they join the ended records, which keep the latest 512 in completion order (including refused attempts). At most 128 active flows per session; excess requests are marked busy.
- The filter applies to both active flows and ended records; with active flows but no ended records, the "no records" empty state is not shown.
- Flow records hold the target host:port (up to 128 ASCII bytes), the result, byte counts, and sniffed summary fields (protocol, SNI/Host, HTTP method/path, DNS query name and type); request headers, bodies, and packet bytes go only into the inspection buffer described below and are not stored as flow records. Active and ended data stay bounded in memory.
- HTTP records include the response status code; CONNECT records only the tunnel result (success or a fixed error category) and carries no business status code; TUN TCP/UDP records carry the result and byte counts, also with no business status code.
- HTTPS keeps tunnel metadata and the sniffed TLS version/SNI/ALPN only: no root CA is installed and bodies are not decrypted; check business results on the target side.
- Errors use fixed localized categories (permission, conflict, component, service, cleanup, timeout, and so on) and never expose raw process or system text; clearing leaves no recoverable copy, and active flows are not retained after stop or window close.
- Application protocol sniffing (no root CA, no decryption): over TCP it recognizes plaintext HTTP/1.x, TLS/HTTPS (version, SNI, ALPN), SSH, and DNS-over-TCP; over UDP it recognizes DNS (query name and type) and QUIC/HTTP3. QUIC uses the RFC 9001 standard public salt to read only Initial packets for SNI and ALPN; encrypted application data stays encrypted and is never decrypted.
- Packet inspection and memory caps: selecting a flow shows its packet list, IPv4/TCP/UDP header fields, and Hex/ASCII payloads. Packet data is kept only in memory in a bounded ring buffer: at most 8192 packets and 32 MiB per session, at most 4096 captured bytes per packet, at most 256 packets per flow, and at most 64 KiB each of plaintext HTTP request and response bodies. Clearing records also clears packet buffers; the oldest packets are evicted when a cap is reached.
- Plain HTTP preview and replay: structured request/response preview is available only for plaintext HTTP (local proxy or plaintext TUN flows). Only an explicit click opens it as an unsaved draft on the Requests page. Whether to send or save the draft is the user's decision in the normal request flow; the app never sends automatically, edits the project, or writes project files. HTTPS/QUIC payloads stay encrypted, with no decryption or replay.
- PCAP export, open, and local history: captured packets can be exported as standard Wireshark-compatible `.pcap` (`LINKTYPE_RAW`); the app can also open `.pcap` files exported by itself or Wireshark (`RAW`, `Ethernet`, `NULL`, and `LOOP` link types are supported; 64 MiB / 32768 packets per file) into an independent offline browsing mode that does not affect a live session in the background. Local history is written only when the user explicitly saves or exports, under the application config directory (`os.UserConfigDir()/GoRequest/capture-history`, never inside a Git project directory), keeps at most 20 entries of at most 32 MiB each, and supports reopening, renaming, and deletion. These capabilities are all pending on-device acceptance.

## 7. Diagnostics

- The Capture page provides Copy Diagnostics: whether the session is not started, running, stopped, or failed, one action copies the last session's fixed redacted diagnostics. Failure, stop, clearing records, or switching mode/exit does not erase that report; only the next actual session start or a new synchronous validation failure replaces it.
- The text is a fixed key=value list: platform, architecture, OS version, and Go version; mode/scope/exit; whether target and upstream are configured (booleans only); helper state and fixed error code; session state and stage; relative timings for open, running, first error, stop request, and done, plus whether stop timed out; primary stage, error code, and detail; independent cleanup state and detail; device kind, MTU, open state, health checks/retries, last health, last error stage, packet counters (read, non-IPv4, filtered, written, no-buffer drops); flow counts (active, started, finished, rejected) and record count/cap.
- The text contains fixed enum tokens or sanitized tokens only: no real addresses, ports, hostnames, paths, credentials, traffic payloads, or raw system errors. Success and failure both produce explicit feedback; failure is never reported as success.
- For temporary-signature macOS builds, upgrading the helper protocol (for example enabling All Public IPv4) requires reinstalling and re-approving the Helper with the new build; an older installed Helper produces a fixed component/protocol category error.

## 8. Stopping and restoring

- Stop or window close cancels the session first; Stop waits up to 5 seconds, and a timeout means cleanup is still pending, so keep observing. Cleanup failure asks for a route check and does not claim restoration.
- Helper approval can be revoked in System Settings > Login Items & Extensions; after revocation TUN is unavailable and the local proxy is unaffected. The app does not change system settings on the user's behalf.
- A normal stop releases only devices and routes created by this session; All Public IPv4 never replaces the system default route, so no manual restore is needed; system proxy, DNS configuration, and the default route stay at their pre-start state.
- An abnormal exit relies on the platform device lifecycle to reclaim the utun/Wintun device and its routes (including All Public IPv4 prefix routes); the app provides no reopen-based recovery entry or restore action, and the next start revalidates conflicts.
- After a failure or abnormal termination, copy the diagnostics first to keep the primary cause, then check routes and device status; the report contains no real addresses or traffic content.
- This page gives no commands to change the system default route or proxy or to bypass signature verification, and gives no instructions for configuring passwordless privilege escalation.

## 9. Common failures

| Symptom | Meaning and handling |
| --- | --- |
| Empty client list | First check the scope: the local proxy accepts only clients explicitly pointed at the 127.0.0.1 listen address and never takes over other apps; TUN Single IPv4 captures only the specified host; All Public IPv4 needs real public IPv4 traffic from the host. In-flight connections show as active flows and enter ended records only after they finish |
| Capture service terminated unexpectedly | When the session shows failed or terminated, click Copy Diagnostics to keep the primary stage/error, cleanup state, and device/packet counters, then check the scope, routes, and helper status; restarting the session replaces the report |
| TUN fails right after an upgrade (macOS local build) | A new build's helper protocol (for example All Public IPv4) does not match an older installed Helper and shows a fixed component/protocol category error; reinstall with the new build and re-approve the Helper in System Settings |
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
| Windows pairing signature mismatch | The two EXEs are not from the same build, one was replaced or tampered with, the role or architecture does not match, or the embedded pairing key is missing; TUN shows a fixed component/signature error and never falls back to the paired path; obtain the original package again from a trusted channel |
| Route or Wintun conflict | The macOS target not using enN, a host route, gateway, or /1 VPN split-route conflict is refused; a Wintun conflict may also be refused; the original configuration is kept |
| Upstream unreachable or refusing | The request fails with an error category and never falls back to direct or another exit |
| UDP blocked | HTTP/SOCKS5 exits do not carry UDP inside TUN; under All Public IPv4 the system DNS resolvers are bypassed out of TUN and other UDP is recorded as the fixed blocked category; use Direct when UDP is required |
| Only SNI and ciphertext packets are visible for HTTPS/QUIC | The app installs no root CA and does not decrypt TLS/QUIC; the TLS version, SNI, ALPN, and QUIC Initial SNI/ALPN come from handshake metadata, and business payloads must be checked on the target side |
| Older packets are gone from the list | The per-session packet buffer holds at most 8192 packets and 32 MiB, at most 256 packets per flow, and at most 4096 captured bytes per packet; the oldest packets are evicted when a cap is reached, so export a `.pcap` first when a complete record is needed |
| Opening a `.pcap` is refused | Only standard libpcap content with `RAW`, `Ethernet`, `NULL`, or `LOOP` link types is accepted; files over 64 MiB or 32768 packets, corrupt files, or non-libpcap content are refused without a partial import and without affecting the current session |
| CONNECT succeeded, business failed | The record holds only the tunnel result; check business status on the target side |

## 10. Limits

- Not in the first release: global takeover, per-app split, IPv6 TUN, HTTPS decryption, SOCKS5 UDP, and upstream authentication. All Public IPv4 still covers IPv4 only and is neither a global takeover nor a per-app interceptor.
- Capture inspection parses plaintext protocols and handshake metadata only: no root CA is installed, TLS/QUIC application data is never decrypted, and QUIC Initial packets are read only with the RFC 9001 standard public salt; packet contents, plain HTTP preview, and PCAP/history stay local for viewing and saving.
- Installer may request administrator authorization. GoRequest never receives the password. Ad-hoc signing cannot establish publisher identity. Cancel installation if you cannot verify the source. The GR60 pairing signature also cannot prove the publisher or resist whole-package replacement; authorize only an original package obtained from a trusted channel after checking the published checksums.
- Platforms, architectures, and packages follow [README](../README.md) and the [release workflow](../.github/workflows/release.yml).
