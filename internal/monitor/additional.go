package monitor

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// additionalInfo 是动态附加卡片（预约、投票、抽奖、商品等）的紧凑展示摘要。
// 以 JSON 形式持久化在 dynamics.additional 列，不参与 fingerprint，
// 因此预约人数等附加信息变化不会触发「编辑了动态」通知。
type additionalInfo struct {
	Type  string   `json:"type"`
	Title string   `json:"title,omitempty"`
	Lines []string `json:"lines,omitempty"`
	Jump  string   `json:"jump,omitempty"`
}

// flexText 兼容 B 站附加卡片里既可能是字符串、也可能是 {"text": "..."} 对象的描述字段。
type flexText string

func (f *flexText) UnmarshalJSON(b []byte) error {
	b = bytesTrim(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexText(s)
		return nil
	}
	if b[0] == '{' {
		var obj struct {
			Text flexText `json:"text"`
		}
		if err := json.Unmarshal(b, &obj); err != nil {
			return nil
		}
		*f = obj.Text
	}
	return nil
}

func (f flexText) String() string { return strings.TrimSpace(string(f)) }

type additionalDesc struct {
	Text    flexText `json:"text"`
	JumpURL string   `json:"jump_url"`
}

func (d *additionalDesc) UnmarshalJSON(b []byte) error {
	b = bytesTrim(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		return d.Text.UnmarshalJSON(b)
	}
	type plain additionalDesc
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return nil
	}
	*d = additionalDesc(p)
	return nil
}

type additionalReserve struct {
	Title   flexText       `json:"title"`
	Desc1   additionalDesc `json:"desc1"`
	Desc2   additionalDesc `json:"desc2"`
	Desc3   additionalDesc `json:"desc3"`
	JumpURL string         `json:"jump_url"`
	Button  *struct {
		Status  int `json:"status"`
		Uncheck *struct {
			Text    flexText `json:"text"`
			Disable int      `json:"disable"`
		} `json:"uncheck"`
	} `json:"button"`
	State flexInt64 `json:"state"`
	Stype flexInt64 `json:"stype"`
}

type additionalVote struct {
	Desc    flexText  `json:"desc"`
	JoinNum flexInt64 `json:"join_num"`
	VoteID  flexInt64 `json:"vote_id"`
	Title   flexText  `json:"title"`
	Options []struct {
		Desc flexText `json:"desc"`
		Text flexText `json:"text"`
	} `json:"options"`
	Choices []struct {
		Desc flexText `json:"desc"`
	} `json:"choice"`
}

type additionalCommon struct {
	Title    flexText       `json:"title"`
	HeadText flexText       `json:"head_text"`
	Desc1    additionalDesc `json:"desc1"`
	Desc2    additionalDesc `json:"desc2"`
	JumpURL  string         `json:"jump_url"`
	Button   *struct {
		JumpURL string   `json:"jump_url"`
		Text    flexText `json:"text"`
	} `json:"button"`
}

type additionalUGC struct {
	Title      flexText `json:"title"`
	HeadText   flexText `json:"head_text"`
	DescSecond flexText `json:"desc_second"`
	Duration   flexText `json:"duration"`
	JumpURL    string   `json:"jump_url"`
}

type additionalGoods struct {
	HeadText flexText `json:"head_text"`
	JumpURL  string   `json:"jump_url"`
	Items    []struct {
		Name    flexText `json:"name"`
		Brief   flexText `json:"brief"`
		Price   flexText `json:"price"`
		JumpURL string   `json:"jump_url"`
	} `json:"items"`
}

type additionalMatchSide struct {
	Name flexText `json:"name"`
}

type additionalMatch struct {
	HeadText flexText `json:"head_text"`
	JumpURL  string   `json:"jump_url"`
	Match    *struct {
		Title    flexText             `json:"title"`
		SubTitle flexText             `json:"sub_title"`
		Status   flexText             `json:"status"`
		JumpURL  string               `json:"jump_url"`
		Home     *additionalMatchSide `json:"home"`
		Away     *additionalMatchSide `json:"away"`
	} `json:"match_info"`
	Title  flexText `json:"title"`
	Status flexText `json:"status"`
}

