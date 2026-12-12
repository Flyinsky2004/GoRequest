# GoRequest 的 macOS 打包

开发入口仍为 `sh scripts/make-macos-app.sh [--require-capture-helper] [output-dir]`，默认输出到 `bin/GoRequest.app`。可用 `GOARCH=arm64` 或 `GOARCH=amd64` 选择架构。开发包与发行包都要求目标名称未被占用，已有 App 请保留并另选构建目录。脚本不修改已安装的 App。

[发行流程](../.github/workflows/release.yml) 先按架构暂存 helper，再调用 `bash scripts/gr55-package-macos.sh <arch> <version>`。版本须与 `mygo.json` 一致。MyGo 0.7.4 在私有目录构建 App 并跳过 DMG。脚本将 [plist](../scripts/local.gorequest.desktop.tun-mac.plist) 放入 `Contents/Library/LaunchDaemons`，依次签名 `Contents/Resources/gorequest-tun-mac` 和 App，再制作 DMG。发行校验会只读挂载镜像，复核签名、架构、启动参数与套接字，并逐文件比对 App。通过后才发布到 `bin/release/darwin-<arch>`。暂存资源仍由 GR53 的清单清理。

默认按单一架构构建，桌面和 Helper 均启用强化运行时并使用 ad-hoc 签名。受信构建需在构建机预先提供可用的 Apple 签名身份，将证书的 40 位十六进制 SHA-1 指纹设为环境变量 `GOREQUEST_MACOS_SIGN_IDENTITY`。非 PR 的 macOS 发行任务可从同名仓库变量读取指纹，托管 runner 默认没有项目证书。脚本不导入证书、不管理钥匙串、不公证。已配置身份时，签名失败或团队不匹配会中止构建，DMG 也须使用同一身份签名。

打包不会注册或启动服务。macOS 13+ 的 Apple 团队签名版从 `/Applications` 内的完整 App 发起 SMAppService 注册，按系统提示审批。套接字模式 0666 只允许本机连接，服务端仍须验证对端内核身份与代码签名。macOS 12 沿用管理员预部署方式。

## 临时签名版的本机安装（GR56）

在 macOS 13+ 上把完整 App 移到 `/Applications`，重新打开，进入「抓包 → TUN」。只有点击「安装 Helper」才会通过系统的 `pkgbuild` 在临时目录制作未签名的安装包并交给 macOS 安装器。请核实应用来源后再授权。安装器可能要求管理员凭据，GoRequest 不接收密码。若系统策略拒绝，请取消安装并使用本机代理。

关闭安装器，回到应用点击「刷新状态」。服务尚未就绪时可打开系统设置检查「登录项与扩展」的后台权限。安装完成不代表已启动 TUN。安装器会写入独立的系统服务，每台机器只保留一组本地授权。它记录发起安装的用户 UID、桌面和 Helper 的 CDHash。更新程序或切换账户后需要重新安装，重新绑定会替换之前的本地授权。代码哈希无法证明发布者身份。

本机服务名为 `local.gorequest.desktop.tun-mac.local`。删除 App 不会卸载系统服务。若要移除，先停止会话并退出应用，再由管理员卸载该系统域的 launchd 作业，删除 `/Library/LaunchDaemons/local.gorequest.desktop.tun-mac.local.plist` 和 `/Library/PrivilegedHelperTools/local.gorequest.desktop.tun-mac.local` 专属目录，按需清理同名安装收据。保留相邻的其他项目及正式签名服务。
