package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"crazyzbot-go/internal/services"
)

const (
	fbMaxResponseBytes = 16 << 20
	fbSnapSaveTimeout  = 45 * time.Second
	fbCrawlerUA        = "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_voiced.php)"
	fbBrowserUA        = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
)

var (
	fbOGTypeRe      = regexp.MustCompile(`<meta[^>]*(?:property|content)="og:type"[^>]*content="([^"]+)"|<meta[^>]*content="([^"]+)"[^>]*(?:property|content)="og:type"`)
	fbOGTitleRe     = regexp.MustCompile(`<meta[^>]*(?:property|content)="og:title"[^>]*content="([^"]+)"|<meta[^>]*content="([^"]+)"[^>]*(?:property|content)="og:title"`)
	fbOGImageRe     = regexp.MustCompile(`<meta[^>]*(?:property|content)="og:image"[^>]*content="([^"]+)"|<meta[^>]*content="([^"]+)"[^>]*(?:property|content)="og:image"`)
	fbCanonicalRe   = regexp.MustCompile(`<link[^>]+rel="canonical"[^>]+href="([^"]+)"`)
	fbOGURLRe       = regexp.MustCompile(`<meta[^>]+property="og:url"[^>]+content="([^"]+)"`)
	fbAlbumBlockRe  = regexp.MustCompile(`"all_subattachments":\{"count":(\d+)`)
	fbAlbumViewerRe = regexp.MustCompile(`"viewer_image":\{"height":(\d+),"width":(\d+),"uri":"(https:\\?/\\?/scontent[^"]+?)"`)
	fbAlbumThumbRe  = regexp.MustCompile(`"image":\{"uri":"(https:\\?/\\?/scontent[^"]+?)"`)
	fbPhotoBaseRe   = regexp.MustCompile(`/(\d{6,}_\d+_\d+)_`)
	fbAlbumNodeRe   = regexp.MustCompile(`"deduplication_key"`)
	fbSinglePhotoRe = regexp.MustCompile(`"photo_image":\{"uri":"(https:\\?/\\?/scontent[^"]+?)"`)
	fbCometImageRe  = regexp.MustCompile(`https?:\\?/\\?/[^\s"'>]+?fbcdn\.net[^\s"'>]+?(?:_n\.[a-zA-Z0-9]+|/t39\.[^\s"'>]+?\.[a-zA-Z0-9]+)[^\s"'>]*`)

	fbProgressiveURLRe = regexp.MustCompile(`"progressive_url":"(https:\\?/\\?/[^"]+?)"[^}]*?"quality":"(\w+)"`)
	fbBrowserNativeHD  = regexp.MustCompile(`"browser_native_hd_url":"(https:\\?/\\?/[^"]+?)"`)
	fbBrowserNativeSD  = regexp.MustCompile(`"browser_native_sd_url":"(https:\\?/\\?/[^"]+?)"`)
	fbPlayableHDRe     = regexp.MustCompile(`"playable_url_quality_hd":"(https?:\\?/\\?/[^"]+)"`)
	fbPlayableSDRe     = regexp.MustCompile(`"playable_url":"(https?:\\?/\\?/[^"]+)"`)
	fbEmbedHDRe        = regexp.MustCompile(`"hd_src":"([^"]+)"`)
	fbEmbedSDRe        = regexp.MustCompile(`"sd_src":"([^"]+)"`)
	fbMessageTextRe    = regexp.MustCompile(`"message":\{"text":"((?:[^"\\]|\\.)*)"`)
	fbTitleTagRe       = regexp.MustCompile(`<title[^>]*>([^<]+)</title>`)

	fbVideoIDPatterns = []*regexp.Regexp{
		regexp.MustCompile(`/videos/(?:[^/]+/)?(\d+)/?`),
		regexp.MustCompile(`/reel/(\d+)`),
		regexp.MustCompile(`/watch/?\?.*?v=(\d+)`),
		regexp.MustCompile(`/story\.php\?.*?story_fbid=([^&]+)`),
		regexp.MustCompile(`/permalink\.php\?.*?story_fbid=([^&]+)`),
		regexp.MustCompile(`/posts/([^/?#]+)`),
	}
)

type fbMediaCandidate struct {
	Type    string // "image" or "video"
	Quality string // "hd", "sd", "1536x2048", etc.
	URL     string
}

type fbExtractedInfo struct {
	Caption string
	Photos  []fbMediaCandidate
	Videos  []fbMediaCandidate
}

func (s *Service) fbHTTPClient() *http.Client {
	if s != nil && s.httpClient != nil {
		return s.httpClient
	}
	return &http.Client{Timeout: apiTimeout}
}

