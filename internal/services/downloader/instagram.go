package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"crazyzbot-go/internal/services"
)

const (
	igDesktopUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
	igMobileUA       = "Instagram 347.0.0.30.101 Android (33/13; 540dpi; 1080x2400; samsung; SM-S908E; q5q; qcom; en_US; 679421354)"
	igAppID          = "936619743392459"
	igSnapSaveTimeout = 50 * time.Second
)

var (
	igPathRe   = regexp.MustCompile(`^/(?:(p|reel|reels|tv)|share/(p|reel|reels))/([A-Za-z0-9_-]+)`)
	igScriptRe = regexp.MustCompile(`(?is)<script[^>]*data-sjs[^>]*>(.*?)</script>`)
)

type igNormalizedURL struct {
	URL       string
	Shortcode string
	Kind      string // "p", "reel", "tv"
	IsShare   bool
}

// normalizeInstagramURL strips tracking query parameters and extracts the shortcode and kind.
func normalizeInstagramURL(rawURL string) (*igNormalizedURL, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("invalid Instagram URL")
	}

	host := strings.TrimPrefix(strings.ToLower(parsed.Host), "www.")
	host = strings.TrimPrefix(host, "m.")
	if host != "instagram.com" && host != "instagr.am" {
		return nil, fmt.Errorf("not an Instagram URL: %s", parsed.Host)
	}

	matches := igPathRe.FindStringSubmatch(parsed.Path)
	if len(matches) < 4 {
		return nil, fmt.Errorf("unsupported Instagram URL path: %s", parsed.Path)
	}

	kind := matches[1]
	isShare := false
	if kind == "" {
		kind = matches[2]
		isShare = true
	}
	if kind == "reels" {
		kind = "reel"
	}
	shortcode := matches[3]

	canonical := fmt.Sprintf("https://www.instagram.com/%s/%s/", kind, shortcode)
	if isShare {
		canonical = fmt.Sprintf("https://www.instagram.com/share/%s/%s/", kind, shortcode)
	}

	return &igNormalizedURL{
		URL:       canonical,
		Shortcode: shortcode,
		Kind:      kind,
		IsShare:   isShare,
	}, nil
}

// shortcodeToMediaID mathematically converts an Instagram base64 URL-safe shortcode
// into the corresponding numeric media ID.
func shortcodeToMediaID(shortcode string) (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	id := new(big.Int)
	base := big.NewInt(64)
	for _, ch := range shortcode {
		idx := strings.IndexRune(alphabet, ch)
		if idx == -1 {
			return "", fmt.Errorf("invalid shortcode character: %c", ch)
		}
		id.Mul(id, base)
		id.Add(id, big.NewInt(int64(idx)))
	}
	if id.Sign() <= 0 {
		return "", fmt.Errorf("invalid calculated media ID")
	}
	return id.String(), nil
}

