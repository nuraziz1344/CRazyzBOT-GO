package handler

import (
	"context"
	"strings"
	"time"

	"crazyzbot-go/internal/commands"
	"crazyzbot-go/internal/config"
	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/services/stickercollection"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type BotHandler struct {
	client         *whatsmeow.Client
	registry       *commands.Registry
	stickerService *stickercollection.Service
}

func NewBotHandler(client *whatsmeow.Client, _ *config.Config, registry *commands.Registry) *BotHandler {
	return &BotHandler{
		client:   client,
		registry: registry,
	}
}

// SetStickerCollectionService attaches an optional sticker collection service for
// tracking incoming stickers asynchronously.
func (h *BotHandler) SetStickerCollectionService(svc *stickercollection.Service) {
	if h == nil {
		return
	}
	h.stickerService = svc
}

func (h *BotHandler) EventHandler(evt any) {
	switch v := evt.(type) {
	case *events.Message:
		h.handleMessage(v)
	case *events.Connected:
		logutil.Lifecycle(context.Background(), "BOT Connected!")
	}
}

func (h *BotHandler) handleMessage(msg *events.Message) {
	// Inject logID and request-scoped logger into context for traceability
	ctx := logutil.WithLogID(context.Background())

	parsedMsg, ok := parseMessage(ctx, h.client, msg)
	if !ok {
		return
	}
	if parsedMsg.Media != nil && *parsedMsg.Media != nil {
		if sticker, ok := (*parsedMsg.Media).(*waE2E.StickerMessage); ok {
			if sticker.GetAudioMessage() != nil {
				alternateChat := msg.Info.RecipientAlt
				if !msg.Info.IsFromMe && !msg.Info.IsGroup {
					alternateChat = msg.Info.SenderAlt
				}
				helper.RememberStickerAudio(h.client, parsedMsg.From, alternateChat, parsedMsg.StanzaID, sticker)
			}

			if !msg.Info.IsFromMe && h.stickerService != nil && len(sticker.GetFileSHA256()) > 0 {
				svc := h.stickerService
				senderID := parsedMsg.Phone
				visualSHA := append([]byte(nil), sticker.GetFileSHA256()...)
				audio := sticker.GetAudioMessage()
				var audioSHA []byte
				var audioSeconds float64
				if audio != nil {
					audioSHA = append([]byte(nil), audio.GetFileSHA256()...)
					audioSeconds = float64(audio.GetSeconds())
				}
				isAnimated := sticker.GetIsAnimated() || audio != nil
				go func() {
					bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					if _, _, err := svc.TrackAndMaybeCollect(
						bgCtx,
						senderID,
						visualSHA,
						audioSHA,
						isAnimated,
						audioSeconds,
						func(dlCtx context.Context) ([]byte, []byte, error) {
							webp, err := h.client.Download(dlCtx, sticker)
							if err != nil {
								return nil, nil, err
							}
							var audioBytes []byte
							if audio != nil {
								audioBytes, err = h.client.Download(dlCtx, audio)
								if err != nil {
									return nil, nil, err
								}
							}
							return webp, audioBytes, nil
						},
					); err != nil {
						logutil.Warn(bgCtx, "Failed to track incoming sticker", "error", err)
					}
				}()
			}
		}
	}

	logutil.Debug(ctx, "Incoming message",
		"msgID", parsedMsg.StanzaID,
		"from", parsedMsg.From,
		"sender", parsedMsg.Phone,
		"pushName", parsedMsg.PushName,
	)

	h.client.MarkRead(context.Background(), []types.MessageID{types.MessageID(msg.Info.ID)}, time.Now(), msg.Info.Chat, msg.Info.Sender)
	h.registry.Handle(ctx, h.client, parsedMsg)
}

func parseMessage(ctx context.Context, client *whatsmeow.Client, msg *events.Message) (*dto.ParsedMsg, bool) {
	if time.Since(msg.Info.Timestamp).Seconds() > 60 {
		return nil, false
	}

	sender := helper.GetSenderPhone(msg.Info)
	pushName := msg.Info.PushName
	message := msg.Message
	var body string
	var groupInfo *types.GroupInfo
	var quotedMessage *waE2E.Message
	var quotedStanzaID *types.MessageID
	var quotedParticipant *string
	var media whatsmeow.DownloadableMessage
	var mediaType dto.MediaType
	var mediaFilename string

	if strings.Contains(msg.Info.Chat.String(), "@g.us") {
		info, err := client.GetGroupInfo(context.Background(), msg.Info.Chat)
		if err != nil {
			logutil.Warn(ctx, "Error getting group info", "error", err, "chat", msg.Info.Chat.String())
			return nil, false
		}
		groupInfo = info
	}

	if message.ViewOnceMessage != nil {
		message = message.ViewOnceMessage.Message
	} else if message.DocumentWithCaptionMessage != nil {
		message = message.DocumentWithCaptionMessage.Message
	}

	switch {
	case message.Conversation != nil:
		body = message.GetConversation()
	case message.ExtendedTextMessage != nil:
		body = message.ExtendedTextMessage.GetText()
		quotedMessage, quotedStanzaID, quotedParticipant = extractQuotedContext(message.ExtendedTextMessage.GetContextInfo())
	case message.ImageMessage != nil:
		mediaType = "image"
		body = message.ImageMessage.GetCaption()
		media = message.ImageMessage
	case message.VideoMessage != nil:
		mediaType = "video"
		body = message.VideoMessage.GetCaption()
		media = message.VideoMessage
	case message.DocumentMessage != nil:
		mediaType = "document"
		media = message.DocumentMessage
		mediaFilename = message.DocumentMessage.GetFileName()
		if mediaFilename == "" {
			mediaFilename = message.DocumentMessage.GetTitle()
		}
		if message.DocumentMessage.GetTitle() != message.DocumentMessage.GetCaption() {
			body = message.DocumentMessage.GetCaption()
		}
	default:
		if sticker, kind := helper.ParseStickerMedia(message); sticker != nil {
			media, mediaType = sticker, kind
			quotedMessage, quotedStanzaID, quotedParticipant = extractQuotedContext(sticker.GetContextInfo())
		}
	}

	parsedMsg := &dto.ParsedMsg{
		StanzaID: msg.Info.ID,
		Message:  message,

		QuotedMessage:     quotedMessage,
		QuotedStanzaID:    quotedStanzaID,
		QuotedParticipant: quotedParticipant,

		From:        msg.Info.Chat,
		Sender:      msg.Info.Sender,
		Participant: sender + "@s.whatsapp.net",

		IsGroup:   strings.Contains(msg.Info.Chat.String(), "@g.us"),
		GroupInfo: groupInfo,

		PushName: pushName,
		Phone:    sender,

		Timestamp:     msg.Info.Timestamp,
		Body:          helper.TrimString(body),
		Media:         &media,
		MediaType:     mediaType,
		MediaFilename: mediaFilename,
	}

	return parsedMsg, true
}

func extractQuotedContext(contextInfo *waE2E.ContextInfo) (*waE2E.Message, *types.MessageID, *string) {
	quotedMessage := contextInfo.GetQuotedMessage()
	if quotedMessage == nil {
		return nil, nil, nil
	}
	return quotedMessage, contextInfo.StanzaID, contextInfo.Participant
}
