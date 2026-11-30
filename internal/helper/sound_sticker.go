package helper

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/logutil"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

type stickerAudioReference struct {
	client        *whatsmeow.Client
	chat          types.JID
	alternateChat types.JID
	id            types.MessageID
	visualHash    []byte
	audio         *waE2E.AudioMessage
}

// Quotes can omit the audio attachment, so keep references to the original sound stickers.
var recentStickerAudio struct {
	sync.Mutex
	entries [256]stickerAudioReference
	next    int
}

func RememberStickerAudio(client *whatsmeow.Client, chat, alternateChat types.JID, id types.MessageID, sticker *waE2E.StickerMessage) {
	audio := sticker.GetAudioMessage()
	if client == nil || chat.IsEmpty() || id == "" || len(sticker.GetFileSHA256()) == 0 ||
		audio.GetDirectPath() == "" || len(audio.GetFileSHA256()) == 0 {
		return
	}
	entry := stickerAudioReference{
		client:        client,
		chat:          chat.ToNonAD(),
		alternateChat: alternateChat.ToNonAD(),
		id:            id,
		visualHash:    bytes.Clone(sticker.GetFileSHA256()),
		audio:         audio,
	}
	recentStickerAudio.Lock()
	defer recentStickerAudio.Unlock()
	recentStickerAudio.entries[recentStickerAudio.next] = entry
	recentStickerAudio.next = (recentStickerAudio.next + 1) % len(recentStickerAudio.entries)
}

func FindStickerAudio(client *whatsmeow.Client, chat types.JID, id types.MessageID, visualHash []byte) *waE2E.AudioMessage {
	if client == nil || chat.IsEmpty() || id == "" || len(visualHash) == 0 {
		return nil
	}
	chat = chat.ToNonAD()
	recentStickerAudio.Lock()
	defer recentStickerAudio.Unlock()
	for offset := 1; offset <= len(recentStickerAudio.entries); offset++ {
		index := (recentStickerAudio.next + len(recentStickerAudio.entries) - offset) % len(recentStickerAudio.entries)
		entry := recentStickerAudio.entries[index]
		if entry.client == client && entry.id == id && (entry.chat == chat || entry.alternateChat == chat) &&
			bytes.Equal(entry.visualHash, visualHash) {
			return entry.audio
		}
	}
	return nil
}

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
	result, err := c.SendMessage(ctx, from, msg)
	if err != nil {
		err = fmt.Errorf("send sound sticker message: %w", err)
		logutil.Error(ctx, "Error sending sound sticker message", "error", err, "to", from.String())
		return err
	}
	sticker, _ := ParseStickerMedia(msg)
	RememberStickerAudio(c, from, result.Chat, result.ID, sticker)
	return nil
}
