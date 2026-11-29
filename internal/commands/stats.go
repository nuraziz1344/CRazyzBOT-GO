package commands

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/proxy"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
)

type proxyStatsProvider interface {
	Stats() proxy.Stats
}

// StatsHandler handles the owner-only /stats command.
type StatsHandler struct {
	startedAt  time.Time
	proxyStats proxyStatsProvider
	nowFunc    func() time.Time
}

// NewStatsHandler creates a StatsHandler initialized with the bot start time
// and optional proxy manager.
func NewStatsHandler(startedAt time.Time, proxyManager *proxy.Manager) *StatsHandler {
	var provider proxyStatsProvider
	if proxyManager != nil {
		provider = proxyManager
	}
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	return &StatsHandler{
		startedAt:  startedAt,
		proxyStats: provider,
		nowFunc:    time.Now,
	}
}

// HandleStats handles the owner-only /stats command to display bot health,
// uptime, subscriber counts, proxy pool status, and runtime metrics.
func (h *StatsHandler) HandleStats(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	if msg == nil {
		return
	}

	if !isOwner(msg) {
		logutil.Debug(ctx, "Unauthorized /stats attempt", "from", msg.From.String(), "phone", msg.Phone)
		helper.SendTextMessage(ctx, c, msg.From, "❌ This command is restricted to the bot owner.", msg.AsQuoted())
		return
	}

	connected := c != nil && c.IsConnected()
	reply, err := h.buildStatsMessage(ctx, store, connected)
	if err != nil {
		logutil.Error(ctx, "Failed to build stats message", "error", err)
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

func (h *StatsHandler) buildStatsMessage(ctx context.Context, store storage.Store, connected bool) (string, error) {
	prayerSubs, err := store.ListPrayerSubscriptions(ctx)
	if err != nil {
		return "", fmt.Errorf("list prayer subscriptions: %w", err)
	}

	earthquakeSubs, err := store.ListEarthquakeSubscriptions(ctx)
	if err != nil {
		return "", fmt.Errorf("list earthquake subscriptions: %w", err)
	}

	now := h.nowFunc()
	uptime := formatUptime(now.Sub(h.startedAt))

	connStatus := "Disconnected"
	if connected {
		connStatus = "Connected"
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	allocMB := float64(mem.Alloc) / (1024 * 1024)
	sysMB := float64(mem.Sys) / (1024 * 1024)

	var b strings.Builder
	b.WriteString("📊 *Bot Stats*\n\n")
	fmt.Fprintf(&b, "⏱️ *Uptime:* %s\n", uptime)
	fmt.Fprintf(&b, "🔌 *WhatsApp:* %s\n\n", connStatus)

	b.WriteString("👥 *Subscribers*\n")
	fmt.Fprintf(&b, "• 🕌 Prayer Reminders: %d\n", len(prayerSubs))
	fmt.Fprintf(&b, "• 🌋 Earthquake Alerts: %d\n\n", len(earthquakeSubs))

	b.WriteString("📡 *Proxy Pool*\n")
	if h.proxyStats == nil {
		b.WriteString("• Status: Disabled\n\n")
	} else {
		ps := h.proxyStats.Stats()
		state := "Active"
		if ps.Refreshing {
			state = "Refreshing..."
		} else if ps.Checking {
			state = "Checking stored proxies..."
		} else if ps.ActiveCount == 0 {
			state = "Empty"
		}
		if ps.PreferredCountry != "" {
			fmt.Fprintf(&b, "• Status: %s (%s)\n", state, ps.PreferredCountry)
		} else {
			fmt.Fprintf(&b, "• Status: %s\n", state)
		}
		fmt.Fprintf(&b, "• Active Proxies: %d\n", ps.ActiveCount)

		switch {
		case !ps.LastCrawl.FinishedAt.IsZero():
			fmt.Fprintf(&b, "• Last Crawl: %s (%d/%d reachable, %d/%d sources)\n",
				formatAge(now.Sub(ps.LastCrawl.FinishedAt)),
				ps.LastCrawl.Reachable,
				ps.LastCrawl.Tested,
				ps.LastSourcesOK,
				ps.TotalSources,
			)
		case !ps.LastRefresh.IsZero():
			fmt.Fprintf(&b, "• Last Crawl: %s (persisted)\n", formatAge(now.Sub(ps.LastRefresh)))
		case ps.Refreshing:
			b.WriteString("• Last Crawl: Pending\n")
		default:
			b.WriteString("• Last Crawl: Never\n")
		}

		if ps.RefreshInterval > 0 {
			fmt.Fprintf(&b, "• Refresh Interval: %s\n", formatInterval(ps.RefreshInterval))
		}
		if ps.CheckInterval > 0 {
			switch {
			case !ps.LastStoredCheck.FinishedAt.IsZero():
				fmt.Fprintf(&b, "• Last Stored Proxy Check: %s (%d/%d reachable)\n",
					formatAge(now.Sub(ps.LastStoredCheck.FinishedAt)),
					ps.LastStoredCheck.Reachable,
					ps.LastStoredCheck.Tested,
				)
			case ps.Checking:
				b.WriteString("• Last Stored Proxy Check: In progress\n")
			default:
				b.WriteString("• Last Stored Proxy Check: Never\n")
			}
			fmt.Fprintf(&b, "• Stored Proxy Check Interval: %s\n", formatInterval(ps.CheckInterval))
		} else {
			b.WriteString("• Stored Proxy Checker: Disabled\n")
		}
		b.WriteString("\n")
	}

	b.WriteString("⚙️ *Runtime*\n")
	fmt.Fprintf(&b, "• Memory: %.1f MB (Sys: %.1f MB)\n", allocMB, sysMB)
	fmt.Fprintf(&b, "• Goroutines: %d\n", runtime.NumGoroutine())
	fmt.Fprintf(&b, "• Go: %s", runtime.Version())

	return b.String(), nil
}

func formatUptime(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSeconds := int64(d.Seconds())
	days := totalSeconds / 86400
	hours := (totalSeconds % 86400) / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60

	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %dm %ds", days, hours, minutes, seconds)
	case hours > 0:
		return fmt.Sprintf("%dh %dm %ds", hours, minutes, seconds)
	case minutes > 0:
		return fmt.Sprintf("%dm %ds", minutes, seconds)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

func formatAge(d time.Duration) string {
	if d < time.Second {
		return "just now"
	}
	totalSeconds := int64(d.Seconds())
	switch {
	case totalSeconds < 60:
		return fmt.Sprintf("%ds ago", totalSeconds)
	case totalSeconds < 3600:
		return fmt.Sprintf("%dm ago", totalSeconds/60)
	case totalSeconds < 86400:
		hours := totalSeconds / 3600
		mins := (totalSeconds % 3600) / 60
		if mins > 0 {
			return fmt.Sprintf("%dh %dm ago", hours, mins)
		}
		return fmt.Sprintf("%dh ago", hours)
	default:
		days := totalSeconds / 86400
		hours := (totalSeconds % 86400) / 3600
		if hours > 0 {
			return fmt.Sprintf("%dd %dh ago", days, hours)
		}
		return fmt.Sprintf("%dd ago", days)
	}
}

func formatInterval(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	totalSeconds := int64(d.Seconds())
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60

	var parts []string
	if hours > 0 {
		parts = append(parts, fmt.Sprintf("%dh", hours))
	}
	if minutes > 0 {
		parts = append(parts, fmt.Sprintf("%dm", minutes))
	}
	if seconds > 0 || len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("%ds", seconds))
	}
	return strings.Join(parts, " ")
}
