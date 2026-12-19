# MCP

`mcp` is a Go client for the Model Context Protocol. It completes the JSON-RPC handshake with an MCP server, then calls the tools, prompts, and resources that server exposes. The transport is replaceable. Protocol calls go through `Client`.

Supported protocol versions are `2025-03-26` and `2024-11-05`. A new connection uses `2025-03-26`.

## Connect

A local process uses stdio. The client starts a subprocess, writes requests to stdin, and reads responses from stdout one line at a time.

```go
transport := mcp.NewStdioTransport("npx", []string{"-y", "@modelcontextprotocol/server-filesystem", "."})
client := mcp.NewClient("tiny-go-harness", "0.1", mcp.WithTransport(transport))
if err := client.Connect(ctx); err != nil {
    return err
}
defer client.Close()
```

`WithStdioEnv`, `WithStdioDir`, and `WithStdioStderr` set the subprocess environment, working directory, and stderr. The environment inherits the current process. Pass only the variables the subprocess needs.

A remote server uses Streamable HTTP. The client POSTs JSON-RPC to the server URL. When the server offers SSE, the client also opens a GET stream. A 405 or 404 means the server accepts POST only, and the connection still works.

```go
transport := mcp.NewHTTPTransport(serverURL, mcp.WithHTTPHeaders(headers))
client := mcp.NewClient("tiny-go-harness", "0.1", mcp.WithTransport(transport))
```

Older servers use SSE. Connect the event stream first. After the server sends an `endpoint` event, POST requests to that address.

```go
transport := mcp.NewSSETransport(serverURL, mcp.WithSSEHeaders(headers))
```

`Connect` starts the transport, sends `initialize`, stores the server capabilities, then sends `notifications/initialized`. After that you can read:

- `ServerInfo()`: server name and version
- `ServerCapabilities()`: whether tools, prompts, and resources are supported
- `Instructions()`: usage notes the server gives the model
- `ProtocolVersion()`: the negotiated protocol version

A single request waits 60 seconds by default. Change it with `WithRequestTimeout`.

## Tools, prompts, and resources

Each call checks that the server declared the matching capability. A missing capability returns an error. List methods take `ListParams` and page with `NextCursor`. Pass `nil` to start at the first page.

```go
tools, err := client.ListTools(ctx, nil)
result, err := client.CallTool(ctx, "read_file", map[string]any{"path": "README.md"})

prompts, err := client.ListPrompts(ctx, nil)
prompt, err := client.GetPrompt(ctx, "review", map[string]string{"path": "main.go"})

resources, err := client.ListResources(ctx, nil)
content, err := client.ReadResource(ctx, "file:///README.md")
```

`CallTool` returns `CallToolResult`. `Content` is the raw JSON blocks. `ParseTextContent` extracts the text. `IsError` is true when the tool execution failed. `FormatContent` joins the text blocks into one string.

Server change notifications:

```go
client.OnToolsChanged(func() { /* call ListTools again */ })
client.OnPromptsChanged(func() {})
client.OnResourcesChanged(func() {})
client.OnLogMessage(func(level, logger, data string) {})
```

`Ping` checks that the connection is still alive.

## OAuth

When a remote server requires a login, obtain a token and pass an HTTP client that sends a Bearer token to the transport.

```go
source, err := mcp.NewOAuthTokenSource(ctx, mcp.OAuthConfig{
    ServerURL:   serverURL,
    ClientName:  "tiny-go-harness",
    RedirectURI: redirectURI,
    Store:       mcp.NewMemoryTokenStore(),
    Authorize: func(ctx context.Context, authURL string) (string, error) {
        // Show authURL to the user and return the full redirect URL or the authorization code.
        return redirectURL, nil
    },
})
httpClient := mcp.NewOAuthHTTPClient(source, nil)
transport := mcp.NewHTTPTransport(serverURL, mcp.WithHTTPClient(httpClient))
```

When `Metadata` is omitted, the client discovers the authorization server with RFC 9728 and RFC 8414. When `ClientID` is omitted, it tries RFC 7591 dynamic registration. Authorization uses PKCE. An expired access token is refreshed with the refresh token. An HTTP 401 invalidates the token and retries once.

If no token is available and `Authorize` is not set, the call returns `ErrAuthorizationRequired`.

## Errors

A server JSON-RPC error is `*mcp.MCPError`. Use `errors.As` to read `Code` and `Message`. Common codes:

- `-32700` parse error
- `-32600` invalid request
- `-32601` method not found
- `-32602` invalid params
- `-32603` internal error
- `-32000` server error

## GoAI tools

`ConvertTools` turns MCP tools into `Tool` values from `github.com/zendev-sh/goai`. Execution calls `CallTool` and builds the result text with `FormatContent`. Those values are not this repository's `tools.Tool`. Adapting them into the harness needs another layer.
