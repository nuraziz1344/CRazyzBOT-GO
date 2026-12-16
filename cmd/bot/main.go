package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/joho/godotenv/autoload"
	"github.com/mdp/qrterminal"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"

	"crazyzbot-go/internal/commands"
	"crazyzbot-go/internal/config"
	"crazyzbot-go/internal/handler"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/proxy"
	"crazyzbot-go/internal/services/downloader"
	"crazyzbot-go/internal/services/earthquake"
	"crazyzbot-go/internal/services/minecraft"
	"crazyzbot-go/internal/services/prayer"
	"crazyzbot-go/internal/services/shipping"
	"crazyzbot-go/internal/services/stickercollection"
	"crazyzbot-go/internal/storage"
)

func main() {
	startedAt := time.Now()
	logutil.InitJSONLogger(os.Getenv("LOG_LEVEL"))
	cfg := config.LoadConfig()

	logutil.Lifecycle(context.Background(), "Starting BOT...")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dbLog := logutil.NewWaLogger("Database", cfg.LogLevel)

	// Create a new Postgres-backed whatsmeow session store
	db, err := sqlstore.New(context.Background(), "pgx", cfg.PostgresDSN, dbLog)
	if err != nil {
		slog.Error("Failed to connect to database", "error", err)
		os.Exit(1)
	}

	deviceStore, err := db.GetFirstDevice(context.Background())
	if err != nil {
		slog.Error("Failed to get device store", "error", err)
		os.Exit(1)
	}

	// Log levels: ERROR, WARN, INFO, DEBUG
	clientLog := logutil.NewWaLogger("Client", "WARN")
	client := whatsmeow.NewClient(deviceStore, clientLog)

	// Initialize Services
	minecraftService := minecraft.NewService()
	prayerService := prayer.NewService()
	shippingService := shipping.NewService(os.Getenv("BINDERBYTE_API_KEY"))

	// Initialize application storage, including the persisted proxy pool.
	subscriptionStore, err := storage.NewPostgresSubscriptionStore(context.Background(), cfg.PostgresDSN)
	if err != nil {
		slog.Error("Failed to initialize subscription storage", "error", err)
		os.Exit(1)
	}
	defer subscriptionStore.Close()

	// Initialize optional proxy manager for downloader
	var proxyManager *proxy.Manager
	var downloaderOpts []downloader.ServiceOption
	if cfg.ProxyEnabled {
		proxyManager = proxy.NewManager(cfg.ProxyCountry, cfg.ProxyRefreshInterval)
		proxyManager.SetStore(subscriptionStore)
		proxyManager.Start(ctx, cfg.ProxyCheckInterval)
		logutil.Lifecycle(ctx, "Proxy manager started", "country", cfg.ProxyCountry, "refresh", cfg.ProxyRefreshInterval.String(), "check", cfg.ProxyCheckInterval.String())
		downloaderOpts = append(downloaderOpts, downloader.WithProxyManager(proxyManager))
	}
	downloaderService := downloader.NewService(downloaderOpts...)
	earthquakeService := earthquake.NewServiceWithConfig(earthquake.Config{
		MinMagnitude: cfg.EarthquakeMinMagnitude,
		MaxEventAge:  cfg.EarthquakeMaxEventAge,
	})
	stickerService := stickercollection.NewService(subscriptionStore, stickercollection.LoadConfigFromEnv())
	commands.SetStickerCollectionService(stickerService)

	// Initialize Handlers
	gameHandler := commands.NewGameHandler(minecraftService)
	religionHandler := commands.NewReligionHandler(prayerService)
	utilityHandler := commands.NewUtilityHandler(shippingService)
	downloaderHandler := commands.NewDownloaderHandler(downloaderService, proxyManager)
	statsHandler := commands.NewStatsHandler(startedAt, proxyManager)
	stickerCollectionHandler := commands.NewStickerCollectionHandler(stickerService)

	// Register commands
	registry := commands.NewRegistry(subscriptionStore)
	registry.Register("ping", commands.HandlePing)
	registry.Register("help", commands.HandleHelp, "h")
	registry.Register("sticker", commands.HandleSticker, "s", "stiker")
	registry.Register("soundsticker", commands.HandleSoundSticker, "ss", "soundstiker")
	registry.Register("toimg", commands.HandleToImg)
	registry.Register("skatalog", stickerCollectionHandler.HandleCatalog, "sk", "katalog", "stickerkatalog")
	registry.Register("sget", stickerCollectionHandler.HandleGetSticker, "sg", "getsticker")
	registry.Register("srandom", stickerCollectionHandler.HandleRandomSticker, "sr", "gacha", "sgacha")
	registry.Register("tagall", commands.HandleTagAll, "all", "everyone")

	registry.Register("minecraft", gameHandler.HandleMinecraft, "mc")
	registry.Register("sholat", religionHandler.HandlePrayer, "jadwalsholat")
	registry.Register("cekresi", utilityHandler.HandleResi)

	registry.Register("yts", downloaderHandler.HandleYTSearch)
	registry.Register("yts2", downloaderHandler.HandleYTSearch2)
	registry.Register("ytdl3", downloaderHandler.HandleYoutubeDL3)
	registry.Register("ytdl", downloaderHandler.HandleDownloader)
	registry.Register("ytdl2", downloaderHandler.HandleYoutubeDLP, "ytdlp")
	registry.Register("tiktok", downloaderHandler.HandleDownloader, "t")
	registry.Register("instagram", downloaderHandler.HandleDownloader, "ig", "igdl")
	registry.Register("facebook", downloaderHandler.HandleDownloader, "fb", "fbdl")
	registry.Register("twitter", downloaderHandler.HandleDownloader, "x", "twitterdl")

	registry.Register("ocr", commands.HandleOCR)
	registry.Register("gempa", commands.HandleEarthquake, "earthquake", "quake")

	registry.Register("proxystatus", downloaderHandler.HandleProxyStatus, "proxypool")
	registry.Register("proxytest", downloaderHandler.HandleProxyTest)
	registry.Register("stats", statsHandler.HandleStats, "status", "stat")

	// Initialize Handler
	botHandler := handler.NewBotHandler(client, cfg, registry)
	botHandler.SetStickerCollectionService(stickerService)
	client.AddEventHandler(botHandler.EventHandler)

	if client.Store.ID == nil {
		// No ID stored, new login
		qrChan, _ := client.GetQRChannel(context.Background())
		err = client.Connect()
		if err != nil {
			slog.Error("Failed to connect", "error", err)
			os.Exit(1)
		}
		for evt := range qrChan {
			switch evt.Event {
			case "code":
				qrterminal.GenerateHalfBlock(evt.Code, qrterminal.L, os.Stdout)
				logutil.Lifecycle(ctx, "QR code generated", "code", evt.Code)
			case "success":
				logutil.Lifecycle(ctx, "WhatsApp login successful", "event", evt.Event)
			case "timeout":
				slog.Warn("WhatsApp QR login timed out", "event", evt.Event)
			case "error":
				slog.Error("WhatsApp QR login error", "event", evt.Event, "error", evt.Error)
			default:
				if evt.Error != nil {
					slog.Warn("WhatsApp login event", "event", evt.Event, "error", evt.Error)
				} else {
					logutil.Lifecycle(ctx, "WhatsApp login event", "event", evt.Event)
				}
			}
		}
	} else {
		err = client.Connect()
		if err != nil {
			slog.Error("Failed to connect", "error", err)
			os.Exit(1)
		}
	}

	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM, syscall.SIGINT)

	earthquake.StartScheduler(ctx, client, earthquakeService, subscriptionStore)
	prayer.StartScheduler(ctx, client, prayerService, subscriptionStore)
	ytDlpUpdaterDone := downloader.StartYtDlpUpdater(ctx)

	<-c
	cancel()

	client.Disconnect()
	<-ytDlpUpdaterDone
}