func (s *Service) downloadFacebook(ctx context.Context, rawURL string) ([]*services.DownloadResult, error) {
	cookies := strings.TrimSpace(os.Getenv("FACEBOOK_COOKIES"))
	client := s.fbHTTPClient()

	// Tier 1: Direct pure-Go Facebook extractor (adapted from astra).
	resolvedURL, ogType, resolveErr := resolveFacebookRedirect(ctx, client, rawURL, cookies)
	if resolveErr != nil {
		resolvedURL = rawURL
	}

	isVideoURL, isGroup := classifyFacebookURL(resolvedURL)
	wantVideo := isVideoURL ||
		strings.Contains(rawURL, "/share/v/") ||
		strings.Contains(rawURL, "/share/r/") ||
		(!isGroup && !strings.Contains(rawURL, "/share/p/") && strings.HasPrefix(ogType, "video"))

	var tier1Err error
	if !strings.Contains(resolvedURL, "/login/") && !strings.Contains(resolvedURL, "/login.php") {
		if wantVideo {
			results, err := s.downloadFacebookVideoTier1(ctx, client, resolvedURL, cookies)
			if err == nil && len(results) > 0 {
				return results, nil
			}
			tier1Err = err
		} else {
			results, detectedVideo, err := s.downloadFacebookPostTier1(ctx, client, resolvedURL, cookies, isGroup)
			if err == nil && len(results) > 0 {
				return results, nil
			}
			tier1Err = err
			if detectedVideo {
				wantVideo = true
			}
		}
	} else {
		tier1Err = errors.New("Facebook post requires login")
	}

	// Tier 2: yt-dlp + ffmpeg fallback for videos/reels (or when Tier 1 found nothing).
	if wantVideo || tier1Err != nil {
		targetForYtDlp := resolvedURL
		if targetForYtDlp == "" || strings.Contains(targetForYtDlp, "/login") {
			targetForYtDlp = rawURL
		}
		if results, err := s.downloadFacebookViaYtDlp(ctx, targetForYtDlp); err == nil && len(results) > 0 {
			return results, nil
		}
	}

	// Tier 3: Fixed SnapSave fallback (45s timeout, skip render.php, single best direct link).
	fbCtx, cancel := context.WithTimeout(ctx, fbSnapSaveTimeout)
	defer cancel()
	body, err := s.postSnapSave(fbCtx, "https://snapsave.app/action.php?lang=en", "https://snapsave.app", "https://snapsave.app/id/facebook-reels-download", rawURL)
	if err == nil {
		media := parseFacebookSnapSaveMedia(body)
		if len(media) > 0 {
			if results, resErr := s.downloadFacebookSnapSaveResults(fbCtx, media); resErr == nil && len(results) > 0 {
				return results, nil
			}
		}
	}

	if tier1Err != nil {
		return nil, fmt.Errorf("Facebook download failed: %w", tier1Err)
	}
	return nil, errors.New("no Facebook media found")
}

func (s *Service) downloadFacebookVideoTier1(ctx context.Context, client *http.Client, resolvedURL, cookies string) ([]*services.DownloadResult, error) {
	info, embedErr := fetchFacebookVideoViaEmbed(ctx, client, resolvedURL, cookies)
	if embedErr == nil && len(info.Videos) > 0 {
		results, err := s.downloadBestFacebookVideo(ctx, info.Videos, info.Caption)
		if err == nil && len(results) > 0 {
			return results, nil
		}
	}

	// Fallback: fetch the page directly (or watch/?v=<id>) with full browser headers.
	pageURL := resolvedURL
	if vid := extractFacebookVideoID(resolvedURL); vid != "" && !strings.Contains(resolvedURL, "/videos/") && !strings.Contains(resolvedURL, "/reel/") {
		pageURL = "https://www.facebook.com/watch/?v=" + vid
	}
	pageHTML, err := fetchFacebookHTML(ctx, client, pageURL, cookies, true)
	if err != nil && cookies != "" {
		pageHTML, err = fetchFacebookHTML(ctx, client, pageURL, "", true)
	}
	if err != nil {
		if embedErr != nil {
			return nil, embedErr
		}
		return nil, err
	}

	vids := extractFacebookProgressiveVideos(pageHTML)
	if len(vids) == 0 {
		vids = extractFacebookBrowserNativeVideos(pageHTML)
	}
	if len(vids) == 0 {
		vids = extractFacebookPlayableFromPage(pageHTML)
	}
	if len(vids) == 0 {
		if embedErr != nil {
			return nil, embedErr
		}
		return nil, errors.New("no direct Facebook video URL found")
	}

	caption := extractFacebookOGTitle(pageHTML)
	if caption == "" {
		caption = extractFacebookVideoCaption(pageHTML)
	}
	return s.downloadBestFacebookVideo(ctx, vids, caption)
}

