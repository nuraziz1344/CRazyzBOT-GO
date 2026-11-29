package commands

import (
	"context"
	"os"
	"time"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/services/ocr"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
)

const ocrTimeout = 60 * time.Second

func HandleOCR(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "OCR command", "from", msg.From.String())
	var media *whatsmeow.DownloadableMessage

	if msg.MediaType == dto.MediaImage {
		media = msg.Media
	} else if msg.QuotedMessage != nil {
		quoted := helper.ParseQuotedMessage(msg.QuotedMessage)
		if quoted.MediaType == dto.MediaImage {
			media = quoted.Media
		}
	}

	if media == nil {
		helper.SendTextMessage(ctx, c, msg.From, "Please send/reply to an image with /ocr", msg.AsQuoted())
		return
	}

	helper.SendProcessingMessage(ctx, c, msg)
	data, err := c.Download(ctx, *media)
	if err != nil {
		logutil.Error(ctx, "OCR download failed", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	// Save to temp
	tempFile := helper.Temp(".jpg")
	err = os.WriteFile(tempFile, data, 0644)
	if err != nil {
		logutil.Error(ctx, "OCR temp file write failed", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}
	defer os.Remove(tempFile)

	ocrCtx, cancel := context.WithTimeout(ctx, ocrTimeout)
	defer cancel()

	text, err := ocr.RecognizeContext(ocrCtx, tempFile)
	if err != nil {
		logutil.Error(ctx, "OCR recognition failed", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if text == "" {
		text = "No text detected."
	}

	helper.SendTextMessage(ctx, c, msg.From, text, msg.AsQuoted())
}
