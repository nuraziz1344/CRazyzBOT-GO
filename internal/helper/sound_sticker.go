package helper

import (
	"context"
	"fmt"
	"math"
	"time"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/logutil"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func BuildSoundStickerMessage(stickerUpload *whatsmeow.UploadResponse, audioUpload *whatsmeow.UploadResponse, audioSeconds float64, isAnimated bool, contextInfo *waE2E.ContextInfo) *waE2E.Message {
	seconds := uint32(math.Max(1, math.Ceil(audioSeconds)))
	audioMsg := &waE2E.AudioMessage{
		URL: proto.String(audioUpload.URL), DirectPath: proto.String(audioUpload.DirectPath),
		MediaKey: audioUpload.MediaKey, Mimetype: proto.String("audio/ogg; codecs=opus"),
		FileSHA256: audioUpload.FileSHA256, FileEncSHA256: audioUpload.FileEncSHA256,
		FileLength: proto.Uint64(audioUpload.FileLength), Seconds: proto.Uint32(seconds),
		MediaKeyTimestamp: proto.Int64(time.Now().Unix()),
	}
	stickerMsg := &waE2E.StickerMessage{
		URL: proto.String(stickerUpload.URL), DirectPath: proto.String(stickerUpload.DirectPath),
		FileSHA256: stickerUpload.FileSHA256, FileEncSHA256: stickerUpload.FileEncSHA256,
		MediaKey: stickerUpload.MediaKey, Mimetype: proto.String("image/webp"),
		FileLength: proto.Uint64(stickerUpload.FileLength), IsAnimated: proto.Bool(isAnimated),
		ContextInfo: contextInfo,
		Audio:       &waE2E.StickerMessage_AudioMessage{AudioMessage: audioMsg},
	}
	return &waE2E.Message{AudioStickerMessage: &waE2E.FutureProofMessage{
		Message: &waE2E.Message{StickerMessage: stickerMsg},
	}}
}

func SendSoundStickerMessage(ctx context.Context, c *whatsmeow.Client, from types.JID, stickerWebp []byte, audioOgg []byte, audioSeconds float64, isAnimated bool, quoted *dto.Quoted) error {
	stickerUpload, err := c.Upload(ctx, stickerWebp, whatsmeow.MediaImage)
	if err != nil {
		err = fmt.Errorf("upload sound sticker image: %w", err)
		logutil.Error(ctx, "Error uploading sound sticker image", "error", err, "to", from.String())
		return err
	}
	audioUpload, err := c.Upload(ctx, audioOgg, whatsmeow.MediaAudio)
	if err != nil {
		err = fmt.Errorf("upload sound sticker audio: %w", err)
		logutil.Error(ctx, "Error uploading sound sticker audio", "error", err, "to", from.String())
		return err
	}
	var contextInfo *waE2E.ContextInfo
	if quoted != nil {
		contextInfo = GenerateReplyContextInfo(quoted)
	}
	msg := BuildSoundStickerMessage(&stickerUpload, &audioUpload, audioSeconds, isAnimated, contextInfo)
	if _, err = c.SendMessage(ctx, from, msg); err != nil {
		err = fmt.Errorf("send sound sticker message: %w", err)
		logutil.Error(ctx, "Error sending sound sticker message", "error", err, "to", from.String())
		return err
	}
	return nil
}
