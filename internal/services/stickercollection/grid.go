package stickercollection

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
)

// ErrEmptyCatalogGrid is returned when RenderCatalogGrid is called with no items.
var ErrEmptyCatalogGrid = errors.New("stickercollection: empty catalog grid")

// GridItem represents a single sticker entry to render into a catalog grid cell.
type GridItem struct {
	ID         int64
	ThumbPath  string
	IsAnimated bool
	HasAudio   bool
}

// GridOptions configures the catalog grid layout and header labels.
type GridOptions struct {
	Title    string // e.g. "STICKER POPULER (HAL 1/3)"
	Subtitle string // e.g. "Kirim /sget <id> untuk ambil sticker"
	Columns  int    // defaults to 4 if <= 0
	Rows     int    // defaults to 3 if <= 0
}

const (
	defaultGridCols = 4
	defaultGridRows = 3

	gridOuterPad     = 24
	gridGutter       = 16
	gridCellSize     = 240
	gridCellInnerPad = 12
	gridHeaderHeight = 72
	gridCheckSize    = 16

	glyphW = 5
	glyphH = 7
)

var (
	colCanvasBg     = color.RGBA{R: 0x12, G: 0x16, B: 0x1F, A: 0xFF}
	colHeaderBg     = color.RGBA{R: 0x16, G: 0x1B, B: 0x26, A: 0xFF}
	colHeaderBorder = color.RGBA{R: 0x26, G: 0x2E, B: 0x40, A: 0xFF}
	colTitleText    = color.RGBA{R: 0xF8, G: 0xFA, B: 0xFC, A: 0xFF}
	colSubtitleText = color.RGBA{R: 0x94, G: 0xA3, B: 0xB8, A: 0xFF}

	colTileBg     = color.RGBA{R: 0x1E, G: 0x24, B: 0x33, A: 0xFF}
	colTileBorder = color.RGBA{R: 0x2D, G: 0x36, B: 0x4C, A: 0xFF}
	colCheckLight = color.RGBA{R: 0x29, G: 0x31, B: 0x45, A: 0xFF}
	colCheckDark  = color.RGBA{R: 0x23, G: 0x2A, B: 0x3B, A: 0xFF}

	colPlaceholderText = color.RGBA{R: 0x64, G: 0x74, B: 0x8B, A: 0xFF}

	colIDBadgeBg     = color.RGBA{R: 0x0B, G: 0x0F, B: 0x17, A: 0xFF}
	colIDBadgeBorder = color.RGBA{R: 0x33, G: 0x41, B: 0x55, A: 0xFF}
	colIDBadgeText   = color.RGBA{R: 0xFA, G: 0xCC, B: 0x15, A: 0xFF}

	colAudioBadgeBg = color.RGBA{R: 0x25, G: 0x63, B: 0xEB, A: 0xFF}
	colAnimBadgeBg  = color.RGBA{R: 0x7C, G: 0x3A, B: 0xED, A: 0xFF}
	colBadgeWhite   = color.RGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
)

// RenderCatalogGrid renders up to Columns*Rows sticker thumbnails into a single
// crisp PNG image with permanent #ID badges and optional GIF / SND badges.
func RenderCatalogGrid(items []GridItem, opts GridOptions) ([]byte, error) {
	if len(items) == 0 {
		return nil, ErrEmptyCatalogGrid
	}

	cols := opts.Columns
	if cols <= 0 {
		cols = defaultGridCols
	}
	rows := opts.Rows
	if rows <= 0 {
		rows = defaultGridRows
	}

	maxItems := cols * rows
	if len(items) > maxItems {
		items = items[:maxItems]
	}

	rowsNeeded := (len(items) + cols - 1) / cols
	if rowsNeeded < 1 {
		rowsNeeded = 1
	}

	width := 2*gridOuterPad + cols*gridCellSize + (cols-1)*gridGutter
	height := gridHeaderHeight + 2*gridOuterPad + rowsNeeded*gridCellSize + (rowsNeeded-1)*gridGutter

	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	fillRect(canvas, canvas.Bounds(), colCanvasBg)

	drawHeader(canvas, width, opts.Title, opts.Subtitle)

	for i, item := range items {
		r := i / cols
		c := i % cols
		cellX := gridOuterPad + c*(gridCellSize+gridGutter)
		cellY := gridHeaderHeight + gridOuterPad + r*(gridCellSize+gridGutter)
		drawCell(canvas, cellX, cellY, item)
	}

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, canvas); err != nil {
		return nil, fmt.Errorf("encode catalog grid png: %w", err)
	}
	return buf.Bytes(), nil
}

