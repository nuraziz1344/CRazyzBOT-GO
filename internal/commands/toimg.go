package commands

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
)

const toImgTimeout = 60 * time.Second

func getSticker(msg *dto.ParsedMsg) *waE2E.StickerMessage {
	if msg.MediaType != dto.MediaSticker && msg.MediaType != dto.MediaAnimatedSticker && msg.QuotedMessage != nil {
		quoted := helper.ParseQuotedMessage(msg.QuotedMessage)
		msg = &quoted
	}
	if msg.Media == nil || (msg.MediaType != dto.MediaSticker && msg.MediaType != dto.MediaAnimatedSticker) {
		return nil
	}
	sticker, _ := (*msg.Media).(*waE2E.StickerMessage)
	return sticker
}

func HandleToImg(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "ToImg command", "from", msg.From.String())
	sticker := getSticker(msg)
	if sticker == nil {
		helper.SendTextMessage(ctx, c, msg.From, "Please send a sticker or reply to a sticker with this command.", &dto.Quoted{
			QuotedMessage: msg.Message,
			StanzaID:      &msg.StanzaID,
			Participant:   &msg.Participant,
		})
		return
	}

	helper.SendProcessingMessage(ctx, c, msg)

	convertCtx, cancel := context.WithTimeout(ctx, toImgTimeout)
	defer cancel()

	visual, err := c.Download(convertCtx, sticker)
	if err != nil {
		logutil.Error(ctx, "Failed to download sticker", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	sound := sticker.GetAudioMessage()
	var out []byte
	var animated bool
	if sound != nil {
		audio, downloadErr := c.Download(convertCtx, sound)
		if downloadErr != nil {
			logutil.Error(ctx, "Failed to download sticker audio", "error", downloadErr)
			helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
			return
		}
		out, err = soundStickerToMP4(convertCtx, visual, audio)
	} else {
		animated = isAnimated(convertCtx, visual)
		if animated {
			out, err = toMp4(convertCtx, visual)
		} else {
			out, err = toImg(convertCtx, visual)
		}
	}

	if err != nil {
		logutil.Error(ctx, "Failed to convert sticker", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	switch {
	case sound != nil:
		err = helper.SendVideoMessage(ctx, c, msg.From, &out, "", msg.AsQuoted())
	case animated:
		err = helper.SendGifMessage(ctx, c, msg.From, &out, msg.AsQuoted())
	default:
		err = helper.SendImageMessage(ctx, c, msg.From, &out, msg.AsQuoted())
	}

	if err != nil {
		logutil.Error(ctx, "Failed to send converted sticker", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
	}
}

func toImg(ctx context.Context, b []byte) ([]byte, error) {
	tempInput := helper.Temp(".webp")
	tempOutput := helper.Temp(".png")

	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}

	err = os.WriteFile(tempInput, b, 0644)
	if err != nil {
		return nil, err
	}

	defer os.Remove(tempInput)
	err = exec.CommandContext(ctx, ffmpeg, "-i", tempInput, tempOutput).Run()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ffmpeg toImg: %w (%v)", ctx.Err(), err)
		}
		return nil, err
	}

	defer os.Remove(tempOutput)
	b, err = os.ReadFile(tempOutput)
	if err != nil {
		return nil, err
	}

	return b, nil
}

func toMp4(ctx context.Context, b []byte) ([]byte, error) {
	tempInput := helper.Temp(".webp")
	tempOutput := helper.Temp(".mp4")

	iMagick, err := exec.LookPath("magick")
	if err != nil {
		return nil, err
	}

	err = os.WriteFile(tempInput, b, 0644)
	if err != nil {
		return nil, err
	}

	defer os.Remove(tempInput)
	err = exec.CommandContext(ctx, iMagick, "convert", tempInput, tempOutput).Run()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("magick toMp4: %w (%v)", ctx.Err(), err)
		}
		return nil, err
	}

	defer os.Remove(tempOutput)
	b, err = os.ReadFile(tempOutput)
	if err != nil {
		return nil, err
	}

	return b, nil
}

func isAnimated(ctx context.Context, b []byte) bool {
	iMagick, err := exec.LookPath("magick")
	if err != nil {
		return false
	}

	tempInput := helper.Temp(".webp")
	err = os.WriteFile(tempInput, b, 0644)
	if err != nil {
		return false
	}

	defer os.Remove(tempInput)
	out, err := exec.CommandContext(ctx, iMagick, "identify", tempInput).Output()
	if err != nil {
		return false
	}

	outputs := strings.Split(helper.TrimString(string(out)), "\n")
	return len(outputs) > 1
}