func (s *Service) downloadInstagram(ctx context.Context, rawURL string) ([]*services.DownloadResult, error) {
	norm, err := normalizeInstagramURL(rawURL)
	if err != nil {
		return nil, err
	}

	if norm.IsShare {
		if resolved, err := s.resolveInstagramShareURL(ctx, norm.URL); err == nil {
			norm = resolved
		}
	}

	var errs []string

	// Tier 1: Direct Instagram webpage (xig_polaris_media) - fast, no cookies, supports photos/carousels/reels.
	if items, caption, err := s.fetchInstagramPolaris(ctx, norm); err == nil && len(items) > 0 {
		if res, dlErr := s.instagramResultsFromMedia(ctx, norm.Shortcode, items, caption); dlErr == nil && len(res) > 0 {
			return res, nil
		} else if dlErr != nil {
			errs = append(errs, fmt.Sprintf("polaris download: %v", dlErr))
		}
	} else if err != nil {
		errs = append(errs, fmt.Sprintf("polaris: %v", err))
	}

	// Tier 2: Instagram Mobile API (when INSTAGRAM_COOKIES is configured).
	if cookies := strings.TrimSpace(os.Getenv("INSTAGRAM_COOKIES")); cookies != "" {
		if items, caption, err := s.fetchInstagramMobileAPI(ctx, norm, cookies); err == nil && len(items) > 0 {
			if res, dlErr := s.instagramResultsFromMedia(ctx, norm.Shortcode, items, caption); dlErr == nil && len(res) > 0 {
				return res, nil
			} else if dlErr != nil {
				errs = append(errs, fmt.Sprintf("mobile api download: %v", dlErr))
			}
		} else if err != nil {
			errs = append(errs, fmt.Sprintf("mobile api: %v", err))
		}
	}

	// Tier 3: yt-dlp CLI tier (reliable for Reels and video posts).
	if res, err := s.downloadInstagramYtDlp(ctx, norm); err == nil && len(res) > 0 {
		return res, nil
	} else if err != nil {
		errs = append(errs, fmt.Sprintf("yt-dlp: %v", err))
	}

	// Tier 4: Fixed SnapSave fallback (prefers full-res link over thumb, 50s timeout, retry once).
	if items, err := s.fetchInstagramSnapSave(ctx, norm.URL); err == nil && len(items) > 0 {
		if res, dlErr := s.instagramResultsFromMedia(ctx, norm.Shortcode, items, "Instagram media"); dlErr == nil && len(res) > 0 {
			return res, nil
		} else if dlErr != nil {
			errs = append(errs, fmt.Sprintf("snapsave download: %v", dlErr))
		}
	} else if err != nil {
		errs = append(errs, fmt.Sprintf("snapsave: %v", err))
	}

	return nil, fmt.Errorf("Instagram download failed (%s)", strings.Join(errs, "; "))
}

func (s *Service) resolveInstagramShareURL(ctx context.Context, shareURL string) (*igNormalizedURL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, shareURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", igDesktopUA)
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.Request != nil && resp.Request.URL != nil {
		if resolved, err := normalizeInstagramURL(resp.Request.URL.String()); err == nil && !resolved.IsShare {
			return resolved, nil
		}
	}
	return nil, errors.New("could not resolve Instagram share URL")
}

// --- Shared IG API / Polaris JSON structures ---

