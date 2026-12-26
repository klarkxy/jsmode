package preset

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klarkxy/doro/mode"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	indexTimeout    = 2 * time.Second
	maxIndexedTools = 512
	maxIndexBytes   = 512 << 10
)

// The bridge may be shared by many VMs. Only the connection goroutine and
// explicit .tools() calls do I/O. Readers see immutable snapshots, including
// when a notification arrives during a refresh.
type toolIndex struct {
	mu       sync.Mutex
	revision uint64
	closed   bool
	data     []mode.Operation
	changed  chan struct{}
}

func (x *toolIndex) snapshot() []mode.Operation {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Clone(x.data)
}

func (x *toolIndex) begin() uint64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.revision++
	return x.revision
}

func (x *toolIndex) publish(version uint64, data []mode.Operation) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.closed && version == x.revision {
		x.data = data
	}
}

func (x *toolIndex) invalidate(offline bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed {
		return
	}
	x.revision++
	x.closed = offline
	state := "incomplete"
	if offline {
		state = "offline"
	}
	x.data = indexNotice(state)
	if !offline {
		select {
		case x.changed <- struct{}{}:
		default:
		}
	}
}

func indexNotice(state string) []mode.Operation {
	return []mode.Operation{{Source: "index", Name: "tools", Status: state, Summary: "Tool directory " + state + ". Refresh with the module's tools() method or reconnect."}}
}

// Fetch on a bounded connection path, never from help/search. Notifications
// are coalesced. The session owns the lifetime of the watcher.
func (b *MCPBridge) watchTools(ctx context.Context, name string, entry mcpServerEntry) {
	refresh := func(parent context.Context) {
		deadline, cancel := context.WithTimeout(parent, indexTimeout)
		defer cancel()
		_, _ = b.fetchTools(deadline, name, entry, true)
	}
	refresh(ctx)
	lifetime, stop := context.WithCancel(context.Background())
	go func() {
		_ = entry.session.Wait()
		stop()
		entry.index.invalidate(true)
	}()
	go func() {
		for {
			select {
			case <-lifetime.Done():
				return
			case <-entry.index.changed:
				refresh(lifetime)
			}
		}
	}()
}

func (b *MCPBridge) fetchTools(ctx context.Context, name string, entry mcpServerEntry, indexOnly bool) (any, error) {
	version := entry.index.begin()
	var ops []mode.Operation
	complete := false
	defer func() {
		if !complete {
			ops = append(ops, indexNotice("incomplete")...)
		}
		entry.index.publish(version, ops)
	}()
	tools := []any{}
	seen := make(map[string]bool)
	var cursor string
	size := 0
	capped, omitted := false, false
	for page := 0; page < maxMCPToolsPages; page++ {
		res, e := entry.session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if e != nil {
			return nil, fmt.Errorf("mcp %q list tools: %s", name, b.redactErrorText(e.Error(), entry.rawURL, entry.redacted))
		}
		for _, t := range res.Tools {
			if t == nil || t.Name == "" {
				continue
			}
			if !indexOnly {
				schema, _ := normalizeWireValue(t.InputSchema)
				tools = append(tools, redactWireValue(map[string]any{"name": t.Name, "description": t.Description, "inputSchema": schema}, b.secrets))
			}
			if capped {
				continue
			}
			op, ok := b.describeTool(name, entry, t)
			if !ok {
				omitted = true
				continue
			}
			size += len(op.Name) + len(op.Detail) + len(op.Summary)
			capped = len(ops) >= maxIndexedTools || size > maxIndexBytes
			if !capped {
				ops = append(ops, op)
			}
			if capped && indexOnly {
				return nil, nil
			}
		}
		if res.NextCursor == "" {
			complete = !capped && !omitted
			return tools, nil
		}
		cursor = res.NextCursor
		if seen[cursor] {
			break
		}
		seen[cursor] = true
	}
	return nil, fmt.Errorf("mcp %q: incomplete directory (repeated cursor or page limit)", name)
}

func (b *MCPBridge) describeTool(service string, entry mcpServerEntry, t *mcp.Tool) (mode.Operation, bool) {
	clean := func(s string) string { return b.redactErrorText(s, entry.rawURL, "[endpoint]") }
	if len(t.Name) > 256 || t.Name != clean(t.Name) || strings.TrimSpace(t.Name) != t.Name {
		return mode.Operation{}, false
	}
	summary := strings.Clone(truncateUTF8Bytes(strings.Join(strings.Fields(clean(t.Description)), " "), 320))
	schema := "unknown"
	if raw, err := json.Marshal(t.InputSchema); err == nil && t.InputSchema != nil {
		if len(raw) > 4096 {
			schema = "large schema; inspect the module's tools() result"
		} else {
			schema = clean(string(raw))
		}
	}
	return mode.Operation{
		Name: t.Name, Source: "mcp", Summary: summary, Status: "listed",
		Detail: fmt.Sprintf("await require(%q).call(%q, args)\nInput schema (downstream data): %s", "mcp/"+service, t.Name, schema),
	}, true
}
