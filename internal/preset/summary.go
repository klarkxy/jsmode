package preset

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/klarkxy/doro/mode"
)

// SummaryBytes bounds the public task index, independently of result and
// log budgets. This fits a typical small project plus the search fallback.
const SummaryBytes = 1024
const searchGuide = "Find operations by task with help.search(query), then help(match.id)."

// Never embed untrusted downstream prose or schemas as instructions. The
// words below are deliberately finite. Raw metadata stays in on-demand help.
var taskVocabulary = strings.Fields("issue issues PR pull request review reviews repositories commits git branches browser screenshot navigate pages web search filesystem read write edit remove list grep glob subprocess command files directory database query SQL tables schema data documents tickets tasks calendar events email messages logs containers docker deployments charts images video audio media convert resize transcode books authors chapter chapters publish inventory stock price pricing currency payments invoices orders analytics feedback bugs tests code 库存 单价 金额 商品 订单 小说 章节 检索 更新 排行 作者 书籍 发布 问题 缺陷 反馈 仓库 提交 评审 数据库 查询 文件 搜索 转码 图片 视频")
var taskWord = regexp.MustCompile(`[a-z0-9]+`)
var identifier = regexp.MustCompile(`^[@\p{L}\p{N}_$.-][\p{L}\p{N}_.$/@+-]{0,95}$`)

func taskTerms(name, summary string) []string {
	text := strings.ToLower(name + " " + summary)
	tokens := taskWord.FindAllString(text, -1)
	var out []string
	for _, term := range taskVocabulary {
		if term[0] >= 128 && strings.Contains(text, term) || slices.Contains(tokens, strings.ToLower(term)) {
			out = append(out, term)
		}
	}
	return out
}

type taskGroup struct {
	label    string
	words    []string
	names    []string
	priority int
}

// CapabilitySummary is a startup snapshot. Query the window for the live
// index after list changes. No extra tool or model call is needed.
func CapabilitySummary(reg mode.ModuleRegistry, redact func(string) string) string {
	items := mode.Capabilities(reg)
	if redact != nil {
		for i := range items {
			c := &items[i]
			c.Summary = redact(c.Summary)
			c.Name = redact(c.Name)
			c.Module = redact(c.Module)
			for j, k := range c.Keywords {
				c.Keywords[j] = redact(k)
			}
		}
	}
	return summarize(items, SummaryBytes)
}

func summarize(items []mode.Capability, budget int) string {
	// Order operations before applying the per-source cap, so a pinned
	// action in a large directory is represented in its source's first words.
	items = slices.Clone(items)
	slices.SortFunc(items, func(a, b mode.Capability) int {
		if n := cmp.Compare(b.Priority, a.Priority); n != 0 {
			return n
		}
		return cmp.Compare(a.ID, b.ID)
	})
	groups := map[string]*taskGroup{}
	partial := false
	for _, c := range items {
		if c.Source == "index" {
			partial = true
			continue
		}
		if c.Status == "not_found" || c.Status == "offline" || c.Status == "unverified" {
			continue
		}
		var label string
		var words []string
		switch c.Source {
		case "mcp":
			label = c.Module
			words = taskTerms(c.Name, c.Summary)
			// In the MCP bridge only explicit host hints supply the public
			// keywords. Downstream prose stays behind the finite vocabulary.
			words = append(slices.Clone(c.Keywords), words...)
			// Add opaque names only after every operation has contributed
			// its business terms, so early names cannot crowd out later purposes.
		case "cli":
			if !identifier.MatchString(c.Name) {
				continue
			}
			label = "cli/" + c.Name
			words = append([]string{c.Summary}, c.Keywords...)
		case "module", "package":
			if c.Source == "module" && (strings.HasPrefix(c.Module, "mcp/") || c.Module == "mcp") {
				continue
			}
			label = c.Module
			if c.Summary != "" {
				words = taskTerms("", c.Summary)
			}
		default:
			continue
		}
		if !identifier.MatchString(label) {
			partial = true
			continue
		}
		group := groups[label]
		if group == nil {
			group = &taskGroup{label: label, priority: c.Priority}
			groups[label] = group
		}
		group.priority = max(group.priority, c.Priority)
		if c.Source == "mcp" && identifier.MatchString(c.Name) {
			if len(group.names) < 8 {
				group.names = append(group.names, c.Name)
			} else {
				partial = true
			}
		}
		for _, word := range words {
			if len(group.words) >= 18 {
				partial = true
				break
			}
			// CLI descriptions come from explicit host configuration. Keep
			// separators and markup out of the compact table.
			word = strings.Join(strings.FieldsFunc(word, func(r rune) bool { return r < ' ' || strings.ContainsRune("[];<>", r) }), " ")
			word = strings.Join(strings.Fields(word), " ")
			if word != "" && !slices.Contains(group.words, word) {
				group.words = append(group.words, word)
			}
		}
	}
	if len(groups) == 0 && !partial {
		return ""
	}
	ordered := make([]*taskGroup, 0, len(groups))
	for _, g := range groups {
		ordered = append(ordered, g)
	}
	slices.SortFunc(ordered, func(a, b *taskGroup) int {
		if n := cmp.Compare(b.priority, a.priority); n != 0 {
			return n
		}
		return cmp.Compare(a.label, b.label)
	})
	var lines []string
	left := budget - len(searchGuide) - len("Task index: .  (partial, 8192 omitted)")
	// For a broad catalog, reserve a short cross-source vocabulary before
	// individual service names consume the budget.
	if len(ordered) > 16 {
		terms := map[string]bool{}
		for _, g := range ordered {
			for _, word := range taskTerms(g.label, strings.Join(g.words, " ")) {
				terms[word] = true
			}
		}
		var topics []string
		for _, term := range taskVocabulary {
			if terms[term] {
				topics = append(topics, term)
			}
		}
		if len(topics) > 0 {
			line := "topics [" + truncateUTF8Bytes(strings.Join(topics, ", "), 256) + "]"
			if len(line)+2 <= left {
				lines = append(lines, line)
				left -= len(line) + 2
			}
		}
	}
	omitted := 0
	for _, g := range ordered {
		line := g.label
		if len(g.words)+len(g.names) > 0 {
			maxLen := min(152, max(28, budget/max(len(groups), 1)-len(line)-8))
			if g.priority > 0 {
				maxLen = 160
			}
			words := strings.Join(append(g.words, g.names...), ", ")
			if len(words) > maxLen {
				words = truncateUTF8Bytes(words, maxLen) + "…"
				partial = true
			}
			line += " [" + words + "]"
		}
		if len(line)+2 > left {
			omitted++
			continue
		}
		lines = append(lines, line)
		left -= len(line) + 2
	}
	text := "Task index: " + strings.Join(lines, "; ")
	if omitted > 0 {
		text += fmt.Sprintf(" (partial, %d omitted)", omitted)
	} else if partial {
		text += " (partial)"
	}
	return text + ". " + searchGuide
}
