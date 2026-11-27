package helper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

var ErrNoAudio = errors.New("video has no audio stream")

func HasAudioStream(ctx context.Context, inputPath string) (bool, error) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return false, fmt.Errorf("lookpath ffprobe: %w", err)
	}
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=index", "-of", "csv=p=0", inputPath)
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("probe audio stream: %w", err)
	}
	return strings.TrimSpace(string(out)) != "", nil
}

func BuildSoundStickerMedia(ctx context.Context, inputPath string) (webp []byte, audioOgg []byte, audioSeconds float64, err error) {
	tmpWebp := Temp(".webp")
	defer os.Remove(tmpWebp)
	tmpOgg := Temp(".ogg")
	defer os.Remove(tmpOgg)

	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, nil, 0, fmt.Errorf("lookpath ffmpeg: %w", err)
	}
	hasAudio, err := HasAudioStream(ctx, inputPath)
	if err != nil {
		return nil, nil, 0, err
	}
	if !hasAudio {
		return nil, nil, 0, ErrNoAudio
	}
	if output, runErr := exec.CommandContext(ctx, ffmpeg, GenerateFfmpegArgs(inputPath, tmpWebp, true)...).CombinedOutput(); runErr != nil {
		return nil, nil, 0, fmt.Errorf("encode webp: %w: %s", runErr, strings.TrimSpace(string(output)))
	}
	audioArgs := []string{"-y", "-v", "error", "-i", inputPath, "-map", "0:a:0", "-t", "5", "-vn", "-c:a", "libopus", "-b:a", "64k", "-ar", "48000", "-ac", "1", tmpOgg}
	if output, runErr := exec.CommandContext(ctx, ffmpeg, audioArgs...).CombinedOutput(); runErr != nil {
		return nil, nil, 0, fmt.Errorf("encode audio: %w: %s", runErr, strings.TrimSpace(string(output)))
	}
	webp, err = os.ReadFile(tmpWebp)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("read webp: %w", err)
	}
	audioOgg, err = os.ReadFile(tmpOgg)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("read audio: %w", err)
	}
	audioSeconds, err = GetVideoDuration(tmpOgg)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("probe output audio duration: %w", err)
	}
	return webp, audioOgg, audioSeconds, nil
}