func drawHeader(dst *image.RGBA, width int, title, subtitle string) {
	fillRect(dst, image.Rect(0, 0, width, gridHeaderHeight-1), colHeaderBg)
	fillRect(dst, image.Rect(0, gridHeaderHeight-1, width, gridHeaderHeight), colHeaderBorder)

	maxTextW := width - 2*gridOuterPad
	if title != "" && subtitle != "" {
		drawTextClipped(dst, gridOuterPad, 14, title, 3, colTitleText, maxTextW)
		drawTextClipped(dst, gridOuterPad, 44, subtitle, 2, colSubtitleText, maxTextW)
		return
	}
	if title != "" {
		// Center vertically in header when no subtitle is provided.
		y := (gridHeaderHeight - glyphH*3) / 2
		drawTextClipped(dst, gridOuterPad, y, title, 3, colTitleText, maxTextW)
		return
	}
	if subtitle != "" {
		y := (gridHeaderHeight - glyphH*2) / 2
		drawTextClipped(dst, gridOuterPad, y, subtitle, 2, colSubtitleText, maxTextW)
	}
}

func drawCell(dst *image.RGBA, cellX, cellY int, item GridItem) {
	cellRect := image.Rect(cellX, cellY, cellX+gridCellSize, cellY+gridCellSize)
	fillRect(dst, cellRect, colTileBg)
	drawRectBorder(dst, cellRect, colTileBorder)

	innerRect := image.Rect(
		cellX+1,
		cellY+1,
		cellX+gridCellSize-1,
		cellY+gridCellSize-1,
	)
	drawCheckerboard(dst, innerRect, gridCheckSize, colCheckLight, colCheckDark)

	thumbBox := image.Rect(
		cellX+gridCellInnerPad,
		cellY+gridCellInnerPad,
		cellX+gridCellSize-gridCellInnerPad,
		cellY+gridCellSize-gridCellInnerPad,
	)
	if img, ok := decodeThumb(item.ThumbPath); ok {
		drawScaledFit(dst, thumbBox, img)
	} else {
		drawPlaceholder(dst, thumbBox)
	}

	drawIDBadge(dst, cellX+8, cellY+8, item.ID)

	if item.HasAudio {
		drawStatusBadge(dst, cellX+gridCellSize-8, cellY+8, "SND", colAudioBadgeBg)
	} else if item.IsAnimated {
		drawStatusBadge(dst, cellX+gridCellSize-8, cellY+8, "GIF", colAnimBadgeBg)
	}
}