type igMediaCandidate struct {
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type igImageVersions struct {
	Candidates []igMediaCandidate `json:"candidates"`
}

type igVideoVersion struct {
	Type   int    `json:"type"`
	URL    string `json:"url"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type igMediaItem struct {
	MediaType      int              `json:"media_type"` // 1=photo, 2=video, 8=carousel
	VideoVersions  []igVideoVersion `json:"video_versions"`
	ImageVersions2 *igImageVersions `json:"image_versions2"`
	CarouselMedia  []struct {
		MediaType      int              `json:"media_type"`
		VideoVersions  []igVideoVersion `json:"video_versions"`
		ImageVersions2 *igImageVersions `json:"image_versions2"`
	} `json:"carousel_media"`
	Caption *struct {
		Text string `json:"text"`
	} `json:"caption"`
}

func (s *Service) fetchInstagramPolaris(ctx context.Context, norm *igNormalizedURL) ([]mediaItem, string, error) {
	pageURL := fmt.Sprintf("https://www.instagram.com/p/%s/", norm.Shortcode)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", igDesktopUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	if cookies := strings.TrimSpace(os.Getenv("INSTAGRAM_COOKIES")); cookies != "" {
		req.Header.Set("Cookie", cookies)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var buf strings.Builder
	tmp := make([]byte, 32*1024)
	for {
		n, rErr := resp.Body.Read(tmp)
		if n > 0 {
			buf.Write(tmp[:n])
		}
		if rErr != nil {
			break
		}
	}

	return parseInstagramPolarisHTML(buf.String(), norm.Kind)
}

func parseInstagramPolarisHTML(pageHTML string, kind string) ([]mediaItem, string, error) {
	for _, match := range igScriptRe.FindAllStringSubmatch(pageHTML, -1) {
		rawJSON := match[1]
		if !strings.Contains(rawJSON, "xig_polaris_media") {
			continue
		}
		var root any
		if err := json.Unmarshal([]byte(rawJSON), &root); err != nil {
			continue
		}
		polarisObj := findJSONKey(root, "xig_polaris_media")
		if polarisObj == nil {
			continue
		}
		target := polarisObj
		if gated, ok := polarisObj["if_not_gated_logged_out"].(map[string]any); ok && gated != nil {
			target = gated
		}
		encoded, err := json.Marshal(target)
		if err != nil {
			continue
		}
		var item igMediaItem
		if err := json.Unmarshal(encoded, &item); err != nil {
			continue
		}
		items, caption := convertIGMediaItem(&item, kind)
		if len(items) > 0 {
			return items, caption, nil
		}
	}
	return nil, "", errors.New("no xig_polaris_media found in page")
}

func findJSONKey(node any, key string) map[string]any {
	switch v := node.(type) {
	case map[string]any:
		if sub, ok := v[key].(map[string]any); ok && sub != nil {
			return sub
		}
		for _, child := range v {
			if found := findJSONKey(child, key); found != nil {
				return found
			}
		}
	case []any:
		for _, child := range v {
			if found := findJSONKey(child, key); found != nil {
				return found
			}
		}
	}
	return nil
}

func (s *Service) fetchInstagramMobileAPI(ctx context.Context, norm *igNormalizedURL, cookies string) ([]mediaItem, string, error) {
	mediaID, err := shortcodeToMediaID(norm.Shortcode)
	if err != nil {
		return nil, "", err
	}

	endpoint := fmt.Sprintf("https://i.instagram.com/api/v1/media/%s/info/", mediaID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", igMobileUA)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-IG-App-ID", igAppID)
	req.Header.Set("Cookie", cookies)
	for _, part := range strings.Split(cookies, ";") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, "csrftoken=") {
			req.Header.Set("X-CSRFToken", strings.TrimPrefix(part, "csrftoken="))
			break
		}
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("mobile API HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Items []igMediaItem `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, "", err
	}
	if len(payload.Items) == 0 {
		return nil, "", errors.New("empty mobile API items")
	}

	items, caption := convertIGMediaItem(&payload.Items[0], norm.Kind)
	if len(items) == 0 {
		return nil, "", errors.New("no media items in mobile API response")
	}
	return items, caption, nil
}

func convertIGMediaItem(item *igMediaItem, kind string) ([]mediaItem, string) {
	caption := "Instagram media"
	if item.Caption != nil && strings.TrimSpace(item.Caption.Text) != "" {
		caption = strings.TrimSpace(item.Caption.Text)
	}

	var items []mediaItem
	switch item.MediaType {
	case 8: // carousel
		for _, cm := range item.CarouselMedia {
			if cm.MediaType == 2 || len(cm.VideoVersions) > 0 {
				if vURL := bestIGVideoURL(cm.VideoVersions); vURL != "" {
					items = append(items, mediaItem{Type: "video", URL: vURL})
					continue
				}
			}
			if pURL := bestIGPhotoURL(cm.ImageVersions2); pURL != "" {
				items = append(items, mediaItem{Type: "image", URL: pURL})
			}
		}
	case 2: // single video
		if vURL := bestIGVideoURL(item.VideoVersions); vURL != "" {
			items = append(items, mediaItem{Type: "video", URL: vURL})
		}
	default: // single photo (or reel fallback guard)
		if kind == "reel" || kind == "tv" {
			if vURL := bestIGVideoURL(item.VideoVersions); vURL != "" {
				items = append(items, mediaItem{Type: "video", URL: vURL})
			}
			return items, caption
		}
		if pURL := bestIGPhotoURL(item.ImageVersions2); pURL != "" {
			items = append(items, mediaItem{Type: "image", URL: pURL})
		}
	}

	return dedupeMedia(items), caption
}

