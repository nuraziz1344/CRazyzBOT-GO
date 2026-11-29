package commands

import (
	"context"
	"fmt"
	"time"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/proxy"
	"crazyzbot-go/internal/services"
	"crazyzbot-go/internal/services/downloader"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
)

const downloaderTimeout = 3 * time.Minute

type DownloaderHandler struct {
	service      *downloader.Service
	proxyManager *proxy.Manager
}

func NewDownloaderHandler(service *downloader.Service, proxyManager *proxy.Manager) *DownloaderHandler {
	return &DownloaderHandler{
		service:      service,
		proxyManager: proxyManager,
	}
}

func (h *DownloaderHandler) HandleYTSearch(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "YTSearch command", "query", args, "from", msg.From.String())
	if args == "" {
		helper.SendTextMessage(ctx, c, msg.From, "Usage: /yts <query>", msg.AsQuoted())
		return
	}

	res, err := h.service.Search(ctx, args, 5)
	if err != nil {
		logutil.Error(ctx, "YouTube search failed", "query", args, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if len(res) == 0 {
		helper.SendTextMessage(ctx, c, msg.From, "No results found", msg.AsQuoted())
		return
	}

	reply := "YouTube Search Results:\n"
	for i, video := range res {
		reply += fmt.Sprintf("%d. %s (%s)\n%s\n\n", i+1, video.Title, video.Uploader, video.Webpage)
	}
	reply += "Type /ytdl <url> to download."

	helper.SendTextMessage(ctx, c, msg.From, reply, msg.AsQuoted())
}

func (h *DownloaderHandler) HandleYTSearch2(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "YTSearch2 command", "query", args, "from", msg.From.String())
	if args == "" {
		helper.SendTextMessage(ctx, c, msg.From, "Usage: /yts2 <query>", msg.AsQuoted())
		return
	}

	res, err := h.service.SearchInvidious(ctx, args, 5)
	if err != nil {
		logutil.Error(ctx, "YouTube search (invidious) failed", "query", args, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if len(res) == 0 {
		helper.SendTextMessage(ctx, c, msg.From, "No results found", msg.AsQuoted())
		return
	}

	reply := "YouTube Search Results:\n\n"
	for i, video := range res {
		duration := formatDuration(int(video.Duration))
		reply += fmt.Sprintf("%d. %s\n   👤 %s • 🕒 %s\n   🔗 %s\n\n", i+1, video.Title, video.Uploader, duration, video.Webpage)
	}
	reply += "Type /ytdl <url> to download."

	helper.SendTextMessage(ctx, c, msg.From, reply, msg.AsQuoted())
}

func formatDuration(seconds int) string {
	if seconds <= 0 {
		return "0:00"
	}
	mins := seconds / 60
	secs := seconds % 60
	hours := mins / 60
	mins = mins % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, mins, secs)
	}
	return fmt.Sprintf("%d:%02d", mins, secs)
}

