# GR61-W · Windows Npcap 只读旁路抓包

本文件描述 `internal/capture` 在 Windows 上的只读旁路抓包实现（GR61-W）。实现只新增平台文件，不接入 UI、代理、TUN 或公共注册表；上层 K 负责 `pcapDecodePacket`、双向判断与目标过滤。

## 1. 范围与边界

- 用现有 `golang.org/x/sys/windows` 动态加载本机**已安装的官方 Npcap**，不使用 cgo、Npcap SDK、新模块，也不捆绑或再分发任何 Npcap 文件。
- 只读取所选物理适配器上的 Ethernet 帧；IPv4、方向判断与用户目标过滤由上层 K 完成，平台层不做协议过滤。不注入、不混杂、不修改 Npcap 服务、注册表、路由或提权策略。
- 与代理模式、单目标 TUN、全部公网 TUN 完全独立：没有新的 `Mode` 值，没有 `init()` 注册，没有公共注册表改动。本卡交付到 `openPassiveSource` 端口为止，UI 与 `ModePassive` 归 K。

## 2. 运行前提

### 2.1 官方 Npcap 安装

- 需要官方 Npcap 安装器安装的 Npcap（非 WinPcap）。加载路径固定为：

  ```text
  %SystemRoot%\System32\Npcap\wpcap.dll
  ```

  路径来自 `GetSystemDirectory`，不接受用户指定路径、PATH、当前目录或 rpcap URL。
- 只加载 `wpcap.dll`，**调用** `pcap_lib_version()` 并校验其返回的 `Npcap version <major>.<minor>` 产品标识（官方串形如 `Npcap version 1.80, based on libpcap version 1.10.5`）；`GetProcAddress` 得到的是函数入口，绝不能当字符串读取。WinPcap、改名库或无法解析的版本串都按 `ErrComponent` 拒绝。
- 依赖搜索使用 `LoadLibraryExW` 的 `LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_SYSTEM32`：只在 `System32\Npcap` 与 `System32` 内解析依赖，不修改进程全局搜索策略。
- 未安装 Npcap、DLL 架构不匹配（例如 arm64 进程遇到 x64 DLL）、缺少必要导出函数，均返回 `ErrComponent`，不会退回 WinPcap 或静默降级。

### 2.2 管理员限制

- Npcap 安装器提供“Restrict Npcap driver's access to Administrators only”选项。启用该限制时，非管理员进程 `pcap_open_live` 会因访问被拒失败，本实现映射为 `ErrPermission`。
- 本卡不发起 UAC、不修改驱动 ACL、不更改 Npcap 安装选项。需要抓包时由用户决定以管理员身份运行应用，或由管理员调整 Npcap 安装选项；应用内不提供绕过路径。
- 中文环境的 errbuf 是系统 ANSI 代码页文本（如 GBK）。实现先按 `CP_ACP` 转为 UTF-16/UTF-8，再匹配英文与简繁中文的“拒绝访问/权限/提升”等关键词；不得只匹配英文，否则中文 Windows 会把权限拒绝误报为设备不可用。
- 上层对 `ErrPermission` 的提示应说明两条合法路径：以管理员身份运行应用，或由管理员在安装 Npcap 时不启用仅管理员访问限制；不得引导绕过系统安全策略。
- `ErrPermission` 只表示操作系统拒绝打开适配器，不会泄露驱动原始错误文本、设备路径或 GUID。

### 2.3 平台

- 构建目标：`windows/amd64`、`windows/arm64`，均使用 `CGO_ENABLED=0` 交叉编译验证。
- 运行时 Npcap 架构必须与应用进程一致；Windows on Arm 需要厂商提供的 arm64 Npcap，缺失或架构不符时按 `ErrComponent` 报告。
- macOS/Linux 不包含这些文件（build tag `windows`）；Darwin BPF 实现由 M 卡在独立文件提供同样的 `openPassiveSource` 签名。

## 3. 接口契约

```go
func openPassiveSource(ctx context.Context, index int, emit func([]byte, time.Time)) (Service, error)
```

