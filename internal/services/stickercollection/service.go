package stickercollection

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"crazyzbot-go/internal/storage"
)

const (
	// DefaultStorageDir is the default root directory for content-addressed sticker files.
	DefaultStorageDir = "data/stickers"
	// DefaultMinUniqueSenders is the default minimum unique senders before collecting a received sticker.
	DefaultMinUniqueSenders = 3
)

// Config holds filesystem and collection threshold settings for Service.
type Config struct {
	StorageDir       string
	MinUniqueSenders int
}

// LoadConfigFromEnv reads STICKER_STORAGE_DIR and STICKER_MIN_UNIQUE_USERS from environment variables.
func LoadConfigFromEnv() Config {
	cfg := Config{
		StorageDir:       DefaultStorageDir,
		MinUniqueSenders: DefaultMinUniqueSenders,
	}

	if dir := strings.TrimSpace(os.Getenv("STICKER_STORAGE_DIR")); dir != "" {
		cfg.StorageDir = dir
	}

	if raw := strings.TrimSpace(os.Getenv("STICKER_MIN_UNIQUE_USERS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			cfg.MinUniqueSenders = n
		}
	}

	return cfg
}

// ComputeBytesSHA256 returns the raw SHA-256 digest of data.
func ComputeBytesSHA256(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

// ComputeFileHash returns the canonical hex hash for a sticker from its visual and optional audio SHA-256 digests.
func ComputeFileHash(visualSHA256, audioSHA256 []byte) string {
	visualHex := hex.EncodeToString(visualSHA256)
	if len(audioSHA256) == 0 {
		return visualHex
	}
	audioHex := hex.EncodeToString(audioSHA256)
	combined := sha256.Sum256([]byte(visualHex + ":" + audioHex))
	return hex.EncodeToString(combined[:])
}

// StripWebPEXIF removes any EXIF chunks from a RIFF/WEBP container while updating the RIFF size header.
// If webpData is not a valid RIFF/WEBP container, it is returned unchanged.
func StripWebPEXIF(webpData []byte) []byte {
	if len(webpData) < 12 || string(webpData[:4]) != "RIFF" || string(webpData[8:12]) != "WEBP" {
		return webpData
	}

	riffEnd := 8 + uint64(binary.LittleEndian.Uint32(webpData[4:8]))
	if riffEnd < 12 || riffEnd > uint64(len(webpData)) {
		return webpData
	}

	out := make([]byte, 12, len(webpData))
	copy(out, webpData[:12])

	stripped := false
	for pos := uint64(12); pos < riffEnd; {
		if pos+8 > riffEnd {
			return webpData
		}
		chunkSize := uint64(binary.LittleEndian.Uint32(webpData[pos+4 : pos+8]))
		paddedSize := chunkSize + (chunkSize % 2)
		next := pos + 8 + paddedSize
		if next > riffEnd {
			return webpData
		}

		if string(webpData[pos:pos+4]) == "EXIF" {
			stripped = true
		} else {
			out = append(out, webpData[pos:next]...)
		}
		pos = next
	}

	if !stripped {
		return webpData
	}

	binary.LittleEndian.PutUint32(out[4:8], uint32(len(out)-8))
	return out
}

// ComputeContentHash computes a hex SHA-256 hash of the EXIF-stripped WebP and optional audio bytes.
func ComputeContentHash(webpData, audioData []byte) string {
	stripped := StripWebPEXIF(webpData)
	visualSHA := ComputeBytesSHA256(stripped)
	var audioSHA []byte
	if len(audioData) > 0 {
		audioSHA = ComputeBytesSHA256(audioData)
	}
	return ComputeFileHash(visualSHA, audioSHA)
}

// ThumbnailGenerator creates a 256x256 PNG thumbnail at thumbPath from webpPath.
type ThumbnailGenerator func(ctx context.Context, webpPath, thumbPath string) error

// Service manages sticker deduplication, disk persistence, thumbnail generation, and Postgres queries.
type Service struct {
	store            storage.StickerStore
	storageDir       string
	minUniqueSenders int
	thumbGen         ThumbnailGenerator
}

// NewService constructs a Service with defaults applied to zero-valued Config fields.
func NewService(store storage.StickerStore, cfg Config) *Service {
	dir := strings.TrimSpace(cfg.StorageDir)
	if dir == "" {
		dir = DefaultStorageDir
	}
	minSenders := cfg.MinUniqueSenders
	if minSenders <= 0 {
		minSenders = DefaultMinUniqueSenders
	}
	return &Service{
		store:            store,
		storageDir:       dir,
		minUniqueSenders: minSenders,
		thumbGen:         generateThumbnail,
	}
}

// WithThumbnailGenerator overrides the thumbnail generator (primarily for unit tests).
func (s *Service) WithThumbnailGenerator(fn ThumbnailGenerator) *Service {
	if fn != nil {
		s.thumbGen = fn
	}
	return s
}

type stickerPaths struct {
	webpPath  string
	audioPath string
	thumbPath string
}

func (s *Service) pathsForHash(fileHash string, hasAudio bool) stickerPaths {
	prefix := fileHash
	if len(prefix) > 2 {
		prefix = prefix[:2]
	}
	baseDir := filepath.Join(s.storageDir, prefix)
	p := stickerPaths{
		webpPath:  filepath.Join(baseDir, fileHash+".webp"),
		thumbPath: filepath.Join(baseDir, fileHash+".thumb.png"),
	}
	if hasAudio {
		p.audioPath = filepath.Join(baseDir, fileHash+".ogg")
	}
	return p
}

func writeFileAtomic(dstPath string, data []byte) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file %s: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %s: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return fmt.Errorf("rename %s to %s: %w", tmpPath, dstPath, err)
	}
	cleanup = false
	return nil
}

