package commands

import (
	"context"
	"fmt"
	"strings"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/services"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
)

type ReligionHandler struct {
	prayerService services.PrayerProvider
}

func NewReligionHandler(prayerService services.PrayerProvider) *ReligionHandler {
	return &ReligionHandler{
		prayerService: prayerService,
	}
}

func (h *ReligionHandler) HandlePrayer(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "Prayer schedule command", "args", args, "from", msg.From.String())
	if strings.TrimSpace(args) == "" {
		helper.SendTextMessage(ctx, c, msg.From, h.buildPrayerUsageMessage(ctx, msg.From.String(), store), msg.AsQuoted())
		return
	}

	parts := strings.SplitN(args, " ", 2)
	sub := strings.ToLower(parts[0])

	switch sub {
	case "subscribe", "sub":
		cityArg := ""
		if len(parts) > 1 {
			cityArg = strings.TrimSpace(parts[1])
		}
		h.handlePrayerSubscribe(ctx, c, msg, cityArg, store)
		return
	case "unsub", "unsubscribe":
		h.handlePrayerUnsubscribe(ctx, c, msg, store)
		return
	}

	if strings.HasPrefix(strings.ToLower(args), "listkota") {
		keyword := strings.TrimSpace(strings.TrimPrefix(args, "listkota"))
		if keyword == "" {
			helper.SendTextMessage(ctx, c, msg.From, "Please provide a keyword to search city", msg.AsQuoted())
			return
		}

		cities, err := h.prayerService.SearchCity(ctx, keyword)
		if err != nil {
			logutil.Error(ctx, "City search failed", "keyword", keyword, "error", err)
			helper.SendTextMessage(ctx, c, msg.From, "Error searching city", msg.AsQuoted())
			return
		}

		if len(cities) == 0 {
			logutil.Debug(ctx, "City search returned no results", "keyword", keyword)
			helper.SendTextMessage(ctx, c, msg.From, "City not found", msg.AsQuoted())
			return
		}

		res := "List Kota:\n"
		for _, city := range cities {
			res += fmt.Sprintf("- %s (ID: %s)\n", city.Lokasi, city.ID)
		}
		helper.SendTextMessage(ctx, c, msg.From, res, msg.AsQuoted())
		return
	}

	// Assuming args is city ID or name. Since API needs ID, we should probably search first if not ID.
	// But first try as keyword
	cities, err := h.prayerService.SearchCity(ctx, args)
	if err != nil {
		logutil.Error(ctx, "City lookup failed", "args", args, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}
	if len(cities) == 0 {
		logutil.Debug(ctx, "City lookup returned no results", "args", args)
		helper.SendTextMessage(ctx, c, msg.From, "City not found", msg.AsQuoted())
		return
	}

	schedule, err := h.prayerService.GetSchedule(ctx, cities[0].ID)
	if err != nil {
		logutil.Error(ctx, "Prayer schedule fetch failed", "cityID", cities[0].ID, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, "Error getting schedule", msg.AsQuoted())
		return
	}

	res := fmt.Sprintf("Jadwal Sholat %s\nTanggal: %s\n\n", cities[0].Lokasi, schedule.Date)
	res += fmt.Sprintf("Imsak: %s\n", schedule.Imsak)
	res += fmt.Sprintf("Subuh: %s\n", schedule.Fajr)
	res += fmt.Sprintf("Dzuhur: %s\n", schedule.Dhuhr)
	res += fmt.Sprintf("Ashar: %s\n", schedule.Asr)
	res += fmt.Sprintf("Maghrib: %s\n", schedule.Maghrib)
	res += fmt.Sprintf("Isya: %s", schedule.Isha)

	helper.SendTextMessage(ctx, c, msg.From, res, msg.AsQuoted())
}

func (h *ReligionHandler) handlePrayerSubscribe(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, cityArg string, store storage.Store) {
	logutil.Info(ctx, "Prayer subscribe", "city", cityArg, "jid", msg.From.String())
	if cityArg == "" {
		helper.SendTextMessage(ctx, c, msg.From, "Usage: /sholat subscribe <city>\nExample: /sholat subscribe Sleman", msg.AsQuoted())
		return
	}

	cities, err := h.prayerService.SearchCity(ctx, cityArg)
	if err != nil {
		logutil.Error(ctx, "Prayer subscribe: city lookup failed", "city", cityArg, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}
	if len(cities) == 0 {
		logutil.Debug(ctx, "Prayer subscribe: city not found", "city", cityArg)
		helper.SendTextMessage(ctx, c, msg.From, "City not found", msg.AsQuoted())
		return
	}
	city := cities[0]

	if err := store.SetPrayerSubscription(ctx, msg.From.String(), city.ID); err != nil {
		logutil.Error(ctx, "Prayer subscribe failed", "jid", msg.From.String(), "city", city.ID, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, fmt.Sprintf("Failed to subscribe: %v", err), msg.AsQuoted())
		return
	}

	helper.SendTextMessage(ctx, c, msg.From, fmt.Sprintf("✅ Subscribed to prayer notifications for: %s", city.Lokasi), msg.AsQuoted())
}

func (h *ReligionHandler) buildPrayerUsageMessage(ctx context.Context, jid string, store storage.Store) string {
	usage := "Usage:\n/sholat <city name>\n/sholat listkota <keyword>\n/sholat subscribe <city name>\n/sholat unsub"
	if store == nil {
		return usage
	}

	cityID, err := store.GetPrayerSubscription(ctx, jid)
	if err != nil {
		logutil.Error(ctx, "Failed to get prayer subscription", "jid", jid, "error", err)
		return usage
	}

	if cityID == "" {
		return usage + "\n\nSubscription Status: ❌ Not subscribed"
	}

	display := cityID
	if h.prayerService != nil {
		if city, err := h.prayerService.GetCityByID(ctx, cityID); err == nil && city != nil && city.Lokasi != "" {
			display = city.Lokasi
		}
	}

	return fmt.Sprintf("%s\n\nSubscription Status: ✅ Subscribed (%s)", usage, display)
}

func (h *ReligionHandler) handlePrayerUnsubscribe(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, store storage.Store) {
	logutil.Info(ctx, "Prayer unsubscribe", "jid", msg.From.String())
	if err := store.DeletePrayerSubscription(ctx, msg.From.String()); err != nil {
		logutil.Error(ctx, "Prayer unsubscribe failed", "jid", msg.From.String(), "error", err)
		helper.SendTextMessage(ctx, c, msg.From, fmt.Sprintf("Failed to unsubscribe: %v", err), msg.AsQuoted())
		return
	}

	helper.SendTextMessage(ctx, c, msg.From, "✅ Unsubscribed from prayer notifications", msg.AsQuoted())
}