- `index` 是 Go `net.Interface.Index`，必须为正。成功返回即已绑定适配器：`pcap_open_live` 成功、链路类型为 Ethernet、已切到非阻塞。
- `emit` 必须非空，只在 `Serve` 期间由单协程同步调用。每次传入一帧完整 Ethernet 数据（含 14 字节二层头，不含 BPF/pcap 记录头）与抓取时间；内存只借用至回调返回，实现会复用内部缓冲。回调内不得调用本 Service 的 `Close`：`Close` 会等待在途回调返回后才完成，以保证此后不再回调。
- 双向不做过滤：适配器收到与发出的帧都按原样交给上层，由 K 依据本机地址判断方向并按用户目标过滤。
- 错误归一为既有 `ErrPermission`、`ErrComponent`、`ErrDeviceUnavailable`、`ErrCleanup` 或上下文错误；不新增错误值。
- `Close` 在 `Serve` 未启动、并发执行或已结束时都可用且幂等；必须能解除空闲等待；返回前关闭 pcap handle、卸载 DLL，且此后不再调用 `emit`。
- `Serve` 正常取消或关闭时返回 `nil`；驱动读取失败返回 `ErrDeviceUnavailable`。`Serve` 退出时也会自行 `Close`，与上层清理重复调用安全。

## 4. 选择适配器与加载库

1. `net.InterfaceByIndex(index)` 必须是 up、非 loopback、非 point-to-point，且至少有一个 IPv4 地址；任何一项不满足返回 `ErrDeviceUnavailable`。
2. 用 `GetAdaptersAddresses(AF_INET)` 找到 `IfIndex == index` 的条目，取 `AdapterName`（GUID 字符串）。不按友好名、字符串子串或“第一个设备”猜测。
3. `AdapterName` 必须匹配规范 `{XXXXXXXX-XXXX-XXXX-XXXX-XXXXXXXXXXXX}` 形式，统一转大写后拼成唯一的设备名：

   ```text
   \Device\NPF_{...}
   ```

   其他形式（rpcap、任意路径、错误长度、非十六进制字符、嵌入 NUL）一律拒绝，不进入 DLL。
4. 从 `GetSystemDirectory` 构造绝对路径加载 `wpcap.dll`，解析以下最小只读 API 并逐项检查：

   - `pcap_lib_version`
   - `pcap_open_live`
   - `pcap_datalink`
   - `pcap_setnonblock`
   - `pcap_next_ex`
   - `pcap_close`

`pcap_open_live` 使用 `promisc=0`、`snaplen=65553`（= 65535 字节最大 IPv4 报文 + 14 字节 Ethernet 头 + 4 字节 VLAN 头）、100ms 短超时，错误缓冲区固定 256 字节。任何打开失败先按 `CP_ACP` 解码 errbuf，再按中英文关键词映射：拒绝访问/权限/提升类返回 `ErrPermission`，其余返回 `ErrDeviceUnavailable`；errbuf 原文不外泄。

## 5. 帧、时间戳与轮询

- `pcap_datalink` 必须返回 `DLT_EN10MB`（1），否则关闭 handle 并返回 `ErrDeviceUnavailable`。
- `pcap_setnonblock(1)` 必须成功；空闲时用 10ms 定时等待（可被取消或 `Close` 立即打断），不忙循环。持续有包时每帧都检查上下文与关闭信号。
- Windows 为 LLP64，`struct pcap_pkthdr` 为 16 字节：`int32 tv_sec`、`int32 tv_usec`、`uint32 caplen`、`uint32 len`。实现按偏移读取，绝不把 `long` 当成 64 位；时间戳按 Unix 秒/微秒解释后传给上层。
- `pcap_next_ex` 返回值按 32 位有符号整数解释：`1` 有包，`0` 暂无包，负数终止。每条返回的驱动指针只在当次调用内有效，header 与数据立即复制到 Go 缓冲，不跨调用保存。
- 数据长度校验：`caplen` 不得超过 `snaplen`（否则视为 ABI/驱动异常并终止）；`caplen == snaplen` 是合法边界。单帧要求 `14 <= caplen == len` 且数据切片长度一致，时间戳字段合法；截断帧、零长帧、异常时间戳逐帧丢弃，不向上层传出半帧。snaplen 取 65553 是为了容纳最大 IPv4 报文加上 Ethernet/VLAN 链路层头，避免最大合法帧被截断后丢弃。
- 每会话只有一块 65553 字节复用缓冲，内存有界。

## 6. 生命周期与并发

- `pcap_next_ex`、`emit` 与 `pcap_close` 由同一互斥量串行化：`Close` 会等待正在执行的读取/回调结束，之后不再有任何回调，也不会出现 `pcap_close` 与读取并发。
- 打开失败路径（库版本不符、`pcap_open_live` 失败、链路类型不符、`pcap_setnonblock` 失败、上下文取消）都会关闭已打开的 handle 并卸载 DLL。
- DLL 只在 handle 关闭后卸载；`Close` 幂等，`Serve` 未启动、正常结束、出错结束三种情况都由统一路径回收。
- 不保留任何驱动指针、设备名或原始错误文本；诊断只使用既有错误值。

