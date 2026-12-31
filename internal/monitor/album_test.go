package monitor

import (
	"fmt"
	"testing"
)

func albumKeys(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("img_%d", i+1)
	}
	return keys
}

func TestImageAlbumLayoutByCount(t *testing.T) {
	cases := []struct {
		n    int
		mode string
	}{
		{2, "bisect"},
		{3, "trisect"},
		{4, "bisect"},
		{5, "trisect"},
		{6, "trisect"},
		{7, "trisect"},
		{8, "trisect"},
		{9, "trisect"},
	}
	one := imageElements(albumKeys(1), true)
	if len(one) != 1 {
		t.Fatalf("single image elements %d", len(one))
	}
	img := one[0].(map[string]any)
	if img["tag"] != "img" || img["scale_type"] != "crop_center" || img["size"] != "large" || img["preview"] != true || img["mode"] != nil {
		t.Fatalf("single dynamic image changed %+v", img)
	}
	for _, tc := range cases {
		got := imageElements(albumKeys(tc.n), true)
		if len(got) != 1 {
			t.Fatalf("%d images: elements %d", tc.n, len(got))
		}
		m := got[0].(map[string]any)
		if m["tag"] != "img_combination" || m["combination_mode"] != tc.mode || m["corner_radius"] != "8px" {
			t.Fatalf("%d images: %+v", tc.n, m)
		}
		list := m["img_list"].([]any)
		if len(list) != tc.n {
			t.Fatalf("%d images: list %d", tc.n, len(list))
		}
		for i, item := range list {
			if item.(map[string]any)["img_key"] != fmt.Sprintf("img_%d", i+1) {
				t.Fatalf("%d images: order %+v", tc.n, list)
			}
		}
	}
	// 超过单块上限 9 张时拆块，且剩余 1 张退回单张方图缩略图，避免图片被飞书丢弃。
	split := imageElements(albumKeys(10), true)
	if len(split) != 2 || split[0].(map[string]any)["combination_mode"] != "trisect" || len(split[0].(map[string]any)["img_list"].([]any)) != 9 {
		t.Fatalf("split %+v", split)
	}
	last := split[1].(map[string]any)
	if last["tag"] != "img" || last["img_key"] != "img_10" || last["size"] != "large" {
		t.Fatalf("split tail %+v", last)
	}
}

func TestVideoCoversStayFitHorizontal(t *testing.T) {
	for _, n := range []int{1, 2, 5} {
		got := imageElements(albumKeys(n), false)
		if len(got) != n {
			t.Fatalf("%d covers: elements %d", n, len(got))
		}
		for _, el := range got {
			m := el.(map[string]any)
			if m["tag"] != "img" || m["mode"] != "fit_horizontal" || m["preview"] != true || m["scale_type"] != nil || m["size"] != nil {
				t.Fatalf("%d covers: %+v", n, m)
			}
		}
	}
	if got := imageElements(nil, true); len(got) != 0 {
		t.Fatalf("no images %+v", got)
	}
}

func TestCardPayloadMultiImageAlbum(t *testing.T) {
	keys := albumKeys(5)
	payload := cardPayload(card{Title: "📢 呆咪 发布了新动态", Body: "正文", Template: "green", CompactImages: true, Link: "https://www.bilibili.com/opus/1"}, keys)
	elements := payload["card"].(map[string]any)["elements"].([]any)
	if elements[1].(map[string]any)["tag"] != "img_combination" || elements[1].(map[string]any)["combination_mode"] != "trisect" {
		t.Fatalf("album position %+v", elements)
	}
	if _, ok := payload["card"].(map[string]any)["schema"]; ok {
		t.Fatalf("card should stay JSON 1.0")
	}
}
