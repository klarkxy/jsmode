package tui

import (
	"context"
	"errors"
	"io"
	"strings"
)

// The zero value keeps stream input and confirmation prompts on the original JS
// path, without interpreting editor commands or changing key bindings.
type inputMode string

const (
	jsInput inputMode = "JS"
	aiInput inputMode = "AI"
)

func (m inputMode) command(line string) inputMode {
	if m == "" {
		return ""
	}
	switch strings.Trim(line, " \t") {
	case ".mode js":
		return jsInput
	case ".mode ai":
		return aiInput
	case ".mode toggle":
		if m == aiInput {
			return jsInput
		}
		return aiInput
	}
	return ""
}

// All four JS line terminators must start a new comment, even in a single
// pasted string. A line comment cannot be closed by a literal */ in prose.
var commentBreaks = strings.NewReplacer(
	"\r\n", "\n// ", "\r", "\n// ", "\n", "\n// ",
	"\u2028", "\n// ", "\u2029", "\n// ",
)

func (m inputMode) prepare(text string) (string, InputClassification) {
	if m != aiInput {
		return text, ClassifyInput(text)
	}
	if strings.TrimSpace(text) == "" {
		return "", InputClassification{Kind: InputEmpty}
	}
	// Pass through the original question. ClassifyInput intentionally trims
	// ordinary JS comments and drops blank lines.
	return "// " + commentBreaks.Replace(text), InputClassification{
		Kind:        InputCommentOnly,
		CommentText: text,
	}
}

// A decorator embedding *ReadlineEditor inherits both capabilities. Editors
// exposing only LineEditor can switch by command but have no safe AI history.
type modeEditor interface {
	readLine(ctx context.Context, prompt string, mode inputMode, first bool) (string, error)
	addHistory(entry string, mode inputMode)
}

// readInput returns either one complete submission or a mode change. Mode
// commands are recognized only on the first line and never enter history.
func (m inputMode) readInput(ctx context.Context, ed LineEditor, primary, cont string) (text string, switchTo inputMode, err error) {
	text, switchTo, err = m.collect(ctx, ed, primary, cont)
	if err == nil && ctx.Err() == nil {
		m.remember(ed, text)
	}
	return
}

func (m inputMode) collect(ctx context.Context, ed LineEditor, primary, cont string) (text string, switchTo inputMode, err error) {
	interactive, _ := ed.(modeEditor)
	var buf strings.Builder
	for first := true; ; first = false {
		prompt := primary
		if !first {
			prompt = cont
		}

		var line string
		if interactive != nil && m != "" {
			line, err = interactive.readLine(ctx, prompt, m, first)
		} else {
			line, err = ed.ReadLine(ctx, prompt)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && !first && strings.TrimSpace(buf.String()) != "" {
				break
			}
			return "", "", err
		}
		if first {
			if next := m.command(line); next != "" {
				return "", next, nil
			}
			if strings.TrimSpace(line) == "" {
				return "", "", nil
			}
		} else {
			buf.WriteByte('\n')
		}
		stripped, explicit := StripTrailingLineContinuation(line)
		buf.WriteString(stripped)
		if !explicit && (m == aiInput || !IsIncompleteJS(buf.String())) {
			break
		}
	}

	return buf.String(), "", nil
}

func (m inputMode) remember(ed LineEditor, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if m == aiInput {
		if interactive, ok := ed.(modeEditor); ok {
			interactive.addHistory(text, m)
		}
		return
	}
	ed.AddHistory(text)
}

// readSubmission is shared by the top-level prompt and user.ask replies.
// Confirmation and secret prompts deliberately bypass the mode controls.
func (t *TUI) readSubmission(ctx context.Context, depth int) (string, InputClassification, error) {
	t.inputMu.Lock()
	t.promptGeneration++
	gen, mode := t.promptGeneration, t.inputMode
	t.inputMu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return "", InputClassification{}, err
		}
		label := t.actor
		if mode != "" {
			label += " [" + string(mode) + "]"
		}
		theme, _, _, _, _, _, _ := t.renderer.snapshot()
		primary := FormatPromptForRole(label, depth, true, theme)
		cont := FormatContPrompt(label, depth, theme)
		text, next, err := mode.collect(ctx, t.editor, primary, cont)
		if ctx.Err() != nil {
			return "", InputClassification{}, ctx.Err()
		}
		if err != nil {
			return "", InputClassification{}, err
		}
		if next == "" {
			code, cls := mode.prepare(text)
			if mode == aiInput && cls.Kind == InputEmpty {
				continue
			}
			t.inputMu.Lock()
			if t.promptGeneration != gen || ctx.Err() != nil {
				t.inputMu.Unlock()
				return "", InputClassification{}, context.Canceled
			}
			mode.remember(t.editor, text)
			t.inputMu.Unlock()
			return code, cls, nil
		}
		if next == aiInput && !t.cfg.HasModel {
			if err := t.consumer.Consume(WindowEvent{
				Type:       EventSystemNotice,
				FloorDepth: depth,
				Notice:     "未配置模型，无法切换到 AI。当前仍为 JS 模式。",
			}); err != nil {
				return "", InputClassification{}, err
			}
			continue
		}
		t.inputMu.Lock()
		if t.promptGeneration != gen || ctx.Err() != nil {
			t.inputMu.Unlock()
			return "", InputClassification{}, context.Canceled
		}
		t.inputMode, mode = next, next
		t.inputMu.Unlock()
	}
}