## 7. 回归测试源码（本轮未执行）

测试按 build tag `windows` 编写，通过可替换的依赖表注入假接口/假 pcap 表，不需要真实驱动或真实网卡：

- 合法、大小写混合与伪造 GUID/路径（rpcap、任意设备路径、错误长度、非十六进制、NUL）的规范化与拒绝。
- 接口不存在、index 不符、down、loopback、point-to-point、只有 IPv6、地址查询失败、AdapterName 查询失败。
- 库缺失（`ErrComponent`）、打开被拒（`ErrPermission`）、错误链路类型、`pcap_setnonblock` 失败与打开失败时的 handle/DLL 回收。
- 双向帧与时间戳透传；零长、短帧、`caplen != len`、数据长度不符、微秒越界、负时间戳逐帧丢弃；`caplen == snaplen` 接受、`snaplen+1` 拒绝，并断言 snaplen 至少为 65535+18。
- 读空后的可取消等待、上下文取消、`Close` 解除阻塞、重复 `Close`、`Serve` 前后 `Close`、驱动错误终止、关闭与回调的先后关系、卸载失败映射 `ErrCleanup`。
- `pcap_lib_version` 的调用层：用 `windows.NewCallback` 构造本地假库函数，返回包级保活字符串地址，断言实现调用函数后读取返回值，而不是读取函数入口机器码；另测官方 `Npcap version 1.80, based on libpcap version 1.10.5` 串与解析边界。
- `pcap_pkthdr` 的 LLP64 偏移、`caplen` 上限、`snaplen` 边界夹具。
- errbuf 权限映射：英文、简体中文与繁体中文关键词；中文夹具按系统 `CP_ACP` 编码，代码页无法无损表示时显式 skip，并以纯匹配器用例覆盖中文文本判定。

本轮用户明确要求只构建、不执行任何测试（包括 `internal/doccheck`），以上用例只做编译检查。

## 8. 构建级验收记录（2026-12-14）

工作树 `gr61-w`，共同基线 `e5c526d`。本轮实际执行且逐项退出 0：

```text
gofmt -l internal/capture/passive_windows.go internal/capture/npcap_windows.go \
        internal/capture/passive_windows_test.go internal/capture/npcap_windows_test.go   # 无输出
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./internal/capture
CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go vet ./internal/capture
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go test -exec=/usr/bin/true -run '^$' ./internal/capture
CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go test -exec=/usr/bin/true -run '^$' ./internal/capture
```

全仓构建、vet、测试编译与三目标交叉构建结果见交付 `result.txt`。**构建级通过，测试未跑**：没有运行任何测试、UI、真实网卡抓包或实机授权流程，因此不能据此声称功能已在 Windows 实机验证。

## 9. 实机验收步骤（全部待验）

后续在 Windows 实机（amd64/arm64 各一台）按下列顺序验证，并保留脱敏记录：

1. 用官方安装器安装 Npcap，确认 `%SystemRoot%\System32\Npcap\wpcap.dll` 存在；应用与 Npcap 架构一致。
2. 由 K 的入口选择一块有 IPv4 的物理网卡，先建立局域网/默认网关上的 TCP 连接再开始旁路抓包，确认连接中途打开也能看到双向帧。
3. 制造合成流量（例如私网地址之间的 TCP/UDP），确认上下行都到达详情页；确认没有注入、没有混杂模式、没有改动 Npcap 服务/注册表/路由。窗口允许时用受控的最大长度 IPv4 报文（含 Ethernet/VLAN 头，接近 65553 字节）验证完整帧不被截断或丢弃。
4. 反复停止与重新开始至少 10 次，确认每次都成功重新绑定（无 handle 或 DLL 泄漏），关闭过程不卡住。
5. 分别验证：未安装 Npcap → `ErrComponent`；安装器限制管理员访问且以普通用户运行 → `ErrPermission`；所选接口无 IPv4/down → `ErrDeviceUnavailable`；错误架构 DLL → `ErrComponent`。
6. 在简体中文与繁体中文 Windows 上重复第 5 步的管理员限制用例，确认本地化 errbuf 仍映射 `ErrPermission`，且提示同时给出“以管理员身份运行”和“管理员调整 Npcap 安装选项”两条路径。
7. 应用空闲时卸载/升级 Npcap，确认错误被归类且不影响代理与 TUN 原有模式。

以上各项在实机执行前均标记为“待验”，不以交叉编译或测试源码编译代替。
