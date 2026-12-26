package engine

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSnapshotJSStringsAndBudgets(t *testing.T) {
	for _, tc := range []struct {
		expr         string
		cap, total   int
		reason, want string
	}{
		{`"A😀中"`, 10, 10, "", `"A😀中"`},
		{`"A😀中"`, 9, 15, "var_size_exceeded", ""},
		{`"A😀中"`, 10, 9, "total_size_exceeded", ""},
		{`"A😀中"`, 8, 5, "var_size_exceeded", ""},
		{`"中文".repeat(3000)`, 1024, 512, "var_size_exceeded", ""},
		{`"中".repeat(3000)`, 18000, 1024, "total_size_exceeded", ""},
		{`"x\ud800\udc00\ufffd"`, 64, 64, "", `"x𐀀�"`},
		{`"\ud800"`, 64, 64, "lone_surrogate", ""},
		{`"\udc01"`, 64, 64, "lone_surrogate", ""},
		{`"\ud800" + "a"`, 64, 64, "lone_surrogate", ""},
		{`["ok","\ud800"]`, 64, 64, "lone_surrogate", ""},
		{`"\ud800"`, 4, 64, "var_size_exceeded", ""},
		{`"\ud800"`, 64, 4, "total_size_exceeded", ""},
		{`"A".repeat(300)+"\ud800"`, 2048, 2048, "lone_surrogate", ""},
		{`({["\udc01"]:5})`, 128, 128, "lone_surrogate", ""},
		{`({["\ufffd"]:5})`, 128, 128, "", `{"�":5}`},
		{`["\ud83d"+"\ude00", "数据"]`, 128, 128, "", `["😀","数据"]`},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			r, err := NewRuntime(RuntimeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			mustEval(t, r, "const sample = "+tc.expr+"; 1", nil)
			s, err := r.InspectBindings(SnapshotOptions{MaxVarBytes: tc.cap, MaxTotalBytes: tc.total})
			if err != nil || len(s) != 1 {
				t.Fatalf("snapshots = %v, err=%v", s, err)
			}
			if s[0].UnarchivedReason != tc.reason || s[0].Restorable != (tc.reason == "") || string(s[0].ValueJSON) != tc.want {
				t.Fatalf("cap=%d total=%d status=%q bytes=%d want reason=%q value=%q", tc.cap, tc.total, s[0].UnarchivedReason, len(s[0].ValueJSON), tc.reason, tc.want)
			}
		})
	}
}

func TestHelpLongNestedStringAndSnapshot(t *testing.T) {
	r, err := NewRuntime(RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data := strings.Repeat("中文🌳", 300)
	mustEval(t, r, `const example = {data: "中文🌳".repeat(300), imported:inputs.text}; 1`, map[string]any{"text": data})
	if got := mustEval(t, r, "help(example)", nil); !got.HasResult || strings.Count(got.Value.(string), trimToUTF8Bytes(data, 128)+"...") != 2 {
		t.Fatal("unexpected help preview", got)
	}
	s, err := r.InspectBindings(SnapshotOptions{})
	if err != nil || len(s) != 1 || !s[0].Restorable {
		t.Fatal("snapshot failed", err)
	}
	want, _ := json.Marshal(map[string]string{"data": data, "imported": data})
	if string(s[0].ValueJSON) != string(want) {
		t.Fatal("help or inspection altered live data")
	}
}

func BenchmarkSnapshotText(b *testing.B) {
	for _, tc := range []struct{ name, expr string }{
		{"ASCII", `"abcdef".repeat(40000)`},
		{"Unicode", `"样本🌳".repeat(30000)`},
		{"Over", `"样本🌳".repeat(350000)`},
		{"Help", `({note:"样本🌳".repeat(350000)})`},
		{"HelpString", `"样本🌳".repeat(350000)`},
		{"Rows", `Array.from({length:512},(_,i)=>({i,note:"可信🌳",ok:true}))`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			r, err := NewRuntime(RuntimeOptions{})
			if err != nil {
				b.Fatal(err)
			}
			defer r.Close()
			if _, err = r.Eval(b.Context(), "const example = "+tc.expr+"; 1", nil); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if strings.HasPrefix(tc.name, "Help") {
					result, err := r.Eval(b.Context(), "help(example)", nil)
					if err != nil || !result.HasResult || len(result.Value.(string)) > 1024 {
						b.Fatal("help", err)
					}
					continue
				}
				items, err := r.InspectBindings(SnapshotOptions{})
				if err != nil || len(items) != 1 || items[0].Restorable != (tc.name != "Over") {
					b.Fatal("snapshot", err)
				}
			}
		})
	}
}
