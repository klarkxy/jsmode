package tui

import (
	"bufio"
	"context"
	"io"
	"sync"

	"github.com/nyaosorg/go-readline-ny"
	"github.com/nyaosorg/go-ttyadapter"
)

// Reserve a full tab stop (or two CJK cells) beyond readline's scroll margin.
// Very small or minimized terminals still need a usable logical viewport.
const minEditWidth = int(readline.ScrollMargin) + 4

// promptTTY belongs to a single ReadLine. Resize notifications can arrive on a
// different goroutine, including during startup, editing commands and teardown.
// Only touch the buffer while readline is waiting for the next top-level key.
type promptTTY struct {
	ttyadapter.Tty
	prompt    string
	columns   int
	wrapped   bool
	buffer    *readline.Buffer
	inCommand bool

	mu            sync.Mutex
	waiting       bool
	pendingWidth  int
	pendingHeight int
	resize        func(int, int)
}

func readWithPrompt(ctx context.Context, ed *readline.Editor, prompt string) (string, error) {
	ed.Init() // Resolve the default TTY and install readline's own render hooks.
	term := &promptTTY{Tty: ed.Tty, prompt: prompt, columns: int(readline.GetStringWidth(StripANSI(prompt)))}
	writer, render, after := ed.PromptWriter, ed.OnAfterRender, ed.AfterCommand
	ed.Tty, ed.PromptWriter = term, term.writePrompt
	ed.OnAfterRender = func(b *readline.Buffer, available int) {
		// The initial empty line is drawn before the first GetKey.
		term.buffer = b
		ed.OnAfterRender = render
		if render != nil {
			render(b, available)
		}
	}
	ed.AfterCommand = func(b *readline.Buffer) {
		term.inCommand = false
		if after != nil {
			after(b)
		}
	}
	defer func() {
		ed.Tty, ed.PromptWriter = term.Tty, writer
		ed.OnAfterRender, ed.AfterCommand = render, after
	}()
	return ed.ReadLine(ctx)
}

func (t *promptTTY) Size() (int, int, error) {
	// Size supersedes notifications from Open. Leave the lock free during
	// the measurement so a newer notification can queue for the first key.
	t.mu.Lock()
	t.pendingWidth = 0
	t.mu.Unlock()

	w, h, err := t.Tty.Size()
	return t.layout(w), h, err
}

func (t *promptTTY) layout(width int) int {
	// ResetViewStart includes the cell under the cursor. If even one cell
	// cannot fit (e.g. a displayed <1F600>), it can scroll past Cursor.
	need := minEditWidth
	if t.buffer != nil {
		for _, cell := range t.buffer.Buffer {
			need = max(need, int(cell.Moji.Width()+readline.ScrollMargin))
		}
	}
	t.wrapped = width < t.columns+need
	return max(width, need)
}

func (t *promptTTY) writePrompt(w io.Writer) (int, error) {
	if !t.wrapped {
		return io.WriteString(w, t.prompt)
	}
	if t.waiting {
		// RepaintLastLine turns newlines into carriage returns. The label is
		// already on the row above the editable line.
		return 0, nil
	}
	return io.WriteString(w, t.prompt+"\r\n")
}

func (t *promptTTY) Open(resize func(int, int)) error {
	t.resize = resize
	return t.Tty.Open(func(w, h int) {
		if w <= 0 {
			return
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		t.pendingWidth, t.pendingHeight = w, h
		if t.waiting {
			t.redraw()
		}
	})
}

func (t *promptTTY) GetKey() (string, error) {
	// Quoted insert and incremental search read more keys while holding
	// readline's command lock. Defer any resize until that command returns.
	if t.inCommand {
		return t.Tty.GetKey()
	}
	t.mu.Lock()
	t.waiting = true
	t.redraw()
	t.mu.Unlock()

	key, err := t.Tty.GetKey()
	t.mu.Lock()
	t.waiting = false
	t.mu.Unlock()
	t.inCommand = true
	return key, err
}

func (t *promptTTY) redraw() {
	if t.pendingWidth <= 0 {
		return
	}
	wasWrapped := t.wrapped
	width := t.layout(t.pendingWidth)
	t.pendingWidth = 0
	b := t.buffer
	if wasWrapped != t.wrapped {
		// Only RepaintAll updates readline's cached prompt column. Stage that
		// change off-screen at the old terminal width, with no text left of
		// the cursor, before resize resets ViewStart using the new width.
		out := b.Out
		b.Out = bufio.NewWriter(io.Discard)
		b.ViewStart = b.Cursor
		b.RepaintAll()
		b.Out = out
		if t.wrapped {
			out.WriteString("\r\x1b[0K" + t.prompt + "\r\n")
		} else {
			// Reuse the label row above our explicit line break.
			out.WriteString("\r\x1b[0K\x1b[1A")
		}
	}
	t.resize(width, t.pendingHeight)
	b.Out.Flush()
}
