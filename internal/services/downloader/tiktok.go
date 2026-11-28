package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"crazyzbot-go/internal/services"
)

const (
	tikwmAPIEndpoint  = "https://tikwm.com/api/"
	tikwmBaseURL      = "https://tikwm.com"
	tikwmRateInterval = 1100 * time.Millisecond
)

var (
	tikwmRateMu      sync.Mutex
	tikwmLastRequest time.Time
)

type tikwmResponse struct {
	Code int        `json:"code"`
	Msg  string     `json:"msg"`
	Data *tikwmData `json:"data"`
}

type tikwmData struct {
	ID     string   `json:"id"`
	Title  string   `json:"title"`
	Cover  string   `json:"cover"`
	Play   string   `json:"play"`
	Hdplay string   `json:"hdplay"`
	Wmplay string   `json:"wmplay"`
	Music  string   `json:"music"`
	Images []string `json:"images"`
}

type htmlInput struct {
	Name  string
	Value string
	Type  string
	ID    string
}

func (s *Service) downloadTikTok(ctx context.Context, rawURL string) ([]*services.DownloadResult, error) {
	var errs []string

	if results, err := s.downloadTikTokTikWM(ctx, rawURL); err == nil && len(results) > 0 {
		return results, nil
	} else if err != nil {
		errs = append(errs, fmt.Sprintf("tikwm: %v", err))
	}

	if results, err := s.downloadTikTokMusicalDown(ctx, rawURL); err == nil && len(results) > 0 {
		return results, nil
	} else if err != nil {
		errs = append(errs, fmt.Sprintf("musicaldown: %v", err))
	}

	if results, err := s.downloadTikTokYtDlp(ctx, rawURL); err == nil && len(results) > 0 {
		return results, nil
	} else if err != nil {
		errs = append(errs, fmt.Sprintf("yt-dlp: %v", err))
	}

	if len(errs) == 0 {
		return nil, errors.New("no TikTok media found")
	}
	return nil, fmt.Errorf("all TikTok providers failed (%s)", strings.Join(errs, "; "))
}

func waitTikWMRateLimit(ctx context.Context) error {
	tikwmRateMu.Lock()
	now := time.Now()
	next := tikwmLastRequest.Add(tikwmRateInterval)
	if now.Before(next) {
		delay := next.Sub(now)
		tikwmLastRequest = next
		tikwmRateMu.Unlock()

		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	tikwmLastRequest = now
	tikwmRateMu.Unlock()
	return nil
}

func (s *Service) downloadTikTokTikWM(ctx context.Context, rawURL string) ([]*services.DownloadResult, error) {
	if err := waitTikWMRateLimit(ctx); err != nil {
		return nil, err
	}

	apiURL := tikwmAPIEndpoint + "?url=" + url.QueryEscape(rawURL) + "&hd=1"
	body, _, err := s.doRequest(ctx, http.MethodGet, apiURL, nil, map[string]string{
		"Accept": "application/json",
	})
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}

	data, err := parseTikWMResponse(body)
	if err != nil {
		return nil, err
	}

	return s.buildTikWMResults(ctx, data)
}

func parseTikWMResponse(body []byte) (*tikwmData, error) {
	var resp tikwmResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("invalid JSON response: %w", err)
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("API error (%d): %s", resp.Code, resp.Msg)
	}
	if resp.Data == nil {
		return nil, errors.New("empty data in response")
	}
	return resp.Data, nil
}

