package helper

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"strconv"
	"time"

	"go.mau.fi/whatsmeow"
)

const (
	thumbnailEdge      = 64
	maxThumbnailPixels = 16 * 1024 * 1024
	thumbnailTimeout   = 2 * time.Second
)

func generateThumbnail(ctx context.Context, media []byte, kind whatsmeow.MediaType) []byte {
	if len(media) == 0 || ctx.Err() != nil {
		return nil
	}

	var source image.Image
	var bounds image.Rectangle
	var err error
	switch {
	case kind == whatsmeow.MediaVideo:
		source, err = decodeThumbnailFrame(ctx, media, "mov,matroska")
	case kind == whatsmeow.MediaImage && len(media) >= 12 && string(media[:4]) == "RIFF" && string(media[8:12]) == "WEBP":
		source, err = decodeThumbnailFrame(ctx, media, "webp_pipe")
	case kind == whatsmeow.MediaImage:
		reader := bytes.NewReader(media)
		config, _, configErr := image.DecodeConfig(reader)
		if configErr != nil || config.Width <= 0 || config.Height <= 0 || config.Width > maxThumbnailPixels/config.Height || ctx.Err() != nil {
			return nil
		}
		// A GIF's first frame may cover only part of its logical canvas.
		bounds = image.Rect(0, 0, config.Width, config.Height)
		reader.Reset(media)
		source, _, err = image.Decode(reader)
	default:
		return nil
	}
	if err != nil || ctx.Err() != nil {
		return nil
	}
	if bounds.Empty() {
		bounds = source.Bounds()
	}
	thumbnail := resizeThumbnail(source, bounds)
	softenThumbnail(thumbnail)
	var output bytes.Buffer
	if jpeg.Encode(&output, thumbnail, &jpeg.Options{Quality: 65}) != nil || ctx.Err() != nil {
		return nil
	}
	return output.Bytes()
}

func decodeThumbnailFrame(ctx context.Context, media []byte, formats string) (image.Image, error) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, thumbnailTimeout)
	defer cancel()

	// MP4 with a trailing moov atom needs seekable input.
	input, err := os.CreateTemp("", "crazyzbot-thumbnail-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(input.Name())
	_, writeErr := input.Write(media)
	closeErr := input.Close()
	if writeErr != nil {
		return nil, writeErr
	}
	if closeErr != nil {
		return nil, closeErr
	}

	// Fit the display aspect ratio inside the source dimensions and the thumbnail limit.
	scale := fmt.Sprintf("scale=w='max(1,round(min(min(iw,%[1]d),min(ih,%[1]d)*dar)))':"+
		"h='max(1,round(min(min(ih,%[1]d),min(iw,%[1]d)/dar)))':flags=area,setsar=1", thumbnailEdge)
	output, err := exec.CommandContext(ctx, ffmpeg,
		"-nostdin", "-v", "error", "-xerror", "-filter_threads", "1", "-max_alloc", strconv.Itoa(maxThumbnailPixels*4),
		"-protocol_whitelist", "file", "-format_whitelist", formats, "-nofind_stream_info",
		"-max_pixels", strconv.Itoa(maxThumbnailPixels), "-threads", "1", "-i", "file:"+input.Name(),
		"-map", "0:V:0", "-frames:v", "1", "-vf", scale, "-map_metadata", "-1",
		"-c:v", "png", "-pix_fmt", "rgba", "-threads", "1", "-f", "image2pipe", "pipe:1",
	).Output()
	if err != nil {
		return nil, err
	}
	return png.Decode(bytes.NewReader(output))
}

func resizeThumbnail(source image.Image, bounds image.Rectangle) *image.RGBA {
	width, height := bounds.Dx(), bounds.Dy()
	longEdge := max(width, height)
	if longEdge <= thumbnailEdge {
		result := image.NewRGBA(image.Rect(0, 0, width, height))
		draw.Draw(result, result.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(result, result.Bounds(), source, bounds.Min, draw.Over)
		return result
	}

	w := max(1, (width*thumbnailEdge+longEdge/2)/longEdge)
	h := max(1, (height*thumbnailEdge+longEdge/2)/longEdge)
	result := image.NewRGBA(image.Rect(0, 0, w, h))
	// Four samples per pixel limit resize work even on large source images.
	samplePositions := func(index, sourceSize, targetSize int) [2]int {
		source, target := int64(sourceSize), int64(4*targetSize)
		return [2]int{int(int64(4*index+1) * source / target), int(int64(4*index+3) * source / target)}
	}
	for y := range h {
		ySamples := samplePositions(y, height, h)
		for x := range w {
			xSamples := samplePositions(x, width, w)
			var red, green, blue, white uint32
			for _, sy := range ySamples {
				for _, sx := range xSamples {
					r, g, b, a := source.At(bounds.Min.X+sx, bounds.Min.Y+sy).RGBA()
					red += r
					green += g
					blue += b
					white += 0xffff - a
				}
			}
			result.SetRGBA(x, y, color.RGBA{
				R: uint8((red + white) / (4 * 256)),
				G: uint8((green + white) / (4 * 256)),
				B: uint8((blue + white) / (4 * 256)),
				A: 255,
			})
		}
	}
	return result
}

func softenThumbnail(thumbnail *image.RGBA) {
	width, height := thumbnail.Bounds().Dx(), thumbnail.Bounds().Dy()
	if width < 3 || height < 3 {
		return
	}
	pixels := bytes.Clone(thumbnail.Pix)
	stride := thumbnail.Stride
	for y := 1; y < height-1; y++ {
		for x := 1; x < width-1; x++ {
			start := thumbnail.PixOffset(x, y)
			for i := start; i < start+3; i++ {
				sum := 4*uint16(pixels[i]) + uint16(pixels[i-4]) + uint16(pixels[i+4]) +
					uint16(pixels[i-stride]) + uint16(pixels[i+stride])
				thumbnail.Pix[i] = uint8((sum + 4) / 8)
			}
		}
	}
}
