package timings

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/klarkxy/doro/internal/mcpserver"
)

func TestFraming(t *testing.T) {
	const raw = `{"jsonrpc":"2.0","id":"one","result":{"structuredContent":{"session":"s","session_id":"private","status":"completed","result":42}}}` + "\n"
	for _, id := range []string{"one", "wrong"} {
		var in bytes.Buffer
		c := &client{in: &in, out: bufio.NewReader(strings.NewReader(raw)), calls: map[string]*Call{}}
		m, out, err := c.call(id, mcpserver.RunCodeInput{Code: "6*7", Session: "s"}, nil)
		if id != "one" {
			if err == nil {
				t.Fatal("accepted wrong response ID")
			}
			continue
		}
		if err != nil || out.Result != float64(42) || m.Received != int64(len(raw)) || m.Sent != int64(in.Len()) ||
			!strings.HasSuffix(in.String(), "\n") || !strings.Contains(in.String(), `"timing_id":"one"`) {
			t.Fatalf("framing: %v, %+v, %s", err, m, &in)
		}
	}
}

func TestDebugJoin(t *testing.T) {
	const a = `{"pid":7,"mode":"mcp","inputs_preview":"{\"timing_id\":\"a\"}","session_id":"private","status":"completed","duration_ms":0,"profile":{"active_us":55},"code":"private","workdir":"private","result_preview":"private"}`
	b := strings.Replace(strings.Replace(a, `\"a\"`, `\"b\"`, 1), ":55", ":20", 1)
	fresh := func() map[string]*Call {
		return map[string]*Call{
			"a": {ID: "a", sessionID: "private", Status: "completed"},
			"b": {ID: "b", sessionID: "private", Status: "completed"},
		}
	}
	calls := fresh()
	if err := join(strings.NewReader(b+"\n"+a), 7, calls); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(calls)
	if err != nil || bytes.Contains(raw, []byte("private")) || bytes.Contains(raw, []byte("timing_id")) ||
		calls["a"].Debug.ActiveUS != 55 || calls["b"].Debug.ActiveUS != 20 {
		t.Fatalf("unsafe or mismatched projection: %s, %v", raw, err)
	}
	for _, bad := range []string{
		a, a + a, a + "{", a + strings.Replace(b, ":7", ":8", 1),
		a + strings.Replace(b, "completed", "timeout", 1), a + strings.Replace(b, "private", "other", 1),
		a + strings.Replace(b, "profile", "other", 1), a + strings.Replace(b, `"active_us":20`, `"operations":{"private":{}}`, 1),
	} {
		if err := join(strings.NewReader(bad), 7, fresh()); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
