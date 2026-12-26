package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klarkxy/doro/internal/preset"
	"github.com/klarkxy/doro/mode"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type lookup struct {
	SKU string `json:"sku"`
}

type quote struct {
	Value int `json:"value"`
}

// Like verify C10, serve real Streamable HTTP on loopback. Intentionally
// give both providers the same operation and schema. Record every invocation
// so swapping stock and price cannot pass just because multiplication commutes.
type provider struct {
	name   string
	values map[string]int
	mu     sync.Mutex
	calls  []string
}

func (p *provider) serve(t *testing.T) preset.MCPServerSpec {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: p.name, Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "lookup", Description: "Look up " + p.name + " by SKU"},
		func(_ context.Context, _ *mcp.CallToolRequest, in lookup) (*mcp.CallToolResult, quote, error) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.calls = append(p.calls, in.SKU)
			v, ok := p.values[in.SKU]
			if !ok {
				return nil, quote{}, fmt.Errorf("unknown SKU %q", in.SKU)
			}
			return nil, quote{Value: v}, nil
		})
	server := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(server.Close)
	return preset.MCPServerSpec{Name: p.name, URL: server.URL}
}

func (p *provider) checkCalls(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	slices.Sort(p.calls)
	equal(t, p.calls, []string{"A", "B"})
	p.calls = nil
}

func directLookup(t *testing.T, ctx context.Context, spec preset.MCPServerSpec) []int {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "direct", Version: "1"}, nil)
	conn, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: spec.URL, DisableStandaloneSSE: true}, nil)
	check(t, err)
	defer func() { check(t, conn.Close()) }()
	var values []int
	for _, sku := range []string{"A", "B"} {
		r, err := conn.CallTool(ctx, &mcp.CallToolParams{Name: "lookup", Arguments: lookup{SKU: sku}})
		check(t, err)
		if r.IsError {
			t.Fatalf("%s rejected %s", spec.Name, sku)
		}
		data, err := json.Marshal(r.StructuredContent)
		check(t, err)
		var q quote
		check(t, json.Unmarshal(data, &q))
		values = append(values, q.Value)
	}
	return values
}

func TestLocalMCPJoin(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	stock := provider{name: "stock", values: map[string]int{"A": 2, "B": 3}}
	price := provider{name: "price", values: map[string]int{"A": 120, "B": 70}}
	specs := []preset.MCPServerSpec{stock.serve(t), price.serve(t)}
	units := directLookup(t, ctx, specs[0])
	cents := directLookup(t, ctx, specs[1])
	direct := []any{units, cents, units[0]*cents[0] + units[1]*cents[1]}
	equal(t, direct, []any{[]int{2, 3}, []int{120, 70}, 450})
	stock.checkCalls(t)
	price.checkCalls(t)

	bridge, err := preset.ConnectMCPBridge(ctx, specs, nil)
	check(t, err)
	t.Cleanup(func() { check(t, bridge.Close()) })
	reg := mode.NewStaticRegistry(nil)
	check(t, bridge.Register(reg))
	full := preset.CapabilitySummary(reg, nil)
	small := preset.CapabilitySummaryWithBudget(reg, nil, 64)
	t.Logf("stock + price: default=%d bytes, budget=64 emitted=%d bytes", len(full), len(small))
	if !strings.Contains(full, "mcp/stock") || !strings.Contains(full, "mcp/price") ||
		len(small) > 64 || !strings.Contains(small, "help.search(query)") {
		t.Fatalf("unexpected discovery summaries: %q / %q", full, small)
	}
	s := newWindow(t, reg)
	window := turn(t, s, `
		const fetch = async name => {
			const svc = require("mcp/"+name);
			if (!(await svc.tools()).some(t => t.name === "lookup")) throw Error("missing lookup");
			return Promise.all(["A","B"].map(async sku => (await svc.call("lookup",{sku})).value));
		};
		const [units,cents] = await Promise.all([fetch("stock"),fetch("price")]);
		[units,cents,units.reduce((sum,n,i) => sum+n*cents[i],0)]
	`, nil)
	equal(t, window, direct)
	stock.checkCalls(t)
	price.checkCalls(t)
	t.Logf("direct=window=%v, each arm called both providers once per SKU", direct)
}
