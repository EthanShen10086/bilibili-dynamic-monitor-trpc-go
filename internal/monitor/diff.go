package monitor

import (
	"strings"
	"unicode"
)

type kind int

const (
	kindEqual kind = iota
	kindDelete
	kindInsert
)

type segment struct {
	Kind kind
	Text string
}

func diffText(oldText, newText string) []segment {
	if oldText == newText {
		if oldText == "" {
			return nil
		}
		return []segment{{Kind: kindEqual, Text: oldText}}
	}
	a := []rune(oldText)
	b := []rune(newText)
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	var segs []segment
	if prefix > 0 {
		segs = append(segs, segment{Kind: kindEqual, Text: string(a[:prefix])})
	}
	if len(a)-suffix > prefix {
		segs = append(segs, segment{Kind: kindDelete, Text: string(a[prefix : len(a)-suffix])})
	}
	if len(b)-suffix > prefix {
		segs = append(segs, segment{Kind: kindInsert, Text: string(b[prefix : len(b)-suffix])})
	}
	if suffix > 0 {
		segs = append(segs, segment{Kind: kindEqual, Text: string(a[len(a)-suffix:])})
	}
	return segs
}

func renderDiff(segs []segment) string {
	var b strings.Builder
	for _, seg := range segs {
		text := escapeLark(seg.Text)
		switch seg.Kind {
		case kindDelete:
			b.WriteString(wrapStyledLines(text, "<font color='red'>~~", "~~</font>"))
		case kindInsert:
			b.WriteString(wrapStyledLines(text, "<font color='green'>**", "**</font>"))
		default:
			b.WriteString(text)
		}
	}
	return b.String()
}

// wrapStyledLines 按行包裹飞书 lark_md 样式标签，避免 ** 或 ~~ 跨换行或包裹首尾空白导致渲染出原始符号。
func wrapStyledLines(text, openTag, closeTag string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		core := strings.TrimSpace(line)
		if core == "" {
			continue
		}
		lead := leadingSpace(line)
		trail := trailingSpace(line)
		lines[i] = lead + openTag + core + closeTag + trail
	}
	return strings.Join(lines, "\n")
}

func leadingSpace(s string) string {
	i := 0
	for i < len(s) {
		r := rune(s[i])
		if r < 128 && unicode.IsSpace(r) {
			i++
			continue
		}
		break
	}
	return s[:i]
}

func trailingSpace(s string) string {
	end := len(s)
	for end > 0 {
		r := rune(s[end-1])
		if r < 128 && unicode.IsSpace(r) {
			end--
			continue
		}
		break
	}
	return s[end:]
}

func escapeLark(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}
