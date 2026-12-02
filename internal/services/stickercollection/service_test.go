package stickercollection

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"crazyzbot-go/internal/storage"
)

type fakeStickerStore struct {
	seenCounts map[string]map[string]struct{}
	usage      map[string]int
	published  map[string]*storage.StickerRecord
	byID       map[int64]*storage.StickerRecord
	nextID     int64
	publishLog []*storage.StickerRecord
}

func newFakeStickerStore() *fakeStickerStore {
	return &fakeStickerStore{
		seenCounts: make(map[string]map[string]struct{}),
		usage:      make(map[string]int),
		published:  make(map[string]*storage.StickerRecord),
		byID:       make(map[int64]*storage.StickerRecord),
		nextID:     1,
	}
}

func (f *fakeStickerStore) RecordStickerSeen(ctx context.Context, fileHash, senderID string) (storage.StickerSeenResult, error) {
	if _, ok := f.seenCounts[fileHash]; !ok {
		f.seenCounts[fileHash] = make(map[string]struct{})
	}
	if senderID != "" {
		f.seenCounts[fileHash][senderID] = struct{}{}
	}
	f.usage[fileHash]++

	rec := f.published[fileHash]
	var id int64
	var isPublished bool
	if rec != nil {
		id = rec.ID
		isPublished = rec.Published
	}
	return storage.StickerSeenResult{
		ID:            id,
		Published:     isPublished,
		UniqueSenders: len(f.seenCounts[fileHash]),
		UsageCount:    f.usage[fileHash],
	}, nil
}

func (f *fakeStickerStore) PublishSticker(ctx context.Context, rec *storage.StickerRecord, senderID string) (*storage.StickerRecord, error) {
	copyRec := *rec
	if existing, ok := f.published[rec.FileHash]; ok {
		copyRec.ID = existing.ID
	} else {
		copyRec.ID = f.nextID
		f.nextID++
	}
	if _, ok := f.seenCounts[rec.FileHash]; !ok {
		f.seenCounts[rec.FileHash] = make(map[string]struct{})
	}
	if senderID != "" {
		f.seenCounts[rec.FileHash][senderID] = struct{}{}
	}
	if rec.Source == storage.StickerSourceBot || f.usage[rec.FileHash] == 0 {
		f.usage[rec.FileHash]++
	}
	copyRec.Published = true
	copyRec.UniqueSenders = len(f.seenCounts[rec.FileHash])
	copyRec.UsageCount = f.usage[rec.FileHash]

	f.published[rec.FileHash] = &copyRec
	f.byID[copyRec.ID] = &copyRec
	f.publishLog = append(f.publishLog, &copyRec)
	return &copyRec, nil
}

func (f *fakeStickerStore) GetPublishedStickerByID(ctx context.Context, id int64) (*storage.StickerRecord, error) {
	rec, ok := f.byID[id]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return rec, nil
}

func (f *fakeStickerStore) ListPopularStickers(ctx context.Context, limit, offset int) ([]storage.StickerRecord, int, error) {
	return nil, 0, nil
}

func (f *fakeStickerStore) ListBotStickers(ctx context.Context, limit, offset int) ([]storage.StickerRecord, int, error) {
	return nil, 0, nil
}

func (f *fakeStickerStore) GetRandomPublishedSticker(ctx context.Context, filter storage.StickerFilter) (*storage.StickerRecord, error) {
	return nil, sql.ErrNoRows
}

func buildTestWebP(chunks ...struct {
	fourCC string
	data   []byte
}) []byte {
	var body bytes.Buffer
	body.WriteString("WEBP")
	for _, c := range chunks {
		body.WriteString(c.fourCC)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(c.data)))
		body.Write(sz[:])
		body.Write(c.data)
		if len(c.data)%2 == 1 {
			body.WriteByte(0)
		}
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	var riffSize [4]byte
	binary.LittleEndian.PutUint32(riffSize[:], uint32(body.Len()))
	out.Write(riffSize[:])
	out.Write(body.Bytes())
	return out.Bytes()
}

func TestLoadConfigFromEnv(t *testing.T) {
	t.Setenv("STICKER_STORAGE_DIR", "")
	t.Setenv("STICKER_MIN_UNIQUE_USERS", "")
	cfg := LoadConfigFromEnv()
	if cfg.StorageDir != DefaultStorageDir || cfg.MinUniqueSenders != DefaultMinUniqueSenders {
		t.Fatalf("unexpected default config: %+v", cfg)
	}

	t.Setenv("STICKER_STORAGE_DIR", "/tmp/custom-stickers")
	t.Setenv("STICKER_MIN_UNIQUE_USERS", "5")
	cfg = LoadConfigFromEnv()
	if cfg.StorageDir != "/tmp/custom-stickers" || cfg.MinUniqueSenders != 5 {
		t.Fatalf("unexpected env config: %+v", cfg)
	}

	t.Setenv("STICKER_MIN_UNIQUE_USERS", "-2")
	cfg = LoadConfigFromEnv()
	if cfg.MinUniqueSenders != DefaultMinUniqueSenders {
		t.Fatalf("expected fallback for non-positive min users, got %d", cfg.MinUniqueSenders)
	}
}