type additionalLottery struct {
	Title    flexText       `json:"title"`
	HeadText flexText       `json:"head_text"`
	Desc     additionalDesc `json:"desc"`
	Desc1    additionalDesc `json:"desc1"`
	JumpURL  string         `json:"jump_url"`
	Hint     *struct {
		Title flexText `json:"title"`
		Text  flexText `json:"text"`
	} `json:"hint"`
}

// rawAdditional 对应 feed 的 modules.module_dynamic.additional，
// 以及 opus/detail 中 MODULE_TYPE_ADDITIONAL 的 module_additional。
type rawAdditional struct {
	Type          string             `json:"type"`
	Reserve       *additionalReserve `json:"reserve"`
	Vote          *additionalVote    `json:"vote"`
	Common        *additionalCommon  `json:"common"`
	UGC           *additionalUGC     `json:"ugc"`
	Goods         *additionalGoods   `json:"goods"`
	Match         *additionalMatch   `json:"match"`
	Lottery       *additionalLottery `json:"lottery"`
	UpowerLottery *additionalLottery `json:"upower_lottery"`
}

func pushLine(lines []string, s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return lines
	}
	for _, prev := range lines {
		if prev == s {
			return lines
		}
	}
	return append(lines, s)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// summarizeAdditional 把 B 站 additional 原始结构转成紧凑摘要；无法识别或为空时返回 nil。
func summarizeAdditional(raw *rawAdditional) *additionalInfo {
	if raw == nil || strings.TrimSpace(raw.Type) == "" {
		return nil
	}
	info := &additionalInfo{Type: strings.TrimSpace(raw.Type)}
	var ok bool
	switch info.Type {
	case "ADDITIONAL_TYPE_RESERVE":
		ok = fillReserveAdditional(info, raw)
	case "ADDITIONAL_TYPE_VOTE":
		ok = fillVoteAdditional(info, raw)
	case "ADDITIONAL_TYPE_UGC":
		ok = fillUGCAdditional(info, raw)
	case "ADDITIONAL_TYPE_GOODS":
		ok = fillGoodsAdditional(info, raw)
	case "ADDITIONAL_TYPE_MATCH":
		ok = fillMatchAdditional(info, raw)
	case "ADDITIONAL_TYPE_LOTTERY", "ADDITIONAL_TYPE_UPOWER_LOTTERY":
		ok = fillLotteryAdditional(info, raw)
	default:
		if raw.Common == nil && raw.Reserve != nil {
			cp := *raw
			cp.Type = "ADDITIONAL_TYPE_RESERVE"
			return summarizeAdditional(&cp)
		}
		ok = fillCommonAdditional(info, raw)
	}
	if !ok || (info.Title == "" && len(info.Lines) == 0) {
		return nil
	}
	info.Jump = httpsURL(strings.TrimSpace(info.Jump))
	return info
}

func fillReserveAdditional(info *additionalInfo, raw *rawAdditional) bool {
	r := raw.Reserve
	if r == nil {
		return false
	}
	info.Title = r.Title.String()
	info.Lines = pushLine(info.Lines, r.Desc1.Text.String())
	info.Lines = pushLine(info.Lines, r.Desc2.Text.String())
	info.Lines = pushLine(info.Lines, r.Desc3.Text.String())
	if r.Button != nil && r.Button.Uncheck != nil && r.Button.Uncheck.Disable == 1 {
		info.Lines = pushLine(info.Lines, r.Button.Uncheck.Text.String())
	}
	info.Jump = firstNonEmpty(r.JumpURL, r.Desc1.JumpURL)
	return true
}

