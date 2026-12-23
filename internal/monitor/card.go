package monitor

import (
	"strconv"
	"strings"
	"time"
)

type post struct {
	ID           string
	Author       string
	PubTS        int64
	PubLabel     string
	Text         string
	Images       []string
	Summary      string
	Video        bool
	Bvid         string
	Duration     int
	DurationText string
	CommentType  int
	CommentID    string
	Pinned       bool
	Jump         string
	Ready        bool
	PinRPID      string
	PinUser      string
	PinText      string
	PinLikes     int
	PinReplies   int
	PinAt        int64
}

func (p post) Link() string {
	link := ""
	if p.Jump != "" {
		if strings.HasPrefix(p.Jump, "//") {
			link = "https:" + p.Jump
		} else {
			link = p.Jump
		}
	} else {
		link = "https://www.bilibili.com/opus/" + p.ID
	}
	if strings.Contains(link, "space.bilibili.com") {
		return "https://www.bilibili.com/opus/" + p.ID
	}
	return link
}

func (p post) When() string {
	if p.PubTS <= 0 {
		return strings.TrimSpace(p.PubLabel)
	}
	loc := time.FixedZone("Asia/Shanghai", 8*60*60)
	return time.Unix(p.PubTS, 0).In(loc).Format("2006-01-02 15:04")
}

type card struct {
	Template      string
	Title         string
	Body          string
	Link          string
	Images        []string
	Footer        string
	Button        string
	Primary       bool
	CompactImages bool
}

func splitLead(text string) (lead, rest string) {
	text = strings.TrimSpace(text)
	head, tail, ok := strings.Cut(text, "\n")
	head = strings.TrimSpace(head)
	tail = strings.TrimSpace(tail)
	if ok && head != "" && tail != "" {
		return head, tail
	}
	return "", text
}

func buildCard(displayName string, fresh bool, current, previous post) card {
	name := displayName
	if name == "" {
		name = current.Author
	}
	if name == "" {
		name = "博主"
	}
	if current.Video && fresh {
		return buildVideoCard(name, current)
	}
	c := card{Link: current.Link(), Button: "查看动态", Images: uniqueImages(current.Images), CompactImages: true}
	if fresh {
		c.Template = "green"
		c.Title = "📢 " + name + " 发布了新动态"
		lead, rest := splitLead(current.Text)
		if lead != "" {
			c.Body = "**" + escapeLark(lead) + "**\n\n" + escapeLark(rest)
		} else {
			c.Body = escapeLark(current.Text)
		}
	} else {
		c.Template = "yellow"
		c.Title = "✏️ " + name + " 编辑了动态"
		oldLead, oldRest := splitLead(previous.Text)
		newLead, newRest := splitLead(current.Text)
		if oldLead != "" && oldLead == newLead {
			c.Body = "**" + escapeLark(newLead) + "**\n\n" + renderDiff(diffText(oldRest, newRest))
		} else {
			c.Body = renderDiff(diffText(previous.Text, current.Text))
		}
	}
	if strings.TrimSpace(c.Body) == "" {
		c.Body = "（无正文）"
	}
	if len([]rune(c.Body)) > 3500 {
		c.Body = string([]rune(c.Body)[:3500]) + "…"
	}
	if when := current.When(); when != "" {
		c.Footer = "🕐 " + escapeLark(when)
	}
	if strings.Contains(current.PubLabel, "编辑") && fresh {
		c.Footer += "（看到时已经编辑过）"
	}
	return c
}

func buildVideoCard(name string, current post) card {
	lead, rest := splitLead(current.Text)
	body := escapeLark(current.Text)
	if lead != "" {
		body = "**" + escapeLark(lead) + "**"
		if rest != "" {
			body += "\n\n" + escapeLark(rest)
		}
	}
	if strings.TrimSpace(body) == "" {
		body = "（无标题）"
	}
	footer := ""
	if when := current.When(); when != "" {
		footer = "发布时间：" + escapeLark(when)
	}
	if length := videoDurationLabel(current); length != "" {
		if footer != "" {
			footer += "\n"
		}
		footer += "视频时长：" + length
	}
	return card{
		Template: "blue",
		Title:    "📢 " + name + " 发布了新视频",
		Body:     body,
		Footer:   footer,
		Link:     current.Link(),
		Images:   uniqueImages(current.Images),
		Button:   "点击观看",
		Primary:  true,
	}
}

func videoDurationLabel(p post) string {
	if label := formatDuration(p.Duration); label != "" {
		return label
	}
	text := strings.TrimSpace(p.DurationText)
	if text == "" {
		return ""
	}
	if sec := archiveSeconds(0, text); sec > 0 {
		return formatDuration(sec)
	}
	return text
}

func formatDuration(sec int) string {
	if sec <= 0 {
		return ""
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return strconv.Itoa(h) + ":" + two(m) + ":" + two(s)
	}
	return strconv.Itoa(m) + ":" + two(s)
}

func two(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

func buildPinCard(displayName string, current post) card {
	name := displayName
	if name == "" {
		name = current.Author
	}
	if name == "" {
		name = "博主"
	}
	when := ""
	if current.PinAt > 0 {
		when = time.Unix(current.PinAt, 0).In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04")
	}
	body := escapeLark(current.PinText) + "\n\n评论者：" + escapeLark(current.PinUser) + " | 👍 " + strconv.Itoa(current.PinLikes) + " | 💬 " + strconv.Itoa(current.PinReplies)
	if when != "" {
		body += "\n\n🕐 " + when
	}
	return card{
		Template: "orange",
		Title:    "📌 " + name + " 的动态有新置顶评论",
		Body:     body,
		Link:     current.Link(),
		Button:   "查看动态",
		Primary:  true,
	}
}
