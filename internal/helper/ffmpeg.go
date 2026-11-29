package helper

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
)

// StickerEncodeOptions configures FFmpeg encoding for static and animated WebP stickers.
type StickerEncodeOptions struct {
	IsAnimated  bool
	FPS         int
	Quality     int
	MaxDuration float64
	Bitrate     int
}

func GenerateFfmpegArgs(input, output string, isAnimated bool) []string {
	if isAnimated {
		return GenerateStickerFfmpegArgs(input, output, StickerEncodeOptions{
			IsAnimated:  true,
			FPS:         15,
			Quality:     65,
			MaxDuration: 10,
		})
	}
	return GenerateStickerFfmpegArgs(input, output, StickerEncodeOptions{
		IsAnimated: false,
		Quality:    75,
	})
}

// GenerateStickerFfmpegArgs builds FFmpeg arguments for encoding a WebP sticker
// with configurable FPS, quality, trim duration, and optional target video bitrate.
func GenerateStickerFfmpegArgs(input, output string, opts StickerEncodeOptions) []string {
	if !opts.IsAnimated {
		quality := opts.Quality
		if quality <= 0 {
			quality = 75
		}
		return []string{
			"-y", "-i", input,
			"-c:v", "libwebp",
			"-preset", "icon",
			"-vf",
			"scale=512:512:force_original_aspect_ratio=decrease:flags=lanczos,pad=512:512:(ow-iw)/2:(oh-ih)/2:color=black@0.0",
			"-quality", strconv.Itoa(quality),
			"-pix_fmt", "yuva420p",
			"-v", "error",
			output,
		}
	}

	fps := opts.FPS
	if fps <= 0 {
		fps = 15
	}
	quality := opts.Quality
	if quality <= 0 {
		quality = 65
	}

	vf := fmt.Sprintf("fps=%d,scale=512:512:force_original_aspect_ratio=decrease:flags=lanczos,pad=512:512:(ow-iw)/2:(oh-ih)/2:color=black@0.0,format=rgba", fps)
	if opts.MaxDuration > 0 {
		vf += ",trim=start=0:end=" + strconv.FormatFloat(opts.MaxDuration, 'f', -1, 64)
	}

	args := []string{
		"-y", "-i", input,
	}
	if opts.MaxDuration > 0 {
		args = append(args, "-t", strconv.FormatFloat(opts.MaxDuration, 'f', -1, 64))
	}
	args = append(args,
		"-c:v", "libwebp_anim",
		"-preset", "drawing",
	)
	if opts.Bitrate > 0 {
		args = append(args, "-b:v", strconv.Itoa(opts.Bitrate))
	}
	args = append(args,
		"-vf", vf,
		"-quality", strconv.Itoa(quality),
		"-pix_fmt", "yuva420p",
		"-loop", "0",
		"-an",
		"-v", "error",
		output,
	)
	return args
}

// CalculateTargetBitrate computes a bounded video bitrate (bps) to target targetBytes over duration seconds.
func CalculateTargetBitrate(targetBytes int, duration float64) int {
	if duration <= 0 {
		duration = 10.0
	}
	if targetBytes <= 0 {
		return 50000
	}
	bitrate := int((float64(targetBytes) * 8) / duration)
	if bitrate < 50000 {
		bitrate = 50000
	}
	if bitrate > 2000000 {
		bitrate = 2000000
	}
	return bitrate
}

// GetVideoDuration returns the duration of a video file in seconds
func GetVideoDuration(input string) (float64, error) {
	return GetVideoDurationContext(context.Background(), input)
}

// GetVideoDurationContext returns the duration of a video file in seconds, respecting ctx cancellation.
func GetVideoDurationContext(ctx context.Context, input string) (float64, error) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return 0, err
	}

	cmd := exec.CommandContext(ctx, ffprobe,
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "json",
		input,
	)

	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return 0, fmt.Errorf("ffprobe duration: %w (%v)", ctx.Err(), err)
		}
		return 0, err
	}

	var result struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}

	if err := json.Unmarshal(output, &result); err != nil {
		return 0, err
	}

	duration, err := strconv.ParseFloat(result.Format.Duration, 64)
	if err != nil {
		return 0, err
	}

	return duration, nil
}

// GenerateFfmpegArgsWithBitrate generates FFmpeg args with dynamic bitrate based on duration
// Target: keep file under 1MB (using 700KB as safety margin to account for encoding overhead)
func GenerateFfmpegArgsWithBitrate(input, output string, isAnimated bool, duration float64) []string {
	if !isAnimated {
		return []string{
			"-y", "-i", input,
			"-c:v", "libwebp",
			"-preset", "icon",
			"-vf",
			"scale=512:512:force_original_aspect_ratio=decrease:flags=lanczos,pad=512:512:(ow-iw)/2:(oh-ih)/2:color=black@0.0",
			"-quality", "50",
			"-pix_fmt", "yuva420p",
			"-v", "error",
			output,
		}
	}

	// Target size: 700KB (safety margin under 1MB to account for WebP overhead and metadata)
	// bitrate = (target_size * 8) / duration_in_seconds
	targetSizeKB := 700.0
	bitrate := int((targetSizeKB * 8 * 1024) / duration)

	// Minimum bitrate to maintain some quality (100k)
	if bitrate < 100000 {
		bitrate = 100000
	}
	// Maximum bitrate cap (2M)
	if bitrate > 2000000 {
		bitrate = 2000000
	}

	return []string{
		"-y", "-i", input,
		"-c:v", "libwebp_anim",
		"-preset", "drawing",
		"-b:v", strconv.Itoa(bitrate),
		"-vf",
		"fps=10,scale=512:512:force_original_aspect_ratio=decrease:flags=lanczos,pad=512:512:(ow-iw)/2:(oh-ih)/2:color=black@0.0,format=rgba,trim=start=0:end=10",
		"-quality", "60",
		"-pix_fmt", "yuva420p",
		"-loop", "0",
		"-an",
		"-v", "error",
		output,
	}
}
