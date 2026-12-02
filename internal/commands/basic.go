package commands

import (
	"context"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
)

func HandlePing(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "Ping command invoked", "from", msg.From.String())
	helper.SendTextMessage(ctx, c, msg.From, "Pong!", &dto.Quoted{
		QuotedMessage: msg.Message,
		StanzaID:      &msg.StanzaID,
		Participant:   &msg.Participant,
	})
}

func HandleHelp(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	logutil.Debug(ctx, "Help command invoked", "from", msg.From.String())
	helper.SendTextMessage(ctx, c, msg.From, buildHelpMessage(msg), msg.AsQuoted())
}

func buildHelpMessage(msg *dto.ParsedMsg) string {
	helpText := `*CRazyzBOT Features*

	*General*
	- /help (h) - Show this menu
	- /ping - Check bot status

	*Media Tools*
	- /sticker (s, stiker) [pack name] - Convert image, video, or document media to sticker
	- /soundsticker (ss, soundstiker) - Create an animated sticker with sound from a video
	- /toimg - Convert stickers to images or GIFs, or stickers with sound to videos
	- /ocr - Extract text from an image

	*Sticker Collection*
	- /skatalog (sk, katalog, stickerkatalog) [page] - Browse popular and bot-created stickers
	- /sget (sg, getsticker) <id...> - Get up to 5 stickers by catalog ID
	- /srandom (sr, gacha, sgacha) [bot|umum|anim|sound] - Get a random sticker from the collection

	*Group Tools*
	- /tagall [message] - Mention everyone with optional message

	*Downloader*
	- /yts <query> - Search YouTube
	- /ytdl <url> - Download from supported video links
	- /ytdl2 (ytdlp) <url> - Download YouTube using yt-dlp
	- /ytdl3 <url> - Download YouTube using Tool77
	- /tiktok (t) <url> - Download TikTok media
	- /instagram (ig, igdl) <url> - Download Instagram media
	- /facebook (fb, fbdl) <url> - Download Facebook media
	- /twitter (x, twitterdl) <url> - Download Twitter/X media

	*Utilities*
	- /minecraft (mc) [host] - Check Minecraft server status
	- /cekresi <courier> <awb> - Track a shipment

	*Prayer Times*
	- /sholat <city> - Get prayer times (e.g., /sholat Jakarta)
	- /sholat listkota <keyword> - Search supported prayer cities
	- /sholat subscribe (sub) <city> - Subscribe to prayer notifications for a city
	- /sholat unsub (unsubscribe) - Unsubscribe from prayer notifications

	*Earthquake*
	- /gempa (earthquake, quake) - Show the last 3 recorded earthquakes
	- /gempa subscribe (sub) - Subscribe to earthquake alert notifications
	- /gempa unsub (unsubscribe) - Unsubscribe from earthquake notifications

	*Auto Features*
	- Send a sticker in private chat to auto-convert it with /toimg
	- Earthquake alerts and prayer reminders run automatically when configured for subscribed users`

	if isOwner(msg) {
		helpText += `

	*Owner*
	- /stats (status, stat) - Show bot uptime, subscribers, proxy pool, and runtime stats
	- /proxystatus (proxypool) - Show proxy pool breakdown by source
	- /proxytest - Test a random proxy from the pool`
	}

	return helpText
}