func (h *DownloaderHandler) HandleYoutubeDLP(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "YoutubeDLP command", "url", args, "from", msg.From.String())
	url := args
	if url == "" {
		helper.SendTextMessage(ctx, c, msg.From, "Usage: /ytdl2 <youtube-url>", msg.AsQuoted())
		return
	}

	helper.SendProcessingMessage(ctx, c, msg)

	dlCtx, cancel := context.WithTimeout(ctx, downloaderTimeout)
	defer cancel()

	result, err := h.service.DownloadYouTubeViaYtDlp(dlCtx, url)
	if err != nil {
		logutil.Error(ctx, "YoutubeDLP failed", "url", url, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if err := sendDownloadResult(ctx, c, msg, result, true); err != nil {
		logutil.Error(ctx, "YoutubeDLP send error", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}
}

func (h *DownloaderHandler) HandleYoutubeDL3(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "YoutubeDL3 command", "url", args, "from", msg.From.String())
	url := args
	if url == "" {
		helper.SendTextMessage(ctx, c, msg.From, "Usage: /ytdl3 <youtube-url>", msg.AsQuoted())
		return
	}

	helper.SendProcessingMessage(ctx, c, msg)

	dlCtx, cancel := context.WithTimeout(ctx, downloaderTimeout)
	defer cancel()

	result, err := h.service.DownloadYouTubeViaTool77(dlCtx, url)
	if err != nil {
		logutil.Error(ctx, "YoutubeDL3 failed", "url", url, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if err := sendDownloadResult(ctx, c, msg, result, true); err != nil {
		logutil.Error(ctx, "YoutubeDL3 send error", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}
}

func (h *DownloaderHandler) HandleDownloader(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "Download command", "url", args, "from", msg.From.String())
	url := args
	if url == "" {
		helper.SendTextMessage(ctx, c, msg.From, "Please provide a URL", msg.AsQuoted())
		return
	}

	helper.SendProcessingMessage(ctx, c, msg)

	dlCtx, cancel := context.WithTimeout(ctx, downloaderTimeout)
	defer cancel()

	results, err := h.service.Resolve(dlCtx, url)
	if err != nil {
		if err.Error() == "invalid URL" || err.Error() == "unsupported downloader URL" {
			logutil.Debug(ctx, "Download invalid or unsupported URL", "url", url, "error", err)
			helper.SendTextMessage(ctx, c, msg.From, "Invalid or unsupported URL.", msg.AsQuoted())
			return
		}
		logutil.Error(ctx, "Download resolve failed", "url", url, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}
	if len(results) == 0 {
		helper.SendTextMessage(ctx, c, msg.From, "No downloadable media found", msg.AsQuoted())
		return
	}

	for i, result := range results {
		if err := sendDownloadResult(ctx, c, msg, result, i == 0); err != nil {
			logutil.Error(ctx, "Downloader send error", "error", err)
			helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
			return
		}
	}
}

func (h *DownloaderHandler) HandleProxyStatus(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	if h.proxyManager == nil {
		helper.SendTextMessage(ctx, c, msg.From, "Proxy manager is not enabled. Set PROXY_ENABLED=true in your .env file.", msg.AsQuoted())
		return
	}

	stats := h.proxyManager.PoolStats()
	total, _ := stats["total"].(int)

	reply := fmt.Sprintf("📡 *Proxy Pool Status*\n\nTotal proxies: %d\n", total)
	reply += fmt.Sprintf("Last refresh: %s\n", stats["last_refresh"])

	if bySource, ok := stats["by_source"].(map[string]int); ok {
		reply += "\n*By source:*\n"
		for src, count := range bySource {
			reply += fmt.Sprintf("  • %s: %d\n", src, count)
		}
	}
	reply += fmt.Sprintf("\nPreferred country: %s\n", h.proxyManager.PreferredCountry())
	reply += "Type /proxytest to test a random proxy."

	helper.SendTextMessage(ctx, c, msg.From, reply, msg.AsQuoted())
}

func (h *DownloaderHandler) HandleProxyTest(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	if h.proxyManager == nil {
		helper.SendTextMessage(ctx, c, msg.From, "Proxy manager is not enabled.", msg.AsQuoted())
		return
	}

	proxy := h.proxyManager.GetRandom()
	if proxy == nil {
		helper.SendTextMessage(ctx, c, msg.From, "No proxies in pool. Try again later.", msg.AsQuoted())
		return
	}

	helper.SendTextMessage(ctx, c, msg.From, fmt.Sprintf("Testing proxy %s...", proxy.Address), msg.AsQuoted())
	if h.proxyManager.TestProxy(proxy.Address) {
		helper.SendTextMessage(ctx, c, msg.From, fmt.Sprintf("✅ Proxy %s is working!", proxy.Address), msg.AsQuoted())
	} else {
		helper.SendTextMessage(ctx, c, msg.From, fmt.Sprintf("❌ Proxy %s failed to respond.", proxy.Address), msg.AsQuoted())
	}
}

func sendDownloadResult(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, result *services.DownloadResult, includeCaption bool) error {
	caption := ""
	if includeCaption {
		caption = result.Caption
		if caption == "" {
			caption = result.Title
		}
	}

	switch result.Type {
	case "image":
		if caption != "" {
			return helper.SendImageMessageWithCaption(ctx, c, msg.From, &result.Buffer, caption, msg.AsQuoted())
		}
		return helper.SendImageMessage(ctx, c, msg.From, &result.Buffer, msg.AsQuoted())
	case "video":
		return helper.SendVideoMessage(ctx, c, msg.From, &result.Buffer, caption, msg.AsQuoted())
	case "audio":
		return helper.SendAudioMessage(ctx, c, msg.From, &result.Buffer, result.MimeType, result.Filename, msg.AsQuoted())
	case "document":
		return helper.SendDocumentMessage(ctx, c, msg.From, &result.Buffer, result.MimeType, result.Filename, caption, msg.AsQuoted())
	default:
		return fmt.Errorf("unsupported media type: %s", result.Type)
	}
}