func (s *Service) buildTikWMResults(ctx context.Context, data *tikwmData) ([]*services.DownloadResult, error) {
	title := strings.TrimSpace(data.Title)

	// Photo slideshow: return all images and do not return video/audio.
	if len(data.Images) > 0 {
		if title == "" {
			title = "TikTok slideshow"
		}
		imageURLs := make([]string, 0, len(data.Images))
		for _, img := range data.Images {
			img = strings.TrimSpace(img)
			if img != "" {
				imageURLs = append(imageURLs, absolutizeURL(img, tikwmBaseURL))
			}
		}
		if len(imageURLs) == 0 {
			return nil, errors.New("slideshow contained no valid image URLs")
		}
		return s.fetchTikTokMediaList(ctx, "tiktok", "image", imageURLs, title)
	}

	if title == "" {
		title = "TikTok video"
	}

	// Video: prefer non-watermarked HD, falling back to SD play URL.
	var videoCandidates []string
	if u := strings.TrimSpace(data.Hdplay); u != "" {
		videoCandidates = append(videoCandidates, absolutizeURL(u, tikwmBaseURL))
	}
	if u := strings.TrimSpace(data.Play); u != "" {
		abs := absolutizeURL(u, tikwmBaseURL)
		if len(videoCandidates) == 0 || videoCandidates[0] != abs {
			videoCandidates = append(videoCandidates, abs)
		}
	}

	var lastErr error
	for _, videoURL := range videoCandidates {
		results, err := s.fetchTikTokMediaList(ctx, "tiktok", "video", []string{videoURL}, title)
		if err == nil && len(results) > 0 {
			return results, nil
		}
		lastErr = err
	}

	if u := strings.TrimSpace(data.Music); u != "" {
		results, err := s.fetchTikTokMediaList(ctx, "tiktok", "audio", []string{absolutizeURL(u, tikwmBaseURL)}, title)
		if err == nil && len(results) > 0 {
			return results, nil
		}
		lastErr = err
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("no playable TikTok media in response")
}

func (s *Service) downloadTikTokMusicalDown(ctx context.Context, rawURL string) ([]*services.DownloadResult, error) {
	body, headers, err := s.doRequest(ctx, http.MethodGet, "https://musicaldown.com/en", nil, map[string]string{})
	if err != nil {
		return nil, fmt.Errorf("failed to open MusicalDown: %w", err)
	}

	fields, ok := buildMusicalDownForm(string(body), rawURL)
	if !ok {
		return nil, errors.New("failed to locate MusicalDown URL input")
	}

	cookie := firstCookie(headers.Get("set-cookie"))
	postBody := strings.NewReader(fields.Encode())
	resultBody, _, err := s.doRequest(ctx, http.MethodPost, "https://musicaldown.com/download", postBody, map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Cookie":       cookie,
		"Origin":       "https://musicaldown.com",
		"Referer":      "https://musicaldown.com/en",
	})
	if err != nil {
		return nil, fmt.Errorf("MusicalDown request failed: %w", err)
	}

	content := string(resultBody)
	if images := extractTikTokSlideImages(content); len(images) > 0 {
		return s.fetchTikTokMediaList(ctx, "tiktok", "image", images, "TikTok slideshow")
	}

	links := extractLinks(content)
	var videoSD, videoHD, musicURL string
	for _, link := range links {
		if link.Href == "" || link.Href == "#modal2" {
			continue
		}
		dataEvent := strings.ToLower(attrValue(link.Attrs, "data-event"))
		switch {
		case videoHD == "" && strings.Contains(dataEvent, "hd"):
			videoHD = html.UnescapeString(link.Href)
		case videoSD == "" && strings.Contains(dataEvent, "mp4"):
			videoSD = html.UnescapeString(link.Href)
		case musicURL == "" && strings.Contains(link.Href, "type=mp3"):
			musicURL = html.UnescapeString(link.Href)
		}
	}

	title := textBetween(content, `<p class="video-desc">`, `</p>`)
	if title == "" {
		title = "TikTok video"
	}

	var videoCandidates []string
	if videoHD != "" {
		videoCandidates = append(videoCandidates, absolutizeURL(videoHD, "https://musicaldown.com"))
	}
	if videoSD != "" && videoSD != videoHD {
		videoCandidates = append(videoCandidates, absolutizeURL(videoSD, "https://musicaldown.com"))
	}
	for _, videoURL := range videoCandidates {
		if results, err := s.fetchTikTokMediaList(ctx, "tiktok", "video", []string{videoURL}, title); err == nil && len(results) > 0 {
			return results, nil
		}
	}

	if musicURL != "" {
		if results, err := s.fetchTikTokMediaList(ctx, "tiktok", "audio", []string{absolutizeURL(musicURL, "https://musicaldown.com")}, title); err == nil && len(results) > 0 {
			return results, nil
		}
	}

	return nil, errors.New("no TikTok media found in MusicalDown response")
}