func TestComputeFileHash(t *testing.T) {
	visual := ComputeBytesSHA256([]byte("visual-bytes"))
	audio := ComputeBytesSHA256([]byte("audio-bytes"))

	staticHash := ComputeFileHash(visual, nil)
	if staticHash != hex.EncodeToString(visual) {
		t.Fatalf("expected static hash %s, got %s", hex.EncodeToString(visual), staticHash)
	}

	soundHash := ComputeFileHash(visual, audio)
	expectedCombined := sha256.Sum256([]byte(hex.EncodeToString(visual) + ":" + hex.EncodeToString(audio)))
	if soundHash != hex.EncodeToString(expectedCombined[:]) {
		t.Fatalf("unexpected sound hash: got %s want %s", soundHash, hex.EncodeToString(expectedCombined[:]))
	}
	if soundHash == staticHash {
		t.Fatalf("sound hash must differ from static hash")
	}
}

func TestStripWebPEXIF(t *testing.T) {
	vp8 := struct {
		fourCC string
		data   []byte
	}{"VP8 ", []byte{1, 2, 3, 4, 5, 6}}
	exif1 := struct {
		fourCC string
		data   []byte
	}{"EXIF", []byte("pack-id-1")} // odd length (9 bytes -> 1 byte padding)
	exif2 := struct {
		fourCC string
		data   []byte
	}{"EXIF", []byte("pack-id-22")}

	withExif := buildTestWebP(vp8, exif1)
	withoutExif := buildTestWebP(vp8)
	withDifferentExif := buildTestWebP(vp8, exif2)

	stripped := StripWebPEXIF(withExif)
	if !bytes.Equal(stripped, withoutExif) {
		t.Fatalf("stripped WebP does not match EXIF-less WebP:\ngot:  %x\nwant: %x", stripped, withoutExif)
	}
	if !bytes.Equal(StripWebPEXIF(withDifferentExif), withoutExif) {
		t.Fatalf("stripping second EXIF did not match")
	}

	// Non-EXIF WebP is returned unchanged.
	if !bytes.Equal(StripWebPEXIF(withoutExif), withoutExif) {
		t.Fatalf("non-EXIF WebP was modified")
	}

	// Invalid / non-RIFF inputs are returned safely unchanged.
	for _, invalid := range [][]byte{
		nil,
		[]byte("not-a-webp"),
		[]byte("RIFF\xff\x00\x00\x00WEBP"), // truncated
		[]byte("RIFF\x04\x00\x00\x00AVI "), // not WEBP
	} {
		got := StripWebPEXIF(invalid)
		if !bytes.Equal(got, invalid) {
			t.Fatalf("expected invalid input %q unchanged, got %q", invalid, got)
		}
	}
}

func TestComputeContentHash(t *testing.T) {
	vp8 := struct {
		fourCC string
		data   []byte
	}{"VP8 ", []byte{10, 20, 30, 40}}

	webpA := buildTestWebP(vp8, struct {
		fourCC string
		data   []byte
	}{"EXIF", []byte("random-pack-a")})
	webpB := buildTestWebP(vp8, struct {
		fourCC string
		data   []byte
	}{"EXIF", []byte("random-pack-b-longer")})

	hashA := ComputeContentHash(webpA, nil)
	hashB := ComputeContentHash(webpB, nil)
	if hashA != hashB {
		t.Fatalf("expected identical content hashes when only EXIF differs: %s != %s", hashA, hashB)
	}

	audioHash := ComputeContentHash(webpA, []byte("ogg-audio"))
	if audioHash == hashA {
		t.Fatalf("expected audio to change content hash")
	}
}

