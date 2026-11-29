# MCP

`mcp` 是一个纯 Go 的 Model Context Protocol 客户端。它负责和 MCP 服务端完成 JSON-RPC 握手，再调用服务端提供的工具、提示词和资源。传输层可以替换，协议调用都走 `Client`。

支持的协议版本是 `2025-03-26` 和 `2024-11-05`。新连接默认使用 `2025-03-26`。

## 连接

本地进程用 stdio。客户端启动子进程，请求写入 stdin，响应从 stdout 按行读取。

```go
transport := mcp.NewStdioTransport("npx", []string{"-y", "@modelcontextprotocol/server-filesystem", "."})
client := mcp.NewClient("tiny-go-harness", "0.1", mcp.WithTransport(transport))
if err := client.Connect(ctx); err != nil {
    return err
}
defer client.Close()
```

`WithStdioEnv`、`WithStdioDir`、`WithStdioStderr` 分别设置子进程的环境变量、工作目录和 stderr。环境变量会继承当前进程，只传子进程真正需要的项。

远程服务用 Streamable HTTP。客户端把 JSON-RPC POST 到服务端地址；如果服务端提供 SSE，会额外打开一条 GET 流。返回 405 或 404 表示这个服务端只接收 POST，连接仍然可用。

```go
transport := mcp.NewHTTPTransport(serverURL, mcp.WithHTTPHeaders(headers))
client := mcp.NewClient("tiny-go-harness", "0.1", mcp.WithTransport(transport))
```

旧服务用 SSE。先连接事件流，等服务端发出 `endpoint` 事件后，再把请求 POST 到这个地址。

```go
transport := mcp.NewSSETransport(serverURL, mcp.WithSSEHeaders(headers))
```

`Connect` 会启动传输、发送 `initialize`，保存服务端能力，再发送 `notifications/initialized`。之后可以读：

- `ServerInfo()`：服务端名称和版本
- `ServerCapabilities()`：是否支持 tools、prompts、resources
- `Instructions()`：服务端给模型的使用说明
- `ProtocolVersion()`：协商后的协议版本

单次请求默认等 60 秒，用 `WithRequestTimeout` 修改。

## 工具、提示词、资源

调用前会检查服务端是否声明了对应能力。没有声明就直接返回错误。列表接口都接受 `ListParams`，用 `NextCursor` 翻页；传 `nil` 表示从第一页开始。

```go
tools, err := client.ListTools(ctx, nil)
result, err := client.CallTool(ctx, "read_file", map[string]any{"path": "README.md"})

prompts, err := client.ListPrompts(ctx, nil)
prompt, err := client.GetPrompt(ctx, "review", map[string]string{"path": "main.go"})

resources, err := client.ListResources(ctx, nil)
content, err := client.ReadResource(ctx, "file:///README.md")
```

`CallTool` 返回 `CallToolResult`。`Content` 是原始 JSON 块，文本用 `ParseTextContent` 取出；`IsError` 为 true 表示工具执行失败。`FormatContent` 把文本块拼成一段字符串。

服务端变更通知：

```go
client.OnToolsChanged(func() { /* 重新 ListTools */ })
client.OnPromptsChanged(func() {})
client.OnResourcesChanged(func() {})
client.OnLogMessage(func(level, logger, data string) {})
```

`Ping` 用来检查连接是否还活着。

## OAuth

远程服务需要登录时，先拿 token，再把带 Bearer 的 HTTP 客户端交给传输层。

```go
source, err := mcp.NewOAuthTokenSource(ctx, mcp.OAuthConfig{
    ServerURL:   serverURL,
    ClientName:  "tiny-go-harness",
    RedirectURI: redirectURI,
    Store:       mcp.NewMemoryTokenStore(),
    Authorize: func(ctx context.Context, authURL string) (string, error) {
        // 把 authURL 交给用户，返回完整回跳 URL 或授权 code。
        return redirectURL, nil
    },
})
httpClient := mcp.NewOAuthHTTPClient(source, nil)
transport := mcp.NewHTTPTransport(serverURL, mcp.WithHTTPClient(httpClient))
```

没有传 `Metadata` 时，会按 RFC 9728 和 RFC 8414 自动发现授权服务器。没有 `ClientID` 时，会尝试 RFC 7591 动态注册。授权使用 PKCE。已保存的 access token 过期后用 refresh token 刷新；收到 HTTP 401 会作废并重试一次。

没有可用 token，又没有设置 `Authorize`，返回 `ErrAuthorizationRequired`。

## 错误

服务端的 JSON-RPC 错误是 `*mcp.MCPError`，用 `errors.As` 取出 `Code` 和 `Message`。常见代码：

- `-32700` 解析错误
- `-32600` 请求无效
- `-32601` 方法不存在
- `-32602` 参数无效
- `-32603` 内部错误
- `-32000` 服务端错误

## 转成 GoAI 工具

`ConvertTools` 把 MCP 工具转成 `github.com/zendev-sh/goai` 的 `Tool`。执行时回调 `CallTool`，并用 `FormatContent` 生成结果文本。它不是本仓库 `internal/llm.Tool`，接入 harness 时要再做一层适配。