func fillVoteAdditional(info *additionalInfo, raw *rawAdditional) bool {
	v := raw.Vote
	if v == nil {
		return false
	}
	info.Title = firstNonEmpty(v.Desc.String(), v.Title.String())
	if v.JoinNum > 0 {
		info.Lines = pushLine(info.Lines, strconv.FormatInt(int64(v.JoinNum), 10)+"人参与")
	}
	var opts []string
	for _, o := range v.Options {
		if s := firstNonEmpty(o.Desc.String(), o.Text.String()); s != "" {
			opts = append(opts, s)
		}
	}
	for _, o := range v.Choices {
		if s := o.Desc.String(); s != "" {
			opts = append(opts, s)
		}
	}
	if len(opts) > 4 {
		opts = append(opts[:4], "…")
	}
	if len(opts) > 0 {
		info.Lines = pushLine(info.Lines, "选项："+strings.Join(opts, " / "))
	}
	return true
}

func fillUGCAdditional(info *additionalInfo, raw *rawAdditional) bool {
	u := raw.UGC
	if u == nil {
		return false
	}
	info.Title = u.Title.String()
	info.Lines = pushLine(info.Lines, u.DescSecond.String())
	if d := u.Duration.String(); d != "" {
		info.Lines = pushLine(info.Lines, "时长 "+d)
	}
	info.Jump = u.JumpURL
	return true
}

func fillGoodsAdditional(info *additionalInfo, raw *rawAdditional) bool {
	g := raw.Goods
	if g == nil {
		return false
	}
	info.Title = g.HeadText.String()
	shown := 0
	for _, it := range g.Items {
		if shown >= 3 {
			info.Lines = pushLine(info.Lines, fmt.Sprintf("等共 %d 件商品", len(g.Items)))
			break
		}
		name := firstNonEmpty(it.Name.String(), it.Brief.String())
		if name == "" {
			continue
		}
		if price := it.Price.String(); price != "" {
			if !strings.HasPrefix(price, "¥") && !strings.HasPrefix(price, "￥") {
				price = "¥" + price
			}
			name += " " + price
		}
		info.Lines = pushLine(info.Lines, name)
		shown++
		if info.Jump == "" {
			info.Jump = it.JumpURL
		}
	}
	if g.JumpURL != "" {
		info.Jump = g.JumpURL
	}
	return true
}

func fillMatchAdditional(info *additionalInfo, raw *rawAdditional) bool {
	m := raw.Match
	if m == nil {
		return false
	}
	info.Title = m.HeadText.String()
	info.Jump = m.JumpURL
	if mi := m.Match; mi != nil {
		if info.Title == "" {
			info.Title = mi.Title.String()
		} else {
			info.Lines = pushLine(info.Lines, mi.Title.String())
		}
		if mi.Home != nil && mi.Away != nil {
			home, away := mi.Home.Name.String(), mi.Away.Name.String()
			if home != "" && away != "" {
				info.Lines = pushLine(info.Lines, home+" vs "+away)
			}
		}
		info.Lines = pushLine(info.Lines, mi.SubTitle.String())
		info.Lines = pushLine(info.Lines, mi.Status.String())
		if info.Jump == "" {
			info.Jump = mi.JumpURL
		}
	}
	info.Lines = pushLine(info.Lines, m.Title.String())
	info.Lines = pushLine(info.Lines, m.Status.String())
	return true
}

func fillLotteryAdditional(info *additionalInfo, raw *rawAdditional) bool {
	l := raw.Lottery
	if info.Type == "ADDITIONAL_TYPE_UPOWER_LOTTERY" && raw.UpowerLottery != nil {
		l = raw.UpowerLottery
	}
	if l == nil {
		l = raw.UpowerLottery
	}
	if l == nil {
		return fillCommonAdditional(info, raw)
	}
	info.Title = firstNonEmpty(l.Title.String(), l.HeadText.String())
	info.Lines = pushLine(info.Lines, l.Desc.Text.String())
	info.Lines = pushLine(info.Lines, l.Desc1.Text.String())
	if l.Hint != nil {
		info.Lines = pushLine(info.Lines, firstNonEmpty(l.Hint.Text.String(), l.Hint.Title.String()))
	}
	info.Jump = l.JumpURL
	return true
}