func TestTrackAndMaybeCollect(t *testing.T) {
	ctx := context.Background()
	store := newFakeStickerStore()
	dir := t.TempDir()

	svc := NewService(store, Config{
		StorageDir:       dir,
		MinUniqueSenders: 3,
	}).WithThumbnailGenerator(func(ctx context.Context, webpPath, thumbPath string) error {
		return os.WriteFile(thumbPath, []byte("fake-png-thumb"), 0o644)
	})

	webpBytes := buildTestWebP(struct {
		fourCC string
		data   []byte
	}{"VP8 ", []byte{1, 2, 3, 4}})
	audioBytes := []byte("fake-ogg-audio")
	visualSHA := ComputeBytesSHA256(webpBytes)
	audioSHA := ComputeBytesSHA256(audioBytes)

	downloadCalls := 0
	downloadFn := func(ctx context.Context) ([]byte, []byte, error) {
		downloadCalls++
		return webpBytes, audioBytes, nil
	}

	// 1st unique sender (and repeat from same sender): must not download.
	for _, sender := range []string{"u1", "u1", "u2"} {
		rec, collected, err := svc.TrackAndMaybeCollect(ctx, sender, visualSHA, audioSHA, true, 1.5, downloadFn)
		if err != nil {
			t.Fatalf("unexpected error for sender %s: %v", sender, err)
		}
		if collected || rec != nil {
			t.Fatalf("expected no collection before 3rd unique sender (sender=%s)", sender)
		}
	}
	if downloadCalls != 0 {
		t.Fatalf("expected 0 download calls before threshold, got %d", downloadCalls)
	}

	// 3rd unique sender: must download, write files, and publish.
	rec, collected, err := svc.TrackAndMaybeCollect(ctx, "u3", visualSHA, audioSHA, true, 1.5, downloadFn)
	if err != nil {
		t.Fatalf("unexpected error on 3rd sender: %v", err)
	}
	if !collected || rec == nil {
		t.Fatalf("expected collection on 3rd unique sender")
	}
	if downloadCalls != 1 {
		t.Fatalf("expected 1 download call, got %d", downloadCalls)
	}
	if rec.Source != storage.StickerSourceReceived || !rec.IsAnimated || !rec.HasAudio || rec.UniqueSenders != 3 {
		t.Fatalf("unexpected published record: %+v", rec)
	}

	for _, p := range []string{rec.WebPPath, rec.AudioPath, rec.ThumbPath} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected file %s to exist: %v", p, err)
		}
	}

	// 4th unique sender after already published: must NOT re-download.
	rec4, collected4, err := svc.TrackAndMaybeCollect(ctx, "u4", visualSHA, audioSHA, true, 1.5, downloadFn)
	if err != nil {
		t.Fatalf("unexpected error on 4th sender: %v", err)
	}
	if collected4 || rec4 != nil {
		t.Fatalf("expected no re-collection once published")
	}
	if downloadCalls != 1 {
		t.Fatalf("expected downloadCalls to remain 1, got %d", downloadCalls)
	}
}

func TestSaveBotStickerAndReadStickerFiles(t *testing.T) {
	ctx := context.Background()
	store := newFakeStickerStore()
	dir := t.TempDir()

	svc := NewService(store, Config{StorageDir: dir}).WithThumbnailGenerator(
		func(ctx context.Context, webpPath, thumbPath string) error {
			return os.WriteFile(thumbPath, []byte("thumb"), 0o644)
		},
	)

	webpBytes := buildTestWebP(
		struct {
			fourCC string
			data   []byte
		}{"VP8 ", []byte{9, 8, 7, 6}},
		struct {
			fourCC string
			data   []byte
		}{"EXIF", []byte("bot-pack")},
	)
	audioBytes := []byte("bot-ogg-audio")

	rec, err := svc.SaveBotSticker(ctx, "creator@s.whatsapp.net", webpBytes, false, audioBytes, 2.2)
	if err != nil {
		t.Fatalf("SaveBotSticker failed: %v", err)
	}
	if rec.Source != storage.StickerSourceBot || !rec.HasAudio || rec.AudioSeconds != 2.2 {
		t.Fatalf("unexpected bot sticker record: %+v", rec)
	}

	expectedPrefix := filepath.Join(dir, rec.FileHash[:2])
	if filepath.Dir(rec.WebPPath) != expectedPrefix {
		t.Fatalf("unexpected webp path %s (expected dir %s)", rec.WebPPath, expectedPrefix)
	}

	gotWebP, gotAudio, err := svc.ReadStickerFiles(rec)
	if err != nil {
		t.Fatalf("ReadStickerFiles failed: %v", err)
	}
	if !bytes.Equal(gotWebP, webpBytes) {
		t.Fatalf("read webp mismatch")
	}
	if !bytes.Equal(gotAudio, audioBytes) {
		t.Fatalf("read audio mismatch")
	}

	if _, _, err := svc.ReadStickerFiles(nil); err == nil {
		t.Fatalf("expected error for nil record")
	}
	if _, err := svc.SaveBotSticker(ctx, "u1", nil, false, nil, 0); err == nil {
		t.Fatalf("expected error for empty webp")
	}
	if _, err := svc.GetByID(ctx, rec.ID); err != nil {
		t.Fatalf("GetByID failed: %v", err)
	}
	if _, err := svc.GetByID(ctx, 9999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing ID, got %v", err)
	}
}
