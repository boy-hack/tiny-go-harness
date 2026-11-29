package harness

import (
	"context"
	"fmt"
	"log"
	"strings"

	mcp2 "github.com/boy-hack/tiny-go-harness/harness/mcp"
	"github.com/boy-hack/tiny-go-harness/tools"
)

func attachMCP(ctx context.Context, registry tools.Registry, clients []*mcp2.Client) error {
	usedServers := map[string]int{}
	for i, client := range clients {
		if client == nil {
			continue
		}
		server := uniqueServerName(client.ServerInfo().Name, i, usedServers)
		var cursor string
		for page := 0; page < 20; page++ {
			var params *mcp2.ListParams
			if cursor != "" {
				params = &mcp2.ListParams{Cursor: cursor}
			}
			result, err := client.ListTools(ctx, params)
			if err != nil {
				return err
			}
			if result == nil {
				break
			}
			for _, model := range mcp2.ConvertTools(client, result.Tools) {
				raw := strings.TrimSpace(model.Name)
				if raw == "" {
					continue
				}
				public := mcpPublicName(server, raw)
				if _, exists := registry.Get(public); exists {
					log.Printf("mcp tool %s skipped: %s already registered", raw, public)
					continue
				}
				// ConvertTools calls the server with the original name captured above.
				model.Name = public
				registry.Register(tools.McpTool{Tool: model})
			}
			if result.NextCursor == "" || result.NextCursor == cursor {
				break
			}
			cursor = result.NextCursor
		}
	}
	return nil
}

func uniqueServerName(raw string, index int, used map[string]int) string {
	base := mcpIdent(raw, fmt.Sprintf("server%d", index+1))
	used[base]++
	if used[base] == 1 {
		return base
	}
	return fmt.Sprintf("%s_%d", base, used[base])
}

func mcpPublicName(server, tool string) string {
	return "mcp__" + mcpIdent(server, "server") + "__" + mcpIdent(tool, "tool")
}

func mcpIdent(raw, fallback string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return fallback
	}
	return out
}

func closeMCP(clients []*mcp2.Client) error {
	var err error
	for _, client := range clients {
		if client == nil {
			continue
		}
		if closeErr := client.Close(); err == nil {
			err = closeErr
		}
	}
	return err
}
