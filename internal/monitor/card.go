package monitor

import (
	"strconv"
	"strings"
	"time"
)

type post struct {
	ID          string
	Author      string
	PubTS       int64
	PubLabel    string
	Text        string
	Images      []string
	Summary     string
	CommentType int
	CommentID   string
	Pinned      bool
	Jump        string
	Ready       bool
	PinRPID     string
	PinUser     string
	PinText     string
	PinLikes    int
	PinReplies  int
	PinAt       int64
}

func (p post) Link() string {
	if p.Jump != "" {
		if strings.HasPrefix(p.Jump, "//") {
			return "https:" + p.Jump
		}
		return p.Jump
	}
	return "https://www.bilibili.com/opus/" + p.ID
}

func (p post) When() string {
	if p.PubTS <= 0 {
		return strings.TrimSpace(p.PubLabel)
	}
	loc := time.FixedZone("Asia/Shanghai", 8*60*60)
	return time.Unix(p.PubTS, 0).In(loc).Format("2006-01-02 15:04")
}

type card struct {
	Template string
	Title    string
	Body     string
	Link     string
}

func splitLead(text string) (lead, rest string) {
	text = strings.TrimSpace(text)
	head, tail, ok := strings.Cut(text, "\n")
	head = strings.TrimSpace(head)
	tail = strings.TrimSpace(tail)
	if ok && head != "" && tail != "" && len([]rune(head)) <= 40 {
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
	c := card{Link: current.Link()}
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
	if len([]rune(c.Body)) > 3500 {
		c.Body = string([]rune(c.Body)[:3500]) + "…"
	}
	when := current.When()
	if when != "" {
		c.Body += "\n\n🕐 " + escapeLark(when)
	}
	if strings.Contains(current.PubLabel, "编辑") && fresh {
		c.Body += "（看到时已经编辑过）"
	}
	if len(current.Images) > 0 {
		c.Body += "\n\n[查看配图](" + current.Images[0] + ")"
	}
	return c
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
	}
}