func (s *Service) downloadFacebookPostTier1(ctx context.Context, client *http.Client, resolvedURL, cookies string, isGroup bool) ([]*services.DownloadResult, bool, error) {
	// Use full browser headers first (works for public albums & single photos even without cookies).
	htmlStr, err := fetchFacebookHTML(ctx, client, resolvedURL, cookies, true)
	if err != nil && cookies != "" {
		htmlStr, err = fetchFacebookHTML(ctx, client, resolvedURL, "", true)
	}

	var info *fbExtractedInfo
	if err == nil {
		info = parseFacebookPostHTML(htmlStr, false)
	}

	// If browser fetch failed or found nothing, try facebookexternalhit/1.1 crawler UA for og:image/og:title.
	if info == nil || (len(info.Photos) == 0 && len(info.Videos) == 0) {
		if crawlerHTML, cErr := fetchFacebookHTML(ctx, client, resolvedURL, "", false); cErr == nil {
			cInfo := parseFacebookPostHTML(crawlerHTML, false)
			if len(cInfo.Photos) > 0 || len(cInfo.Videos) > 0 {
				info = cInfo
			}
			if htmlStr == "" {
				htmlStr = crawlerHTML
			}
		}
	}

	if info == nil || (len(info.Photos) == 0 && len(info.Videos) == 0) {
		// Group permalinks that are single videos sometimes only render a cover image or need embed.
		if isGroup || isFacebookVideoPage(htmlStr) {
			if vidsRes, vErr := s.downloadFacebookVideoTier1(ctx, client, resolvedURL, cookies); vErr == nil && len(vidsRes) > 0 {
				return vidsRes, true, nil
			}
			return nil, true, errors.New("no Facebook video found in post")
		}
		return nil, false, errors.New("no Facebook photos or videos found")
	}

	title := cleanFacebookCaption(info.Caption)
	if title == "" {
		title = "Facebook post"
	}

	var results []*services.DownloadResult
	var lastErr error

	for idx, photo := range info.Photos {
		data, contentType, fErr := s.fetchBytes(ctx, photo.URL)
		if fErr != nil {
			lastErr = fErr
			continue
		}
		res := buildFacebookDownloadResult(data, contentType, "image", photo.URL, title, len(results) == 0, idx+1)
		results = append(results, res)
	}

	for idx, video := range info.Videos {
		data, contentType, fErr := s.fetchBytes(ctx, video.URL)
		if fErr != nil {
			lastErr = fErr
			continue
		}
		res := buildFacebookDownloadResult(data, contentType, "video", video.URL, title, len(results) == 0, len(info.Photos)+idx+1)
		results = append(results, res)
	}

	// If a group post only yielded <= 1 photo (often a video poster), check embed for an actual video.
	if isGroup && len(info.Videos) == 0 && len(results) <= 1 {
		if vidsRes, vErr := s.downloadFacebookVideoTier1(ctx, client, resolvedURL, cookies); vErr == nil && len(vidsRes) > 0 {
			return vidsRes, true, nil
		}
	}

	if len(results) == 0 {
		if lastErr != nil {
			return nil, false, lastErr
		}
		return nil, false, errors.New("failed to download Facebook post media")
	}
	return results, false, nil
}

