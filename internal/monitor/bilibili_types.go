package monitor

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
