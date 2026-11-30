package commands

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"crazyzbot-go/internal/helper"
)

func soundStickerToMP4(ctx context.Context, visual, audio []byte) ([]byte, error) {
	if len(audio) == 0 {
		return nil, errors.New("empty sticker audio")
	}
	return stickerToMP4(ctx, visual, audio)
}

func stickerToMP4(ctx context.Context, visual, audio []byte) ([]byte, error) {
	delays, err := webPFrameDelays(visual)
	if err != nil {
		return nil, fmt.Errorf("read WebP timing: %w", err)
	}
	if len(delays) == 0 {
		delays = []int64{0}
	}

	dir, err := os.MkdirTemp("", "toimg-mp4-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	var audioSeconds float64
	if audio != nil {
		audioPath := filepath.Join(dir, "audio")
		if err := os.WriteFile(audioPath, audio, 0600); err != nil {
			return nil, err
		}
		audioSeconds, err = helper.GetVideoDurationContext(ctx, audioPath)
		if err != nil {
			return nil, fmt.Errorf("probe sticker audio duration: %w", err)
		}
		if !(audioSeconds > 0) || math.IsInf(audioSeconds, 1) {
			return nil, fmt.Errorf("invalid sticker audio duration: %v", audioSeconds)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "sticker.webp"), visual, 0600); err != nil {
		return nil, err
	}

	run := func(name string, args ...string) error {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("%s: %w", name, ctx.Err())
			}
			return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := run("magick", "convert", "-regard-warnings", "webp:sticker.webp", "-coalesce",
		"-background", "black", "-alpha", "remove", "-alpha", "off", "+repage", "-scene", "0", "frame-%d.png"); err != nil {
		return nil, err
	}

	var manifest strings.Builder
	manifest.WriteString("ffconcat version 1.0\n")
	var elapsedMS int64
	last := len(delays) - 1
	for i, delay := range delays {
		fmt.Fprintf(&manifest, "file frame-%d.png\noption framerate 1000\n", i)
		if i != last {
			fmt.Fprintf(&manifest, "duration %d.%03d\n", delay/1000, delay%1000)
			elapsedMS += delay
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "frames.ffconcat"), []byte(manifest.String()), 0600); err != nil {
		return nil, err
	}

	// Concat only spaces frame starts. Set the final packet's duration to hold
	// that frame until both the animation and audio have ended.
	lastMS := max(delays[last], int64(math.Ceil(audioSeconds*1000))-elapsedMS, 1)
	lastDuration := fmt.Sprintf("setts=duration='if(eq(N,%d),%d,DURATION)'", last, lastMS)
	args := []string{"-nostdin", "-v", "error", "-xerror", "-abort_on", "empty_output_stream",
		"-f", "concat", "-safe", "0", "-i", "frames.ffconcat"}
	if audio != nil {
		args = append(args, "-i", "audio", "-map", "0:v:0", "-map", "1:a:0", "-c:a", "aac")
	}
	args = append(args, "-vf", "pad=ceil(iw/2)*2:ceil(ih/2)*2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-bf", "0", "-fps_mode", "vfr",
		"-enc_time_base:v", "1:1000", "-video_track_timescale", "1000", "-x264-params", "fps=25/1",
		"-bsf:v", lastDuration, "-movflags", "+faststart", "output.mp4")
	if err := run("ffmpeg", args...); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, "output.mp4"))
}

// Read the millisecond delays from ANMF chunks; older ImageMagick rounds them
// to centiseconds when decoding frames.
func webPFrameDelays(webp []byte) ([]int64, error) {
	if len(webp) < 12 || string(webp[:4]) != "RIFF" || string(webp[8:12]) != "WEBP" {
		return nil, errors.New("invalid WebP header")
	}
	end := 8 + uint64(binary.LittleEndian.Uint32(webp[4:8]))
	if end < 12 || end > uint64(len(webp)) {
		return nil, errors.New("invalid WebP RIFF size")
	}
	var delays []int64
	for chunks := webp[12:end]; len(chunks) != 0; {
		if len(chunks) < 8 {
			return nil, io.ErrUnexpectedEOF
		}
		size := uint64(binary.LittleEndian.Uint32(chunks[4:8]))
		next := 8 + size + size%2
		if next > uint64(len(chunks)) {
			return nil, io.ErrUnexpectedEOF
		}
		if string(chunks[:4]) == "ANMF" {
			if size < 16 {
				return nil, errors.New("invalid WebP frame header")
			}
			// The 24-bit duration starts 12 bytes into the ANMF payload.
			delay := int64(chunks[20]) | int64(chunks[21])<<8 | int64(chunks[22])<<16
			delays = append(delays, max(1, delay))
		}
		chunks = chunks[next:]
	}
	return delays, nil
}
