package handler

import (
	"testing"

	"crazyzbot-go/internal/commands"
	"crazyzbot-go/internal/config"
	"crazyzbot-go/internal/services/stickercollection"
)

func TestBotHandlerSetStickerCollectionService(t *testing.T) {
	var nilHandler *BotHandler
	nilHandler.SetStickerCollectionService(nil)

	h := NewBotHandler(nil, &config.Config{}, commands.NewRegistry(nil))
	if h.stickerService != nil {
		t.Fatalf("expected nil stickerService initially")
	}

	svc := stickercollection.NewService(nil, stickercollection.Config{})
	h.SetStickerCollectionService(svc)
	if h.stickerService != svc {
		t.Fatalf("expected stickerService to be set")
	}

	h.SetStickerCollectionService(nil)
	if h.stickerService != nil {
		t.Fatalf("expected stickerService to be cleared when set to nil")
	}
}
