package tui

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/nyaosorg/go-readline-ny"
	"github.com/nyaosorg/go-readline-ny/keys"
	"github.com/nyaosorg/go-readline-ny/moji"
)

// Keep WriteTo and Len intact for submission, history, undo and composition.
type clippedMoji struct{ readline.Moji }

func (clippedMoji) Width() readline.WidthT { return 1 }

func (m clippedMoji) PrintTo(w io.Writer) {
	// readline's refreshColor prints non-rune cells into a strings.Builder
	// to advance through the original UTF-8 highlight map. Only the actual
	// terminal paint (a bufio.Writer) should see the placeholder.
	if _, ok := w.(*strings.Builder); ok {
		m.WriteTo(w)
		return
	}
	io.WriteString(w, "?")
}

func originalMoji(m readline.Moji) readline.Moji {
	if c, ok := m.(clippedMoji); ok {
		return c.Moji
	}
	return m
}

// readline's MojiToRune only recognizes its own concrete types. Use the
// original cells for word boundaries, keeping the fitted ones for repaint.
func bindWordCommands(ed *readline.Editor) {
	bind := func(cmd *readline.GoCommand, codes ...keys.Code) {
		action := readline.AnonymousCommand(func(ctx context.Context, b *readline.Buffer) readline.Result {
			if tty, ok := b.Tty.(*promptTTY); !ok || !tty.clipped {
				return cmd.Call(ctx, b)
			}
			editClippedWord(b, cmd)
			b.RepaintAfterPrompt()
			return readline.CONTINUE
		})
		for _, code := range codes {
			ed.BindKey(code, action)
		}
	}
	bind(readline.CmdUnixWordRubout, keys.CtrlW)
	bind(readline.CmdBackwardWord, keys.AltB, keys.CtrlLeft, keys.Escape+keys.Left)
	bind(readline.CmdForwardWord, keys.AltF, keys.CtrlRight, keys.Escape+keys.Right)
	bind(readline.CmdBackwardKillWord, keys.AltBackspace, keys.Escape+keys.CtrlW)
	bind(readline.CmdKillWord, keys.AltD)
}

func editClippedWord(b *readline.Buffer, cmd *readline.GoCommand) {
	space := func(i int) bool { return moji.IsSpaceMoji(originalMoji(b.Buffer[i].Moji)) }
	pos := b.Cursor
	if cmd == readline.CmdForwardWord || cmd == readline.CmdKillWord {
		for pos < len(b.Buffer) && space(pos) {
			pos++
		}
		for pos < len(b.Buffer) && !space(pos) {
			pos++
		}
		if cmd == readline.CmdKillWord {
			b.Delete(b.Cursor, pos-b.Cursor)
		} else {
			b.Cursor = pos
		}
		return
	}

	for pos > 0 && space(pos-1) {
		pos--
	}
	if cmd == readline.CmdUnixWordRubout {
		// Ctrl+W respects readline's quote delimiters and updates the clipboard.
		prefix := readline.Buffer{Editor: &readline.Editor{Cursor: pos}, Buffer: slices.Clone(b.Buffer[:pos])}
		for i := range prefix.Buffer {
			prefix.Buffer[i].Moji = originalMoji(prefix.Buffer[i].Moji)
		}
		pos = prefix.CurrentWordTop()
		b.Clipboard.Write(b.SubString(pos, b.Cursor))
	} else {
		for pos > 0 && !space(pos-1) {
			pos--
		}
	}
	if cmd != readline.CmdBackwardWord {
		b.Delete(pos, b.Cursor-pos)
	}
	b.Cursor = pos
}
