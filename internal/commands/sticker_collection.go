package commands

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"

	"crazyzbot-go/internal/dto"
	"crazyzbot-go/internal/helper"
	"crazyzbot-go/internal/logutil"
	"crazyzbot-go/internal/services/stickercollection"
	"crazyzbot-go/internal/storage"

	"go.mau.fi/whatsmeow"
)

const (
	catalogColumns   = 4
	catalogRows      = 3
	catalogPageSize  = catalogColumns * catalogRows
	maxGetStickerIDs = 5
)

var stickerCollectionSvc atomic.Pointer[stickercollection.Service]

// SetStickerCollectionService configures the package-level sticker collection service
// used by standalone command handlers (HandleSticker, HandleSoundSticker, HandleToImg).
func SetStickerCollectionService(svc *stickercollection.Service) {
	stickerCollectionSvc.Store(svc)
}

func getStickerCollectionService() *stickercollection.Service {
	return stickerCollectionSvc.Load()
}

// StickerCollectionHandler handles /skatalog, /sget, and /srandom commands.
type StickerCollectionHandler struct {
	service *stickercollection.Service
}

// NewStickerCollectionHandler creates a StickerCollectionHandler backed by svc.
func NewStickerCollectionHandler(svc *stickercollection.Service) *StickerCollectionHandler {
	return &StickerCollectionHandler{service: svc}
}

type catalogGridBatch struct {
	Items   []stickercollection.GridItem
	Options stickercollection.GridOptions
	Caption string
}

func parseCatalogPage(args string) (int, error) {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return 1, nil
	}
	fields := strings.Fields(trimmed)
	if len(fields) != 1 {
		return 0, errors.New("invalid page argument")
	}
	page, err := strconv.Atoi(fields[0])
	if err != nil || page <= 0 {
		return 0, errors.New("page must be a positive integer")
	}
	return page, nil
}

func parseGetStickerIDs(args string) ([]int64, error) {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return nil, errors.New("no sticker IDs provided")
	}

	seen := make(map[int64]bool, len(fields))
	ids := make([]int64, 0, min(len(fields), maxGetStickerIDs))
	for _, raw := range fields {
		tok := strings.TrimPrefix(raw, "#")
		id, err := strconv.ParseInt(tok, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid sticker ID %q", raw)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}

	if len(ids) > maxGetStickerIDs {
		ids = ids[:maxGetStickerIDs]
	}
	return ids, nil
}

func parseRandomStickerFilter(args string) (storage.StickerFilter, error) {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(args)))
	if len(fields) == 0 {
		return storage.StickerFilter{}, nil
	}
	if len(fields) > 1 {
		return storage.StickerFilter{}, errors.New("too many filter arguments")
	}

	switch fields[0] {
	case "bot":
		return storage.StickerFilter{Source: storage.StickerSourceBot}, nil
	case "umum", "received", "populer":
		return storage.StickerFilter{Source: storage.StickerSourceReceived}, nil
	case "anim", "animated", "gif":
		return storage.StickerFilter{OnlyAnimated: true}, nil
	case "sound", "audio":
		return storage.StickerFilter{OnlyAudio: true}, nil
	default:
		return storage.StickerFilter{}, fmt.Errorf("unknown filter %q", fields[0])
	}
}

func toGridItems(records []storage.StickerRecord) []stickercollection.GridItem {
	items := make([]stickercollection.GridItem, len(records))
	for i, r := range records {
		items[i] = stickercollection.GridItem{
			ID:         r.ID,
			ThumbPath:  r.ThumbPath,
			IsAnimated: r.IsAnimated,
			HasAudio:   r.HasAudio,
		}
	}
	return items
}

func totalCatalogPages(total int) int {
	if total <= 0 {
		return 1
	}
	return (total + catalogPageSize - 1) / catalogPageSize
}

func buildCatalogBatches(
	page int,
	popular []storage.StickerRecord,
	totalPopular int,
	botStickers []storage.StickerRecord,
	totalBot int,
) []catalogGridBatch {
	batches := make([]catalogGridBatch, 0, 2)

	if len(popular) > 0 {
		totalPopPages := totalCatalogPages(totalPopular)
		batches = append(batches, catalogGridBatch{
			Items: toGridItems(popular),
			Options: stickercollection.GridOptions{
				Title:    fmt.Sprintf("STICKER POPULER (HAL %d/%d)", page, totalPopPages),
				Subtitle: "Kirim /sget <id> untuk ambil sticker",
				Columns:  catalogColumns,
				Rows:     catalogRows,
			},
			Caption: fmt.Sprintf(
				"Sticker Populer (Hal %d/%d, total %d). Kirim /sget <id> untuk ambil sticker.",
				page, totalPopPages, totalPopular,
			),
		})
	}

	if len(botStickers) > 0 {
		totalBotPages := totalCatalogPages(totalBot)
		batches = append(batches, catalogGridBatch{
			Items: toGridItems(botStickers),
			Options: stickercollection.GridOptions{
				Title:    fmt.Sprintf("STICKER BUATAN BOT (HAL %d/%d)", page, totalBotPages),
				Subtitle: "Kirim /sget <id> untuk ambil sticker",
				Columns:  catalogColumns,
				Rows:     catalogRows,
			},
			Caption: fmt.Sprintf(
				"Sticker Buatan Bot (Hal %d/%d, total %d). Kirim /sget <id> untuk ambil sticker.",
				page, totalBotPages, totalBot,
			),
		})
	}

	return batches
}

