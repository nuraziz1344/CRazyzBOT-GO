package commands

import (
	"bytes"
	"image/png"
	"reflect"
	"testing"

	"crazyzbot-go/internal/services/stickercollection"
	"crazyzbot-go/internal/storage"
)

func TestParseGetStickerIDs(t *testing.T) {
	tests := []struct {
		name    string
		args    string
		want    []int64
		wantErr bool
	}{
		{name: "single id", args: "12", want: []int64{12}},
		{name: "hash prefix", args: "#12", want: []int64{12}},
		{name: "multiple ids", args: "12 #15 20", want: []int64{12, 15, 20}},
		{name: "deduplicate preserving order", args: "#12 15 12 #15 7", want: []int64{12, 15, 7}},
		{name: "max 5 cap", args: "1 2 3 4 5 6 7", want: []int64{1, 2, 3, 4, 5}},
		{name: "dedup before max 5 cap", args: "1 1 2 3 4 5 6", want: []int64{1, 2, 3, 4, 5}},
		{name: "empty args", args: "   ", wantErr: true},
		{name: "zero id", args: "0", wantErr: true},
		{name: "negative id", args: "-1", wantErr: true},
		{name: "non-numeric id", args: "abc", wantErr: true},
		{name: "hash only", args: "#", wantErr: true},
		{name: "mixed valid and invalid", args: "12 foo", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseGetStickerIDs(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseGetStickerIDs(%q) expected error, got %v", tc.args, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseGetStickerIDs(%q) unexpected error: %v", tc.args, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseGetStickerIDs(%q) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestParseRandomStickerFilter(t *testing.T) {
	tests := []struct {
		name    string
		args    string
		want    storage.StickerFilter
		wantErr bool
	}{
		{name: "empty", args: "", want: storage.StickerFilter{}},
		{name: "bot", args: "BOT", want: storage.StickerFilter{Source: storage.StickerSourceBot}},
		{name: "umum", args: "umum", want: storage.StickerFilter{Source: storage.StickerSourceReceived}},
		{name: "received", args: "received", want: storage.StickerFilter{Source: storage.StickerSourceReceived}},
		{name: "populer", args: "Populer", want: storage.StickerFilter{Source: storage.StickerSourceReceived}},
		{name: "anim", args: "anim", want: storage.StickerFilter{OnlyAnimated: true}},
		{name: "animated", args: "animated", want: storage.StickerFilter{OnlyAnimated: true}},
		{name: "gif", args: "GIF", want: storage.StickerFilter{OnlyAnimated: true}},
		{name: "sound", args: "sound", want: storage.StickerFilter{OnlyAudio: true}},
		{name: "audio", args: "Audio", want: storage.StickerFilter{OnlyAudio: true}},
		{name: "unknown filter", args: "invalid", wantErr: true},
		{name: "multiple args", args: "bot anim", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseRandomStickerFilter(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseRandomStickerFilter(%q) expected error, got %+v", tc.args, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRandomStickerFilter(%q) unexpected error: %v", tc.args, err)
			}
			if got != tc.want {
				t.Fatalf("parseRandomStickerFilter(%q) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}

func TestBuildCatalogBatches(t *testing.T) {
	pop := []storage.StickerRecord{{ID: 1, IsAnimated: false}, {ID: 2, IsAnimated: true}}
	bot := []storage.StickerRecord{{ID: 10, HasAudio: true, IsAnimated: true}}

	t.Run("popular and bot produce 2 batches", func(t *testing.T) {
		batches := buildCatalogBatches(pop, bot)
		if len(batches) != 2 {
			t.Fatalf("expected 2 batches, got %d", len(batches))
		}
		if batches[0].Options.Title != "STICKER POPULER" {
			t.Fatalf("unexpected popular title: %q", batches[0].Options.Title)
		}
		if batches[1].Options.Title != "STICKER BUATAN BOT" {
			t.Fatalf("unexpected bot title: %q", batches[1].Options.Title)
		}
		for i, b := range batches {
			if b.Options.Columns != 4 || b.Options.Rows != 3 {
				t.Fatalf("batch %d expected 4x3 grid, got %dx%d", i, b.Options.Columns, b.Options.Rows)
			}
			imgBytes, err := stickercollection.RenderCatalogGrid(b.Items, b.Options)
			if err != nil {
				t.Fatalf("RenderCatalogGrid failed on batch %d: %v", i, err)
			}
			if _, err := png.Decode(bytes.NewReader(imgBytes)); err != nil {
				t.Fatalf("batch %d output is not valid PNG: %v", i, err)
			}
		}
	})

	t.Run("only popular produces 1 batch", func(t *testing.T) {
		batches := buildCatalogBatches(pop, nil)
		if len(batches) != 1 {
			t.Fatalf("expected 1 batch, got %d", len(batches))
		}
		if batches[0].Options.Title != "STICKER POPULER" {
			t.Fatalf("unexpected title: %q", batches[0].Options.Title)
		}
	})

	t.Run("only bot produces 1 batch", func(t *testing.T) {
		batches := buildCatalogBatches(nil, bot)
		if len(batches) != 1 {
			t.Fatalf("expected 1 batch, got %d", len(batches))
		}
		if batches[0].Options.Title != "STICKER BUATAN BOT" {
			t.Fatalf("unexpected title: %q", batches[0].Options.Title)
		}
	})

	t.Run("empty produces 0 batches", func(t *testing.T) {
		batches := buildCatalogBatches(nil, nil)
		if len(batches) != 0 {
			t.Fatalf("expected 0 batches, got %d", len(batches))
		}
	})
}

func TestSetStickerCollectionService(t *testing.T) {
	defer SetStickerCollectionService(nil)

	svc := stickercollection.NewService(nil, stickercollection.Config{})
	SetStickerCollectionService(svc)
	if got := getStickerCollectionService(); got != svc {
		t.Fatalf("getStickerCollectionService() = %v, want %v", got, svc)
	}

	SetStickerCollectionService(nil)
	if got := getStickerCollectionService(); got != nil {
		t.Fatalf("getStickerCollectionService() = %v, want nil", got)
	}
}
