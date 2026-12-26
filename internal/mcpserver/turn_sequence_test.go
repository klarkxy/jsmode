package mcpserver

import (
	"fmt"
	"strings"
	"testing"

	"github.com/klarkxy/doro/internal/host"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// An archived or reset VM has an empty heap, but its public turn numbers
// and the corresponding _n names remain scoped to the logical session.
func TestMCPWindowTurnSequence(t *testing.T) {
	root, arch := t.TempDir(), t.TempDir()
	var id string
	func() {
		c := openWindowClient(t, root, arch, "readonly")
		defer c.close()
		first := c.run(t, "counter", "41")
		id = first.SessionID
		if first.TurnSeq != 1 {
			t.Fatal(first.TurnSeq)
		}
		reset := c.run(t, id, "await session.reset()")
		if reset.TurnSeq != 2 {
			t.Fatal(reset.TurnSeq)
		}
		after := c.run(t, id, `"X".repeat(90000)+"end"`)
		if after.TurnSeq != 3 || !after.Truncated || !strings.Contains(after.Notice, "_3") {
			t.Fatalf("after reset seq=%d truncated=%t notice=%q", after.TurnSeq, after.Truncated, after.Notice)
		}
		c.want(t, id, `[typeof _1,typeof _2,_3.slice(-3),(await session.history(1))[0].turn_seq].join("|")`, "undefined|undefined|end|3")
		if _, err := c.srv.HostManager().Archive(t.Context(), c.key("counter"), host.ArchiveReasonManual); err != nil {
			t.Fatal(err)
		}
		beat := c.run(t, id, "throw Error('should not run')")
		if beat.Status != "session_archived" || beat.TurnSeq != 0 {
			t.Fatalf("beat one: %+v", beat)
		}
		after = c.run(t, "counter", `[typeof _3,(await session.history(1))[0].turn_seq].join("|")`)
		if after.TurnSeq != 5 || after.Result != "undefined|4" {
			t.Errorf("after wake: seq=%d, value=%v", after.TurnSeq, after.Result)
		}
	}()
	c := openWindowClient(t, root, arch, "readonly")
	defer c.close()
	if beat := c.run(t, id, "throw Error('should not run')"); beat.Status != "session_archived" || beat.TurnSeq != 0 {
		t.Fatal(beat.Status, beat.TurnSeq)
	}
	after := c.run(t, id, `(await session.history()).map(x=>x.turn_seq).join(",")`)
	if after.TurnSeq != 6 || after.Result != "1,2,3,4,5" {
		t.Errorf("after restart: seq=%d, history=%v", after.TurnSeq, after.Result)
	}
	c.want(t, id, fmt.Sprintf("String(_%d)", after.TurnSeq), "1,2,3,4,5")
}

func TestMCPWindowResetTruncationNotice(t *testing.T) {
	c := openWindowClient(t, t.TempDir(), "", "coding")
	defer c.close()
	got := c.run(t, "reset", `await session.reset(); "a".repeat(90000)`)
	if !got.Truncated || !got.SessionRebuilt || strings.Contains(got.Notice, "available in _") || !strings.Contains(got.Notice, "reset") {
		t.Fatalf("stale truncation guidance after reset: %q", got.Notice)
	}
	c.want(t, "reset", "typeof _1", "undefined")
}

func TestMCPWindowResetSoftTimeout(t *testing.T) {
	c := openWindowClient(t, t.TempDir(), "", "coding")
	defer c.close()
	seed := c.run(t, "reset-timeout", "const beforeReset = 123")
	res, err := c.cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: RunCodeToolName,
		Arguments: map[string]any{
			"session": "reset-timeout", "timeout_ms": 250,
			"code": "await session.reset(); while (true) {}",
		},
	})
	if err != nil || !res.IsError {
		t.Fatalf("expected a soft timeout: %v, %v", res, err)
	}
	out := decodeRunCodeOutput(t, res)
	if out.Status != "timeout" || !out.SessionRebuilt || out.SessionClosed || out.VMGeneration != seed.VMGeneration+1 ||
		strings.Contains(out.Notice, "preserved") || !strings.Contains(out.Notice, "reset") {
		t.Errorf("inconsistent reset receipt: %+v", out)
	}
	c.want(t, "reset-timeout", "typeof beforeReset", "undefined")
}
