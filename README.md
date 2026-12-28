# MCP Client Monitor

一个 MCP(Model Context Protocol)客户端监控 UI,类似 [MCP Inspector](https://github.com/modelcontextprotocol/inspector),用 Go 编写:

- UI 框架:[github.com/egoist/mygo](https://github.com/egoist/mygo) v1.0.0-beta.15(web 前端模板,系统 WebView)
- MCP 协议:[github.com/modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk) v1.9.1
- 前端:原生 TypeScript + [Vite](https://vite.dev),无 UI 框架

单个 Go 二进制,前端由 `mygo build` 嵌入;`mygo generate` 从 Go 服务生成带类型的 TypeScript 客户端(`src/mygo.ts`,勿手改)。

## 运行

```sh
npm install        # 首次
npm run dev        # 开发:热重载,自动打开窗口
npm run build      # 打包发布版(嵌入前端)
```

开发要求:Go 1.27+、Node/npm(本机无 bun,`mygo.config.ts` 的 devCommand/buildCommand 已改为 `npm run`)、Windows 需要 WebView2 Runtime。

## 界面布局

```
┌──────────────┬──────────────────────────────────────────┐
│ 侧栏(连接)   │  Tabs: Tools | Resources | Prompts        │
│  Transport   │        | History | Log                   │
│  STDIO/HTTP/ │ ┌────────────┬───────────────────────┐    │
│  SSE         │ │ 列表(过滤) │ 详情 / 参数表单 / 结果  │    │
│  连接表单     │ │ (滚动)     │ (滚动)                │    │
│  服务器信息   │ └────────────┴───────────────────────┘    │
└──────────────┴──────────────────────────────────────────┘
```

- 左侧栏:传输类型切换(STDIO / HTTP / SSE)、连接参数、Connect/Disconnect、服务器信息卡片、Refresh tools 按钮。
- 右侧主区:五个标签页,每个列表页都是「左列表 + 右详情」双栏;列表和详情各自独立滚动,窗口装不下时不出横向溢出。

## 连接逻辑(Go 侧,`mcpclient.go`)

绑定的服务为 `Mcp`(`mygo.Bind`),前端通过生成的 `Mcp.*` 函数调用:

| 方法 | 作用 |
|---|---|
| `Connect(cfg)` | 建立会话。cfg:`{transport, command, args, env}`(stdio)或 `{transport, url, headers, probeIntervalSec}`(http/sse) |
| `Disconnect()` | 关闭会话 |
| `Status()` | 当前服务器信息,未连接返回 null |
| `ListTools()` | 列出工具(自动跟随分页) |
| `CallTool(name, argsJSON)` | 调用工具,argsJSON 为原生 JSON 字符串 |
| `ListResources()` / `ReadResource(uri)` | 列出 / 读取资源 |
| `ListPrompts()` / `GetPrompt(name, argsJSON)` | 列出 / 渲染 Prompt |
| `RefreshTools` 按钮 | 重新执行 `ListTools`(即原来的 Ping,已改为刷新工具列表) |

实现要点:

- **传输**:stdio 用 `exec.Command` + `CommandTransport`(env 在系统环境之上追加);http 用 `StreamableClientTransport`,sse 用 `SSEClientTransport`;自定义 HTTP 头通过包装 `http.Client` 的 `RoundTripper` 注入。
- **握手不持锁**:`Connect` 用 `connecting` 标志防并发,握手在锁外进行,挂死的服务器只阻塞这一次调用;成功后再加锁存入 session。
- **Disconnect 不持锁关闭**:SDK 的 `Close()` 会等通知处理器结束,而处理器(事件转发)也要拿同一把锁,持锁关闭会死锁;先清状态、解锁、再 `Close()`。
- **分页**:`ListTools/ListResources/ListPrompts` 用 SDK 迭代器 `session.Tools/Resources/Prompts`,自动跟随 `nextCursor`,不用单发的 `List*`(只返回第一页)。
- **参数精度**:`CallTool` 的参数以 `json.RawMessage` 透传,前端也按原文拼 JSON,大整数(>2^53)不丢精度。
- **二进制内容**:SDK 把 `ImageContent.Data`、`AudioContent.Data`、`ResourceContents.Blob` 解码为原始字节,Go 侧重新 base64 编码后给前端,前端拼 `data:<mime>;base64,...` 直接渲染图片/音频。
- **stderr 转发**:stdio 服务器的 stderr(MCP 规范指定的日志通道)被接管,逐行作为 `[stderr] ...` 发到 Log 面板,不再丢弃。
- **健壮性**:服务器 `initialize` 缺 `serverInfo` 时不再 panic;`logging/message` 的 `data` 为对象时序列化为 JSON 而非 Go map 语法。

## 事件(Go → 前端)

`mygo.NewEvent`,前端 `events.*.on(...)` 订阅:

| 事件 | 触发 |
|---|---|
| `toolsChanged` / `resourcesChanged` / `promptsChanged` | 服务器主动通知列表变化 → 自动重新拉取对应列表 |
| `serverLog` | 服务器 `logging/message` 通知 + stdio stderr,逐行进 Log 面板 |
| `statusChanged` | 连接自愈:断线自动重连成功(携带新的服务器信息)或连接丢失(stdio 服务器退出,携带 null) |

## 断线自愈(watch 循环,`mcpclient.go`)

连接成功后启动 watch 循环,应对服务器重启(旧会话连同 `subscriptions/listen` 流整体失效):

- **检测**:`session.Wait()`(连接被服务器关闭/失败时返回)+ 可选的 `tools/list` 探活(连接配置 `probeIntervalSec`,界面下拉 Off/30s/60s,**默认关闭**;`subscriptions/listen` 流可能静默结束,且连接被拒的 POST 不会打断连接,探活能更快、更全面地发现断连)。
- **恢复**:检测到失败后丢弃旧会话(界面先显示断开、调用快速失败),按保存的连接配置整体重建——官方 SDK 在 `Connect` 时会自动重开 `subscriptions/listen` 订阅,无需额外处理。重连带指数退避(1s 起、上限 15s,会话稳定 30s 后重置)。
- **stdio 不自动重启**:本地命令退出只报告丢失,不 respawn。
- **事件**:全过程在 Log 面板留痕(`subscriptions/listen error: ...`(服务端关闭/重启了通知流)、`connection lost: ...`、`reconnecting in ...`、`reconnected to ...`),重连成功发 `statusChanged` 让界面刷新。

## 前端逻辑(`src/main.ts`)

- **连接表单**:按传输类型切换字段;配置存 `localStorage`,下次启动自动恢复(含未断开的会话状态,`Status()` 启动时查询)。
- **Tools 页**:左侧过滤框 + 工具列表(显示 `title || name`);点击工具,右侧按其 `inputSchema.properties` 自动生成参数表单:
  - `string` → 文本框;`enum` → 下拉;`number/integer` → 数字框(提交时按原文写入 JSON);`boolean` → 三态下拉(—/true/false,能显式传 `false`);`object/array` → JSON 文本域(提交前校验)。
  - 必填(`required`)参数留空时阻止提交并提示。
  - 结果区:ok/error 状态 + 耗时、内容块(文本/图片/音频/内嵌资源)、结构化输出 JSON、可折叠的原始 JSON-RPC 结果。
- **Resources 页**:点击资源即读取;文本直接显示,blob 显示字节数(图片直接渲染)。
- **Prompts 页**:按 `arguments` 生成表单(必填校验),渲染后的消息按 role 显示。
- **History 页**:记录每次工具调用(时间、状态、耗时);点击历史条目跳回 Tools 页并选中对应工具显示当时的结果;工具已不在列表时显示「记录的结果」头。
- **Log 页**:连接/断开/刷新、服务器通知、stderr,全部带时间戳,上限 500 条。
- **断开**:清空工具/资源/Prompt 列表与计数徽标(History 保留,它是本地记录)。

## 测试服务器

`testserver/` 是用同一 SDK 写的示例 stdio 服务器,用于试用本 UI:

```sh
# 连接方式:Transport 选 STDIO
# Command: go    Args: run ./testserver
```

提供:工具 `echo`、`add`(结构化输出)、`flag`(布尔参数,验证 false 传参)、资源 `test://greeting`、Prompt `greet`。

## 自动化测试

`main.go` 引入了 `mygo/plugins/automation`(发布版构建自动变为 no-op),开发构建可用 `mygo-automation` 驱动真实窗口做端到端验证:

```sh
go install github.com/egoist/mygo/plugins/automation/cmd/mygo-automation@v1.0.0-beta.15
mygo-automation list
mygo-automation open --pid <pid>
mygo-automation eval "document.querySelector('#conn-badge').textContent"
```

## 项目结构

```
main.go            窗口、服务绑定、automation 插件
mcpclient.go       Mcp 服务:连接、列表、调用、事件(全部业务逻辑)
testserver/main.go 示例 MCP stdio 服务器
src/main.ts        前端逻辑(无框架)
src/style.css      样式(双栏滚动布局)
src/mygo.ts        生成的 TS 客户端(勿手改)
mygo.config.ts     应用配置(名称、devUrl、构建命令)
```
