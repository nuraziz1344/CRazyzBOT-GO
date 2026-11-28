package downloader

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"crazyzbot-go/internal/services"
)

const tool77API = "https://www.tool77.com/en/v/download/all/request"

type tool77Request struct {
	URL string `json:"url"`
}

type tool77Response struct {
	Code string      `json:"code"`
	Data *tool77Data `json:"data"`
}

// tool77Data supports both the live single-level {"code":"success","data":{...}}
// schema and the legacy nested {"code":"success","data":{"data":{...}}} schema.
type tool77Data struct {
	tool77Payload
	Data *tool77Payload `json:"data"`
}

type tool77Payload struct {
	Title        string        `json:"title"`
	Thumbnail    string        `json:"thumbnail"`
	ChannelTitle string        `json:"channelTitle"`
	Normals      []tool77Media `json:"normals"`
	Videos       []tool77Media `json:"videos"`
	Audios       []tool77Media `json:"audios"`
}

type tool77Media struct {
	Name          string `json:"name"`
	URL           string `json:"url"`
	Extension     string `json:"extension"`
	ContentLength *int64 `json:"contentLength"`
}

// tool77Decrypt reverses and base64-decodes the obfuscated URL.
func tool77Decrypt(encrypted string) (string, error) {
	runes := []rune(encrypted)
	for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
		runes[i], runes[j] = runes[j], runes[i]
	}
	reversed := string(runes)

	decoded, err := base64.StdEncoding.DecodeString(reversed)
	if err != nil {
		return "", fmt.Errorf("tool77 decrypt failed: %w", err)
	}
	return string(decoded), nil
}

// normalizeYouTubeURL converts any YouTube URL shape (youtu.be, shorts, embed,
// v, live, watch with extra params) into canonical https://www.youtube.com/watch?v=<id>.
func normalizeYouTubeURL(rawURL string) string {
	videoID := extractYouTubeVideoID(rawURL)
	if videoID == "" {
		return rawURL
	}
	return "https://www.youtube.com/watch?v=" + videoID
}

// DownloadYouTubeViaTool77 downloads a YouTube video via the Tool77 API,
// ensuring the returned video always includes an audio track.
func (s *Service) DownloadYouTubeViaTool77(ctx context.Context, rawURL string) (*services.DownloadResult, error) {
	videoID := extractYouTubeVideoID(rawURL)
	if videoID == "" {
		return nil, fmt.Errorf("invalid YouTube URL")
	}

	apiURL := normalizeYouTubeURL(rawURL)

	body, _ := json.Marshal(tool77Request{URL: apiURL})
	respBody, _, err := s.doRequest(ctx, "POST", tool77API, bytes.NewReader(body), map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
		"Referer":      "https://www.tool77.com/en/v/downloader",
	})
	if err != nil {
		return nil, fmt.Errorf("tool77 request failed: %w", err)
	}

	payload, err := parseTool77Payload(respBody)
	if err != nil {
		return nil, err
	}

	title := strings.TrimSpace(payload.Title)
	if title == "" {
		title = "YouTube video"
	}

	// 1. Prefer combined video+audio streams (normals), even when contentLength is nil.
	if chosen := pickBestTool77Video(payload); chosen != nil {
		if res, err := s.downloadTool77Combined(ctx, chosen, title); err == nil {
			return res, nil
		}
	}

	// 2. If normals is missing/over-limit, mux adaptive video-only + audio-only with ffmpeg.
	if res, err := s.downloadAndMuxTool77(ctx, payload, title); err == nil {
		return res, nil
	}

	// 3. Last resort: audio-only if no video under 50MB is available.
	audio := pickBestTool77Audio(payload)
	if audio == nil {
		return nil, fmt.Errorf("no suitable media found")
	}
	decryptedURL, err := tool77Decrypt(audio.URL)
	if err != nil {
		return nil, err
	}
	data, contentType, err := s.fetchBytes(ctx, decryptedURL)
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}
	ext := strings.ToLower(strings.TrimSpace(audio.Extension))
	if ext == "" {
		ext = "mp3"
	}
	mimeType := audioMimeFromExt(ext)
	if contentType != "" && strings.HasPrefix(contentType, "audio/") {
		mimeType = contentType
	}

	return &services.DownloadResult{
		Type:     "audio",
		URL:      decryptedURL,
		Title:    title,
		Caption:  title,
		MimeType: mimeType,
		Filename: sanitizeFilename(title) + "." + ext,
		Provider: "youtube",
		Buffer:   data,
	}, nil
}