func (s *Service) persistStickerFiles(ctx context.Context, fileHash string, webpData, audioData []byte) (stickerPaths, error) {
	paths := s.pathsForHash(fileHash, len(audioData) > 0)

	if err := writeFileAtomic(paths.webpPath, webpData); err != nil {
		return stickerPaths{}, fmt.Errorf("persist webp: %w", err)
	}
	if paths.audioPath != "" {
		if err := writeFileAtomic(paths.audioPath, audioData); err != nil {
			return stickerPaths{}, fmt.Errorf("persist audio: %w", err)
		}
	}
	if err := s.thumbGen(ctx, paths.webpPath, paths.thumbPath); err != nil {
		return stickerPaths{}, fmt.Errorf("generate thumbnail: %w", err)
	}
	return paths, nil
}

func generateThumbnail(ctx context.Context, webpPath, thumbPath string) error {
	dir := filepath.Dir(thumbPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create thumbnail dir: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".thumb-*.png")
	if err != nil {
		return fmt.Errorf("create temp thumbnail: %w", err)
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	ffmpegArgs := []string{
		"-nostdin", "-y", "-v", "error",
		"-i", webpPath,
		"-vframes", "1",
		"-vf", "format=rgba,scale=256:256:force_original_aspect_ratio=decrease,pad=256:256:(ow-iw)/2:(oh-ih)/2:color=0x00000000",
		tmpPath,
	}
	if err := runCommand(ctx, "ffmpeg", ffmpegArgs...); err != nil {
		// ffmpeg's libwebp decoder does not support all animated WebP files; fall back to ImageMagick.
		magickArgs := []string{
			webpPath + "[0]",
			"-background", "none",
			"-gravity", "center",
			"-resize", "256x256",
			"-extent", "256x256",
			tmpPath,
		}
		if magickErr := runCommand(ctx, "magick", magickArgs...); magickErr != nil {
			return fmt.Errorf("ffmpeg failed (%v); magick fallback failed (%w)", err, magickErr)
		}
	}

	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return fmt.Errorf("chmod thumbnail: %w", err)
	}
	if err := os.Rename(tmpPath, thumbPath); err != nil {
		return fmt.Errorf("rename thumbnail: %w", err)
	}
	return nil
}

