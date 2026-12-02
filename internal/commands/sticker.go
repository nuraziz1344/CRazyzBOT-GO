package commands

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
)

const (
	defaultMaxStickerSizeBytes      = 1048576 // 1MB
	defaultStickerDurationThreshold = 15.0
	defaultStickerMaxDuration       = 30.0
	defaultStickerEncodeTimeout     = 3 * time.Minute
)

type stickerConfig struct {
	MaxSizeBytes      int
	DurationThreshold float64
	MaxDuration       float64
	EncodeTimeout     time.Duration
}

type stickerTooLargeError struct {
	Size  int
	Limit int
}

func (e *stickerTooLargeError) Error() string {
	return fmt.Sprintf("sticker size %d exceeds limit %d", e.Size, e.Limit)
}

func loadStickerConfig() stickerConfig {
	cfg := stickerConfig{
		MaxSizeBytes:      parsePositiveIntEnv("STICKER_MAX_SIZE_BYTES", defaultMaxStickerSizeBytes),
		DurationThreshold: parsePositiveFloatEnv("STICKER_DURATION_THRESHOLD", defaultStickerDurationThreshold),
		MaxDuration:       parsePositiveFloatEnv("STICKER_MAX_DURATION", defaultStickerMaxDuration),
		EncodeTimeout:     parsePositiveDurationEnv("STICKER_ENCODE_TIMEOUT", defaultStickerEncodeTimeout),
	}
	if cfg.MaxDuration < cfg.DurationThreshold {
		cfg.MaxDuration = cfg.DurationThreshold
	}
	return cfg
}

func resolveMaxStickerSize() int {
	return loadStickerConfig().MaxSizeBytes
}

func parsePositiveIntEnv(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func parsePositiveFloatEnv(key string, fallback float64) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return fallback
	}
	return v
}

func parsePositiveDurationEnv(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	if secs, err := strconv.ParseFloat(raw, 64); err == nil && secs > 0 && !math.IsNaN(secs) && !math.IsInf(secs, 0) {
		return time.Duration(secs * float64(time.Second))
	}
	return fallback
}

func parseStickerArgs(args string) (forceFull bool, packName string) {
	tokens := strings.Fields(args)
	if len(tokens) == 0 {
		return false, ""
	}
	kept := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok == "-f" {
			forceFull = true
			continue
		}
		kept = append(kept, tok)
	}
	return forceFull, strings.Join(kept, " ")
}

type animatedDurationDecision struct {
	TrimDuration       float64
	EffectiveDuration  float64
	TrimmedByThreshold bool
	CappedAtMax        bool
}

func resolveAnimatedDuration(probedDuration float64, probeErr error, forceFull bool, cfg stickerConfig) animatedDurationDecision {
	if !forceFull {
		if probeErr == nil && probedDuration > 0 {
			if probedDuration > cfg.DurationThreshold {
				return animatedDurationDecision{
					TrimDuration:       cfg.DurationThreshold,
					EffectiveDuration:  cfg.DurationThreshold,
					TrimmedByThreshold: true,
				}
			}
			return animatedDurationDecision{
				TrimDuration:      0,
				EffectiveDuration: probedDuration,
			}
		}
		return animatedDurationDecision{
			TrimDuration:      cfg.DurationThreshold,
			EffectiveDuration: cfg.DurationThreshold,
		}
	}

	if probeErr == nil && probedDuration > 0 {
		if probedDuration > cfg.MaxDuration {
			return animatedDurationDecision{
				TrimDuration:      cfg.MaxDuration,
				EffectiveDuration: cfg.MaxDuration,
				CappedAtMax:       true,
			}
		}
		return animatedDurationDecision{
			TrimDuration:      0,
			EffectiveDuration: probedDuration,
		}
	}
	return animatedDurationDecision{
		TrimDuration:      cfg.MaxDuration,
		EffectiveDuration: cfg.MaxDuration,
	}
}

