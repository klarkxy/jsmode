package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
)

func TestWindowCLI_CWDSurvivesReset(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	script := strings.Join([]string{
		`cd('sub');process.env.DORO_TEST_WINDOW='first';void 0`,
		`[session.status().cwd.replace(/\\/g,'/')===pwd(),pwd().endsWith('/sub')].join('|')`,
		`const writing=session.save('before.js');cd('..');await writing`,
		`cd('sub');session.reset()`,
		`[process.env.DORO_TEST_WINDOW,pwd().endsWith('/sub')].join('|')`,
		`cd('..');pwd().endsWith('/sub')?'unexpected':'returned-to-base'`,
	}, "\n") + "\n"
	app, stdout, stderr := newTestApp(script, emptyEnv)
	app.WorkDir = root
	if rc := app.Run([]string{"--no-setup", "--confine-workdir"}); rc != ExitOK {
		t.Fatalf("exit=%d: %s", rc, stderr.String())
	}
	for _, want := range []string{"true|true", "first|true", "returned-to-base"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("missing %q: stdout=%q stderr=%q", want, stdout.String(), stderr.String())
		}
	}
	if _, err := os.Stat(filepath.Join(root, "sub", "before.js")); err != nil {
		t.Errorf("session.save should use the directory at dispatch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "before.js")); !os.IsNotExist(err) {
		t.Errorf("session.save unexpectedly used later cwd: %v", err)
	}
}

func TestACPPinnedWorkdirWinsOverClientCWD(t *testing.T) {
	root, clientDir := t.TempDir(), t.TempDir()
	for dir, val := range map[string]string{root: "from-pinned", clientDir: "from-client"} {
		if err := os.WriteFile(filepath.Join(dir, "tag.txt"), []byte(val), 0600); err != nil {
			t.Fatal(err)
		}
	}
	client, conn, stop := startCLITestACP(t, []string{"acp", "--preset", "coding", "--workdir", root}, emptyEnv, clientDir, runSingleTurnCodeClient(`(await fs.read("tag.txt")).content`))
	defer func() {
		if rc, msg := stop(); rc != ExitOK {
			t.Errorf("exit=%d: %s", rc, msg)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := conn.Initialize(ctx, acpsdk.InitializeRequest{ProtocolVersion: acpsdk.ProtocolVersionNumber}); err != nil {
		t.Fatal(err)
	}
	sess, err := conn.NewSession(ctx, acpsdk.NewSessionRequest{Cwd: clientDir, McpServers: []acpsdk.McpServer{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Prompt(ctx, acpsdk.PromptRequest{SessionId: sess.SessionId, Prompt: []acpsdk.ContentBlock{acpsdk.TextBlock("read the workspace tag")}}); err != nil {
		t.Fatal(err)
	}
	if out := client.text(); !strings.Contains(out, "from-pinned") || strings.Contains(out, "from-client") {
		t.Fatal(out)
	}
}