func runCommand(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s: %w", name, ctx.Err())
		}
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SaveBotSticker persists a bot-generated sticker to disk and publishes it in Postgres.
func (s *Service) SaveBotSticker(
	ctx context.Context,
	senderID string,
	webpData []byte,
	isAnimated bool,
	audioOgg []byte,
	audioSeconds float64,
) (*storage.StickerRecord, error) {
	if len(webpData) == 0 {
		return nil, errors.New("webp data is empty")
	}

	visualSHA := ComputeBytesSHA256(webpData)
	var audioSHA []byte
	if len(audioOgg) > 0 {
		audioSHA = ComputeBytesSHA256(audioOgg)
	}

	fileHash := ComputeFileHash(visualSHA, audioSHA)
	contentHash := ComputeContentHash(webpData, audioOgg)

	paths, err := s.persistStickerFiles(ctx, fileHash, webpData, audioOgg)
	if err != nil {
		return nil, err
	}

	return s.store.PublishSticker(ctx, &storage.StickerRecord{
		FileHash:     fileHash,
		ContentHash:  contentHash,
		Source:       storage.StickerSourceBot,
		IsAnimated:   isAnimated,
		HasAudio:     len(audioOgg) > 0,
		AudioSeconds: audioSeconds,
		WebPPath:     paths.webpPath,
		AudioPath:    paths.audioPath,
		ThumbPath:    paths.thumbPath,
	}, senderID)
}

// TrackAndMaybeCollect records a received sticker sighting and downloads/publishes it once
// the unique-sender threshold is reached.
func (s *Service) TrackAndMaybeCollect(
	ctx context.Context,
	senderID string,
	visualSHA256, audioSHA256 []byte,
	isAnimated bool,
	audioSeconds float64,
	downloadFn func(context.Context) (webp []byte, audio []byte, err error),
) (*storage.StickerRecord, bool, error) {
	if len(visualSHA256) == 0 {
		return nil, false, errors.New("visual SHA-256 is empty")
	}

	fileHash := ComputeFileHash(visualSHA256, audioSHA256)
	seen, err := s.store.RecordStickerSeen(ctx, fileHash, senderID)
	if err != nil {
		return nil, false, err
	}

	if seen.Published || seen.UniqueSenders < s.minUniqueSenders {
		return nil, false, nil
	}

	if downloadFn == nil {
		return nil, false, errors.New("downloadFn is nil")
	}

	webpData, audioData, err := downloadFn(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("download sticker media: %w", err)
	}
	if len(webpData) == 0 {
		return nil, false, errors.New("downloaded webp data is empty")
	}

	contentHash := ComputeContentHash(webpData, audioData)
	paths, err := s.persistStickerFiles(ctx, fileHash, webpData, audioData)
	if err != nil {
		return nil, false, err
	}

	rec, err := s.store.PublishSticker(ctx, &storage.StickerRecord{
		FileHash:     fileHash,
		ContentHash:  contentHash,
		Source:       storage.StickerSourceReceived,
		IsAnimated:   isAnimated,
		HasAudio:     len(audioData) > 0,
		AudioSeconds: audioSeconds,
		WebPPath:     paths.webpPath,
		AudioPath:    paths.audioPath,
		ThumbPath:    paths.thumbPath,
	}, senderID)
	if err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// ReadStickerFiles reads the stored WebP and optional OGG audio bytes for a StickerRecord.
func (s *Service) ReadStickerFiles(rec *storage.StickerRecord) ([]byte, []byte, error) {
	if rec == nil {
		return nil, nil, errors.New("sticker record is nil")
	}
	if rec.WebPPath == "" {
		return nil, nil, errors.New("sticker webp path is empty")
	}

	webpData, err := os.ReadFile(rec.WebPPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read sticker webp: %w", err)
	}

	var audioData []byte
	if rec.AudioPath != "" {
		audioData, err = os.ReadFile(rec.AudioPath)
		if err != nil {
			return nil, nil, fmt.Errorf("read sticker audio: %w", err)
		}
	}
	return webpData, audioData, nil
}

// GetByID returns a published sticker by its ID.
func (s *Service) GetByID(ctx context.Context, id int64) (*storage.StickerRecord, error) {
	return s.store.GetPublishedStickerByID(ctx, id)
}

// ListPopular returns published received stickers ordered by popularity and total count.
func (s *Service) ListPopular(ctx context.Context, limit, offset int) ([]storage.StickerRecord, int, error) {
	return s.store.ListPopularStickers(ctx, limit, offset)
}

// ListBot returns published bot-created stickers ordered newest-first and total count.
func (s *Service) ListBot(ctx context.Context, limit, offset int) ([]storage.StickerRecord, int, error) {
	return s.store.ListBotStickers(ctx, limit, offset)
}

// GetRandom returns one random published sticker matching filter.
func (s *Service) GetRandom(ctx context.Context, filter storage.StickerFilter) (*storage.StickerRecord, error) {
	return s.store.GetRandomPublishedSticker(ctx, filter)
}