func (s *Service) downloadBestFacebookVideo(ctx context.Context, candidates []fbMediaCandidate, caption string) ([]*services.DownloadResult, error) {
	title := cleanFacebookCaption(caption)
	if title == "" {
		title = "Facebook video"
	}
	var lastErr error
	for _, cand := range candidates {
		data, contentType, err := s.fetchBytes(ctx, cand.URL)
		if err != nil {
			lastErr = err
			continue
		}
		if !matchesMediaType("video", contentType) {
			lastErr = fmt.Errorf("unexpected content-type %s", contentType)
			continue
		}
		res := buildFacebookDownloadResult(data, contentType, "video", cand.URL, title, true, 1)
		return []*services.DownloadResult{res}, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("no downloadable Facebook video candidate")
}

func (s *Service) downloadFacebookViaYtDlp(ctx context.Context, targetURL string) ([]*services.DownloadResult, error) {
	if _, err := exec.LookPath("yt-dlp"); err != nil {
		return nil, err
	}

	tmpDir, err := os.MkdirTemp("", "fb-ytdlp-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	outTemplate := filepath.Join(tmpDir, "video.%(ext)s")
	args := []string{
		"-S", "res:720,vcodec:h264,acodec:m4a,ext:mp4:m4a",
		"--merge-output-format", "mp4",
		"--max-filesize", "50M",
		"--no-playlist",
		"--no-warnings",
		"-o", outTemplate,
	}
	if cookiesFile := ytDlpCookiesFile(); cookiesFile != "" {
		args = append(args, "--cookies", cookiesFile)
	}
	args = append(args, targetURL)

	cmd := exec.CommandContext(ctx, "yt-dlp", args...)
	if output, err := cmd.CombinedOutput(); err != nil {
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
		info, err := entry.Info()
		if err != nil || info.Size() == 0 || info.Size() > maxDownloadSize {
			continue
		}
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		res := buildFacebookDownloadResult(data, "video/mp4", "video", targetURL, "Facebook video", true, 1)
		return []*services.DownloadResult{res}, nil
	}
	return nil, errors.New("yt-dlp produced no output file under 50MB")
}

func (s *Service) downloadFacebookSnapSaveResults(ctx context.Context, media []mediaItem) ([]*services.DownloadResult, error) {
	var lastErr error
	for idx, item := range media {
		data, contentType, err := s.fetchBytes(ctx, item.URL)
		if err != nil {
			lastErr = err
			continue
		}
		expectedType := item.Type
		if expectedType == "" {
			expectedType = "video"
		}
		if !matchesMediaType(expectedType, contentType) {
			// If SnapSave returned an image when we weren't sure, accept image/video as long as it's valid media.
			if strings.HasPrefix(contentType, "image/") {
				expectedType = "image"
			} else if strings.HasPrefix(contentType, "video/") {
				expectedType = "video"
			} else {
				lastErr = fmt.Errorf("download URL returned %s", contentType)
				continue
			}
		}
		title := "Facebook video"
		if expectedType == "image" {
			title = "Facebook post"
		}
		res := buildFacebookDownloadResult(data, contentType, expectedType, item.URL, title, true, idx+1)
		return []*services.DownloadResult{res}, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("failed to download SnapSave Facebook media")
}

func buildFacebookDownloadResult(data []byte, contentType, fallbackType, rawURL, title string, includeCaption bool, index int) *services.DownloadResult {
	title = cleanFacebookCaption(title)
	mimeType := normalizeFacebookMime(data, contentType, fallbackType)
	mediaType := fallbackType
	if strings.HasPrefix(mimeType, "image/") {
		mediaType = "image"
	} else if strings.HasPrefix(mimeType, "video/") {
		mediaType = "video"
	}

	ext := extFromMime(mimeType, mediaType)
	base := sanitizeFilename(title)
	if base == "" || base == "download" {
		base = "facebook"
	}
	filename := fmt.Sprintf("%s_%d%s", base, index, ext)

	caption := ""
	if includeCaption {
		caption = title
	}

	return &services.DownloadResult{
		Type:     mediaType,
		URL:      rawURL,
		Title:    title,
		Caption:  caption,
		MimeType: mimeType,
		Filename: filename,
		Provider: "facebook",
		Buffer:   data,
	}
}

func normalizeFacebookMime(data []byte, contentType, fallbackType string) string {
	ct := strings.TrimSpace(contentType)
	if ct != "" {
		if parsed, _, err := mime.ParseMediaType(ct); err == nil && parsed != "" {
			ct = strings.ToLower(parsed)
		}
	}
	if ct == "" || ct == "application/octet-stream" {
		if len(data) > 0 {
			detected := strings.ToLower(http.DetectContentType(data))
			if parsed, _, err := mime.ParseMediaType(detected); err == nil && parsed != "" {
				detected = parsed
			}
			if detected != "" && detected != "application/octet-stream" {
				return detected
			}
		}
		return mimeFromType(fallbackType)
	}
	return ct
}

func extFromMime(mimeType, fallbackType string) string {
	switch strings.ToLower(mimeType) {
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		if fallbackType == "image" {
			return ".jpg"
		}
		return ".mp4"
	}
}

func setFacebookBrowserHeaders(req *http.Request) {
	h := req.Header
	h.Set("User-Agent", fbBrowserUA)
	h.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	h.Set("Accept-Language", "en-US,en;q=0.9")
	h.Set("Sec-Ch-Ua", `"Chromium";v="120", "Not:A-Brand";v="99"`)
	h.Set("Sec-Ch-Ua-Mobile", "?0")
	h.Set("Sec-Ch-Ua-Platform", `"Linux"`)
	h.Set("Sec-Fetch-Dest", "document")
	h.Set("Sec-Fetch-Mode", "navigate")
	h.Set("Sec-Fetch-Site", "none")
	h.Set("Sec-Fetch-User", "?1")
	h.Set("Upgrade-Insecure-Requests", "1")
}

func resolveFacebookRedirect(ctx context.Context, client *http.Client, rawURL, cookies string) (string, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", "", fmt.Errorf("invalid URL: %w", err)
	}

	host := strings.ToLower(u.Host)
	path := u.Path
	if !(strings.HasPrefix(host, "fb.watch") || strings.HasPrefix(host, "www.fb.watch") || strings.Contains(path, "/fb.watch/") || strings.Contains(path, "/share/")) {
		return rawURL, "", nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", fmt.Errorf("create request: %w", err)
	}
	setFacebookBrowserHeaders(req)
	if cookies != "" {
		req.Header.Set("Cookie", cookies)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	htmlStr := string(body)

	ogType := extractFacebookOGType(htmlStr)
	finalURL := resp.Request.URL.String()
	if finalURL == rawURL {
		if m := fbCanonicalRe.FindStringSubmatch(htmlStr); len(m) > 1 {
			finalURL = html.UnescapeString(m[1])
		} else if m := fbOGURLRe.FindStringSubmatch(htmlStr); len(m) > 1 {
			finalURL = html.UnescapeString(m[1])
		}
	}

	if ogType == "" && !strings.Contains(rawURL, "/share/v/") && !strings.Contains(rawURL, "/share/r/") {
		ogType = probeFacebookOGType(ctx, client, finalURL)
	}
	return finalURL, ogType, nil
}

func probeFacebookOGType(ctx context.Context, client *http.Client, rawURL string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", fbCrawlerUA)

	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	return extractFacebookOGType(string(body))
}

func fetchFacebookHTML(ctx context.Context, client *http.Client, targetURL, cookies string, browserHeaders bool) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	if browserHeaders {
		setFacebookBrowserHeaders(req)
		if cookies != "" {
			req.Header.Set("Cookie", cookies)
		}
	} else {
		req.Header.Set("User-Agent", fbCrawlerUA)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", fmt.Errorf("HTTP %d fetching Facebook page", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, fbMaxResponseBytes))
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func fetchFacebookVideoViaEmbed(ctx context.Context, client *http.Client, targetURL, cookies string) (*fbExtractedInfo, error) {
	embedURL := "https://www.facebook.com/plugins/video.php?href=" + url.QueryEscape(targetURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, embedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create embed request: %w", err)
	}
	req.Header.Set("User-Agent", fbBrowserUA)
	if cookies != "" {
		req.Header.Set("Cookie", cookies)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("embed request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, fbMaxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read embed body: %w", err)
	}

	return parseFacebookEmbedHTML(string(body))
}

func parseFacebookEmbedHTML(htmlStr string) (*fbExtractedInfo, error) {
	var videos []fbMediaCandidate
	if m := fbEmbedHDRe.FindStringSubmatch(htmlStr); len(m) > 1 {
		videos = append(videos, fbMediaCandidate{Type: "video", Quality: "hd", URL: cleanFacebookJSURL(m[1])})
	}
	if m := fbEmbedSDRe.FindStringSubmatch(htmlStr); len(m) > 1 {
		videos = append(videos, fbMediaCandidate{Type: "video", Quality: "sd", URL: cleanFacebookJSURL(m[1])})
	}
	if len(videos) == 0 {
		return nil, errors.New("no video sources found in embed player")
	}

	caption := extractFacebookOGTitle(htmlStr)
	if caption == "" {
		caption = extractFacebookVideoCaption(htmlStr)
	}
	return &fbExtractedInfo{
		Caption: caption,
		Videos:  videos,
	}, nil
}

func parseFacebookPostHTML(htmlStr string, wantVideo bool) *fbExtractedInfo {
	info := &fbExtractedInfo{
		Caption: extractFacebookOGTitle(htmlStr),
	}

	if photos, videos := extractFacebookAlbumMedia(htmlStr); len(photos)+len(videos) > 0 {
		info.Photos = photos
		info.Videos = videos
		if info.Caption == "" {
			info.Caption = extractFacebookVideoCaption(htmlStr)
		}
		return info
	}

	if !wantVideo && !isFacebookVideoPage(htmlStr) {
		if single := extractFacebookSinglePhoto(htmlStr); single != nil {
			info.Photos = []fbMediaCandidate{*single}
			if info.Caption == "" {
				info.Caption = extractFacebookVideoCaption(htmlStr)
			}
			return info
		}
	}

	if wantVideo || isFacebookVideoPage(htmlStr) {
		vids := extractFacebookProgressiveVideos(htmlStr)
		if len(vids) == 0 {
			vids = extractFacebookBrowserNativeVideos(htmlStr)
		}
		if len(vids) > 0 {
			info.Videos = vids
			if info.Caption == "" {
				info.Caption = extractFacebookVideoCaption(htmlStr)
			}
			return info
		}
	}

	seen := make(map[string]bool)
	for _, m := range fbOGImageRe.FindAllStringSubmatch(htmlStr, -1) {
		val := m[1]
		if val == "" {
			val = m[2]
		}
		clean := cleanFacebookJSURL(html.UnescapeString(val))
		if isIgnoredFacebookAsset(clean) || seen[clean] {
			continue
		}
		seen[clean] = true
		info.Photos = append(info.Photos, fbMediaCandidate{Type: "image", URL: clean})
	}

	if len(info.Photos) == 0 && !wantVideo && !isFacebookVideoPage(htmlStr) {
		for _, m := range fbCometImageRe.FindAllString(htmlStr, -1) {
			clean := cleanFacebookJSURL(m)
			if isIgnoredFacebookAsset(clean) || seen[clean] {
				continue
			}
			seen[clean] = true
			info.Photos = append(info.Photos, fbMediaCandidate{Type: "image", URL: clean})
		}
	}

	if info.Caption == "" {
		info.Caption = extractFacebookVideoCaption(htmlStr)
	}
	return info
}

func extractFacebookAlbumMedia(htmlStr string) (photos, videos []fbMediaCandidate) {
	loc := fbAlbumBlockRe.FindStringSubmatchIndex(htmlStr)
	if loc == nil {
		return nil, nil
	}
	count := 0
	for _, c := range htmlStr[loc[2]:loc[3]] {
		count = count*10 + int(c-'0')
	}
	if count < 1 {
		return nil, nil
	}

	tail := htmlStr[loc[1]:]
	starts := fbAlbumNodeRe.FindAllStringIndex(tail, count+1)
	if len(starts) == 0 {
		return nil, nil
	}

	seen := make(map[string]bool)
	for i := 0; i < count && i < len(starts); i++ {
		end := len(tail)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		node := tail[starts[i][0]:end]

		if strings.Contains(node, `"__typename":"Video"`) {
			v := extractFacebookProgressiveVideos(node)
			if len(v) == 0 {
				v = extractFacebookBrowserNativeVideos(node)
			}
			if len(v) > 0 {
				videos = append(videos, v[0])
			}
			continue
		}

		if m := fbAlbumViewerRe.FindStringSubmatch(node); len(m) > 3 {
			clean := cleanFacebookJSURL(m[3])
			key := fbPhotoBaseName(clean)
			if key == "" {
				key = clean
			}
			if !seen[key] {
				seen[key] = true
				photos = append(photos, fbMediaCandidate{Type: "image", Quality: m[2] + "x" + m[1], URL: clean})
				continue
			}
		}
		if m := fbAlbumThumbRe.FindStringSubmatch(node); len(m) > 1 {
			clean := cleanFacebookJSURL(m[1])
			key := fbPhotoBaseName(clean)
			if key == "" {
				key = clean
			}
			if !seen[key] {
				seen[key] = true
				photos = append(photos, fbMediaCandidate{Type: "image", URL: clean})
			}
		}
	}
	return photos, videos
}

func extractFacebookSinglePhoto(htmlStr string) *fbMediaCandidate {
	loc := strings.Index(htmlStr, "StoryAttachmentPhotoStyleRenderer")
	if loc == -1 {
		return nil
	}
	end := loc + 2000
	if end > len(htmlStr) {
		end = len(htmlStr)
	}
	chunk := htmlStr[loc:end]
	if m := fbSinglePhotoRe.FindStringSubmatch(chunk); len(m) > 1 {
		return &fbMediaCandidate{Type: "image", URL: cleanFacebookJSURL(m[1])}
	}
	return nil
}

func extractFacebookProgressiveVideos(htmlStr string) []fbMediaCandidate {
	matches := fbProgressiveURLRe.FindAllStringSubmatchIndex(htmlStr, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var hd, sd []fbMediaCandidate
	for _, m := range matches {
		if len(m) < 6 {
			continue
		}
		if isFacebookAdContext(htmlStr, m[2]) {
			continue
		}
		clean := cleanFacebookJSURL(htmlStr[m[2]:m[3]])
		q := strings.ToLower(htmlStr[m[4]:m[5]])
		if seen[q] {
			continue
		}
		seen[q] = true
		item := fbMediaCandidate{Type: "video", Quality: q, URL: clean}
		if q == "hd" {
			hd = append(hd, item)
		} else {
			sd = append(sd, item)
		}
	}
	return append(hd, sd...)
}

func extractFacebookBrowserNativeVideos(htmlStr string) []fbMediaCandidate {
	var out []fbMediaCandidate
	for _, m := range fbBrowserNativeHD.FindAllStringSubmatchIndex(htmlStr, -1) {
		if len(m) >= 4 && !isFacebookAdContext(htmlStr, m[2]) {
			out = append(out, fbMediaCandidate{Type: "video", Quality: "hd", URL: cleanFacebookJSURL(htmlStr[m[2]:m[3]])})
			break
		}
	}
	for _, m := range fbBrowserNativeSD.FindAllStringSubmatchIndex(htmlStr, -1) {
		if len(m) >= 4 && !isFacebookAdContext(htmlStr, m[2]) {
			out = append(out, fbMediaCandidate{Type: "video", Quality: "sd", URL: cleanFacebookJSURL(htmlStr[m[2]:m[3]])})
			break
		}
	}
	return out
}

func extractFacebookPlayableFromPage(htmlStr string) []fbMediaCandidate {
	var out []fbMediaCandidate
	for _, m := range fbPlayableHDRe.FindAllStringSubmatchIndex(htmlStr, -1) {
		if len(m) >= 4 && !isFacebookAdContext(htmlStr, m[2]) {
			out = append(out, fbMediaCandidate{Type: "video", Quality: "hd", URL: cleanFacebookJSURL(htmlStr[m[2]:m[3]])})
			break
		}
	}
	for _, m := range fbPlayableSDRe.FindAllStringSubmatchIndex(htmlStr, -1) {
		if len(m) >= 4 && !isFacebookAdContext(htmlStr, m[2]) {
			out = append(out, fbMediaCandidate{Type: "video", Quality: "sd", URL: cleanFacebookJSURL(htmlStr[m[2]:m[3]])})
			break
		}
	}
	return out
}

func isFacebookAdContext(htmlStr string, matchStart int) bool {
	start := matchStart - 2000
	if start < 0 {
		start = 0
	}
	end := matchStart + 1000
	if end > len(htmlStr) {
		end = len(htmlStr)
	}
	window := htmlStr[start:end]
	return strings.Contains(window, "VIDEO_DR_STYLE") ||
		strings.Contains(window, "StoryAttachmentLinkOpenCallToActionRenderer") ||
		strings.Contains(window, `"link_style":"VIDEO_DR_STYLE"`) ||
		strings.Contains(window, `"is_sponsored":true`)
}

func isFacebookVideoPage(htmlStr string) bool {
	if strings.Contains(htmlStr, `content="Grup Facebook"`) ||
		strings.Contains(htmlStr, `content="Facebook Groups"`) ||
		strings.Contains(htmlStr, `property="og:url" content="https://www.facebook.com/groups/`) ||
		strings.Contains(htmlStr, `property="og:url" content="https://web.facebook.com/groups/`) {
		return false
	}
	return strings.HasPrefix(extractFacebookOGType(htmlStr), "video")
}

func classifyFacebookURL(rawURL string) (isVideo bool, isGroup bool) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false, false
	}
	path := u.Path
	isVideo = strings.Contains(path, "/videos/") ||
		strings.Contains(path, "/reel/") ||
		strings.Contains(path, "/watch") ||
		u.Query().Get("v") != ""
	isGroup = strings.Contains(path, "/groups/")
	return isVideo, isGroup
}

func extractFacebookVideoID(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	target := u.Path
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	for _, pat := range fbVideoIDPatterns {
		if m := pat.FindStringSubmatch(target); len(m) > 1 {
			return m[1]
		}
	}
	return ""
}

func extractFacebookOGType(htmlStr string) string {
	m := fbOGTypeRe.FindStringSubmatch(htmlStr)
	if len(m) < 3 {
		return ""
	}
	if m[1] != "" {
		return m[1]
	}
	return m[2]
}

func extractFacebookOGTitle(htmlStr string) string {
	t := fbOGTitleRe.FindStringSubmatch(htmlStr)
	if len(t) < 3 {
		return ""
	}
	val := t[1]
	if val == "" {
		val = t[2]
	}
	return html.UnescapeString(strings.TrimSpace(val))
}

func extractFacebookVideoCaption(htmlStr string) string {
	if m := fbMessageTextRe.FindStringSubmatch(htmlStr); len(m) > 1 {
		var s string
		if err := json.Unmarshal([]byte(`"`+m[1]+`"`), &s); err == nil && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if t := fbTitleTagRe.FindStringSubmatch(htmlStr); len(t) > 1 {
		return html.UnescapeString(strings.TrimSpace(t[1]))
	}
	return ""
}

func cleanFacebookCaption(caption string) string {
	trimmed := strings.TrimSpace(caption)
	if idx := strings.Index(trimmed, "|"); idx != -1 {
		prefix := strings.TrimSpace(trimmed[:idx])
		lowerPrefix := strings.ToLower(prefix)
		isStats := strings.HasPrefix(prefix, "🎬") ||
			strings.Contains(lowerPrefix, "view") ||
			strings.Contains(lowerPrefix, "react") ||
			strings.Contains(lowerPrefix, "comment") ||
			strings.Contains(lowerPrefix, "share") ||
			strings.Contains(lowerPrefix, "like") ||
			strings.Contains(lowerPrefix, "play") ||
			strings.Contains(lowerPrefix, "penayangan") ||
			strings.Contains(lowerPrefix, "tanggapan") ||
			strings.Contains(lowerPrefix, "suka") ||
			strings.Contains(lowerPrefix, "komentar") ||
			strings.Contains(lowerPrefix, "bagikan")
		if isStats {
			return strings.TrimSpace(trimmed[idx+1:])
		}
	}
	return trimmed
}

func fbPhotoBaseName(u string) string {
	m := fbPhotoBaseRe.FindStringSubmatch(u)
	if m == nil {
		return ""
	}
	return m[1]
}

func isIgnoredFacebookAsset(u string) bool {
	return u == "" ||
		strings.Contains(u, "static.xx") ||
		strings.Contains(u, "rsrc.php") ||
		strings.Contains(u, "/cp0/") ||
		strings.Contains(u, "/s40x40/") ||
		strings.Contains(u, "/s100x100/")
}

func cleanFacebookJSURL(u string) string {
	clean := strings.ReplaceAll(u, `\/`, `/`)
	clean = strings.ReplaceAll(clean, `\u0025`, "%")
	clean = strings.ReplaceAll(clean, `\u0026`, "&")
	clean = strings.ReplaceAll(clean, `&amp;`, `&`)
	return clean
}

// parseFacebookSnapSaveMedia parses SnapSave's decrypted HTML, skipping async
// /render.php progress endpoints and selecting only the single best direct media link.
func parseFacebookSnapSaveMedia(content string) []mediaItem {
	if strings.Contains(content, "error_video_private") || strings.Contains(content, `id="alert"`) {
		return nil
	}

	type scoredCandidate struct {
		item  mediaItem
		score int
	}
	var best *scoredCandidate

	consider := func(href, contextText string) {
		if href == "" || strings.HasPrefix(href, "#") {
			return
		}
		lowerHref := strings.ToLower(href)
		lowerCtx := strings.ToLower(contextText)
		if strings.Contains(lowerHref, "render.php") || strings.Contains(lowerCtx, "get_progressapi") {
			return
		}
		if !isLikelyMediaDownload(href, contextText, "") {
			return
		}

		mediaType := "video"
		if strings.Contains(lowerCtx, "photo") || strings.Contains(lowerCtx, "image") || looksLikeImageURL(href) {
			mediaType = "image"
		}

		score := 1
		if mediaType == "video" {
			score = 10
		}
		if strings.Contains(lowerCtx, "1080") {
			score += 50
		} else if strings.Contains(lowerCtx, "720") || strings.Contains(lowerCtx, "hd") {
			score += 40
		} else if strings.Contains(lowerCtx, "480") {
			score += 20
		} else if strings.Contains(lowerCtx, "sd") || strings.Contains(lowerCtx, "360") {
			score += 10
		}
		if strings.Contains(lowerHref, ".mp4") {
			score += 5
		}

		if best == nil || score > best.score {
			best = &scoredCandidate{
				item:  mediaItem{Type: mediaType, URL: href},
				score: score,
			}
		}
	}

	for _, link := range extractLinks(content) {
		href := normalizeSnapSaveURL(link.Href)
		consider(href, link.Text+" "+link.Attrs)
	}

	if best == nil {
		// Fallback for download-items / card containers if links weren't caught above.
		itemRe := regexp.MustCompile(`(?is)<div[^>]+class=["'][^"']*(?:download-items|card)[^"']*["'][^>]*>(.*?)</div>\s*</div>`)
		for _, match := range itemRe.FindAllStringSubmatch(content, -1) {
			href := normalizeSnapSaveURL(firstHref(match[1]))
			consider(href, stripTags(match[1]))
		}
	}

	if best == nil {
		return nil
	}
	return []mediaItem{best.item}
}