func fillCommonAdditional(info *additionalInfo, raw *rawAdditional) bool {
	c := raw.Common
	if c == nil {
		return false
	}
	info.Title = firstNonEmpty(c.Title.String(), c.HeadText.String())
	if head := c.HeadText.String(); head != "" && head != info.Title {
		info.Lines = pushLine(info.Lines, head)
	}
	info.Lines = pushLine(info.Lines, c.Desc1.Text.String())
	info.Lines = pushLine(info.Lines, c.Desc2.Text.String())
	info.Jump = c.JumpURL
	if info.Jump == "" && c.Button != nil {
		info.Jump = c.Button.JumpURL
	}
	return true
}

func encodeAdditional(info *additionalInfo) string {
	if info == nil {
		return ""
	}
	b, err := json.Marshal(info)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeAdditional(s string) *additionalInfo {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var info additionalInfo
	if json.Unmarshal([]byte(s), &info) != nil || info.Type == "" {
		return nil
	}
	return &info
}

func additionalLabel(kind string) string {
	switch kind {
	case "ADDITIONAL_TYPE_RESERVE":
		return "📅 **预约**"
	case "ADDITIONAL_TYPE_VOTE":
		return "📊 **投票**"
	case "ADDITIONAL_TYPE_LOTTERY":
		return "🎁 **互动抽奖**"
	case "ADDITIONAL_TYPE_UPOWER_LOTTERY":
		return "⚡ **充电抽奖**"
	case "ADDITIONAL_TYPE_GOODS":
		return "🛍️ **相关商品**"
	case "ADDITIONAL_TYPE_UGC":
		return "🎬 **相关视频**"
	case "ADDITIONAL_TYPE_MATCH":
		return "🏆 **赛事**"
	case "ADDITIONAL_TYPE_COMMON":
		return "🔗 **相关卡片**"
	}
	return "🔗 **附加卡片**"
}

// renderAdditional 生成附加卡片的紧凑子块；没有附加卡片时返回空串。
func renderAdditional(p post) string {
	info := decodeAdditional(p.Additional)
	if info == nil {
		return ""
	}
	head := additionalLabel(info.Type)
	if info.Title != "" {
		head += " · " + escapeLark(info.Title)
	}
	jump := strings.TrimSpace(info.Jump)
	if jump != "" && jump != p.Link() && (strings.HasPrefix(jump, "https://") || strings.HasPrefix(jump, "http://")) {
		head += " [查看](" + jump + ")"
	}
	lines := []string{head}
	for _, line := range info.Lines {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, escapeLark(line))
		}
	}
	return strings.Join(lines, "\n")
}

// withAdditional 在卡片正文下方追加附加卡片子块。
func withAdditional(body string, p post) string {
	block := renderAdditional(p)
	if block == "" {
		return body
	}
	if strings.TrimSpace(body) == "" {
		return block
	}
	return body + "\n\n" + block
}

// detailLinkCard 是 opus/detail 正文段落里的链接卡片（para_type 6），
// 呆咪的直播预约在详情接口中就以 LINK_CARD_TYPE_RESERVE 出现在这里。
type detailLinkCard struct {
	Card *struct {
		Type    string             `json:"type"`
		Reserve *additionalReserve `json:"reserve"`
		Vote    *additionalVote    `json:"vote"`
		Common  *additionalCommon  `json:"common"`
		UGC     *additionalUGC     `json:"ugc"`
		Goods   *additionalGoods   `json:"goods"`
		Match   *additionalMatch   `json:"match"`
		Lottery *additionalLottery `json:"lottery"`
	} `json:"card"`
}

func summarizeLinkCard(lc *detailLinkCard) *additionalInfo {
	if lc == nil || lc.Card == nil {
		return nil
	}
	c := lc.Card
	kind := strings.TrimPrefix(strings.TrimSpace(c.Type), "LINK_CARD_TYPE_")
	if kind == "" {
		return nil
	}
	return summarizeAdditional(&rawAdditional{
		Type:    "ADDITIONAL_TYPE_" + kind,
		Reserve: c.Reserve,
		Vote:    c.Vote,
		Common:  c.Common,
		UGC:     c.UGC,
		Goods:   c.Goods,
		Match:   c.Match,
		Lottery: c.Lottery,
	})
}
