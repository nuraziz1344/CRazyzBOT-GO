package commands

import (
	"context"
	"fmt"
	"os"
	"strings"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
)

// HandleSubs handles the owner-only /subs command to display subscriber counts.
func HandleSubs(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	if msg == nil {
		return
	}

	if !isOwner(msg) {
		logutil.Debug(ctx, "Unauthorized /subs attempt", "from", msg.From.String(), "phone", msg.Phone)
		helper.SendTextMessage(ctx, c, msg.From, "❌ This command is restricted to the bot owner.", msg.AsQuoted())
		return
	}

	reply, err := buildSubsCountMessage(ctx, store)
	if err != nil {
		logutil.Error(ctx, "Failed to list subscriptions", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	helper.SendTextMessage(ctx, c, msg.From, reply, msg.AsQuoted())
}

func isOwner(msg *dto.ParsedMsg) bool {
	if msg == nil {
		return false
	}

	owner := normalizePhone(os.Getenv("OWNER_NUMBER"))
	if owner == "" {
		return false
	}

	return normalizePhone(msg.Phone) == owner || normalizePhone(msg.Sender.User) == owner
}

func normalizePhone(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "@"); idx != -1 {
		s = s[:idx]
	}
	s = strings.TrimPrefix(s, "+")
	return strings.TrimSpace(s)
}

func buildSubsCountMessage(ctx context.Context, store storage.Store) (string, error) {
	prayerSubs, err := store.ListPrayerSubscriptions(ctx)
	if err != nil {
		return "", fmt.Errorf("list prayer subscriptions: %w", err)
	}

	earthquakeSubs, err := store.ListEarthquakeSubscriptions(ctx)
	if err != nil {
		return "", fmt.Errorf("list earthquake subscriptions: %w", err)
	}

	return fmt.Sprintf(
		"📊 *Subscriber Count*\n\n🕌 Prayer Reminders: %d\n🌋 Earthquake Alerts: %d",
		len(prayerSubs),
		len(earthquakeSubs),
	), nil
}
