package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
)

// videoExtensions are filename extensions treated as a video when a document's
// mimetype is missing or generic (e.g. application/octet-stream).
var videoExtensions = map[string]bool{
	".mp4":  true,
	".mkv":  true,
	".webm": true,
	".mov":  true,
	".m4v":  true,
	".avi":  true,
	".3gp":  true,
}

// isVideoDocument reports whether a document carries a video, judged by the
// declared mimetype, the sniffed content type, or the filename extension.
func isVideoDocument(filename, mimetype, sniffed string) bool {
	if strings.HasPrefix(mimetype, "video/") || strings.HasPrefix(sniffed, "video/") {
		return true
	}
	return videoExtensions[strings.ToLower(filepath.Ext(filename))]
}

// buildSoundStickerMediaTimeout bounds the ffmpeg/ffprobe work so a corrupt
// or oversized video cannot hang the command.
// maxSoundStickerInputSize is the largest video accepted as sound sticker
// input, checked before the media is downloaded into memory.
const maxSoundStickerInputSize = 50 * 1024 * 1024 // 50MB

// buildSoundStickerFromVideo converts a local video file into the WebP and Ogg
// parts of a sound sticker, syncing trim duration and auto-fitting the WebP
// under STICKER_MAX_SIZE_BYTES.
func buildSoundStickerFromVideo(ctx context.Context, inputPath, packName string, forceFull bool) ([]byte, []byte, float64, animatedDurationDecision, stickerConfig, error) {
	cfg := loadStickerConfig()
	ctx, cancel := context.WithTimeout(ctx, cfg.EncodeTimeout)
	defer cancel()

	probed, probeErr := helper.GetVideoDurationContext(ctx, inputPath)
	decision := resolveAnimatedDuration(probed, probeErr, forceFull, cfg)

	ogg, seconds, err := helper.ExtractSoundStickerAudio(ctx, inputPath, decision.TrimDuration)
	if err != nil {
		return nil, nil, 0, decision, cfg, err
	}

	passes := buildStickerEncodePasses(true, decision.TrimDuration, decision.EffectiveDuration, cfg.MaxSizeBytes)
	webp, err := encodeStickerWithAutoFit(cfg.MaxSizeBytes, passes, func(opts helper.StickerEncodeOptions) ([]byte, error) {
		return runStickerFFmpeg(ctx, inputPath, packName, opts)
	})
	if err != nil {
		return nil, nil, 0, decision, cfg, err
	}

	return webp, ogg, seconds, decision, cfg, nil
}

// resolveSoundStickerMedia finds a video source in the command message itself
// (video message or document containing a video) or in the quoted message.
func resolveSoundStickerMedia(msg *dto.ParsedMsg) (*whatsmeow.DownloadableMessage, dto.MediaType, string, bool) {
	if msg.MediaType == dto.MediaVideo && msg.Media != nil {
		return msg.Media, dto.MediaVideo, "", true
	}
	if msg.MediaType == dto.MediaDocument && msg.Media != nil {
		return msg.Media, dto.MediaDocument, msg.MediaFilename, true
	}

	if msg.QuotedMessage == nil {
		return nil, "", "", false
	}
	quotedMsg := helper.ParseQuotedMessage(msg.QuotedMessage)
	if quotedMsg.MediaType == dto.MediaVideo && quotedMsg.Media != nil {
		return quotedMsg.Media, dto.MediaVideo, "", true
	}
	if quotedMsg.MediaType == dto.MediaDocument && quotedMsg.Media != nil {
		return quotedMsg.Media, dto.MediaDocument, quotedMsg.MediaFilename, true
	}
	return nil, "", "", false
}

func HandleSoundSticker(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	forceFull, packName := parseStickerArgs(args)
	logutil.Debug(ctx, "Soundsticker command", "pack", resolveStickerPackName(packName), "forceFull", forceFull, "from", msg.From.String())

	media, mediaType, filename, ok := resolveSoundStickerMedia(msg)
	if !ok {
		logutil.Debug(ctx, "No media found for sound sticker", "from", msg.From.String())
		helper.SendTextMessage(ctx, c, msg.From, "Please send or reply to a video with this command to create a sound sticker.", buildQuotedMessage(msg))
		return
	}

	// size is the sender-declared length; an unknown type or missing length
	// stays 0 and is not rejected here.
	var size uint64
	switch m := (*media).(type) {
	case *waE2E.VideoMessage:
		size = m.GetFileLength()
	case *waE2E.DocumentMessage:
		size = m.GetFileLength()
	}
	if size > maxSoundStickerInputSize {
		helper.SendTextMessage(ctx, c, msg.From, fmt.Sprintf("Video too large (%.1f MB). Sound stickers accept videos up to %d MB; try a shorter or smaller video.", float64(size)/(1024*1024), maxSoundStickerInputSize/(1024*1024)), buildQuotedMessage(msg))
		return
	}

	helper.SendProcessingMessage(ctx, c, msg)
	mediaBytes, err := c.Download(ctx, *media)
	if err != nil {
		logutil.Error(ctx, "Error downloading media", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if mediaType == dto.MediaDocument && !isVideoDocument(filename, "", http.DetectContentType(mediaBytes)) {
		helper.SendTextMessage(ctx, c, msg.From, "Please send or reply to a video (not an image or GIF) to create a sound sticker.", buildQuotedMessage(msg))
		return
	}

	// For mkv/mov documents that sniff as application/octet-stream, fall back
	// to the filename extension.
	ext := ".mp4"
	if mediaType == dto.MediaDocument {
		sniffed := http.DetectContentType(mediaBytes)
		if sniffed == "application/octet-stream" {
			if e := filepath.Ext(filename); videoExtensions[strings.ToLower(e)] {
				ext = e
			}
		}
	}

	inputPath := helper.Temp(ext)
	defer os.Remove(inputPath)
	if err := os.WriteFile(inputPath, mediaBytes, 0644); err != nil {
		logutil.Error(ctx, "Error writing temp file", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	webp, ogg, seconds, decision, cfg, err := buildSoundStickerFromVideo(ctx, inputPath, packName, forceFull)
	if err != nil {
		if errors.Is(err, helper.ErrNoAudio) {
			helper.SendTextMessage(ctx, c, msg.From, "This video has no audio, so there is nothing to put in a sound sticker.", buildQuotedMessage(msg))
			return
		}
		var tooLarge *stickerTooLargeError
		if errors.As(err, &tooLarge) {
			sendStickerTooLargeError(ctx, c, msg, tooLarge)
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			logutil.Error(ctx, "Sound sticker encoding timed out", "timeout", cfg.EncodeTimeout.String(), "error", err)
		} else {
			logutil.Error(ctx, "Error building sound sticker", "error", err)
		}
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if err := helper.SendSoundStickerMessage(ctx, c, msg.From, webp, ogg, seconds, true, buildQuotedMessage(msg)); err != nil {
		logutil.Error(ctx, "Error sending sound sticker", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if svc := getStickerCollectionService(); svc != nil {
		webpCopy := append([]byte(nil), webp...)
		oggCopy := append([]byte(nil), ogg...)
		senderID := msg.Phone
		dur := seconds
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if _, err := svc.SaveBotSticker(bgCtx, senderID, webpCopy, true, oggCopy, dur); err != nil {
				logutil.Warn(bgCtx, "Failed to save bot sound sticker to collection", "error", err)
			}
		}()
	}

	sendStickerDurationNotice(ctx, c, msg, "/soundsticker", decision, cfg)
}