func decodeThumb(path string) (image.Image, bool) {
	if path == "" {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil || img == nil {
		return nil, false
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil, false
	}
	return img, true
}

func drawPlaceholder(dst *image.RGBA, box image.Rectangle) {
	const scale = 6
	w, h := measureText("?", scale)
	x := box.Min.X + (box.Dx()-w)/2
	y := box.Min.Y + (box.Dy()-h)/2
	drawText(dst, x, y, "?", scale, colPlaceholderText)
}

func drawIDBadge(dst *image.RGBA, x, y int, id int64) {
	const scale = 3
	const padX = 8
	const padY = 5

	label := fmt.Sprintf("#%d", id)
	tw, th := measureText(label, scale)
	rect := image.Rect(x, y, x+tw+2*padX, y+th+2*padY)
	fillRect(dst, rect, colIDBadgeBg)
	drawRectBorder(dst, rect, colIDBadgeBorder)
	drawText(dst, x+padX, y+padY, label, scale, colIDBadgeText)
}

func drawStatusBadge(dst *image.RGBA, rightX, y int, label string, bg color.RGBA) {
	const scale = 2
	const padX = 7
	const padY = 5

	tw, th := measureText(label, scale)
	bw := tw + 2*padX
	bh := th + 2*padY
	rect := image.Rect(rightX-bw, y, rightX, y+bh)
	fillRect(dst, rect, bg)
	drawText(dst, rect.Min.X+padX, rect.Min.Y+padY, label, scale, colBadgeWhite)
}

func fillRect(dst *image.RGBA, r image.Rectangle, c color.RGBA) {
	draw.Draw(dst, r, &image.Uniform{C: c}, image.Point{}, draw.Src)
}

func drawRectBorder(dst *image.RGBA, r image.Rectangle, c color.RGBA) {
	if r.Dx() <= 0 || r.Dy() <= 0 {
		return
	}
	fillRect(dst, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+1), c)
	fillRect(dst, image.Rect(r.Min.X, r.Max.Y-1, r.Max.X, r.Max.Y), c)
	fillRect(dst, image.Rect(r.Min.X, r.Min.Y, r.Min.X+1, r.Max.Y), c)
	fillRect(dst, image.Rect(r.Max.X-1, r.Min.Y, r.Max.X, r.Max.Y), c)
}

func drawCheckerboard(dst *image.RGBA, r image.Rectangle, size int, light, dark color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y += size {
		yEnd := min(y+size, r.Max.Y)
		rowIdx := (y - r.Min.Y) / size
		for x := r.Min.X; x < r.Max.X; x += size {
			xEnd := min(x+size, r.Max.X)
			colIdx := (x - r.Min.X) / size
			c := dark
			if (rowIdx+colIdx)%2 == 0 {
				c = light
			}
			fillRect(dst, image.Rect(x, y, xEnd, yEnd), c)
		}
	}
}

// drawScaledFit scales src preserving aspect ratio to fit inside box and
// composites it centered onto dst using bilinear interpolation.
func drawScaledFit(dst *image.RGBA, box image.Rectangle, src image.Image) {
	srcB := src.Bounds()
	srcW, srcH := srcB.Dx(), srcB.Dy()
	maxW, maxH := box.Dx(), box.Dy()
	if srcW <= 0 || srcH <= 0 || maxW <= 0 || maxH <= 0 {
		return
	}

	var dstW, dstH int
	if srcW*maxH >= srcH*maxW {
		dstW = maxW
		dstH = max(1, (srcH*maxW+srcW/2)/srcW)
	} else {
		dstH = maxH
		dstW = max(1, (srcW*maxH+srcH/2)/srcH)
	}

	offX := box.Min.X + (maxW-dstW)/2
	offY := box.Min.Y + (maxH-dstH)/2

	for dy := 0; dy < dstH; dy++ {
		sy := (float64(dy)+0.5)*float64(srcH)/float64(dstH) - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := min(y0+1, srcH-1)
		fy := sy - float64(y0)
		iy0 := srcB.Min.Y + y0
		iy1 := srcB.Min.Y + y1

		for dx := 0; dx < dstW; dx++ {
			sx := (float64(dx)+0.5)*float64(srcW)/float64(dstW) - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := min(x0+1, srcW-1)
			fx := sx - float64(x0)
			ix0 := srcB.Min.X + x0
			ix1 := srcB.Min.X + x1

			r00, g00, b00, a00 := src.At(ix0, iy0).RGBA()
			r10, g10, b10, a10 := src.At(ix1, iy0).RGBA()
			r01, g01, b01, a01 := src.At(ix0, iy1).RGBA()
			r11, g11, b11, a11 := src.At(ix1, iy1).RGBA()

			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy

			sr := float64(r00)*w00 + float64(r10)*w10 + float64(r01)*w01 + float64(r11)*w11
			sg := float64(g00)*w00 + float64(g10)*w10 + float64(g01)*w01 + float64(g11)*w11
			sb := float64(b00)*w00 + float64(b10)*w10 + float64(b01)*w01 + float64(b11)*w11
			sa := float64(a00)*w00 + float64(a10)*w10 + float64(a01)*w01 + float64(a11)*w11

			if sa <= 0 {
				continue
			}

			// Porter-Duff Over onto opaque/premultiplied RGBA destination.
			px := offX + dx
			py := offY + dy
			if !image.Pt(px, py).In(dst.Bounds()) {
				continue
			}
			off := dst.PixOffset(px, py)
			invA := 1.0 - sa/65535.0
			dr := sr/257.0 + float64(dst.Pix[off+0])*invA
			dg := sg/257.0 + float64(dst.Pix[off+1])*invA
			db := sb/257.0 + float64(dst.Pix[off+2])*invA
			da := sa/257.0 + float64(dst.Pix[off+3])*invA

			dst.Pix[off+0] = clampUint8(dr)
			dst.Pix[off+1] = clampUint8(dg)
			dst.Pix[off+2] = clampUint8(db)
			dst.Pix[off+3] = clampUint8(da)
		}
	}
}

