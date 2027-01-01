package monitor

import (
	"encoding/json"
	"strings"
)

// origPost 保存转发动态所引用的原动态结构化摘要。
type origPost struct {
	ID       string `json:"id,omitempty"`
	Author   string `json:"author,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Title    string `json:"title,omitempty"`
	Summary  string `json:"summary,omitempty"`
	Link     string `json:"link,omitempty"`
	Charging bool   `json:"charging,omitempty"`
}

func encodeOrig(o *origPost) string {
	if o == nil {
		return ""
	}
	if o.ID == "" && o.Author == "" && o.Title == "" && o.Summary == "" && o.Link == "" {
		return ""
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return ""
	}
	return string(raw)
}

func decodeOrig(raw string) (origPost, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return origPost{}, false
	}
	var o origPost
	if json.Unmarshal([]byte(raw), &o) != nil {
		return origPost{}, false
	}
	if o.ID == "" && o.Author == "" && o.Title == "" && o.Summary == "" && o.Link == "" {
		return origPost{}, false
	}
	return o, true
}

func parseForwardOrig(orig *feedOrigItem) *origPost {
	if orig == nil {
		return nil
	}
	major := orig.Modules.Dynamic.Major
	author := strings.TrimSpace(orig.Modules.Author.Name)
	iconBadge := ""
	if orig.Modules.Author.IconBadge != nil {
		iconBadge = orig.Modules.Author.IconBadge.Text
	}
	charging := isChargingSignal(orig.Basic.IsOnlyFans, iconBadge, major.Type, major.Archive.Badge.Text, major.Blocked)
	title, body := extractOrigText(orig)
	if charging && title == "" && body == "" {
		body = formatChargingHint(blockedHint(major.Blocked))
	}
	title, summary := condenseOrigText(title, body)
	out := &origPost{
		ID:       strings.TrimSpace(orig.ID),
		Author:   author,
		Kind:     origKindLabel(orig, charging),
		Title:    title,
		Summary:  summary,
		Link:     resolveOrigLink(orig),
		Charging: charging,
	}
	if out.ID == "" && out.Author == "" && out.Title == "" && out.Summary == "" && out.Link == "" {
		return nil
	}
	return out
}

func extractOrigText(orig *feedOrigItem) (title, body string) {
	major := orig.Modules.Dynamic.Major
	title = firstNonEmpty(major.Opus.Title, major.Archive.Title, major.Article.Title)
	if title == "" && major.LiveRcmd != nil {
		lt, _, _ := parseLiveRcmd(major.LiveRcmd.Content)
		title = lt
	}
	if title == "" && major.Live != nil {
		title = strings.TrimSpace(major.Live.Title)
	}
	archiveDesc := strings.TrimSpace(major.Archive.Desc)
	if archiveDesc == "-" {
		archiveDesc = ""
	}
	liveDesc := ""
	if major.Live != nil {
		liveDesc = strings.TrimSpace(major.Live.DescFirst)
	}
	noneTips := ""
	if major.None != nil {
		noneTips = strings.TrimSpace(major.None.Tips)
	}
	body = firstNonEmpty(major.Opus.Summary.Text, orig.Modules.Dynamic.Desc.Text, archiveDesc, major.Article.Desc, liveDesc, noneTips)
	return title, body
}

func condenseOrigText(title, body string) (outTitle, outSummary string) {
	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	if title == "" && body != "" {
		head, tail, ok := strings.Cut(body, "\n")
		head = strings.TrimSpace(head)
		tail = strings.TrimSpace(tail)
		if ok && head != "" {
			title = truncateRunes(head, 60)
			outSummary = truncateRunes(collapseSpaces(tail), 120)
			return title, outSummary
		}
		return truncateRunes(collapseSpaces(body), 60), ""
	}
	if body != "" && body != title {
		outSummary = truncateRunes(collapseSpaces(body), 120)
	}
	return truncateRunes(title, 60), outSummary
}

func origKindLabel(orig *feedOrigItem, charging bool) string {
	major := orig.Modules.Dynamic.Major
	video := orig.Type == "DYNAMIC_TYPE_AV" || major.Type == "MAJOR_TYPE_ARCHIVE"
	if charging {
		if video {
			return "充电专属视频"
		}
		return "充电专属动态"
	}
	if video {
		return "视频"
	}
	if isLiveItem(orig.Type, major.Type) {
		return "直播"
	}
	if orig.Type == "DYNAMIC_TYPE_ARTICLE" || major.Type == "MAJOR_TYPE_ARTICLE" {
		return "专栏"
	}
	if orig.Type == "DYNAMIC_TYPE_DRAW" || len(major.Opus.Pics) > 0 || len(major.Draw.Items) > 0 {
		return "图文"
	}
	return "动态"
}

func resolveOrigLink(orig *feedOrigItem) string {
	major := orig.Modules.Dynamic.Major
	if bvid := strings.TrimSpace(major.Archive.Bvid); bvid != "" {
		return "https://www.bilibili.com/video/" + bvid
	}
	liveJump := ""
	if major.LiveRcmd != nil {
		_, _, liveJump = parseLiveRcmd(major.LiveRcmd.Content)
	}
	if liveJump == "" && major.Live != nil {
		liveJump = major.Live.JumpURL
	}
	raw := firstNonEmpty(major.Archive.JumpURL, major.Opus.JumpURL, major.Article.JumpURL, liveJump, orig.Basic.JumpURL)
	if raw != "" {
		link := normalizeJumpURL(raw)
		if link != "" && !strings.Contains(link, "space.bilibili.com") {
			return link
		}
	}
	if id := strings.TrimSpace(orig.ID); id != "" {
		return "https://www.bilibili.com/opus/" + id
	}
	return ""
}

func formatOrigQuote(o origPost) string {
	lines := []string{"**转发内容：**"}
	kind := o.Kind
	if kind == "" {
		kind = "动态"
	}
	if o.Author != "" {
		lines = append(lines, "👤 "+escapeLark(o.Author)+" 的"+escapeLark(kind))
	} else {
		lines = append(lines, "👤 原"+escapeLark(kind))
	}
	title := strings.TrimSpace(o.Title)
	summary := strings.TrimSpace(o.Summary)
	if o.Charging {
		if title != "" {
			lines = append(lines, "⚡ **【充电专属】"+escapeLark(title)+"**")
		} else {
			lines = append(lines, "⚡ **【充电专属】**")
		}
	} else if title != "" {
		lines = append(lines, "**"+escapeLark(title)+"**")
	}
	if summary != "" && (title == "" || len([]rune(title)) < 12) {
		lines = append(lines, escapeLark(summary))
	}
	return strings.Join(lines, "\n\n")
}

// migrateLegacyForwardPost 在升级后首次看到旧格式转发动态时，静默迁移 orig 字段，
// 并剥离旧版拼进正文里的「转发自 @...」与原动态配图，避免误触发编辑推送。
func migrateLegacyForwardPost(known *row, item post) (migrated, syncNotifiedHash bool) {
	if item.Kind != postKindForward || item.Orig == "" || known.Orig != "" {
		return false, false
	}
	known.Orig = item.Orig
	known.Kind = postKindForward
	migrated = true

	legacyComment, wasLegacy := stripLegacyForwardQuote(known.Text)
	if wasLegacy {
		known.Text = legacyComment
		known.Summary = firstLineSummary(legacyComment)
		known.Images = uniqueImages(item.Images)
		if legacyComment == item.Text {
			syncNotifiedHash = true
		}
	}
	return migrated, syncNotifiedHash
}

func stripLegacyForwardQuote(text string) (comment string, ok bool) {
	if idx := strings.Index(text, "\n\n转发自 @"); idx >= 0 {
		return strings.TrimSpace(text[:idx]), true
	}
	if strings.HasPrefix(text, "转发自 @") {
		return "", true
	}
	return text, false
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

func normalizeJumpURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	return raw
}