func buildStickerEncodePasses(isAnimated bool, trimDuration, effectiveDuration float64, maxSizeBytes int) []helper.StickerEncodeOptions {
	if !isAnimated {
		return []helper.StickerEncodeOptions{
			{IsAnimated: false, Quality: 75},
			{IsAnimated: false, Quality: 50},
			{IsAnimated: false, Quality: 30},
			{IsAnimated: false, Quality: 15},
		}
	}

	if effectiveDuration > 15 {
		return []helper.StickerEncodeOptions{
			{
				IsAnimated:  true,
				FPS:         10,
				Quality:     50,
				MaxDuration: trimDuration,
				Bitrate:     helper.CalculateTargetBitrate(int(float64(maxSizeBytes)*0.55), effectiveDuration),
			},
			{
				IsAnimated:  true,
				FPS:         8,
				Quality:     35,
				MaxDuration: trimDuration,
				Bitrate:     helper.CalculateTargetBitrate(int(float64(maxSizeBytes)*0.40), effectiveDuration),
			},
		}
	}

	return []helper.StickerEncodeOptions{
		{
			IsAnimated:  true,
			FPS:         15,
			Quality:     65,
			MaxDuration: trimDuration,
		},
		{
			IsAnimated:  true,
			FPS:         12,
			Quality:     60,
			MaxDuration: trimDuration,
			Bitrate:     helper.CalculateTargetBitrate(int(float64(maxSizeBytes)*0.75), effectiveDuration),
		},
		{
			IsAnimated:  true,
			FPS:         10,
			Quality:     50,
			MaxDuration: trimDuration,
			Bitrate:     helper.CalculateTargetBitrate(int(float64(maxSizeBytes)*0.55), effectiveDuration),
		},
		{
			IsAnimated:  true,
			FPS:         8,
			Quality:     35,
			MaxDuration: trimDuration,
			Bitrate:     helper.CalculateTargetBitrate(int(float64(maxSizeBytes)*0.40), effectiveDuration),
		},
	}
}

func encodeStickerWithAutoFit(
	maxSizeBytes int,
	passes []helper.StickerEncodeOptions,
	encodeFn func(helper.StickerEncodeOptions) ([]byte, error),
) ([]byte, error) {
	var lastSize int
	for _, opts := range passes {
		data, err := encodeFn(opts)
		if err != nil {
			return nil, err
		}
		lastSize = len(data)
		if lastSize <= maxSizeBytes {
			return data, nil
		}
	}
	return nil, &stickerTooLargeError{Size: lastSize, Limit: maxSizeBytes}
}