func bestIGVideoURL(versions []igVideoVersion) string {
	if len(versions) == 0 {
		return ""
	}
	best := versions[0]
	bestArea := best.Width * best.Height
	for _, v := range versions[1:] {
		if v.URL == "" {
			continue
		}
		area := v.Width * v.Height
		if area > bestArea {
			best = v
			bestArea = area
		}
	}
	return best.URL
}

func bestIGPhotoURL(img *igImageVersions) string {
	if img == nil || len(img.Candidates) == 0 {
		return ""
	}
	// Candidates[0] is Instagram's highest-resolution original candidate; if dimensions are populated,
	// pick the largest area just in case.
	best := img.Candidates[0]
	bestArea := best.Width * best.Height
	for _, c := range img.Candidates[1:] {
		if c.URL == "" {
			continue
		}
		area := c.Width * c.Height
		if area > bestArea {
			best = c
			bestArea = area
		}
	}
	return best.URL
}

// --- Tier 3: yt-dlp CLI ---

func (s *Service) downloadInstagramYtDlp(ctx context.Context, norm *igNormalizedURL) ([]*services.DownloadResult, error) {
	tmpDir, err := os.MkdirTemp("", "ig-ytdlp-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	outTemplate := filepath.Join(tmpDir, "%(autonumber)s_%(id)s.%(ext)s")
	args := []string{
		"--no-warnings",
		"--no-playlist",
		"-f", "best[ext=mp4][filesize<50M]/bestvideo[ext=mp4][filesize<45M]+bestaudio[ext=m4a]/best[ext=mp4]/best",
		"--merge-output-format", "mp4",
		"--max-filesize", "50M",
		"-o", outTemplate,
	}

	if cookiesFile := firstExistingFile(os.Getenv("INSTAGRAM_COOKIES_FILE"), os.Getenv("COOKIES_FILE")); cookiesFile != "" {
		args = append(args, "--cookies", cookiesFile)
	}
	args = append(args, norm.URL)

	cmd := exec.CommandContext(ctx, "yt-dlp", args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(output))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("%w: %s", err, msg)
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil, err
	}

	var files []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasSuffix(e.Name(), ".part") {
			continue
		}
		files = append(files, filepath.Join(tmpDir, e.Name()))
	}
	sort.Strings(files)

	if len(files) == 0 {
		return nil, errors.New("yt-dlp produced no output files")
	}

	results := make([]*services.DownloadResult, 0, len(files))
	for i, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if len(data) == 0 || len(data) > maxDownloadSize {
			continue
		}
		mimeType := normalizeDetectedMIME("video", http.DetectContentType(data), "")
		ext := extensionFromMIME("video", mimeType)
		caption := ""
		if len(results) == 0 {
			caption = "Instagram video"
		}
		results = append(results, &services.DownloadResult{
			Type:     "video",
			URL:      norm.URL,
			Title:    "Instagram video",
			Caption:  caption,
			MimeType: mimeType,
			Filename: fmt.Sprintf("instagram_%s_%d%s", norm.Shortcode, i+1, ext),
			Provider: "instagram",
			Buffer:   data,
		})
	}

	if len(results) == 0 {
		return nil, errors.New("yt-dlp output exceeded size limit or was unreadable")
	}
	return results, nil
}

