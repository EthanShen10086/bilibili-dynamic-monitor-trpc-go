package monitor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func albumKeys(n int) []cardImage {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("img_%d", i+1)
	}
	return plainImages(keys)
}

func sizedImages(sizes ...[2]int) []cardImage {
	out := make([]cardImage, 0, len(sizes))
	for i, s := range sizes {
		out = append(out, cardImage{Key: fmt.Sprintf("img_%d", i+1), Width: s[0], Height: s[1]})
	}
	return out
}

func rowColumns(t *testing.T, el any) []any {
	t.Helper()
	m, ok := el.(map[string]any)
	if !ok || m["tag"] != "column_set" {
		t.Fatalf("expected column_set, got %+v", el)
	}
	if m["flex_mode"] != "none" || m["horizontal_spacing"] != "default" {
		t.Fatalf("row layout %+v", m)
	}
	cols := m["columns"].([]any)
	if len(cols) != 3 {
		t.Fatalf("row should always have 3 columns, got %d", len(cols))
	}
	for _, c := range cols {
		cm := c.(map[string]any)
		if cm["tag"] != "column" || cm["width"] != "weighted" || cm["weight"] != 1 {
			t.Fatalf("column %+v", cm)
		}
	}
	return cols
}

func columnImage(t *testing.T, col any) map[string]any {
	t.Helper()
	els := col.(map[string]any)["elements"].([]any)
	if len(els) != 1 {
		t.Fatalf("column elements %d", len(els))
	}
	img := els[0].(map[string]any)
	if img["tag"] != "img" || img["preview"] != true {
		t.Fatalf("column image %+v", img)
	}
	return img
}

func TestSingleDynamicImageAspect(t *testing.T) {
	for _, im := range []cardImage{{Key: "img_1"}, {Key: "img_1", Width: 1080, Height: 2347}, {Key: "img_1", Width: 800, Height: 800}} {
		got := imageElements([]cardImage{im}, true)
		if len(got) != 1 {
			t.Fatalf("single image elements %d", len(got))
		}
		img := got[0].(map[string]any)
		if img["tag"] != "img" || img["scale_type"] != "crop_center" || img["size"] != "large" || img["preview"] != true || img["mode"] != nil {
			t.Fatalf("single portrait image %+v for %+v", img, im)
		}
	}
	got := imageElements(sizedImages([2]int{1320, 850}), true)
	img := got[0].(map[string]any)
	if len(got) != 1 || img["tag"] != "img" || img["scale_type"] != "fit_horizontal" || img["size"] != nil || img["preview"] != true {
		t.Fatalf("single wide image %+v", got)
	}
}

func TestMultiImageThreeColumnGrid(t *testing.T) {
	for _, n := range []int{2, 3, 4, 5, 6, 7, 8, 9, 10} {
		got := imageElements(albumKeys(n), true)
		wantRows := (n + 2) / 3
		if len(got) != wantRows {
			t.Fatalf("%d images: rows %d want %d", n, len(got), wantRows)
		}
		seen := 0
		for r, el := range got {
			cols := rowColumns(t, el)
			inRow := n - r*3
			if inRow > 3 {
				inRow = 3
			}
			for c, col := range cols {
				els := col.(map[string]any)["elements"].([]any)
				if c >= inRow {
					if len(els) != 0 {
						t.Fatalf("%d images row %d: spacer column %d not empty", n, r, c)
					}
					continue
				}
				img := columnImage(t, col)
				seen++
				if img["img_key"] != fmt.Sprintf("img_%d", seen) {
					t.Fatalf("%d images: order %+v", n, img)
				}
				if img["scale_type"] != "crop_center" || img["size"] != "large" {
					t.Fatalf("%d images: %+v", n, img)
				}
			}
		}
		if seen != n {
			t.Fatalf("%d images: rendered %d", n, seen)
		}
	}
	if got := imageElements(nil, true); len(got) != 0 {
		t.Fatalf("no images %+v", got)
	}
}