func HandleSticker(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	forceFull, packName := parseStickerArgs(args)
	logutil.Debug(ctx, "Sticker command", "pack", packName, "forceFull", forceFull, "from", msg.From.String())

	media, mediaType, ok := resolveStickerMedia(msg)
	if !ok {
		logutil.Debug(ctx, "No media found for sticker generation", "from", msg.From.String())
		helper.SendTextMessage(ctx, c, msg.From, "Please send or reply to an image or video with this command to create a sticker.", msg.AsQuoted())
		return
	}

	helper.SendProcessingMessage(ctx, c, msg)
	res, err := c.Download(ctx, *media)
	if err != nil {
		logutil.Error(ctx, "Error downloading media", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	ext, isAnimated := detectStickerInput(mediaType, res)
	inputPath, err := writeStickerInput(res, ext)
	if err != nil {
		logutil.Error(ctx, "Error preparing sticker input", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}
	defer os.Remove(inputPath)

	cfg := loadStickerConfig()
	encodeCtx, cancel := context.WithTimeout(ctx, cfg.EncodeTimeout)
	defer cancel()

	var decision animatedDurationDecision
	if isAnimated {
		probed, probeErr := helper.GetVideoDurationContext(encodeCtx, inputPath)
		decision = resolveAnimatedDuration(probed, probeErr, forceFull, cfg)
	}

	passes := buildStickerEncodePasses(isAnimated, decision.TrimDuration, decision.EffectiveDuration, cfg.MaxSizeBytes)
	res, err = encodeStickerWithAutoFit(cfg.MaxSizeBytes, passes, func(opts helper.StickerEncodeOptions) ([]byte, error) {
		return runStickerFFmpeg(encodeCtx, inputPath, packName, opts)
	})
	if err != nil {
		var tooLarge *stickerTooLargeError
		if errors.As(err, &tooLarge) {
			sendStickerTooLargeError(ctx, c, msg, tooLarge)
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			logutil.Error(ctx, "Sticker encoding timed out", "timeout", cfg.EncodeTimeout.String(), "error", err)
		} else {
			logutil.Error(ctx, "Error generating sticker", "error", err)
		}
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	err = helper.SendStickerMessage(ctx, c, msg.From, &res, isAnimated, buildQuotedMessage(msg))
	if err != nil {
		logutil.Error(ctx, "Error sending sticker message", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if svc := getStickerCollectionService(); svc != nil {
		bytesCopy := append([]byte(nil), res...)
		senderID := msg.Phone
		animated := isAnimated
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if _, err := svc.SaveBotSticker(bgCtx, senderID, bytesCopy, animated, nil, 0); err != nil {
				logutil.Warn(bgCtx, "Failed to save bot sticker to collection", "error", err)
			}
		}()
	}

	sendStickerDurationNotice(ctx, c, msg, "/sticker", decision, cfg)
}

func sendStickerTooLargeError(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, tooLarge *stickerTooLargeError) {
	sizeMB := float64(tooLarge.Size) / (1024 * 1024)
	limitMB := float64(tooLarge.Limit) / (1024 * 1024)
	errMsg := fmt.Sprintf("Sticker too large (%.2f MB) even after maximum compression (limit: %.2f MB). Try a shorter or smaller file.", sizeMB, limitMB)
	helper.SendTextMessage(ctx, c, msg.From, errMsg, buildQuotedMessage(msg))
}

func sendStickerDurationNotice(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, cmdName string, decision animatedDurationDecision, cfg stickerConfig) {
	if decision.TrimmedByThreshold {
		thresholdStr := strconv.FormatFloat(cfg.DurationThreshold, 'f', -1, 64)
		maxStr := strconv.FormatFloat(cfg.MaxDuration, 'f', -1, 64)
		note := fmt.Sprintf("Sticker trimmed to %ss. Use %s -f to keep up to %ss.", thresholdStr, cmdName, maxStr)
		helper.SendTextMessage(ctx, c, msg.From, note, buildQuotedMessage(msg))
	} else if decision.CappedAtMax {
		maxStr := strconv.FormatFloat(cfg.MaxDuration, 'f', -1, 64)
		note := fmt.Sprintf("Sticker capped at maximum duration of %ss.", maxStr)
		helper.SendTextMessage(ctx, c, msg.From, note, buildQuotedMessage(msg))
	}
}

func writeStickerInput(media []byte, ext string) (string, error) {
	inputPath := helper.Temp(ext)
	if err := os.WriteFile(inputPath, media, 0644); err != nil {
		_ = os.Remove(inputPath)
		return "", err
	}
	return inputPath, nil
}

func resolveStickerMedia(msg *dto.ParsedMsg) (*whatsmeow.DownloadableMessage, dto.MediaType, bool) {
	if isSupportedStickerMedia(msg.MediaType) {
		return msg.Media, msg.MediaType, msg.Media != nil
	}
	if msg.QuotedMessage == nil {
		return nil, "", false
	}

	quotedMsg := helper.ParseQuotedMessage(msg.QuotedMessage)
	if !isSupportedStickerMedia(quotedMsg.MediaType) || quotedMsg.Media == nil {
		return nil, "", false
	}

	return quotedMsg.Media, quotedMsg.MediaType, true
}

func isSupportedStickerMedia(mediaType dto.MediaType) bool {
	return mediaType == dto.MediaImage || mediaType == dto.MediaVideo || mediaType == dto.MediaDocument
}

func detectStickerInput(mediaType dto.MediaType, media []byte) (string, bool) {
	switch mediaType {
	case dto.MediaVideo:
		return ".mp4", true
	case dto.MediaDocument:
		mimeType := http.DetectContentType(media)
		if mimeType == "image/gif" {
			return ".gif", true
		}
		if strings.HasPrefix(mimeType, "video/") {
			return ".mp4", true
		}
	}

	return ".png", false
}

func buildQuotedMessage(msg *dto.ParsedMsg) *dto.Quoted {
	return &dto.Quoted{
		QuotedMessage: msg.QuotedMessage,
		StanzaID:      &msg.StanzaID,
		Participant:   &msg.Participant,
	}
}

func runStickerFFmpeg(ctx context.Context, inputPath, packName string, opts helper.StickerEncodeOptions) ([]byte, error) {
	tempOutput := helper.Temp(".webp")
	defer os.Remove(tempOutput)

	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}

	command := helper.GenerateStickerFfmpegArgs(inputPath, tempOutput, opts)
	if err := exec.CommandContext(ctx, ffmpeg, command...).Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ffmpeg encode: %w (%v)", ctx.Err(), err)
		}
		return nil, err
	}

	res, err := os.ReadFile(tempOutput)
	if err != nil {
		return nil, err
	}

	res, err = addStickerMetadata(ctx, res, resolveStickerPackName(packName), resolveStickerAuthor())
	if err != nil {
		logutil.Warn(ctx, "Failed to add sticker metadata", "error", err)
	}

	return res, nil
}

func resolveStickerAuthor() string {
	author := os.Getenv("STICKER_PACK_AUTHOR")
	if author == "" {
		return "CRazyzBOT"
	}
	return author
}

func resolveStickerPackName(packName string) string {
	if packName != "" {
		return packName
	}
	packName = os.Getenv("STICKER_PACK_NAME")
	if packName == "" {
		return "CRazyz Stickers"
	}
	return packName
}

// addStickerMetadata adds WhatsApp-compatible EXIF metadata to WebP sticker
// Based on: https://github.com/Nurutomo/wabot-aq/blob/542ff69e4e2b82423b5875f90157dcd4f9ffb4e3/lib/sticker.js#L136
func addStickerMetadata(ctx context.Context, webpData []byte, packName, author string) ([]byte, error) {
	// Generate random sticker pack ID (32 bytes = 64 hex chars)
	packID := make([]byte, 32)
	if _, err := rand.Read(packID); err != nil {
		return nil, err
	}

	// Build metadata JSON
	metadata := map[string]interface{}{
		"sticker-pack-id":        hex.EncodeToString(packID),
		"sticker-pack-name":      packName,
		"sticker-pack-publisher": author,
		"emojis":                 []string{""},
	}

	jsonData, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}

	// Build EXIF structure: TIFF header + JSON payload
	// Exact format from: https://github.com/Nurutomo/wabot-aq/blob/542ff69e4e2b82423b5875f90157dcd4f9ffb4e3/lib/sticker.js#L136
	exifAttr := []byte{0x49, 0x49, 0x2A, 0x00, 0x08, 0x00, 0x00, 0x00, 0x01, 0x00, 0x41, 0x57, 0x07, 0x00, 0x00, 0x00, 0x00, 0x00, 0x16, 0x00, 0x00, 0x00}

	// Write JSON length at offset 14 (bytes 15-18), little-endian uint32
	binary.LittleEndian.PutUint32(exifAttr[14:18], uint32(len(jsonData)))

	// Concatenate EXIF header + JSON data
	exif := append(exifAttr, jsonData...)

	// Use webpmux to add EXIF chunk
	webpMux, err := exec.LookPath("webpmux")
	if err != nil {
		// webpmux not available, return original data
		return webpData, nil
	}

	tempInput := helper.Temp("_input.webp")
	defer os.Remove(tempInput)
	tempOutput := helper.Temp("_output.webp")
	defer os.Remove(tempOutput)

	// Write WebP to temp file
	if err := os.WriteFile(tempInput, webpData, 0644); err != nil {
		_ = os.Remove(tempInput)
		return nil, err
	}

	// Write EXIF to temp file
	tempExif := helper.Temp(".exif")
	defer os.Remove(tempExif)

	if err := os.WriteFile(tempExif, exif, 0644); err != nil {
		_ = os.Remove(tempExif)
		return nil, err
	}

	// Use webpmux to add EXIF
	cmd := exec.CommandContext(ctx, webpMux, "-set", "exif", tempExif, tempInput, "-o", tempOutput)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("webpmux: %w (%v)", ctx.Err(), err)
		}
		return nil, err
	}

	// Read result
	result, err := os.ReadFile(tempOutput)
	if err != nil {
		return nil, err
	}

	return result, nil
}