func parseTool77Payload(respBody []byte) (*tool77Payload, error) {
	var resp tool77Response
	if err := json.Unmarshal(respBody, &resp); err != nil {
		return nil, fmt.Errorf("tool77 parse failed: %w", err)
	}
	if resp.Code != "success" || resp.Data == nil {
		return nil, fmt.Errorf("tool77 API returned error")
	}

	payload := &resp.Data.tool77Payload
	if resp.Data.Data != nil {
		payload = resp.Data.Data
	}
	if len(payload.Normals) == 0 && len(payload.Videos) == 0 && len(payload.Audios) == 0 {
		return nil, fmt.Errorf("tool77 API returned empty media")
	}
	return payload, nil
}

func (s *Service) downloadTool77Combined(ctx context.Context, chosen *tool77Media, title string) (*services.DownloadResult, error) {
	decryptedURL, err := tool77Decrypt(chosen.URL)
	if err != nil {
		return nil, err
	}
	data, contentType, err := s.fetchBytes(ctx, decryptedURL)
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}

	ext := strings.ToLower(strings.TrimSpace(chosen.Extension))
	if ext == "" {
		ext = "mp4"
	}
	mimeType := "video/mp4"
	if ext == "webm" {
		mimeType = "video/webm"
	}
	if contentType != "" {
		mimeType = contentType
	}

	return &services.DownloadResult{
		Type:     "video",
		URL:      decryptedURL,
		Title:    title,
		Caption:  title,
		MimeType: mimeType,
		Filename: sanitizeFilename(title) + "." + ext,
		Provider: "youtube",
		Buffer:   data,
	}, nil
}

