package downloader

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"crazyzbot-go/internal/services"
)

var youtubeIDRegexp = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)
var youtubeFallbackRegexp = regexp.MustCompile(`(?:youtube\.com/(?:watch\?(?:.*&)?v=|shorts/|embed/|v/|live/)|youtu\.be/)([a-zA-Z0-9_-]{11})`)

// extractYouTubeVideoID extracts the 11-character YouTube video ID from any
// standard YouTube URL (watch, youtu.be, shorts, embed, v, live).
func extractYouTubeVideoID(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil && parsed.Host != "" {
		host := strings.TrimPrefix(strings.ToLower(parsed.Host), "www.")
		host = strings.TrimPrefix(host, "m.")
		host = strings.TrimPrefix(host, "music.")

		if host == "youtu.be" {
			id := strings.Trim(strings.Split(strings.TrimPrefix(parsed.Path, "/"), "/")[0], "/")
			if youtubeIDRegexp.MatchString(id) {
				return id
			}
		}

		if host == "youtube.com" || host == "youtube-nocookie.com" {
			if v := parsed.Query().Get("v"); youtubeIDRegexp.MatchString(v) {
				return v
			}
			parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
			if len(parts) >= 2 {
				switch parts[0] {
				case "shorts", "embed", "v", "live":
					if youtubeIDRegexp.MatchString(parts[1]) {
						return parts[1]
					}
				}
			}
		}
	}

	if match := youtubeFallbackRegexp.FindStringSubmatch(rawURL); len(match) > 1 {
		return match[1]
	}
	return ""
}

// downloadYouTube resolves a YouTube URL using yt-dlp (primary) with automatic
// fallback to Tool77.
func (s *Service) downloadYouTube(ctx context.Context, rawURL string) ([]*services.DownloadResult, error) {
	res, ytdlpErr := s.DownloadYouTubeViaYtDlp(ctx, rawURL)
	if ytdlpErr == nil && res != nil {
		return []*services.DownloadResult{res}, nil
	}

	tool77Res, tool77Err := s.DownloadYouTubeViaTool77(ctx, rawURL)
	if tool77Err == nil && tool77Res != nil {
		return []*services.DownloadResult{tool77Res}, nil
	}

	return nil, fmt.Errorf("youtube download failed (yt-dlp: %v; tool77: %v)", ytdlpErr, tool77Err)
}

// DownloadYouTubeViaYtDlp downloads a YouTube video using yt-dlp + ffmpeg
// with YTDLnis-style format sorting and Innertube player-client fallback.
func (s *Service) DownloadYouTubeViaYtDlp(ctx context.Context, rawURL string) (*services.DownloadResult, error) {
	videoID := extractYouTubeVideoID(rawURL)
	if videoID == "" {
		return nil, fmt.Errorf("invalid YouTube URL")
	}

	targetURL := normalizeYouTubeURL(rawURL)

	tmpDir, err := os.MkdirTemp("", "ytdlp-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := runYtDlp(ctx, tmpDir, targetURL, ""); err != nil {
		if isYouTubePlayerOrBotError(err) {
			if retryErr := runYtDlp(ctx, tmpDir, targetURL, "youtube:player_client=android_vr,tv,web"); retryErr != nil {
				return nil, fmt.Errorf("yt-dlp failed: %w (retry: %v)", err, retryErr)
			}
		} else {
			return nil, fmt.Errorf("yt-dlp failed: %w", err)
		}
	}

	videoPath, title, err := findYtDlpOutput(tmpDir)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(videoPath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat yt-dlp output: %w", err)
	}
	if info.Size() > maxDownloadSize {
		return nil, fmt.Errorf("media too large to send via WhatsApp")
	}

	data, err := os.ReadFile(videoPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read yt-dlp output: %w", err)
	}
	if len(data) > maxDownloadSize {
		return nil, fmt.Errorf("media too large to send via WhatsApp")
	}

	if title == "" {
		title = "YouTube video"
	}

	return &services.DownloadResult{
		Type:     "video",
		URL:      targetURL,
		Title:    title,
		Caption:  title,
		MimeType: "video/mp4",
		Filename: sanitizeFilename(title) + ".mp4",
		Provider: "youtube",
		Buffer:   data,
	}, nil
}

func runYtDlp(ctx context.Context, tmpDir, targetURL, extractorArgs string) error {
	args := []string{
		"--no-playlist",
		"-S", "res:720,fps,vcodec:h264,acodec:m4a,ext:mp4:m4a",
		"-f", "bv*[filesize<42M]+ba[filesize<8M]/b[filesize<50M]/bv*[height<=720]+ba/b[height<=720]/b",
		"--merge-output-format", "mp4",
		"--no-mtime",
		"--write-info-json",
		"--cache-dir", filepath.Join(tmpDir, ".cache"),
		"-o", filepath.Join(tmpDir, "video.%(ext)s"),
	}

	if cookiesPath := findCookiesFile(); cookiesPath != "" {
		args = append(args, "--cookies", cookiesPath)
	}
	if extractorArgs != "" {
		args = append(args, "--extractor-args", extractorArgs)
	}
	args = append(args, targetURL)

	cmd := exec.CommandContext(ctx, "yt-dlp", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func findCookiesFile() string {
	for _, envKey := range []string{"YTDLP_COOKIES", "COOKIES_FILE"} {
		if p := strings.TrimSpace(os.Getenv(envKey)); p != "" {
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
	}
	return ""
}

func isYouTubePlayerOrBotError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	markers := []string{
		"sign in to confirm",
		"not a bot",
		"player",
		"http error 403",
		"unable to extract",
		"nsig",
		"signature",
		"requested format is not available",
	}
	for _, m := range markers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

func findYtDlpOutput(tmpDir string) (string, string, error) {
	var title string
	if infoBytes, err := os.ReadFile(filepath.Join(tmpDir, "video.info.json")); err == nil {
		var meta struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(infoBytes, &meta) == nil {
			title = strings.TrimSpace(meta.Title)
		}
	}

	mp4Path := filepath.Join(tmpDir, "video.mp4")
	if info, err := os.Stat(mp4Path); err == nil && !info.IsDir() {
		return mp4Path, title, nil
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return "", title, fmt.Errorf("failed to read yt-dlp output dir: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".part") || strings.HasPrefix(name, ".") {
			continue
		}
		return filepath.Join(tmpDir, name), title, nil
	}

	return "", title, fmt.Errorf("yt-dlp produced no output file")
}
