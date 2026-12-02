package stickercollection

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func writeTempPNG(t *testing.T, dir, name string, w, h int, c color.RGBA) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A})
		}
	}
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create %s: %v", p, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", p, err)
	}
	return p
}

func writeTempJPEG(t *testing.T, dir, name string, w, h int, c color.RGBA) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create %s: %v", p, err)
	}
	defer f.Close()
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode %s: %v", p, err)
	}
	return p
}

func expectedDimensions(cols, rows int) (int, int) {
	w := 2*gridOuterPad + cols*gridCellSize + (cols-1)*gridGutter
	h := gridHeaderHeight + 2*gridOuterPad + rows*gridCellSize + (rows-1)*gridGutter
	return w, h
}

func TestRenderCatalogGrid_EmptyReturnsError(t *testing.T) {
	_, err := RenderCatalogGrid(nil, GridOptions{})
	if !errors.Is(err, ErrEmptyCatalogGrid) {
		t.Fatalf("expected ErrEmptyCatalogGrid, got %v", err)
	}

	_, err = RenderCatalogGrid([]GridItem{}, GridOptions{Title: "Empty"})
	if !errors.Is(err, ErrEmptyCatalogGrid) {
		t.Fatalf("expected ErrEmptyCatalogGrid for empty slice, got %v", err)
	}
}

func TestRenderCatalogGrid_RowCompactionAndDimensions(t *testing.T) {
	dir := t.TempDir()
	pngThumb := writeTempPNG(t, dir, "s1.png", 128, 128, color.RGBA{R: 0xEF, G: 0x44, B: 0x44, A: 0xFF})
	jpgThumb := writeTempJPEG(t, dir, "s2.jpg", 320, 180, color.RGBA{R: 0x10, G: 0xB9, B: 0x81, A: 0xFF})

	cases := []struct {
		name     string
		count    int
		wantRows int
	}{
		{name: "1 item (1 row)", count: 1, wantRows: 1},
		{name: "5 items (2 rows)", count: 5, wantRows: 2},
		{name: "12 items (3 rows)", count: 12, wantRows: 3},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]GridItem, tc.count)
			for i := range items {
				thumb := pngThumb
				if i%2 == 1 {
					thumb = jpgThumb
				}
				items[i] = GridItem{
					ID:        int64(i + 1),
					ThumbPath: thumb,
				}
			}

			data, err := RenderCatalogGrid(items, GridOptions{
				Title:    "STICKER POPULER (HAL 1/3)",
				Subtitle: "Kirim /sget <id> untuk ambil sticker",
			})
			if err != nil {
				t.Fatalf("RenderCatalogGrid failed: %v", err)
			}

			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("decode output PNG: %v", err)
			}

			wantW, wantH := expectedDimensions(defaultGridCols, tc.wantRows)
			if gotW, gotH := img.Bounds().Dx(), img.Bounds().Dy(); gotW != wantW || gotH != wantH {
				t.Fatalf("got dimensions %dx%d, want %dx%d", gotW, gotH, wantW, wantH)
			}
		})
	}
}

func TestRenderCatalogGrid_CapsItemsToGridCapacity(t *testing.T) {
	dir := t.TempDir()
	thumb := writeTempPNG(t, dir, "s.png", 100, 100, color.RGBA{R: 0x3B, G: 0x82, B: 0xF6, A: 0xFF})

	items := make([]GridItem, 20)
	for i := range items {
		items[i] = GridItem{ID: int64(i + 100), ThumbPath: thumb}
	}

	data, err := RenderCatalogGrid(items, GridOptions{
		Columns: 4,
		Rows:    3,
	})
	if err != nil {
		t.Fatalf("RenderCatalogGrid failed: %v", err)
	}

	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode output PNG: %v", err)
	}

	wantW, wantH := expectedDimensions(4, 3)
	if gotW, gotH := img.Bounds().Dx(), img.Bounds().Dy(); gotW != wantW || gotH != wantH {
		t.Fatalf("got dimensions %dx%d, want %dx%d", gotW, gotH, wantW, wantH)
	}
}

func TestRenderCatalogGrid_BadgesDifferFromStaticTile(t *testing.T) {
	dir := t.TempDir()
	thumb := writeTempPNG(t, dir, "s.png", 120, 120, color.RGBA{R: 0xE2, G: 0xE8, B: 0xF0, A: 0xFF})

	renderOne := func(anim, audio bool) []byte {
		data, err := RenderCatalogGrid([]GridItem{
			{
				ID:         42,
				ThumbPath:  thumb,
				IsAnimated: anim,
				HasAudio:   audio,
			},
		}, GridOptions{Columns: 1, Rows: 1, Title: "TEST"})
		if err != nil {
			t.Fatalf("RenderCatalogGrid(anim=%v, audio=%v): %v", anim, audio, err)
		}
		return data
	}

	staticPNG := renderOne(false, false)
	animPNG := renderOne(true, false)
	audioPNG := renderOne(false, true)
	bothPNG := renderOne(true, true)

	if bytes.Equal(staticPNG, animPNG) {
		t.Fatalf("animated tile PNG should differ from static tile PNG")
	}
	if bytes.Equal(staticPNG, audioPNG) {
		t.Fatalf("audio tile PNG should differ from static tile PNG")
	}
	if bytes.Equal(animPNG, audioPNG) {
		t.Fatalf("audio tile PNG should differ from animated tile PNG")
	}
	if !bytes.Equal(audioPNG, bothPNG) {
		t.Fatalf("HasAudio should take precedence over IsAnimated when both are true")
	}
}

func TestRenderCatalogGrid_MissingOrCorruptThumbGracefulFallback(t *testing.T) {
	dir := t.TempDir()
	corruptPath := filepath.Join(dir, "corrupt.png")
	if err := os.WriteFile(corruptPath, []byte("not a valid image"), 0o644); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}

	items := []GridItem{
		{ID: 1, ThumbPath: ""},
		{ID: 2, ThumbPath: filepath.Join(dir, "does-not-exist.png")},
		{ID: 3, ThumbPath: corruptPath, IsAnimated: true},
	}

	data, err := RenderCatalogGrid(items, GridOptions{
		Title:    "FALLBACK TEST",
		Subtitle: "Missing thumbs",
	})
	if err != nil {
		t.Fatalf("expected graceful fallback, got error: %v", err)
	}

	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode output PNG: %v", err)
	}
	wantW, wantH := expectedDimensions(defaultGridCols, 1)
	if gotW, gotH := img.Bounds().Dx(), img.Bounds().Dy(); gotW != wantW || gotH != wantH {
		t.Fatalf("got dimensions %dx%d, want %dx%d", gotW, gotH, wantW, wantH)
	}
}
