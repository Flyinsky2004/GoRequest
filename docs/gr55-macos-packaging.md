# GoRequest 的 macOS 打包

开发入口仍为 `sh scripts/make-macos-app.sh [--require-capture-helper] [output-dir]`，默认输出到 `bin/GoRequest.app`。可用 `GOARCH=arm64` 或 `GOARCH=amd64` 选择架构。开发包与发行包都要求目标名称未被占用，已有 App 请保留并另选构建目录。脚本不修改已安装的 App。

[发行流程](../.github/workflows/release.yml) 先按架构暂存 helper，再调用 `bash scripts/gr55-package-macos.sh <arch> <version>`。版本须与 `mygo.json` 一致。MyGo 0.7.4 在私有目录构建 App 并跳过 DMG。脚本将 [plist](../scripts/local.gorequest.desktop.tun-mac.plist) 放入 `Contents/Library/LaunchDaemons`，依次签名 `Contents/Resources/gorequest-tun-mac` 和 App，再制作 DMG。发行校验会只读挂载镜像，复核签名、架构、启动参数与套接字，并逐文件比对 App。通过后才发布到 `bin/release/darwin-<arch>`。暂存资源仍由 GR53 的清单清理。

默认使用 ad-hoc 签名，仅支持代理。受信构建需在构建机预先提供可用的 Apple 签名身份，将证书的 40 位十六进制 SHA-1 指纹设为环境变量 `GOREQUEST_MACOS_SIGN_IDENTITY`。非 PR 的 macOS 发行任务可从同名仓库变量读取指纹，托管 runner 默认没有项目证书。脚本不导入证书、不管理钥匙串、不公证。已配置身份时，签名失败或团队不匹配会中止构建，DMG 也须使用同一身份签名。

打包不会注册或启动服务。macOS 13+ 的注册应由用户在直接安装于 `/Applications` 的受信完整 App 中发起，并以系统审批状态为准。套接字模式 0666 只允许本机连接，服务端仍须验证对端内核身份与代码签名。macOS 12 沿用管理员预部署方式。
