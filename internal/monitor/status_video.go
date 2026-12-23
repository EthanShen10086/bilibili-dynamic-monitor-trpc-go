package monitor

// enrichPostFromStore fills video duration from SQLite when the live list item is missing them.
func enrichPostFromStore(st *store, p post) post {
	if p.ID == "" || st == nil {
		return p
	}
	known, ok, err := st.Get(p.ID)
	if err != nil || !ok {
		return p
	}
	if known.Video {
		p.Video = true
	}
	if p.Duration == 0 && known.Duration > 0 {
		p.Duration = known.Duration
	}
	if p.DurationText == "" && known.DurationText != "" {
		p.DurationText = known.DurationText
	}
	return p
}

// applyLastVideoStatus sets last_video and last_duration from the stored dynamic for last_opus.
func applyLastVideoStatus(st *store, s *Status) {
	if st == nil || s == nil || s.LastOpus == "" {
		return
	}
	known, ok, err := st.Get(s.LastOpus)
	if err != nil || !ok {
		return
	}
	label := videoDurationLabel(known.post)
	if !known.Video && label == "" {
		return
	}
	s.LastVideo = known.Video || label != ""
	if label != "" {
		s.LastDuration = label
	}
}