func (s *Service) downloadAndMuxTool77(ctx context.Context, payload *tool77Payload, title string) (*services.DownloadResult, error) {
	audio := pickBestTool77Audio(payload)
	if audio == nil || len(payload.Videos) == 0 {
		return nil, fmt.Errorf("no adaptive video+audio pair available")
	}

	audioSize := int64(0)
	if audio.ContentLength != nil {
		audioSize = *audio.ContentLength
	}
	videoBudget := int64(maxDownloadSize) - audioSize
	if videoBudget <= 0 {
		return nil, fmt.Errorf("audio stream exceeds download limit")
	}

	video := pickBestTool77AdaptiveVideo(payload.Videos, videoBudget)
	if video == nil {
		return nil, fmt.Errorf("no adaptive video under size limit")
	}

	videoURL, err := tool77Decrypt(video.URL)
	if err != nil {
		return nil, err
	}
	audioURL, err := tool77Decrypt(audio.URL)
	if err != nil {
		return nil, err
	}

	videoBytes, _, err := s.fetchBytes(ctx, videoURL)
	if err != nil {
		return nil, fmt.Errorf("adaptive video download failed: %w", err)
	}
	audioBytes, _, err := s.fetchBytes(ctx, audioURL)
	if err != nil {
		return nil, fmt.Errorf("adaptive audio download failed: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "tool77-mux-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	vExt := strings.ToLower(strings.TrimSpace(video.Extension))
	if vExt == "" {
		vExt = "mp4"
	}
	aExt := strings.ToLower(strings.TrimSpace(audio.Extension))
	if aExt == "" {
		aExt = "m4a"
	}

	videoPath := filepath.Join(tmpDir, "video."+vExt)
	audioPath := filepath.Join(tmpDir, "audio."+aExt)
	outPath := filepath.Join(tmpDir, "output.mp4")

	if err := os.WriteFile(videoPath, videoBytes, 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(audioPath, audioBytes, 0o600); err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-y",
		"-i", videoPath,
		"-i", audioPath,
		"-c:v", "copy",
		"-c:a", "aac",
		"-movflags", "+faststart",
		outPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ffmpeg mux failed: %w: %s", err, strings.TrimSpace(string(out)))
	}

	muxed, err := os.ReadFile(outPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read muxed file: %w", err)
	}
	if len(muxed) > maxDownloadSize {
		return nil, fmt.Errorf("media too large to send via WhatsApp")
	}

	return &services.DownloadResult{
		Type:     "video",
		URL:      videoURL,
		Title:    title,
		Caption:  title,
		MimeType: "video/mp4",
		Filename: sanitizeFilename(title) + ".mp4",
		Provider: "youtube",
		Buffer:   muxed,
	}, nil
}

// pickBestTool77Video selects the best combined (video+audio) stream from Normals
// under maxDownloadSize. It never falls back to silent video-only streams.
// Normals with nil ContentLength are treated as eligible and preferred over nothing.
func pickBestTool77Video(payload *tool77Payload) *tool77Media {
	if payload == nil || len(payload.Normals) == 0 {
		return nil
	}

	limit := int64(maxDownloadSize)
	var best *tool77Media
	var bestSize int64 = -1

	for i := range payload.Normals {
		c := &payload.Normals[i]
		if c.ContentLength != nil && *c.ContentLength > limit {
			continue
		}

		size := int64(0)
		if c.ContentLength != nil {
			size = *c.ContentLength
		}

		if best == nil {
			best = c
			bestSize = size
			continue
		}

		// Prefer known-size larger stream under limit, or mp4 over non-mp4 when sizes tie/nil.
		cIsMP4 := strings.EqualFold(c.Extension, "mp4")
		bestIsMP4 := strings.EqualFold(best.Extension, "mp4")
		if size > bestSize || (size == bestSize && cIsMP4 && !bestIsMP4) {
			best = c
			bestSize = size
		}
	}

	return best
}

func pickBestTool77AdaptiveVideo(videos []tool77Media, limit int64) *tool77Media {
	if len(videos) == 0 {
		return nil
	}

	sorted := make([]tool77Media, len(videos))
	copy(sorted, videos)
	sort.SliceStable(sorted, func(i, j int) bool {
		ci, cj := sorted[i].ContentLength, sorted[j].ContentLength
		if ci != nil && cj != nil {
			if *ci != *cj {
				return *ci > *cj
			}
		} else if ci != nil {
			return true
		} else if cj != nil {
			return false
		}
		return strings.EqualFold(sorted[i].Extension, "mp4") && !strings.EqualFold(sorted[j].Extension, "mp4")
	})

	// Prefer mp4 under limit first
	for i := range sorted {
		c := &sorted[i]
		if c.ContentLength != nil && *c.ContentLength <= limit && strings.EqualFold(c.Extension, "mp4") {
			return c
		}
	}
	// Otherwise any format under limit
	for i := range sorted {
		c := &sorted[i]
		if c.ContentLength != nil && *c.ContentLength <= limit {
			return c
		}
	}
	return nil
}

// pickBestTool77Audio selects the best audio stream under maxDownloadSize.
func pickBestTool77Audio(payload *tool77Payload) *tool77Media {
	if payload == nil || len(payload.Audios) == 0 {
		return nil
	}
	candidates := payload.Audios

	limit := int64(maxDownloadSize)
	var best *tool77Media
	var bestSize int64 = -1

	for i := range candidates {
		c := &candidates[i]
		if c.ContentLength != nil && *c.ContentLength > limit {
			continue
		}
		size := int64(0)
		if c.ContentLength != nil {
			size = *c.ContentLength
		}

		cIsM4A := strings.EqualFold(c.Extension, "m4a") || strings.EqualFold(c.Extension, "mp3")
		bestIsM4A := best != nil && (strings.EqualFold(best.Extension, "m4a") || strings.EqualFold(best.Extension, "mp3"))
		if best == nil || (cIsM4A && !bestIsM4A) || (cIsM4A == bestIsM4A && size > bestSize) {
			best = c
			bestSize = size
		}
	}

	return best
}

func audioMimeFromExt(ext string) string {
	switch ext {
	case "m4a", "mp4":
		return "audio/mp4"
	case "opus", "ogg":
		return "audio/ogg"
	case "webm":
		return "audio/webm"
	default:
		return "audio/mpeg"
	}
}
