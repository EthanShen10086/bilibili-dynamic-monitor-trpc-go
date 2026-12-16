package monitor

import "strings"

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
			b.WriteString("<font color='red'>")
			b.WriteString(text)
			b.WriteString("</font>")
		case kindInsert:
			b.WriteString("<font color='green'>")
			b.WriteString(text)
			b.WriteString("</font>")
		default:
			b.WriteString(text)
		}
	}
	return b.String()
}

func escapeLark(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}
