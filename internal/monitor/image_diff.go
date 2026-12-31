package monitor

import (
	"fmt"
	"slices"
	"strings"
)

type imageGroup struct {
	Label    string
	URLs     []string
	Optional bool
}

type renderedImageGroup struct {
	Label  string
	Images []cardImage
}

type imageDiff struct {
	PrevCount int
	CurrCount int
	Added     []string
	Removed   []string
	KeptCount int
	Reordered bool
}

func (d imageDiff) Changed() bool {
	return len(d.Added) > 0 || len(d.Removed) > 0 || d.Reordered
}

func diffImages(prev, curr []string) imageDiff {
	prev = uniqueImages(prev)
	curr = uniqueImages(curr)
	prevSet := make(map[string]struct{}, len(prev))
	for _, u := range prev {
		prevSet[u] = struct{}{}
	}
	currSet := make(map[string]struct{}, len(curr))
	for _, u := range curr {
		currSet[u] = struct{}{}
	}
	var added, removed []string
	kept := 0
	for _, u := range curr {
		if _, ok := prevSet[u]; ok {
			kept++
		} else {
			added = append(added, u)
		}
	}
	for _, u := range prev {
		if _, ok := currSet[u]; !ok {
			removed = append(removed, u)
		}
	}
	reordered := len(added) == 0 && len(removed) == 0 && !slices.Equal(prev, curr)
	return imageDiff{
		PrevCount: len(prev),
		CurrCount: len(curr),
		Added:     added,
		Removed:   removed,
		KeptCount: kept,
		Reordered: reordered,
	}
}

func (d imageDiff) Summary() string {
	if !d.Changed() {
		return ""
	}
	var detail string
	switch {
	case d.Reordered:
		detail = "调整顺序"
	case len(d.Added) > 0 && len(d.Removed) == 0:
		detail = fmt.Sprintf("新增 %d 张", len(d.Added))
	case len(d.Removed) > 0 && len(d.Added) == 0:
		detail = fmt.Sprintf("删除 %d 张", len(d.Removed))
	case len(d.Added) == len(d.Removed):
		detail = fmt.Sprintf("替换 %d 张", len(d.Added))
	default:
		detail = fmt.Sprintf("新增 %d 张，删除 %d 张", len(d.Added), len(d.Removed))
	}
	if !d.Reordered && d.KeptCount > 0 {
		detail += fmt.Sprintf("，保留 %d 张未变", d.KeptCount)
	}
	return fmt.Sprintf("📷 配图变化：%d 张 → %d 张（%s）", d.PrevCount, d.CurrCount, detail)
}

func applyEditImageDiff(c *card, current, previous post, diff imageDiff) {
	summary := diff.Summary()
	if summary == "" {
		return
	}
	block := summary
	if strings.TrimSpace(previous.Text) == strings.TrimSpace(current.Text) {
		block = "（正文未改动，仅配图变更）\n" + summary
	}
	body := strings.TrimRight(c.Body, "\n")
	if strings.TrimSpace(body) == "" {
		c.Body = block
	} else {
		c.Body = body + "\n\n" + block
	}
	c.Images = nil
	if len(diff.Added) > 0 || len(diff.Removed) > 0 {
		if len(diff.Added) > 0 {
			c.ImageGroups = append(c.ImageGroups, imageGroup{
				Label: fmt.Sprintf("<font color='green'>**➕ 新增配图（%d 张）**</font>", len(diff.Added)),
				URLs:  diff.Added,
			})
		}
		if len(diff.Removed) > 0 {
			c.ImageGroups = append(c.ImageGroups, imageGroup{
				Label:    fmt.Sprintf("<font color='red'>**➖ 删除配图（%d 张）**</font>", len(diff.Removed)),
				URLs:     diff.Removed,
				Optional: true,
			})
		}
		return
	}
	if diff.Reordered {
		curr := uniqueImages(current.Images)
		c.ImageGroups = append(c.ImageGroups, imageGroup{
			Label: fmt.Sprintf("🔀 **调整后配图顺序（%d 张）**", len(curr)),
			URLs:  curr,
		})
	}
}