func clampUint8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func measureText(s string, scale int) (int, int) {
	if len(s) == 0 || scale <= 0 {
		return 0, 0
	}
	n := len([]rune(s))
	w := n*glyphW*scale + (n-1)*scale
	h := glyphH * scale
	return w, h
}

func drawTextClipped(dst *image.RGBA, x, y int, s string, scale int, c color.RGBA, maxW int) {
	if maxW <= 0 || scale <= 0 || s == "" {
		return
	}
	charAdvance := (glyphW + 1) * scale
	maxChars := (maxW + scale) / charAdvance
	if maxChars <= 0 {
		return
	}
	runes := []rune(s)
	if len(runes) > maxChars {
		if maxChars > 3 {
			s = string(runes[:maxChars-3]) + "..."
		} else {
			s = string(runes[:maxChars])
		}
	}
	drawText(dst, x, y, s, scale, c)
}

func drawText(dst *image.RGBA, x, y int, s string, scale int, c color.RGBA) {
	if scale <= 0 {
		return
	}
	curX := x
	for _, r := range s {
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		glyph, ok := font5x7[r]
		if !ok {
			glyph = font5x7['?']
		}
		for row := 0; row < glyphH; row++ {
			bits := glyph[row]
			if bits == 0 {
				continue
			}
			for col := 0; col < glyphW; col++ {
				if bits&(1<<(glyphW-1-col)) != 0 {
					px := curX + col*scale
					py := y + row*scale
					fillRect(dst, image.Rect(px, py, px+scale, py+scale), c)
				}
			}
		}
		curX += (glyphW + 1) * scale
	}
}

// font5x7 stores 5x7 pixel bitmaps (5 bits per row, MSB on the left).
var font5x7 = map[rune][glyphH]uint8{
	' ': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	'!': {0x04, 0x04, 0x04, 0x04, 0x04, 0x00, 0x04},
	'#': {0x0A, 0x0A, 0x1F, 0x0A, 0x1F, 0x0A, 0x0A},
	'(': {0x02, 0x04, 0x08, 0x08, 0x08, 0x04, 0x02},
	')': {0x08, 0x04, 0x02, 0x02, 0x02, 0x04, 0x08},
	'+': {0x00, 0x04, 0x04, 0x1F, 0x04, 0x04, 0x00},
	',': {0x00, 0x00, 0x00, 0x00, 0x00, 0x04, 0x08},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x06, 0x06},
	'/': {0x01, 0x01, 0x02, 0x04, 0x08, 0x10, 0x10},
	':': {0x00, 0x06, 0x06, 0x00, 0x06, 0x06, 0x00},
	'<': {0x02, 0x04, 0x08, 0x10, 0x08, 0x04, 0x02},
	'>': {0x08, 0x04, 0x02, 0x01, 0x02, 0x04, 0x08},
	'?': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x00, 0x04},
	'_': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F},

	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x06, 0x08, 0x10, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x06, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},

	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
}
