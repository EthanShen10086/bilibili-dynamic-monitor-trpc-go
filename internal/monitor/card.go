package monitor

import (
	"strconv"
	"strings"
	"time"
)

const (
	postKindForward = "forward"
	postKindArticle = "article"
	postKindLive    = "live"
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
	Charging     bool
	ChargingHint string
	Kind         string
	Additional   string
	Orig         string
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
		link = normalizeJumpURL(p.Jump)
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

type cardAction struct {
	Label   string
	URL     string
	Primary bool
}

type card struct {
	Template      string
	Title         string
	Body          string
	Quote         string
	Link          string
	Images        []string
	ImageGroups   []imageGroup
	Footer        string
	Button        string
	Primary       bool
	Actions       []cardAction
	CompactImages bool
}

func splitLead(text string) (lead, rest string) {
	text = strings.TrimSpace(text)
	head, tail, ok := strings.Cut(text, "\n")
	head = strings.TrimSpace(head)
	tail = strings.TrimSpace(tail)
	if ok && head != "" && tail != "" && isLeadTitle(head) {
		return head, tail
	}
	return "", text
}

// isLeadTitle 判断首行是否像真正的短标题，避免把长首段或多句正文误加粗。
func isLeadTitle(head string) bool {
	runes := []rune(head)
	n := len(runes)
	if n == 0 || n > 45 {
		return false
	}
	for i, r := range runes {
		switch r {
		case '。', '！', '？', '!', '?':
			if i < n-1 {
				return false
			}
		}
	}
	if runes[n-1] == '。' && n > 25 {
		return false
	}
	return true
}

func formatLeadBody(text string) string {
	lead, rest := splitLead(text)
	if lead != "" {
		return "**" + escapeLark(lead) + "**\n\n" + escapeLark(rest)
	}
	return escapeLark(strings.TrimSpace(text))
}

func formatChargingHint(hint string) string {
	lines := strings.Split(strings.ReplaceAll(hint, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		dup := false
		for _, prev := range parts {
			if prev == line || strings.Contains(prev, line) {
				dup = true
				break
			}
		}
		if !dup {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, " · ")
}

func buildChargingBody(current post) string {
	parts := []string{"⚡ **【充电专属】**"}
	text := strings.TrimSpace(current.Text)
	if text != "" {
		lead, rest := splitLead(text)
		if lead != "" {
			parts = append(parts, "**"+escapeLark(lead)+"**\n\n"+escapeLark(rest))
		} else if strings.TrimSpace(current.ChargingHint) != "" {
			// 锁定态下仅有单行标题（如「持仓更新！」），加粗突出展示。
			parts = append(parts, "**"+escapeLark(text)+"**")
		} else {
			parts = append(parts, escapeLark(text))
		}
	}
	if hint := formatChargingHint(current.ChargingHint); hint != "" {
		parts = append(parts, "🔒 "+escapeLark(hint))
	}
	return strings.Join(parts, "\n\n")
}

func resolveAuthorName(displayName, author string) string {
	if displayName != "" {
		return displayName
	}
	if author != "" {
		return author
	}
	return "博主"
}

func buildCard(displayName string, fresh bool, current, previous post) card {
	name := resolveAuthorName(displayName, current.Author)
	if current.Video && fresh {
		return buildVideoCard(name, current)
	}
	if current.Kind == postKindLive && fresh {
		return buildLiveCard(name, current)
	}
	c := card{Link: current.Link(), Button: "查看动态", Images: uniqueImages(current.Images), CompactImages: true}
	if current.Kind == postKindArticle {
		c.Button = "阅读专栏"
	}
	if fresh {
		buildFreshCard(&c, name, current)
	} else {
		buildEditCard(&c, name, current, previous)
	}
	applyForwardQuote(&c, current)
	var imgDiff imageDiff
	if !fresh {
		imgDiff = diffImages(previous.Images, current.Images)
	}
	if strings.TrimSpace(c.Body) == "" && strings.TrimSpace(c.Quote) == "" && !imgDiff.Changed() {
		c.Body = "（无正文）"
	}
	if len([]rune(c.Body)) > 3500 {
		c.Body = string([]rune(c.Body)[:3500]) + "…"
	}
	if !fresh && imgDiff.Changed() {
		applyEditImageDiff(&c, current, previous, imgDiff)
	}
	c.Body = withAdditional(c.Body, current)
	applyCardFooter(&c, current, fresh)
	return c
}

func buildFreshCard(c *card, name string, current post) {
	switch {
	case current.Charging:
		c.Template = "orange"
		c.Title = "⚡ " + name + " 发布了充电专属动态"
		c.Body = buildChargingBody(current)
	case current.Kind == postKindForward:
		c.Template = "indigo"
		c.Title = "🔁 " + name + " 转发了动态"
		c.Body = formatLeadBody(current.Text)
	case current.Kind == postKindArticle:
		c.Template = "wathet"
		c.Title = "📝 " + name + " 发布了新专栏"
		c.Body = formatLeadBody(current.Text)
	default:
		c.Template = "green"
		c.Title = "📢 " + name + " 发布了新动态"
		c.Body = formatLeadBody(current.Text)
	}
}

func buildEditCard(c *card, name string, current, previous post) {
	c.Template = "yellow"
	switch {
	case current.Charging:
		c.Title = "✏️ " + name + " 编辑了充电专属动态"
	case current.Kind == postKindForward:
		c.Title = "✏️ " + name + " 编辑了转发动态"
	default:
		c.Title = "✏️ " + name + " 编辑了动态"
	}
	oldLead, oldRest := splitLead(previous.Text)
	newLead, newRest := splitLead(current.Text)
	if oldLead != "" && oldLead == newLead {
		c.Body = "**" + escapeLark(newLead) + "**\n\n" + renderDiff(diffText(oldRest, newRest))
	} else {
		c.Body = renderDiff(diffText(previous.Text, current.Text))
	}
	if current.Charging {
		c.Body = "⚡ **【充电专属】**\n\n" + c.Body
	}
}

func applyForwardQuote(c *card, current post) {
	if current.Kind != postKindForward {
		return
	}
	orig, ok := decodeOrig(current.Orig)
	if !ok {
		return
	}
	c.Quote = formatOrigQuote(orig)
	if orig.Link != "" {
		c.Actions = []cardAction{
			{Label: c.Button, URL: c.Link, Primary: c.Primary},
			{Label: "查看原动态", URL: orig.Link},
		}
	}
}

func applyCardFooter(c *card, current post, fresh bool) {
	if when := current.When(); when != "" {
		c.Footer = "🕐 " + escapeLark(when)
	}
	if strings.Contains(current.PubLabel, "编辑") && fresh {
		c.Footer += "（看到时已经编辑过）"
	}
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
	template := "blue"
	title := "📢 " + name + " 发布了新视频"
	if current.Charging {
		template = "orange"
		title = "⚡ " + name + " 发布了充电专属视频"
		body = "⚡ **【充电专属】**\n\n" + body
	}
	body = withAdditional(body, current)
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
		Template: template,
		Title:    title,
		Body:     body,
		Footer:   footer,
		Link:     current.Link(),
		Images:   uniqueImages(current.Images),
		Button:   "点击观看",
		Primary:  true,
	}
}

func buildLiveCard(name string, current post) card {
	body := formatLeadBody(current.Text)
	if strings.TrimSpace(body) == "" {
		body = "（正在直播）"
	}
	body = withAdditional(body, current)
	footer := ""
	if when := current.When(); when != "" {
		footer = "🕐 " + escapeLark(when)
	}
	return card{
		Template: "red",
		Title:    "🔴 " + name + " 分享了直播",
		Body:     body,
		Footer:   footer,
		Link:     current.Link(),
		Images:   uniqueImages(current.Images),
		Button:   "进入直播间",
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
	name := resolveAuthorName(displayName, current.Author)
	body := escapeLark(strings.TrimSpace(current.PinText))
	if meta := formatPinMeta(current); meta != "" {
		if body != "" {
			body += "\n\n"
		}
		body += meta
	}
	footer := ""
	if current.PinAt > 0 {
		when := time.Unix(current.PinAt, 0).In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04")
		footer = "🕐 评论时间：" + when
	}
	return card{
		Template: "orange",
		Title:    "📌 " + name + " 的动态有新置顶评论",
		Body:     body,
		Quote:    formatPinParentQuote(current),
		Footer:   footer,
		Link:     current.Link(),
		Button:   "查看动态",
		Primary:  true,
	}
}

func formatPinMeta(current post) string {
	parts := make([]string, 0, 3)
	if user := strings.TrimSpace(current.PinUser); user != "" {
		parts = append(parts, "👤 "+escapeLark(user))
	}
	if current.PinLikes > 0 {
		parts = append(parts, "👍 "+strconv.Itoa(current.PinLikes))
	}
	if current.PinReplies > 0 {
		parts = append(parts, "💬 "+strconv.Itoa(current.PinReplies))
	}
	return strings.Join(parts, " · ")
}

func formatPinParentQuote(current post) string {
	title, excerpt := condensePinParent(current)
	if title == "" && excerpt == "" {
		return ""
	}
	lines := []string{"**所属动态：**"}
	if headline := formatPinParentHeadline(current, title); headline != "" {
		lines = append(lines, headline)
	}
	if excerpt != "" && excerpt != title {
		lines = append(lines, escapeLark(excerpt))
	}
	if when := current.When(); when != "" {
		lines = append(lines, "🕐 原动态发布："+escapeLark(when))
	}
	return strings.Join(lines, "\n\n")
}

func formatPinParentHeadline(current post, title string) string {
	switch {
	case current.Charging && title != "":
		return "⚡ **【充电专属】" + escapeLark(title) + "**"
	case current.Charging:
		return "⚡ **【充电专属】**"
	case title == "":
		return ""
	case current.Video:
		return "🎬 **" + escapeLark(title) + "**"
	case current.Kind == postKindForward:
		return "🔁 **" + escapeLark(title) + "**"
	default:
		return "**" + escapeLark(title) + "**"
	}
}

func condensePinParent(p post) (title, excerpt string) {
	text := strings.TrimSpace(p.Text)
	if text == "" {
		text = strings.TrimSpace(p.Summary)
	}
	if text == "" {
		return "", ""
	}
	if lead, rest := splitLead(text); lead != "" {
		return truncateRunes(lead, 60), truncateRunes(collapseSpaces(rest), 140)
	}
	if head, tail, ok := strings.Cut(text, "\n"); ok {
		head = strings.TrimSpace(head)
		tail = strings.TrimSpace(tail)
		if head != "" && tail != "" {
			return truncateRunes(head, 60), truncateRunes(collapseSpaces(tail), 140)
		}
	}
	flat := collapseSpaces(text)
	if len([]rune(flat)) <= 60 {
		return flat, ""
	}
	return "", truncateRunes(flat, 140)
}
