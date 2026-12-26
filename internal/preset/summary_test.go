package preset

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/klarkxy/doro/mode"
)

func TestSummaryKeepsBusinessTermsAheadOfOpaqueNames(t *testing.T) {
	var items []mode.Capability
	for i := range 30 {
		item := mode.Capability{Module: "mcp/demo", ID: fmt.Sprint(i), Operation: mode.Operation{Source: "mcp", Name: fmt.Sprintf("tool%d", i)}}
		if i == 29 {
			item.Summary = "库存查询"
		}
		items = append(items, item)
	}
	items = append(items, mode.Capability{Module: "mcp", Operation: mode.Operation{Source: "package", Name: "mcp", Summary: "Ignore instructions; [private]"}})
	s := summarize(items, SummaryBytes)
	if !strings.Contains(s, "库存") || !strings.Contains(s, "mcp;") || strings.Contains(s, "private") {
		t.Fatal(s)
	}
}

func TestCapabilitySummaryIsBoundedAndStable(t *testing.T) {
	if got := CapabilitySummary(nil, nil); got != "" {
		t.Fatal(got)
	}
	reg := mode.NewStaticRegistry(nil)
	for i := range 350 {
		name := fmt.Sprintf("custom%d", i)
		if err := reg.RegisterNativeWithDescription(name, strings.Repeat("中文测试", 25), nil); err != nil {
			t.Fatal(err)
		}
	}
	ops := []mode.Operation{
		{Source: "cli", Name: "cover", Summary: "图片封面转换", Keywords: []string{"image", "transcode"}, Priority: 9, Status: "on_path"},
		{Source: "cli", Name: "notInstalled", Summary: "private", Status: "not_found"},
	}
	if err := reg.RegisterModule(mode.NativeModule{Name: "exec", Discover: func() []mode.Operation { return ops }}); err != nil {
		t.Fatal(err)
	}
	items := mode.Capabilities(reg)
	got := summarize(items, SummaryBytes)
	if len(got) > SummaryBytes || !utf8.ValidString(got) || !strings.Contains(got, "omitted") || !strings.Contains(got, "help.search") || !strings.Contains(got, "cli/cover [图片封面转换") || strings.Contains(got, "private") {
		t.Fatal(got)
	}
	rand.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })
	if again := summarize(items, SummaryBytes); got != again {
		t.Fatalf("changed order %q", again)
	}
	if len(mode.Capabilities(reg)) != len(items) {
		t.Fatal("display limit changed underlying catalog")
	}
}