func TestTwoWideImagesStayThirdWidthAndUncropped(t *testing.T) {
	// 2026-12-31 13:23 动态「今天应该是最后一天认购个人养老金」的两张真实尺寸：1320x850、1320x996。
	got := imageElements(sizedImages([2]int{1320, 850}, [2]int{1320, 996}), true)
	if len(got) != 1 {
		t.Fatalf("rows %d", len(got))
	}
	cols := rowColumns(t, got[0])
	for i := 0; i < 2; i++ {
		img := columnImage(t, cols[i])
		if img["scale_type"] != "fit_horizontal" || img["size"] != nil {
			t.Fatalf("wide image %d should not be cropped %+v", i, img)
		}
	}
	if els := cols[2].(map[string]any)["elements"].([]any); len(els) != 0 {
		t.Fatalf("third column should be an empty spacer")
	}
}

func TestMixedAspectGrid(t *testing.T) {
	got := imageElements(sizedImages([2]int{1080, 2347}, [2]int{1320, 850}, [2]int{1000, 1000}, [2]int{1600, 900}), true)
	if len(got) != 2 {
		t.Fatalf("rows %d", len(got))
	}
	first := rowColumns(t, got[0])
	if img := columnImage(t, first[0]); img["scale_type"] != "crop_center" || img["size"] != "large" {
		t.Fatalf("portrait %+v", img)
	}
	if img := columnImage(t, first[1]); img["scale_type"] != "fit_horizontal" {
		t.Fatalf("landscape %+v", img)
	}
	if img := columnImage(t, first[2]); img["scale_type"] != "crop_center" {
		t.Fatalf("square %+v", img)
	}
	second := rowColumns(t, got[1])
	if img := columnImage(t, second[0]); img["img_key"] != "img_4" || img["scale_type"] != "fit_horizontal" {
		t.Fatalf("second row %+v", img)
	}
	for _, c := range second[1:] {
		if els := c.(map[string]any)["elements"].([]any); len(els) != 0 {
			t.Fatalf("spacer not empty")
		}
	}
}

func repeatSize(n int, s [2]int) [][2]int {
	out := make([][2]int, n)
	for i := range out {
		out[i] = s
	}
	return out
}

func TestVideoCoversStayFitHorizontal(t *testing.T) {
	for _, n := range []int{1, 2, 5} {
		got := imageElements(sizedImages(repeatSize(n, [2]int{1920, 1080})...), false)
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
}

func TestCardPayloadMultiImageGrid(t *testing.T) {
	payload := cardPayload(card{Title: "test", Body: "body", Template: "green", CompactImages: true, Link: "https://www.bilibili.com/opus/1"}, albumKeys(5))
	elements := payload["card"].(map[string]any)["elements"].([]any)
	if elements[1].(map[string]any)["tag"] != "column_set" || elements[2].(map[string]any)["tag"] != "column_set" {
		t.Fatalf("grid position %+v", elements)
	}
	if _, ok := payload["card"].(map[string]any)["schema"]; ok {
		t.Fatalf("card should stay JSON 1.0")
	}
	raw, _ := json.Marshal(payload)
	if bytes.Contains(raw, []byte("img_combination")) {
		t.Fatalf("img_combination should no longer be used: %s", raw)
	}
}

func TestImageSizeReadsDimensions(t *testing.T) {
	mk := func(w, h int) image.Image {
		im := image.NewRGBA(image.Rect(0, 0, w, h))
		im.Set(0, 0, color.White)
		return im
	}
	var jb, pb bytes.Buffer
	if err := jpeg.Encode(&jb, mk(1320, 850), nil); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&pb, mk(1080, 2347)); err != nil {
		t.Fatal(err)
	}
	if w, h := imageSize(jb.Bytes()); w != 1320 || h != 850 {
		t.Fatalf("jpeg %dx%d", w, h)
	}
	if w, h := imageSize(pb.Bytes()); w != 1080 || h != 2347 {
		t.Fatalf("png %dx%d", w, h)
	}
	webp := make([]byte, 30)
	copy(webp, "RIFF")
	copy(webp[8:], "WEBPVP8X")
	w, h := 1319, 995
	webp[24], webp[25], webp[26] = byte(w), byte(w>>8), byte(w>>16)
	webp[27], webp[28], webp[29] = byte(h), byte(h>>8), byte(h>>16)
	if gw, gh := imageSize(webp); gw != 1320 || gh != 996 {
		t.Fatalf("webp %dx%d", gw, gh)
	}
	if w, h := imageSize([]byte{0x89, 0x50, 0x4e, 0x47}); w != 0 || h != 0 {
		t.Fatalf("invalid %dx%d", w, h)
	}
}