func firstExistingFile(candidates ...string) string {
	for _, p := range candidates {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

// --- Tier 4: Fixed SnapSave Fallback ---

func (s *Service) fetchInstagramSnapSave(ctx context.Context, normalizedURL string) ([]mediaItem, error) {
	endpoints := []struct {
		url     string
		referer string
	}{
		{"https://snapsave.app/action.php?lang=en", "https://snapsave.app/"},
		{"https://snapsave.app/id/action.php?lang=id", "https://snapsave.app/id"},
	}

	var lastErr error
	for _, ep := range endpoints {
		body, err := s.postSnapSaveWithTimeout(ctx, ep.url, "https://snapsave.app", ep.referer, normalizedURL, igSnapSaveTimeout)
		if err != nil {
			lastErr = err
			continue
		}
		media := parseInstagramMedia(body)
		if len(media) > 0 {
			return media, nil
		}
		lastErr = errors.New("no Instagram media found in SnapSave response")
	}
	return nil, lastErr
}

func (s *Service) postSnapSaveWithTimeout(ctx context.Context, endpoint, origin, referer, rawURL string, timeout time.Duration) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	values := url.Values{"url": {rawURL}}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, strings.NewReader(values.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", referer)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("SnapSave HTTP %d", resp.StatusCode)
	}

	var sb strings.Builder
	buf := make([]byte, 32*1024)
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			sb.Write(buf[:n])
		}
		if rErr != nil {
			break
		}
	}

	params := getEncodedParams(sb.String())
	if len(params) < 6 {
		return "", errors.New("failed to decode SnapSave parameters")
	}
	decoded := decodeSnapApp(params)
	if decoded == "" {
		return "", errors.New("failed to decode SnapSave payload")
	}

	if alertMsg := extractSnapSaveAlert(decoded); alertMsg != "" {
		return "", fmt.Errorf("SnapSave alert: %s", alertMsg)
	}

	htmlSection := getDecodedSnapSave(decoded)
	if htmlSection == "" {
		return "", errors.New("empty SnapSave download section")
	}
	return htmlSection, nil
}

func extractSnapSaveAlert(decodedJS string) string {
	if strings.Contains(decodedJS, "download-section") {
		return ""
	}
	alertRe := regexp.MustCompile(`(?s)(?:innerHTML\s*=\s*|alert-box[^>]*>)\s*"([^"]+)"`)
	if m := alertRe.FindStringSubmatch(decodedJS); len(m) > 1 {
		return strings.TrimSpace(html.UnescapeString(strings.ReplaceAll(m[1], `\"`, `"`)))
	}
	return ""
}

func parseInstagramMedia(content string) []mediaItem {
	if items := parseInstagramDownloadItems(content); len(items) > 0 {
		return items
	}
	if items := parseInstagramTable(content); len(items) > 0 {
		return items
	}
	if items := parseInstagramCards(content); len(items) > 0 {
		return items
	}
	return parseInstagramSingleItem(content)
}

func parseInstagramDownloadItems(content string) []mediaItem {
	itemRe := regexp.MustCompile(`(?is)<div[^>]+class=["'][^"']*download-items[^"']*["'][^>]*>(.*?)</div>\s*</div>`)
	items := []mediaItem{}
	for _, match := range itemRe.FindAllStringSubmatch(content, -1) {
		block := match[1]
		link := normalizeSnapSaveURL(firstHref(block))
		thumb := normalizeSnapSaveURL(firstImageSrc(block))
		spanText := strings.ToLower(stripTags(block))

		isVideo := strings.Contains(block, "<video") ||
			strings.Contains(spanText, "video") ||
			strings.Contains(strings.ToLower(link), ".mp4")

		if isVideo {
			if link != "" {
				items = append(items, mediaItem{Type: "video", URL: link})
			}
			continue
		}

		// Always prefer full-res download link (<a href>) over low-res thumbnail (<img src>).
		imageURL := link
		if imageURL == "" {
			imageURL = thumb
		}
		if imageURL != "" && !strings.Contains(strings.ToLower(imageURL), ".mp4") {
			items = append(items, mediaItem{Type: "image", URL: imageURL})
		}
	}
	return dedupeMedia(items)
}

func parseInstagramTable(content string) []mediaItem {
	if !strings.Contains(content, "table") {
		return nil
	}
	if progressURL := firstProgressAPI(content); progressURL != "" {
		return []mediaItem{{Type: "video", URL: normalizeSnapSaveURL(progressURL)}}
	}
	var items []mediaItem
	for _, link := range extractLinks(content) {
		href := normalizeSnapSaveURL(link.Href)
		if href != "" && isLikelyInstagramMediaURL(href) &&
			(strings.Contains(strings.ToLower(href), ".mp4") || strings.Contains(strings.ToLower(link.Text), "download")) {
			items = append(items, mediaItem{Type: "video", URL: href})
		}
	}
	return dedupeMedia(items)
}

