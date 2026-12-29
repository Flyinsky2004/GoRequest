# GR65 CI 与发布质量门禁

状态：构建级完成，未在 GitHub 远程运行。本文件描述两处工作流的实际约定：[ci.yml](../.github/workflows/ci.yml) 与 [release.yml](../.github/workflows/release.yml)。

## 1. 触发矩阵

| 事件 | 工作流 | 检查的提交 | 说明 |
| --- | --- | --- | --- |
| `pull_request`（任意路径） | ci.yml | `github.ref`（PR 合并 ref） | 所有 PR 都跑 build、vet、test、race |
| `push` 到 main | ci.yml | `github.ref` | 主线持续集成 |
| `workflow_call` | ci.yml | `inputs.ref` | 只由 release.yml 的 quality 作业调用 |
| `release: published` | release.yml | `refs/tags/<release tag>` | quality 通过后才开始四平台打包 |
| `workflow_dispatch`（必填 tag） | release.yml | `refs/tags/<inputs.tag>` | 与 release 事件同一门禁 |

`release.yml` 的 `pull_request` 路径过滤器同时包含 `ci.yml` 与 `release.yml`，因此改动门禁本身也会触发一次四平台打包预检。quality 作业的 `with.ref` 表达式为：PR 取 `github.ref`，release 事件取 `refs/tags/<tag_name>`，手工 dispatch 取 `refs/tags/<inputs.tag>`。tag 只经表达式、workflow 输入和步骤 env 传递，从不拼进 shell 命令行；构建步骤用 Node 读取 `process.env.RELEASE_TAG` 并以版本正则复核后才写入 `mygo.json`，发布步骤用 `"$RELEASE_TAG"` 引用，仓库名来自 `github.repository`。

## 2. 检查项

| 作业 | runner | 超时 | 命令 |
| --- | --- | --- | --- |
| build | `macos-15` | 30 分钟 | `go build ./...`、`go vet ./...` |
| test | `macos-15` | 60 分钟 | `go test -count=1 -timeout 20m ./...` |
| race | `macos-15` | 120 分钟 | `go test -race -count=1 -timeout 40m ./...` |

Go 版本取自 `go.mod`（`actions/setup-go` 的 `go-version-file`，当前 `go 1.27.3`），不另立版本号。checkout 与 setup-go 复用 release.yml 已固定的 SHA，权限为 `contents: read`，不使用 secret，不写入 `mygo.json`，不打包、不上传。

race 作业显式设置 `CGO_ENABLED: '1'`：`workflow_call` 不传递调用方 workflow 级 `env`，竞态检测器又需要 cgo，因此不能依赖调用方或 runner 之外的默认值。build 与 test 沿用 runner 默认的环境。

## 3. TypeScript 版本解析

`internal/sdkgen` 的 `TestTypeScriptTypecheckIfAvailable` 在 `GOREQUEST_TSC` 未设置时回退 PATH 上的 `tsc`，缺失或低于 5.7 时显式 skip。CI 不依赖 runner 预装版本：

1. 在 `$RUNNER_TEMP/gr65-typescript` 先写入最小 `package.json`（`{"name":"gr65-typescript","private":true}`），再以 `npm install --prefix` 安装 `typescript@5.9.3`（`--no-save --no-package-lock --no-fund --no-audit --ignore-scripts`）；安装物与清单都在 runner 临时目录，不写入仓库。
2. 打印 `node --version`、`npm --version`，确认 `node_modules/.bin/tsc` 可执行。
3. 执行 `tsc --version`，要求输出恰为 `Version 5.9.3`，否则退出 1。
4. 把绝对路径写入 `GITHUB_ENV` 的 `GOREQUEST_TSC`，使该测试真正执行而不是 skip。

选 5.9.3 的理由：生成器使用 `rewriteRelativeImportExtensions`，需要 TypeScript 5.7 及以上；固定精确版本避免 minor 升级改变类型检查结果。test 与 race 各自使用全新 runner，因此重复一次安装步骤；两处逻辑必须保持一致。

## 4. 失败行为

- build、test、race 任一失败，`workflow_call` 返回失败，release.yml 的 build 因 `needs: quality` 不会开始，publish 又依赖 build，因此不会创建或上传任何资产。
- 没有 `continue-on-error`、`|| true` 或仅放大超时来吞掉失败；失败保留在 checks 与步骤日志里。
- 打包矩阵仍为 `fail-fast: false` 的四平台；质量门禁失败时整个 build 作业失败，publish 跳过，已有 release 不会被改动。
- 并发组按工作流名与 ref 区分：PR 与 main 的新运行取消旧运行；release 事件与手工 dispatch 为发布门禁，`cancel-in-progress: false`，不会互相取消。
- quality 只读：不签名、不打包、不接触 `GOREQUEST_MACOS_SIGN_IDENTITY`；上传权限仍只出现在原有 publish 作业。

## 5. 与发布流程的衔接

`quality` → `build`（四平台矩阵、签名、清单校验不变）→ `publish`。release 事件检出实际发布 tag，手工 dispatch 检出输入的已存在 tag，PR 检出合并提交；三者都先通过同一套 build、vet、test、race 才进入打包。tag 不存在时 quality 的 checkout 直接失败；tag 存在但不符合 `v1.2.3` 形式时 build 的版本步骤显式报错退出。两者都使门禁失败，不会开始打包。

## 6. 本地静态核对

```bash
ruby -ryaml -e 'YAML.load_file(".github/workflows/ci.yml"); puts "ci ok"'
ruby -ryaml -e 'YAML.load_file(".github/workflows/release.yml"); puts "release ok"'
git diff --check 57d4348740efe158ef639a30122cb02d86157b1f
go build -p 2 ./...
go vet -p 2 ./...
go test -p 2 -exec=/usr/bin/true -run '^$' ./...
go test -exec=/usr/bin/true -run '^$' ./internal/doccheck
```

最后两条用空执行器只编译测试包，不运行用例；复盘条目的结构校验在合入后由 `go test ./internal/doccheck` 实际执行。

## 7. 未覆盖项

- 未触发任何远程运行：runner 镜像、npm 临时安装、macOS 工具链与 race 实跑都待首次推送后验证。
- CI 只覆盖 macOS arm64 原生 runner；Windows、Linux 的语义与四平台打包仍由 release 矩阵和既有验收矩阵（见 [acceptance.md](acceptance.md)）负责。
- 签名、安装包、Helper 部署与实机交互不在本卡范围，相关限制见 [gr53-acceptance.md](gr53-acceptance.md)。
