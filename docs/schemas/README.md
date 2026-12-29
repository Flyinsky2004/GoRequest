# 项目 YAML v1 字段 Schema

状态：v1 发布物（2026-12-29）。全部文件可离线使用：不联网、不执行项目内容、不读取本机凭据。Schema 按 JSON Schema 2020-12 描述 **YAML 解码后的 JSON 结构**，字段与 `internal/core` 的加载代码一一对应。

## 1. 文件清单

| 文件 | 对应存储路径 | 对应 Go 类型 |
| --- | --- | --- |
| [project.schema.json](project.schema.json) | `.gorequest/project.yaml` | `core.ProjectFile`、`core.Defaults` |
| [environment.schema.json](environment.schema.json) | `.gorequest/environments/<id>.yaml` | `core.Environment` |
| [collection.schema.json](collection.schema.json) | `.gorequest/collections/**/collection.yaml` | `core.Collection`、`core.CollectionIdentity` |
| [auth.schema.json](auth.schema.json) | `.gorequest/auth/<id>.auth.yaml` | `core.AuthScheme`、`core.OAuthConfig` |
| [request.schema.json](request.schema.json) | `.gorequest/collections/**/*.request.yaml` | `core.Request` 及其 `HTTPDef`/`WSDef`/`GraphQLDef`/`Body`/`KV`/`AuthRef` |

每个文件都以 `$id` 标识自身（`urn:gorequest:format:v1:<entity>`），`$ref` 只引用本文件的 `#/$defs/*`，因此**单个文件即可离线校验**，不会触发网络抓取。各文件之间有意重复 `authRef`/`authScheme`/`oauth` 定义，换取自包含；修改其中一处时必须同步其余文件。

## 2. 离线使用

语法检查（不需要额外依赖）：

```bash
python3 -m json.tool docs/schemas/request.schema.json > /dev/null
```

语义校验：任选一个支持 JSON Schema 2020-12 的本地校验器，先把目标 YAML 按 YAML 1.2 转成 JSON，再对照相应 `$defs` 校验。注意：**仓库没有捆绑校验器，也没有在 CI 中调用外部校验器**；`internal/doccheck/gr65_schema_test.go` 只检查 Schema 可解析、`$ref` 与元数据自洽，以及字段、枚举和版本常量与 `internal/core` 不漂移。它不代表对某个真实项目做过 Schema 校验。

YAML 与 JSON 的差异需要自行处理：重复键在本产品的严格解析器里是错误，但普通 YAML 转换器可能静默取最后一个；`{{...}}` 只是字符串模板，Schema 不求值。

## 3. Schema 能表达与不能表达的内容

Schema 覆盖：字段集合（`additionalProperties: false`，只有 `extensions` 开放）、`schemaVersion: 1`、类型、枚举、字段互斥（body/assert 目标/AuthRef 形态）、文件引用字段只接受字符串（路径与 `local:<slot>` 的具体规则见下表）、时长字面量。

以下规则只能在运行时检查，Schema 有意不表达：

| 规则 | 检查位置 |
| --- | --- |
| `schemaVersion` 高于 1 立即拒绝，不降级保存 | `core.SupportedSchemaVersion`、`ValidateEntityYAML`、`OpenProject` |
| 未知字段、重复键、`<<` 合并键、Git 冲突标记、非 UTF-8、NUL | `ParseStrictYAMLTree`、`decodeStrict` |
| 跨文件引用：`auth.ref`/`defaults.auth` 指向的方案是否存在（加载时检查）；`body.file` 与 multipart 分段引用的路径安全（加载时）和文件存在（发送前）；`assert.schema.ref` 能否解析（运行前） | `ValidateIdentity`、`ValidateProjectRelPath`、`openBodyFileRef`、`internal/runner` |
| 路径安全：绝对路径、盘符、反斜杠、`..` 穿越、符号链接逃逸 | `ValidateProjectRelPath`、`Store.resolve` |
| 资源上限：单个 YAML 4 MiB、文档 16 MiB、扫描 10000 个文件、嵌套 64 层、50000 节点、64 个别名、展开 100000 节点 | `core.DefaultMax*`、`core.YAMLLimits` |
| `timeout` 必须能被 `time.ParseDuration` 解析且为正数 | `validateRequest` |
| `protocol`、`http.method`、`url` 组合语义（websocket 只接受 `WS`；graphql 默认 POST 且只能用 GET/POST；url 去空白后不得为空） | `validateRequest`、`ValidateGraphQL` |
| `apikey` 必须有 `name`；`in` 只接受 header/query/cookie；OAuth 的 grantType/clientAuthMethod/useToken 归一化后必须在支持集合内 | `validateAuthScheme`、`ValidateOAuthScheme` |
| GraphQL：文档语法、单个操作选择、GET 只能 query、订阅不支持、文档与变量各 256 KiB、variables 必须是 JSON 对象、不得同时写 `http.body` | `ValidateGraphQL`、`auditRequestAST` |
| Body：`value`/`file` 互斥与必需来源、text/xml 必须是标量、未知 form 字段、media type 语法、`local:<slot>` 槽名规则 | `InspectBody`、`ValidateBody` |
| 断言 DSL：每条恰好一个 target、header/jsonpath 至少一个 matcher、`exists: false` 不得与其他 matcher 组合、JSONPath 子集、regex 可编译 | `internal/runner`（本 Schema 只镜像字段名，语义由 runner 拥有） |

## 4. 与加载器的已知差异

Schema 描述 **v1 规范格式**；加载器为兼容旧项目而更宽松。被 Schema 拒绝不代表应用无法打开文件：

| 位置 | Schema | 加载器 |
| --- | --- | --- |
| `project.yaml`、`collection.yaml` 的 `id` | 必填 | 缺失不报错（仅失去稳定身份）；新建文件夹/项目总会写入 |
| `request` 的 `header`/`jsonpath` matcher | 未强制 | 必须至少一个 matcher |
| `text`/`xml` 的 `value`、form 项的 `name`/`value` 等 | 允许标量（含数字/布尔/null） | 按 YAML 标量原文读取，规范写法是字符串 |
| `url`、`id`、`name` 的首尾空白 | 只要求含非空白字符 | 去空白后再判空 |
| `extensions` 内部结构 | 任意 JSON | 原样保留，不解释 |
| `documentation` 引用 | 字符串数组 | 加载时不检查存在性；OpenAPI 导出时才尝试读取已有文档 |

反之，Schema 通过也不代表项目可运行：引用、路径、大小与上表语义仍由上面列出的运行时检查决定。

## 5. 版本与兼容

- 五个文件都固定 `schemaVersion` 为常量 1。更高版本的语义未知，因此**拒绝执行、拒绝降级保存**，不静默删字段。
- 新字段只能加进 `extensions`（不改变 v1 语义），或作为 v2 引入并同时更新本目录、`internal/core` 与 `internal/doccheck/gr65_schema_test.go`。
- 打开项目不会重写未编辑的文件；保存走保留注释与键序的合并写入，未识别但被允许的扩展字段不会被丢弃。
- **不提供自动迁移工具**：本目录只是格式声明。备份、外部冲突与损坏恢复步骤见[存储格式第 9、10 节](../storage-format.md#9-格式-schema-与离线校验)。