func extractOrderedInputs(content string) []htmlInput {
	inputRe := regexp.MustCompile(`(?is)<input\b([^>]*)>`)
	nameRe := regexp.MustCompile(`(?is)name=["']([^"']+)["']`)
	valueRe := regexp.MustCompile(`(?is)value=["']([^"']*)["']`)
	typeRe := regexp.MustCompile(`(?is)type=["']([^"']*)["']`)
	idRe := regexp.MustCompile(`(?is)id=["']([^"']*)["']`)

	matches := inputRe.FindAllStringSubmatch(content, -1)
	inputs := make([]htmlInput, 0, len(matches))
	for _, match := range matches {
		attrs := match[1]
		nameMatch := nameRe.FindStringSubmatch(attrs)
		if len(nameMatch) < 2 {
			continue
		}
		var val, typ, id string
		if m := valueRe.FindStringSubmatch(attrs); len(m) > 1 {
			val = html.UnescapeString(m[1])
		}
		if m := typeRe.FindStringSubmatch(attrs); len(m) > 1 {
			typ = strings.ToLower(strings.TrimSpace(m[1]))
		}
		if m := idRe.FindStringSubmatch(attrs); len(m) > 1 {
			id = strings.ToLower(strings.TrimSpace(m[1]))
		}
		inputs = append(inputs, htmlInput{
			Name:  nameMatch[1],
			Value: val,
			Type:  typ,
			ID:    id,
		})
	}
	return inputs
}

