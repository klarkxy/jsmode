package tui

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/nyaosorg/go-readline-ny"
	"github.com/nyaosorg/go-readline-ny/keys"
	"github.com/nyaosorg/go-ttyadapter/auto"
)

func TestReadlineClippedWordCommands(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		commands    []string
		want        string
	}{
		{"remove whole word", "keep 中abc", []string{keys.CtrlW}, "keep "},
		{"undo and yank", "中abc", []string{keys.CtrlW, keys.CtrlZ, keys.CtrlY}, "中abc中abc"},
		{"quoted word", "a \"中 x\"   ", []string{keys.CtrlW}, "a "},
		{"back over word", "ab\u3000cd", []string{keys.CtrlLeft, "!"}, "ab\u3000!cd"},
		{"forward over word", "ab\u3000cd", []string{keys.Home, keys.AltF, "!"}, "ab!\u3000cd"},
		{"delete previous word", "ab\u3000cd", []string{keys.AltBackspace}, "ab\u3000"},
		{"delete next word", "ab\u3000cd", []string{keys.Home, keys.AltD}, "\u3000cd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			p := &resizePilot{}
			p.Width, p.Text = 2, append(append([]string{tc.input}, tc.commands...), keys.Enter)
			p.OnGetKey = func(pilot *auto.Pilot) error {
				if pilot.Text[0] == keys.Enter {
					p.resize(80, 24)
				}
				return nil
			}
			ed := NewReadlineEditor(ReadlineConfig{Writer: &out, Tty: p})
			defer ed.Close()
			if got, err := ed.ReadLine(t.Context(), "user > "); err != nil || got != tc.want {
				t.Fatalf("got %q, err=%v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestReadlineClippedHighlightOffsets(t *testing.T) {
	const input = "\u200blet"
	for _, tc := range []struct {
		name, color string
		highlight   []readline.Highlight
	}{
		{"default", DefaultTheme(true).Keyword, nil},
		{"custom", "\x1b[31m", []readline.Highlight{{Pattern: regexp.MustCompile("let"), Sequence: "\x1b[31m"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			p := &resizePilot{}
			p.Width, p.Text = 80, []string{input, keys.Enter}
			p.OnGetKey = func(pilot *auto.Pilot) error {
				if pilot.Text[0] == keys.Enter {
					// Four columns fit '?let', then only 'let'. Both use the
					// same original UTF-8 byte offsets for syntax coloring.
					for _, w := range []int{5, 4} {
						out.Reset()
						p.resize(w, 24)
						if !strings.Contains(out.String(), tc.color+"let") {
							t.Errorf("width %d: keyword color offset shifted: %q", w, out.String())
						}
					}
				}
				return nil
			}
			ed := NewReadlineEditor(ReadlineConfig{Writer: &out, Tty: p, Color: true, Highlight: tc.highlight})
			defer ed.Close()
			if got, err := ed.ReadLine(t.Context(), "user > "); err != nil || got != input {
				t.Fatalf("got %q, err=%v", got, err)
			}
		})
	}
}