func (h *StickerCollectionHandler) sendStickerRecord(
	ctx context.Context,
	c *whatsmeow.Client,
	msg *dto.ParsedMsg,
	rec *storage.StickerRecord,
) error {
	webp, audio, err := h.service.ReadStickerFiles(rec)
	if err != nil {
		return err
	}
	if rec.HasAudio && len(audio) > 0 {
		return helper.SendSoundStickerMessage(ctx, c, msg.From, webp, audio, rec.AudioSeconds, rec.IsAnimated, msg.AsQuoted())
	}
	return helper.SendStickerMessage(ctx, c, msg.From, &webp, rec.IsAnimated, msg.AsQuoted())
}

// HandleCatalog sends up to 2 catalog grid images (popular received stickers + bot-created stickers).
func (h *StickerCollectionHandler) HandleCatalog(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	if h == nil || h.service == nil {
		helper.SendTextMessage(ctx, c, msg.From, "Fitur koleksi sticker belum tersedia.", msg.AsQuoted())
		return
	}

	page, err := parseCatalogPage(args)
	if err != nil {
		helper.SendTextMessage(ctx, c, msg.From, "Halaman tidak valid. Contoh: /skatalog atau /skatalog 2.", msg.AsQuoted())
		return
	}

	offset := (page - 1) * catalogPageSize
	popular, totalPopular, err := h.service.ListPopular(ctx, catalogPageSize, offset)
	if err != nil {
		logutil.Error(ctx, "Failed to list popular stickers", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	botStickers, totalBot, err := h.service.ListBot(ctx, catalogPageSize, offset)
	if err != nil {
		logutil.Error(ctx, "Failed to list bot stickers", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	batches := buildCatalogBatches(page, popular, totalPopular, botStickers, totalBot)
	if len(batches) == 0 {
		if page > 1 {
			helper.SendTextMessage(ctx, c, msg.From, fmt.Sprintf("Halaman %d tidak memiliki sticker. Coba /skatalog untuk kembali ke halaman 1.", page), msg.AsQuoted())
		} else {
			helper.SendTextMessage(ctx, c, msg.From, "Koleksi sticker masih kosong.", msg.AsQuoted())
		}
		return
	}

	for _, batch := range batches {
		imgBytes, err := stickercollection.RenderCatalogGrid(batch.Items, batch.Options)
		if err != nil {
			logutil.Error(ctx, "Failed to render catalog grid", "error", err)
			helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
			return
		}
		if err := helper.SendImageMessageWithCaption(ctx, c, msg.From, &imgBytes, batch.Caption, msg.AsQuoted()); err != nil {
			logutil.Error(ctx, "Failed to send catalog grid image", "error", err)
			helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
			return
		}
	}
}

// HandleGetSticker fetches 1 to 5 stickers by ID and sends them to the user.
func (h *StickerCollectionHandler) HandleGetSticker(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	if h == nil || h.service == nil {
		helper.SendTextMessage(ctx, c, msg.From, "Fitur koleksi sticker belum tersedia.", msg.AsQuoted())
		return
	}

	ids, err := parseGetStickerIDs(args)
	if err != nil {
		helper.SendTextMessage(ctx, c, msg.From, "Kirim /sget <id> untuk ambil sticker (maks 5 sekaligus, contoh: /sget 12 atau /sget 12 15).", msg.AsQuoted())
		return
	}

	var notFound []string
	for _, id := range ids {
		rec, err := h.service.GetByID(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				notFound = append(notFound, fmt.Sprintf("#%d", id))
				continue
			}
			logutil.Error(ctx, "Failed to fetch sticker by ID", "id", id, "error", err)
			helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
			return
		}

		if err := h.sendStickerRecord(ctx, c, msg, rec); err != nil {
			logutil.Error(ctx, "Failed to send sticker from collection", "id", id, "error", err)
			helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
			return
		}
	}

	if len(notFound) > 0 {
		helper.SendTextMessage(ctx, c, msg.From, fmt.Sprintf("Sticker tidak ditemukan: %s", strings.Join(notFound, ", ")), msg.AsQuoted())
	}
}

// HandleRandomSticker sends a random published sticker matching an optional filter.
func (h *StickerCollectionHandler) HandleRandomSticker(ctx context.Context, c *whatsmeow.Client, msg *dto.ParsedMsg, args string, store storage.Store) {
	if h == nil || h.service == nil {
		helper.SendTextMessage(ctx, c, msg.From, "Fitur koleksi sticker belum tersedia.", msg.AsQuoted())
		return
	}

	filter, err := parseRandomStickerFilter(args)
	if err != nil {
		helper.SendTextMessage(ctx, c, msg.From, "Filter tidak dikenal. Gunakan: /srandom [bot|umum|anim|sound].", msg.AsQuoted())
		return
	}

	rec, err := h.service.GetRandom(ctx, filter)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			helper.SendTextMessage(ctx, c, msg.From, "Belum ada sticker yang cocok di koleksi.", msg.AsQuoted())
			return
		}
		logutil.Error(ctx, "Failed to get random sticker", "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
		return
	}

	if err := h.sendStickerRecord(ctx, c, msg, rec); err != nil {
		logutil.Error(ctx, "Failed to send random sticker", "id", rec.ID, "error", err)
		helper.SendTextMessage(ctx, c, msg.From, logutil.UserError(ctx), msg.AsQuoted())
	}
}
