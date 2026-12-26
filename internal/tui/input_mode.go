package tui

import (
	"context"
	"errors"
	"io"
	"strings"
)

// The zero value keeps stream input and nested prompts on the original JS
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

// readInput returns either one complete submission or a mode change. Mode
// commands are recognized only on the first line and never enter history.
func (m inputMode) readInput(ctx context.Context, ed LineEditor, primary, cont string) (text string, switchTo inputMode, err error) {
	rl, _ := ed.(*ReadlineEditor)
	var lines []string
	for {
		first := len(lines) == 0
		prompt := primary
		if !first {
			prompt = cont
		}

		var line string
		if rl != nil && m != "" {
			line, err = rl.readLine(ctx, prompt, m, first)
		} else {
			line, err = ed.ReadLine(ctx, prompt)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && !first && strings.TrimSpace(text) != "" {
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
		}
		stripped, explicit := StripTrailingLineContinuation(line)
		lines = append(lines, stripped)
		text = strings.Join(lines, "\n")
		if !explicit && (m == aiInput || !IsIncompleteJS(text)) {
			break
		}
	}

	if strings.TrimSpace(text) != "" {
		if rl != nil && m == aiInput {
			rl.addHistory(text, rl.aiHistory)
		} else {
			ed.AddHistory(text)
		}
	}
	return text, "", nil
}
