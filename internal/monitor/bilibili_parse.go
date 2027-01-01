package monitor

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

func spaceFeedItemCount(body []byte) (int, error) {
	var out struct {
		Data struct {
			Items []json.RawMessage `json:"items"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil {
		return 0, &biliError{Code: -1, Text: "动态列表无法解析", Retry: true}
	}
	return len(out.Data.Items), nil
}

type blockedInfo struct {
	BlockedType int    `json:"blocked_type"`
	Title       string `json:"title"`
	HintMessage string `json:"hint_message"`
	Button      struct {
		Text    string `json:"text"`
		JumpURL string `json:"jump_url"`
	} `json:"button"`
}

type feedMajor struct {
	Type string `json:"type"`
	Opus struct {
		Title   string `json:"title"`
		JumpURL string `json:"jump_url"`
		Summary struct {
			Text string `json:"text"`
		} `json:"summary"`
		Pics []picRef `json:"pics"`
	} `json:"opus"`
	Draw struct {
		Items []picRef `json:"items"`
	} `json:"draw"`
	Archive struct {
		Title        string       `json:"title"`
		Desc         string       `json:"desc"`
		Cover        string       `json:"cover"`
		Duration     flexDuration `json:"duration"`
		DurationText string       `json:"duration_text"`
		JumpURL      string       `json:"jump_url"`
		Bvid         string       `json:"bvid"`
		Badge        struct {
			Text string `json:"text"`
		} `json:"badge"`
	} `json:"archive"`
	Article struct {
		Title   string   `json:"title"`
		Desc    string   `json:"desc"`
		Covers  []string `json:"covers"`
		JumpURL string   `json:"jump_url"`
	} `json:"article"`
	Blocked *blockedInfo `json:"blocked"`
	Live    *struct {
		Title     string `json:"title"`
		Cover     string `json:"cover"`
		JumpURL   string `json:"jump_url"`
		DescFirst string `json:"desc_first"`
	} `json:"live"`
	LiveRcmd *struct {
		Content string `json:"content"`
	} `json:"live_rcmd"`
	None *struct {
		Tips string `json:"tips"`
	} `json:"none"`
}

type feedOrigItem struct {
	ID    string `json:"id_str"`
	Type  string `json:"type"`
	Basic struct {
		IsOnlyFans bool   `json:"is_only_fans"`
		JumpURL    string `json:"jump_url"`
	} `json:"basic"`
	Modules struct {
		Author struct {
			Name      string `json:"name"`
			IconBadge *struct {
				Text string `json:"text"`
			} `json:"icon_badge"`
		} `json:"module_author"`
		Dynamic struct {
			Desc struct {
				Text string `json:"text"`
			} `json:"desc"`
			Major      feedMajor      `json:"major"`
			Additional *rawAdditional `json:"additional"`
		} `json:"module_dynamic"`
	} `json:"modules"`
}

type feedItem struct {
	ID    string `json:"id_str"`
	Type  string `json:"type"`
	Basic struct {
		CommentType int    `json:"comment_type"`
		CommentID   string `json:"comment_id_str"`
		IsOnlyFans  bool   `json:"is_only_fans"`
		JumpURL     string `json:"jump_url"`
	} `json:"basic"`
	Modules struct {
		Tag struct {
			Text string `json:"text"`
		} `json:"module_tag"`
		Author struct {
			Name      string    `json:"name"`
			PubTime   string    `json:"pub_time"`
			PubTS     flexInt64 `json:"pub_ts"`
			IconBadge *struct {
				Text string `json:"text"`
			} `json:"icon_badge"`
		} `json:"module_author"`
		Dynamic struct {
			Desc struct {
				Text string `json:"text"`
			} `json:"desc"`
			Major      feedMajor      `json:"major"`
			Additional *rawAdditional `json:"additional"`
		} `json:"module_dynamic"`
	} `json:"modules"`
	Orig *feedOrigItem `json:"orig"`
}

func isChargingSignal(isOnlyFans bool, iconBadge, majorType, archiveBadge string, blocked *blockedInfo) bool {
	if isOnlyFans || majorType == "MAJOR_TYPE_BLOCKED" {
		return true
	}
	if strings.Contains(iconBadge, "充电") || strings.Contains(archiveBadge, "充电") {
		return true
	}
	if blocked == nil {
		return false
	}
	if blocked.BlockedType > 0 {
		return true
	}
	combined := blocked.Title + " " + blocked.HintMessage + " " + blocked.Button.Text + " " + blocked.Button.JumpURL
	lower := strings.ToLower(combined)
	return strings.Contains(combined, "充电") || strings.Contains(combined, "铁粉") || strings.Contains(lower, "upower") || strings.Contains(lower, "onlyfans")
}

func isLiveItem(itemType, majorType string) bool {
	return itemType == "DYNAMIC_TYPE_LIVE_RCMD" || itemType == "DYNAMIC_TYPE_LIVE" ||
		majorType == "MAJOR_TYPE_LIVE_RCMD" || majorType == "MAJOR_TYPE_LIVE"
}

func blockedHint(b *blockedInfo) string {
	if b == nil {
		return ""
	}
	title := strings.TrimSpace(b.Title)
	hint := strings.TrimSpace(b.HintMessage)
	if title != "" && hint != "" {
		if strings.Contains(hint, title) {
			return hint
		}
		return title + "\n" + hint
	}
	if hint != "" {
		return hint
	}
	return title
}

func parseLiveRcmd(content string) (title, cover, jump string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", "", ""
	}
	var payload struct {
		LivePlayInfo struct {
			Title string `json:"title"`
			Cover string `json:"cover"`
			Link  string `json:"link"`
		} `json:"live_play_info"`
	}
	if json.Unmarshal([]byte(content), &payload) != nil {
		return "", "", ""
	}
	return strings.TrimSpace(payload.LivePlayInfo.Title), strings.TrimSpace(payload.LivePlayInfo.Cover), strings.TrimSpace(payload.LivePlayInfo.Link)
}

func parseSpaceFeed(body []byte) ([]post, error) {
	var out struct {
		Data struct {
			Items []feedItem `json:"items"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil {
		return nil, &biliError{Code: -1, Text: "动态列表无法解析", Retry: true}
	}
	posts := make([]post, 0, len(out.Data.Items))
	for _, item := range out.Data.Items {
		if item.ID == "" {
			continue
		}
		posts = append(posts, parseFeedItem(item))
	}
	return posts, nil
}

func parseFeedItem(item feedItem) post {
	major := item.Modules.Dynamic.Major
	archive := major.Archive
	video, kind := classifyFeedItem(item)
	iconBadge := ""
	if item.Modules.Author.IconBadge != nil {
		iconBadge = item.Modules.Author.IconBadge.Text
	}
	charging := isChargingSignal(item.Basic.IsOnlyFans, iconBadge, major.Type, archive.Badge.Text, major.Blocked)
	title, body, jump := extractFeedContent(item)
	images := extractFeedImages(major)
	if kind == postKindLive {
		title, body, jump, images = applyLiveFields(major, title, body, jump, images)
	}
	bodyText := joinTitleBody(title, body)
	origJSON := ""
	if kind == postKindForward && item.Orig != nil {
		origJSON = encodeOrig(parseForwardOrig(item.Orig))
	}
	jump, bvid := resolveFeedLink(item, video, jump)
	if video {
		if cover := normalizeImageURL(archive.Cover); cover != "" {
			images = []string{cover}
		}
	}
	additional := resolveFeedAdditional(item, kind)
	ready := (video || kind == postKindLive || kind == postKindForward) && (bodyText != "" || origJSON != "")
	return post{
		ID:           item.ID,
		Author:       item.Modules.Author.Name,
		PubTS:        int64(item.Modules.Author.PubTS),
		PubLabel:     item.Modules.Author.PubTime,
		Summary:      firstLineSummary(bodyText),
		Text:         bodyText,
		Images:       images,
		Video:        video,
		Charging:     charging,
		ChargingHint: blockedHint(major.Blocked),
		Kind:         kind,
		Additional:   additional,
		Orig:         origJSON,
		Bvid:         bvid,
		Duration:     archiveSeconds(archive.Duration, archive.DurationText),
		DurationText: strings.TrimSpace(archive.DurationText),
		Pinned:       item.Modules.Tag.Text == "置顶",
		Jump:         jump,
		CommentType:  item.Basic.CommentType,
		CommentID:    item.Basic.CommentID,
		Ready:        ready,
	}
}

func classifyFeedItem(item feedItem) (video bool, kind string) {
	majorType := item.Modules.Dynamic.Major.Type
	video = item.Type == "DYNAMIC_TYPE_AV" || majorType == "MAJOR_TYPE_ARCHIVE"
	if video {
		return true, ""
	}
	switch {
	case isLiveItem(item.Type, majorType):
		return false, postKindLive
	case item.Type == "DYNAMIC_TYPE_FORWARD":
		return false, postKindForward
	case item.Type == "DYNAMIC_TYPE_ARTICLE" || majorType == "MAJOR_TYPE_ARTICLE":
		return false, postKindArticle
	default:
		return false, ""
	}
}

func extractFeedContent(item feedItem) (title, body, jump string) {
	major := item.Modules.Dynamic.Major
	title = strings.TrimSpace(major.Opus.Title)
	jump = major.Opus.JumpURL
	if title == "" {
		title = strings.TrimSpace(major.Archive.Title)
		if major.Archive.JumpURL != "" {
			jump = major.Archive.JumpURL
		}
	}
	if title == "" {
		title = strings.TrimSpace(major.Article.Title)
		if jump == "" {
			jump = major.Article.JumpURL
		}
	}
	archiveDesc := strings.TrimSpace(major.Archive.Desc)
	if archiveDesc == "-" {
		archiveDesc = ""
	}
	body = firstNonEmpty(major.Opus.Summary.Text, item.Modules.Dynamic.Desc.Text, archiveDesc, major.Article.Desc)
	return title, body, jump
}

func extractFeedImages(major feedMajor) []string {
	var images []string
	for _, pic := range major.Opus.Pics {
		images = appendImage(images, pic.URL, pic.Src)
	}
	for _, pic := range major.Draw.Items {
		images = appendImage(images, pic.Src, pic.URL)
	}
	for _, cover := range major.Article.Covers {
		images = appendImage(images, cover)
	}
	return images
}

func applyLiveFields(major feedMajor, title, body, jump string, images []string) (string, string, string, []string) {
	var liveCover, liveJump string
	if major.LiveRcmd != nil {
		lt, lc, lj := parseLiveRcmd(major.LiveRcmd.Content)
		title = firstNonEmpty(title, lt)
		liveCover, liveJump = lc, lj
	}
	if major.Live != nil {
		title = firstNonEmpty(title, major.Live.Title)
		body = firstNonEmpty(body, major.Live.DescFirst)
		liveCover = firstNonEmpty(liveCover, major.Live.Cover)
		liveJump = firstNonEmpty(liveJump, major.Live.JumpURL)
	}
	if cover := normalizeImageURL(liveCover); cover != "" {
		images = []string{cover}
	}
	if liveJump != "" {
		jump = liveJump
	}
	return title, body, jump, images
}

func resolveFeedLink(item feedItem, video bool, jump string) (outJump, bvid string) {
	archive := item.Modules.Dynamic.Major.Archive
	bvid = strings.TrimSpace(archive.Bvid)
	if video {
		if archive.JumpURL != "" {
			jump = archive.JumpURL
		} else if bvid != "" {
			jump = "https://www.bilibili.com/video/" + bvid
		}
	} else if jump == "" && bvid != "" {
		jump = "https://www.bilibili.com/video/" + bvid
	}
	if jump == "" {
		jump = strings.TrimSpace(item.Basic.JumpURL)
	}
	if bvid == "" {
		bvid = bvidFromLink(jump)
	}
	return jump, bvid
}

func resolveFeedAdditional(item feedItem, kind string) string {
	additional := encodeAdditional(summarizeAdditional(item.Modules.Dynamic.Additional))
	if additional == "" && kind == postKindForward && item.Orig != nil {
		// 转发动态的附加卡片挂在原动态上。
		additional = encodeAdditional(summarizeAdditional(item.Orig.Modules.Dynamic.Additional))
	}
	return additional
}

func joinTitleBody(title, body string) string {
	if title == "" {
		return body
	}
	if body == "" || body == title {
		return title
	}
	return title + "\n\n" + body
}

func firstLineSummary(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		return strings.TrimSpace(text[:i])
	}
	return strings.TrimSpace(text)
}

func parsePinResponse(body []byte) (pinInfo, bool, error) {
	var out struct {
		Data struct {
			Top struct {
				Upper *struct {
					RPID   string    `json:"rpid_str"`
					Like   int       `json:"like"`
					RCount int       `json:"rcount"`
					CTime  flexInt64 `json:"ctime"`
					Member struct {
						Name string `json:"uname"`
					} `json:"member"`
					Content struct {
						Message string `json:"message"`
					} `json:"content"`
				} `json:"upper"`
			} `json:"top"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil {
		return pinInfo{}, false, &biliError{Code: -1, Text: "评论区无法解析", Retry: true}
	}
	upper := out.Data.Top.Upper
	if upper == nil || strings.TrimSpace(upper.Content.Message) == "" || upper.RPID == "" {
		return pinInfo{}, false, nil
	}
	return pinInfo{
		RPID:    upper.RPID,
		User:    upper.Member.Name,
		Text:    strings.TrimSpace(upper.Content.Message),
		Likes:   upper.Like,
		Replies: upper.RCount,
		At:      int64(upper.CTime),
	}, true, nil
}

type picRef struct {
	URL    string `json:"url"`
	Src    string `json:"src"`
	ImgSrc string `json:"img_src"`
}

func archiveSeconds(duration flexDuration, text string) int {
	if duration > 0 {
		return int(duration)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	var parsed flexDuration
	if err := parsed.UnmarshalJSON([]byte(`"` + text + `"`)); err != nil {
		return 0
	}
	return int(parsed)
}

type flexDuration int

func (d *flexDuration) UnmarshalJSON(b []byte) error {
	b = bytesTrim(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		return d.unmarshalString(b)
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*d = flexDuration(n)
	return nil
}

func (d *flexDuration) unmarshalString(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if strings.Contains(s, ":") {
		total := 0
		for _, part := range strings.Split(s, ":") {
			n, err := strconv.Atoi(part)
			if err != nil {
				return err
			}
			total = total*60 + n
		}
		*d = flexDuration(total)
		return nil
	}
	n, err := strconv.Atoi(s)
	*d = flexDuration(n)
	return err
}

type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	b = bytesTrim(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if s == "" {
			return nil
		}
		n, err := strconv.ParseInt(s, 10, 64)
		*f = flexInt64(n)
		return err
	}
	var n int64
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = flexInt64(n)
	return nil
}

func bytesTrim(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func parseDetail(body []byte) (post, error) {
	var out struct {
		Data struct {
			Item struct {
				ID    string `json:"id_str"`
				Basic struct {
					CommentType int    `json:"comment_type"`
					CommentID   string `json:"comment_id_str"`
					JumpURL     string `json:"jump_url"`
					IsOnlyFans  bool   `json:"is_only_fans"`
				} `json:"basic"`
				Modules []detailModule `json:"modules"`
			} `json:"item"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &out) != nil || out.Data.Item.ID == "" {
		return post{}, &biliError{Code: -1, Text: "动态详情无法解析", Retry: true}
	}
	p := post{
		ID:          out.Data.Item.ID,
		CommentType: out.Data.Item.Basic.CommentType,
		CommentID:   out.Data.Item.Basic.CommentID,
		Jump:        out.Data.Item.Basic.JumpURL,
		Charging:    out.Data.Item.Basic.IsOnlyFans,
	}
	var text strings.Builder
	var title string
	for _, module := range out.Data.Item.Modules {
		applyDetailModule(&p, &title, &text, module)
	}
	return finalizeDetailPost(p, title, text.String())
}

func applyDetailModule(p *post, title *string, text *strings.Builder, module detailModule) {
	if module.Title != nil && strings.TrimSpace(module.Title.Text) != "" {
		*title = strings.TrimSpace(module.Title.Text)
	}
	if module.Author != nil {
		p.Author = module.Author.Name
		p.PubLabel = module.Author.PubTime
		p.PubTS = int64(module.Author.PubTS)
		if p.Jump == "" {
			p.Jump = module.Author.JumpURL
		}
		if module.Author.IconBadge != nil && strings.Contains(module.Author.IconBadge.Text, "充电") {
			p.Charging = true
		}
	}
	if p.Additional == "" && module.Additional != nil {
		p.Additional = encodeAdditional(summarizeAdditional(module.Additional))
	}
	if module.Blocked != nil {
		if isChargingSignal(p.Charging, "", "", "", module.Blocked) {
			p.Charging = true
		}
		if hint := blockedHint(module.Blocked); hint != "" {
			p.ChargingHint = hint
		}
	}
	if module.Top != nil {
		for _, pic := range module.Top.Display.Album.Pics {
			p.Images = appendImage(p.Images, pic.URL, pic.Src)
		}
	}
	if module.Content == nil {
		return
	}
	for _, para := range module.Content.Paragraphs {
		if p.Additional == "" {
			p.Additional = encodeAdditional(summarizeLinkCard(para.LinkCard))
		}
		p.Images = appendParagraphImages(p.Images, para.Pic, para.Pics)
		writeParagraphText(text, para)
	}
}

func finalizeDetailPost(p post, title, rawText string) (post, error) {
	p.Images = uniqueImages(p.Images)
	p.Text = strings.TrimSpace(rawText)
	if title != "" && !strings.HasPrefix(p.Text, title) {
		p.Text = joinTitleBody(title, p.Text)
	}
	if p.Text == "" && len(p.Images) == 0 && !p.Charging {
		return post{}, fmt.Errorf("动态 %s 没有正文", p.ID)
	}
	if p.Text == "" && len(p.Images) > 0 {
		p.Text = "（配图动态）"
	}
	p.Summary = firstLineSummary(p.Text)
	if p.Summary == "" && p.Charging {
		p.Summary = "【充电专属】"
	}
	return p, nil
}

type detailModule struct {
	Top *struct {
		Display struct {
			Album struct {
				Pics []picRef `json:"pics"`
			} `json:"album"`
		} `json:"display"`
	} `json:"module_top"`
	Title *struct {
		Text string `json:"text"`
	} `json:"module_title"`
	Author *struct {
		Name      string    `json:"name"`
		PubTime   string    `json:"pub_time"`
		PubTS     flexInt64 `json:"pub_ts"`
		JumpURL   string    `json:"jump_url"`
		IconBadge *struct {
			Text string `json:"text"`
		} `json:"icon_badge"`
	} `json:"module_author"`
	Blocked    *blockedInfo   `json:"module_blocked"`
	Additional *rawAdditional `json:"module_additional"`
	Content    *struct {
		Paragraphs []detailParagraph `json:"paragraphs"`
	} `json:"module_content"`
}

type detailParagraph struct {
	Text *struct {
		Nodes []detailNode `json:"nodes"`
	} `json:"text"`
	Pic  json.RawMessage `json:"pic"`
	Pics json.RawMessage `json:"pics"`
	List *struct {
		Items []struct {
			Nodes []detailNode `json:"nodes"`
		} `json:"items"`
	} `json:"list"`
	LinkCard *detailLinkCard `json:"link_card"`
}

type detailNode struct {
	Word *struct {
		Words string `json:"words"`
	} `json:"word"`
	Rich *struct {
		Text     string `json:"text"`
		OrigText string `json:"orig_text"`
	} `json:"rich"`
}

func writeParagraphText(text *strings.Builder, para detailParagraph) {
	wrote := false
	if para.Text != nil {
		for _, node := range para.Text.Nodes {
			if s := nodeText(node); s != "" {
				text.WriteString(s)
				wrote = true
			}
		}
	}
	if para.List != nil {
		for _, item := range para.List.Items {
			if wrote {
				text.WriteByte('\n')
			}
			for _, node := range item.Nodes {
				text.WriteString(nodeText(node))
			}
			wrote = true
		}
	}
	if wrote {
		text.WriteByte('\n')
	}
}

func nodeText(node detailNode) string {
	if node.Word != nil && node.Word.Words != "" {
		return node.Word.Words
	}
	if node.Rich != nil {
		if node.Rich.OrigText != "" {
			return node.Rich.OrigText
		}
		return node.Rich.Text
	}
	return ""
}

func appendParagraphImages(images []string, raws ...json.RawMessage) []string {
	for _, raw := range raws {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var block struct {
			Pics []picRef `json:"pics"`
			URL  string   `json:"url"`
			Src  string   `json:"src"`
		}
		if json.Unmarshal(raw, &block) == nil {
			images = appendImage(images, block.URL, block.Src)
			for _, pic := range block.Pics {
				images = appendImage(images, pic.URL, pic.Src, pic.ImgSrc)
			}
			continue
		}
		var list []picRef
		if json.Unmarshal(raw, &list) == nil {
			for _, pic := range list {
				images = appendImage(images, pic.URL, pic.Src, pic.ImgSrc)
			}
		}
	}
	return images
}

func appendImage(images []string, candidates ...string) []string {
	for _, raw := range candidates {
		if u := normalizeImageURL(raw); u != "" {
			for _, existing := range images {
				if existing == u {
					return images
				}
			}
			return append(images, u)
		}
	}
	return images
}

func uniqueImages(images []string) []string {
	out := make([]string, 0, len(images))
	for _, raw := range images {
		out = appendImage(out, raw)
	}
	return out
}

func mergeImages(primary, extra []string) []string {
	out := uniqueImages(primary)
	for _, raw := range extra {
		out = appendImage(out, raw)
	}
	return out
}

func normalizeImageURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = httpsURL(raw)
	if i := strings.IndexByte(raw, '@'); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		raw = raw[:i]
	}
	return raw
}

func httpsURL(raw string) string {
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	if strings.HasPrefix(raw, "http://") {
		rest := strings.TrimPrefix(raw, "http://")
		if strings.Contains(rest, "hdslb.com") || strings.Contains(rest, "bilibili.com") {
			return "https://" + rest
		}
	}
	return raw
}