func parseInstagramCards(content string) []mediaItem {
	cardRe := regexp.MustCompile(`(?is)<div[^>]+class=["'][^"']*card[^"']*["'][^>]*>(.*?)</div>\s*</div>`)
	var items []mediaItem
	for _, match := range cardRe.FindAllStringSubmatch(content, -1) {
		block := match[1]
		href := normalizeSnapSaveURL(firstHref(block))
		if href == "" || !isLikelyInstagramMediaURL(href) {
			continue
		}
		if strings.Contains(strings.ToLower(stripTags(block)), "photo") || looksLikeImageURL(href) {
			items = append(items, mediaItem{Type: "image", URL: href})
		} else {
			items = append(items, mediaItem{Type: "video", URL: href})
		}
	}
	return dedupeMedia(items)
}

func parseInstagramSingleItem(content string) []mediaItem {
	if progressURL := firstProgressAPI(content); progressURL != "" {
		return []mediaItem{{Type: "video", URL: normalizeSnapSaveURL(progressURL)}}
	}
	var items []mediaItem
	for _, link := range extractLinks(content) {
		href := normalizeSnapSaveURL(link.Href)
		if href == "" || strings.HasPrefix(href, "#") || !isLikelyInstagramMediaURL(href) || !isLikelyMediaDownload(href, link.Text, link.Attrs) {
			continue
		}
		if strings.Contains(strings.ToLower(link.Text), "photo") || looksLikeImageURL(href) {
			items = append(items, mediaItem{Type: "image", URL: href})
		} else {
			items = append(items, mediaItem{Type: "video", URL: href})
		}
	}
	return dedupeMedia(items)
}

func isLikelyInstagramMediaURL(href string) bool {
	lower := strings.ToLower(href)
	if strings.Contains(lower, "play.google.com") || strings.Contains(lower, "apps.apple.com") {
		return false
	}
	if lower == "https://snapsave.app/" || lower == "https://snapsave.app" {
		return false
	}
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// --- Media download & MIME/Filename hygiene ---

func (s *Service) instagramResultsFromMedia(ctx context.Context, shortcode string, media []mediaItem, defaultTitle string) ([]*services.DownloadResult, error) {
	results := make([]*services.DownloadResult, 0, len(media))
	var lastErr error
	for i, item := range media {
		data, contentType, err := s.fetchBytes(ctx, item.URL)
		if err != nil {
			lastErr = err
			continue
		}
		detected := http.DetectContentType(data)
		mimeType := normalizeDetectedMIME(item.Type, detected, contentType)
		if !matchesMediaType(item.Type, mimeType) {
			lastErr = fmt.Errorf("download URL returned %s (detected %s)", contentType, detected)
			continue
		}
		ext := extensionFromMIME(item.Type, mimeType)
		filename := item.Filename
		if filename == "" {
			filename = fmt.Sprintf("instagram_%s_%d%s", shortcode, i+1, ext)
		}
		caption := ""
		if len(results) == 0 {
			caption = defaultTitle
		}
		results = append(results, &services.DownloadResult{
			Type:     item.Type,
			URL:      item.URL,
			Title:    defaultTitle,
			Caption:  caption,
			MimeType: mimeType,
			Filename: filename,
			Provider: "instagram",
			Buffer:   data,
		})
	}
	if len(results) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return results, nil
}

func normalizeDetectedMIME(mediaType, detected, headerCT string) string {
	// Prefer magic-byte detection when header is generic or empty.
	if detected != "" && detected != "application/octet-stream" && !strings.HasPrefix(detected, "text/") {
		return detected
	}
	if headerCT != "" && headerCT != "application/octet-stream" && !strings.HasPrefix(headerCT, "text/") {
		return headerCT
	}
	return mimeFromType(mediaType)
}

func extensionFromMIME(mediaType, mimeType string) string {
	switch strings.ToLower(mimeType) {
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/jpeg":
		return ".jpg"
	}
	if mediaType == "video" {
		return ".mp4"
	}
	return ".jpg"
}