// buildMusicalDownForm preserves all hidden/token inputs intact and populates only the URL text input.
func buildMusicalDownForm(content string, rawURL string) (url.Values, bool) {
	inputs := extractOrderedInputs(content)
	if len(inputs) == 0 {
		return nil, false
	}

	targetIdx := -1
	for i, in := range inputs {
		if in.ID == "link_url" {
			targetIdx = i
			break
		}
	}
	if targetIdx == -1 {
		for i, in := range inputs {
			if in.Type == "text" || in.Type == "url" {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx == -1 {
		for i, in := range inputs {
			if in.Type != "hidden" && in.Value == "" {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx == -1 {
		return nil, false
	}

	values := url.Values{}
	for i, in := range inputs {
		if i == targetIdx {
			values.Set(in.Name, rawURL)
		} else {
			values.Set(in.Name, in.Value)
		}
	}
	return values, true
}

func extractTikTokSlideImages(content string) []string {
	containerRe := regexp.MustCompile(`(?is)<div[^>]+class=["']col\s+s12\s+m3["'][^>]*>(.*?)</div>`)
	imageRe := regexp.MustCompile(`(?is)<img[^>]+src=["']([^"']+)["']`)
	seen := map[string]bool{}
	images := []string{}
	for _, container := range containerRe.FindAllStringSubmatch(content, -1) {
		if len(container) < 2 {
			continue
		}
		match := imageRe.FindStringSubmatch(container[1])
		if len(match) < 2 {
			continue
		}
		imageURL := html.UnescapeString(match[1])
		if imageURL != "" && strings.HasPrefix(imageURL, "http") && !seen[imageURL] {
			seen[imageURL] = true
			images = append(images, imageURL)
		}
	}
	return images
}

func (s *Service) downloadTikTokYtDlp(ctx context.Context, rawURL string) ([]*services.DownloadResult, error) {
	if _, err := exec.LookPath("yt-dlp"); err != nil {
		return nil, fmt.Errorf("yt-dlp not available: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "tiktok-ytdlp-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	outTemplate := filepath.Join(tmpDir, "%(id)s.%(ext)s")
	args := []string{
		"--no-playlist",
		"--no-mtime",
		"-f", "bv*[ext=mp4]+ba[ext=m4a]/b[ext=mp4]/bv*+ba/b",
		"--merge-output-format", "mp4",
		"--max-filesize", fmt.Sprintf("%d", maxDownloadSize),
		"-o", outTemplate,
	}
	if cookiesFile := ytDlpCookiesFile(); cookiesFile != "" {
		args = append(args, "--cookies", cookiesFile)
	}
	args = append(args, "--", rawURL)

	cmd := exec.CommandContext(ctx, "yt-dlp", args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("yt-dlp failed: %w (%s)", err, strings.TrimSpace(string(output)))
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil, err
	}

	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), ".part") {
			continue
		}
		fullPath := filepath.Join(tmpDir, entry.Name())
		data, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, err
		}
		if len(data) == 0 {
			continue
		}
		if len(data) > maxDownloadSize {
			return nil, fmt.Errorf("media too large to send via WhatsApp")
		}

		mimeType := normalizeTikTokMimeType("video", "", data)
		filename := normalizeTikTokFilename(entry.Name(), "video", mimeType, 0, 1)
		return []*services.DownloadResult{
			{
				Type:     "video",
				URL:      rawURL,
				Title:    "TikTok video",
				Caption:  "TikTok video",
				MimeType: mimeType,
				Filename: filename,
				Provider: "tiktok",
				Buffer:   data,
			},
		}, nil
	}

	return nil, errors.New("yt-dlp produced no output file")
}

func (s *Service) fetchTikTokMediaList(ctx context.Context, provider string, mediaType string, urls []string, title string) ([]*services.DownloadResult, error) {
	results := make([]*services.DownloadResult, 0, len(urls))
	var lastErr error
	total := len(urls)

	for i, itemURL := range urls {
		data, contentType, err := s.fetchBytes(ctx, itemURL)
		if err != nil {
			lastErr = err
			continue
		}
		if !matchesMediaType(mediaType, contentType) {
			lastErr = fmt.Errorf("download URL returned %s", contentType)
			continue
		}

		mimeType := normalizeTikTokMimeType(mediaType, contentType, data)
		filename := normalizeTikTokFilename(title, mediaType, mimeType, i+1, total)
		caption := ""
		if len(results) == 0 {
			caption = title
		}
		results = append(results, &services.DownloadResult{
			Type:     mediaType,
			URL:      itemURL,
			Title:    title,
			Caption:  caption,
			MimeType: mimeType,
			Filename: filename,
			Provider: provider,
			Buffer:   data,
		})
	}

	if len(results) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return results, nil
}

func normalizeTikTokMimeType(mediaType string, headerType string, data []byte) string {
	if headerType != "" {
		if parsed, _, err := mime.ParseMediaType(headerType); err == nil {
			headerType = parsed
		}
		if headerType != "" && headerType != "application/octet-stream" && matchesMediaType(mediaType, headerType) {
			return headerType
		}
	}

	if len(data) > 0 {
		sniffed := http.DetectContentType(data)
		if parsed, _, err := mime.ParseMediaType(sniffed); err == nil {
			sniffed = parsed
		}
		if sniffed != "" && sniffed != "application/octet-stream" && matchesMediaType(mediaType, sniffed) {
			return sniffed
		}
	}

	return mimeFromType(mediaType)
}

func normalizeTikTokFilename(title string, mediaType string, mimeType string, index int, total int) string {
	ext := extensionForMime(mediaType, mimeType)
	base := strings.TrimSpace(title)
	if base != "" {
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	base = sanitizeFilename(base)
	if base == "" || base == "download" {
		switch mediaType {
		case "image":
			base = "tiktok_slide"
		case "audio":
			base = "tiktok_audio"
		default:
			base = "tiktok_video"
		}
	}
	if total > 1 && index > 0 {
		return fmt.Sprintf("%s_%d%s", base, index, ext)
	}
	return base + ext
}

func extensionForMime(mediaType string, mimeType string) string {
	switch strings.ToLower(mimeType) {
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "audio/mpeg":
		return ".mp3"
	case "audio/mp4", "audio/m4a":
		return ".m4a"
	}

	switch mediaType {
	case "image":
		return ".jpg"
	case "audio":
		return ".mp3"
	default:
		return ".mp4"
	}
}
