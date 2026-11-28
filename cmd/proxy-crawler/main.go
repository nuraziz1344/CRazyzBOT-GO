package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/joho/godotenv/autoload"

	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/proxy"
	"crazyzbot-go/internal/storage"
)

func main() {
	logutil.InitJSONLogger(os.Getenv("LOG_LEVEL"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	country := os.Getenv("PROXY_COUNTRY")
	if country == "" {
		country = "ID"
	}

	fmt.Printf("🚀 Starting proxy crawler (preferred country: %s)\n\n", country)

	dsn := os.Getenv("POSTGRES_DSN")
	if dsn == "" {
		slog.Error("POSTGRES_DSN is required to persist the proxy pool")
		os.Exit(1)
	}
	store, err := storage.NewPostgresSubscriptionStore(ctx, dsn)
	if err != nil {
		slog.Error("Failed to initialize PostgreSQL storage", "error", err)
		os.Exit(1)
	}
	defer store.Close()

	pm := proxy.NewManager(country, 30*time.Minute)
	pm.SetStore(store)
	pm.Refresh(ctx)

	stats := pm.PoolStats()
	fmt.Printf("📊 Pool stats:\n")
	fmt.Printf("   Total proxies: %d\n", stats["total"])
	fmt.Printf("   Last refresh:  %s\n", stats["last_refresh"])
	if bySource, ok := stats["by_source"].(map[string]int); ok {
		fmt.Printf("   By source:\n")
		for src, count := range bySource {
			fmt.Printf("     • %s: %d\n", src, count)
		}
	}
	fmt.Println()

	fmt.Println("🔍 Sampling random proxies (Indonesian-first):")
	for i := 0; i < 10; i++ {
		p := pm.GetRandomCountry(true)
		if p == nil {
			break
		}
		fmt.Printf("   %d. %s (source: %s)\n", i+1, p.Address, p.Source)
	}

	fmt.Println("\n🧪 Testing proxies (5s timeout each)...")
	testCount, passCount := 0, 0
	for i := 0; i < 10; i++ {
		p := pm.GetRandom()
		if p == nil {
			break
		}
		testCount++
		if pm.TestProxy(p.Address) {
			passCount++
			fmt.Printf("   ✅ %s\n", p.Address)
		} else {
			fmt.Printf("   ❌ %s\n", p.Address)
		}
	}
	fmt.Printf("\n📈 Test results: %d/%d proxies working\n", passCount, testCount)
}
