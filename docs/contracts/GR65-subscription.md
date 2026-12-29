# GR65-sub · 在 Runner 中读取一次 GraphQL 订阅

## 保存请求和 Suite

以下示例假定本地服务在 `127.0.0.1:8080/graphql` 提供 `graphql-transport-ws`，订阅成功后发送的第一条 `next` 含有 `{"data":{"changed":{"room":"blue","id":"evt-1"}}}`。请按实际服务调整地址、字段与断言。两个文件都放在现有项目的 `.gorequest/` 下，使用未占用的文件名和 ID。

`collections/watch.request.yaml`

```yaml
schemaVersion: 1
id: watch-room
name: Watch room
protocol: graphql
http:
  method: POST
  url: http://127.0.0.1:8080/graphql
timeout: 8s
graphql:
  document: |
    subscription Watch($room: String!) {
      changed(room: $room) { room id }
    }
  operationName: Watch
  variables: '{"room":"{{room}}"}'
```

`suites/watch.suite.yaml`

```yaml
schemaVersion: 1
id: room-events
name: Room events
variables:
  room: blue
steps:
  - id: watch
    request: watch-room
    assert:
      - {jsonpath: $.data.changed.room, equals: blue}
      - {jsonpath: $.data.changed.id, exists: true}
    extract:
      - {name: eventId, from: jsonpath, path: $.data.changed.id}
```

在桌面「集合 / Suite 运行器」中选择「已保存 Suite」和上述文件，点击「运行保存快照」。后续步骤声明 `needs: [watch]` 后可引用 `{{steps.watch.eventId}}`。机密值使用已在本地绑定的 `{{secret.name}}` 引用，提取私有字段时显式设置 `sensitive: true`。项目打开和 Runner 预检均不会发起订阅。集合运行也使用保存快照，示例中的 `room` 在集合模式下需由项目、环境、目录或请求提供。

当前 Suite 编辑器的 `suiteedit.CheckSelectable` 仍使用 HTTP 操作校验，不能在编辑器中新增或重存订阅步骤。项目检查也可能显示 HTTP 不支持订阅的诊断。上述文件由 Runner 直接加载。手工订阅仍由 GraphQL 标签页管理，可持续接收多条消息。

## 运行与边界

- `App.StartRunner` 重新打开项目，`prepareDesktopRunner` 冻结网络、凭据与文件。Runner 的 `buildStepPlan` 按 `AnalyzeGraphQLDocument` 选定的操作分派。查询和变更沿用原 HTTP 计划。订阅只在请求副本上构建握手计划，不发送普通 HTTP 请求。多操作文档必须指定 `operationName`。
- `runneradapter.Executor.PreflightProtocol` 离线检查已引用的 SDL、摘要、变量、步骤依赖、握手头、代理、TLS 选项及目标策略。运行时再以实际行、上游输出和认证后的请求检查。URL 保留路径、查询行与认证参数，http/https 分别映射到 ws/wss，已有 ws/wss 可直接使用。OAuth/OIDC 沿用 Runner 非交互提供器，需要用户登录或确认的目标会失败。
- 每次尝试建立一个连接，等待 `connection_ack` 后订阅一个操作。收到首条 `next` 后对仍活动的操作发送 `complete` 并关闭套接字。不自行重连，重试遵循 Suite 规则。取消或失败会释放连接。
- 总时限按设备总超时、请求超时、默认 10 秒的顺序取第一个正值。连接确认最多等 10 秒，正常关闭等待对端响应最多 2 秒，均受总上下文约束。文档和解析后的变量各限 256 KiB，单条 WebSocket 消息限 1 MiB，首条载荷还受 `MaxResponseBytes` 限制。每操作只接收一条消息，队列容量为 1。

## 结果与失败

断言和提取使用首条结果的 `$.data`、`$.errors`、`$.extensions` 及本地生成的 `$.subscription`。业务失败不发布输出。报告中的 `proto` 为 `graphql-transport-ws`，HTTP 状态为零且在 JSON 中省略。每次已执行订阅的 `protocolFacts` 版本为 1，记录 `state`、`acked`、`next`、`errors` 数量、`closeCode`、传输结束原因 `end` 和消息计数 `sent`、`received`。该字段不保存服务器正文、关闭原因文本、认证头或目标 URL。断言及提取结果仍按 Runner 规则脱敏。

| state | 含义 |
| --- | --- |
| next | 收到首条可用结果，随后仍须通过断言和提取 |
| complete-before-next | 服务端在首条结果前结束操作 |
| operation-error | 服务端返回操作级 error |
| graphql-errors | next 带有业务 errors，默认失败。已有 `extensions.graphqlAllowErrors: true` 允许对这种 next 继续断言 |
| invalid-next | 缺少有效结果或数据格式无效 |
| limit | 超出接收消息数或字节限制，标记 truncated |
| timeout / canceled | 订阅超时 / 运行被取消 |
| configuration-error / protocol-error / transport-error | 建连配置被拒、协议错误或传输失败 |

预检失败没有网络尝试或协议计数。回环测试源码见 `internal/protocolrun/runneradapter/subscription_test.go`，已保存请求与 TLS 快照用例见 `internal/desktop/gr65_sub_test.go`。
