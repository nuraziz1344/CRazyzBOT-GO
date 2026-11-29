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
)

const toImgTimeout = 60 * time.Second

func getSticker(msg *dto.ParsedMsg) (media *whatsmeow.DownloadableMessage) {
	if msg.MediaType == dto.MediaSticker || msg.MediaType == dto.MediaAnimatedSticker {
		return msg.Media
	}

	if msg.QuotedMessage != nil {
		quotedMsg := helper.ParseQuotedMessage(msg.QuotedMessage)
		if quotedMsg.MediaType == dto.MediaSticker || quotedMsg.MediaType == dto.MediaAnimatedSticker {
			return quotedMsg.Media
		}
	}
	return nil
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
	bytes, err := c.Download(ctx, *sticker)
	if err != nil {
		logutil.Error(ctx, "Failed to download sticker", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	convertCtx, cancel := context.WithTimeout(ctx, toImgTimeout)
	defer cancel()

	var out []byte
	animated := isAnimated(convertCtx, bytes)
	if animated {
		out, err = toMp4(convertCtx, bytes)
	} else {
		out, err = toImg(convertCtx, bytes)
	}

	if err != nil {
		logutil.Error(ctx, "Failed to convert sticker", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if animated {
		err = helper.SendGifMessage(ctx, c, msg.From, &out, msg.AsQuoted())
	} else {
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
