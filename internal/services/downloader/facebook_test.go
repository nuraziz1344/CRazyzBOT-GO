package downloader

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFacebookResolveRedirectAndOGType(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/share/p/abc123/":
			http.Redirect(w, r, "/user/posts/pfbid02xyz/", http.StatusFound)
		case "/user/posts/pfbid02xyz/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><meta property="og:type" content="article" /></head></html>`))
		case "/share/v/vid123/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><link rel="canonical" href="` + srv.URL + `/page/videos/987654321/" /><meta property="og:type" content="video.other" /></head></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := srv.Client()

	resolved, ogType, err := resolveFacebookRedirect(context.Background(), client, srv.URL+"/share/p/abc123/", "")
	if err != nil {
		t.Fatalf("resolve share/p failed: %v", err)
	}
	if !strings.HasSuffix(resolved, "/user/posts/pfbid02xyz/") {
		t.Fatalf("unexpected resolved URL: %s", resolved)
	}
	if ogType != "article" {
		t.Fatalf("unexpected ogType: %q", ogType)
	}

	resolvedVid, ogTypeVid, err := resolveFacebookRedirect(context.Background(), client, srv.URL+"/share/v/vid123/", "")
	if err != nil {
		t.Fatalf("resolve share/v failed: %v", err)
	}
	if !strings.HasSuffix(resolvedVid, "/page/videos/987654321/") {
		t.Fatalf("unexpected canonical resolved URL: %s", resolvedVid)
	}
	if ogTypeVid != "video.other" {
		t.Fatalf("unexpected video ogType: %q", ogTypeVid)
	}
}

func TestFacebookAlbumAndSinglePhotoExtraction(t *testing.T) {
	albumHTML := `
	<meta property="og:title" content="Test Album" />
	"all_subattachments":{"count":2,"nodes":[
		{"deduplication_key":"k1","media":{"__typename":"Photo","viewer_image":{"height":2048,"width":1536,"uri":"https:\/\/scontent.xx.fbcdn.net\/v\/t39\/111111_222222_333333_n.jpg?stp=dst-jpg"},"image":{"uri":"https:\/\/scontent.xx.fbcdn.net\/v\/t39\/111111_222222_333333_n.jpg?stp=thumb"}}},
		{"deduplication_key":"k2","media":{"__typename":"Photo","viewer_image":{"height":1080,"width":1080,"uri":"https:\/\/scontent.xx.fbcdn.net\/v\/t39\/444444_555555_666666_n.jpg?stp=dst-jpg"}}}
	]}
	`
	photos, videos := extractFacebookAlbumMedia(albumHTML)
	if len(videos) != 0 {
		t.Fatalf("expected 0 videos, got %d", len(videos))
	}
	if len(photos) != 2 {
		t.Fatalf("expected 2 photos, got %d", len(photos))
	}
	if photos[0].Quality != "1536x2048" || !strings.Contains(photos[0].URL, "stp=dst-jpg") {
		t.Fatalf("unexpected first photo: %+v", photos[0])
	}

	singleHTML := `<meta property="og:title" content="Single Photo" />StoryAttachmentPhotoStyleRenderer "viewer_image":{"height":1200,"width":900},"photo_image":{"uri":"https:\/\/scontent.xx.fbcdn.net\/v\/t39\/777_888_999_n.jpg"}`
	info := parseFacebookPostHTML(singleHTML, false)
	if len(info.Photos) != 1 || !strings.Contains(info.Photos[0].URL, "777_888_999_n.jpg") {
		t.Fatalf("expected 1 single photo, got %+v", info.Photos)
	}
}

func TestFacebookVideoExtractionAndAdFiltering(t *testing.T) {
	pad := strings.Repeat("x", 2500)
	htmlWithAd := `
	{"is_sponsored":true,"progressive_url":"https:\/\/video.xx.fbcdn.net\/ad_hd.mp4","quality":"HD"}
	{"StoryAttachmentLinkOpenCallToActionRenderer":{},"browser_native_hd_url":"https:\/\/video.xx.fbcdn.net\/ad_native.mp4"}
	` + pad + `
	{"node":{"__typename":"Video","progressive_url":"https:\/\/video.xx.fbcdn.net\/real_sd.mp4","quality":"SD"}}
	{"node":{"__typename":"Video","progressive_url":"https:\/\/video.xx.fbcdn.net\/real_hd.mp4","quality":"HD"}}
	`
	prog := extractFacebookProgressiveVideos(htmlWithAd)
	if len(prog) != 2 {
		t.Fatalf("expected 2 non-ad progressive videos, got %d: %+v", len(prog), prog)
	}
	if prog[0].Quality != "hd" || !strings.Contains(prog[0].URL, "real_hd.mp4") {
		t.Fatalf("expected HD first and non-ad, got %+v", prog[0])
	}

	nativeHTML := `
	{"VIDEO_DR_STYLE":true,"browser_native_hd_url":"https:\/\/video.xx.fbcdn.net\/ad_native_hd.mp4"}
	` + pad + `
	{"id":"123","browser_native_hd_url":"https:\/\/video.xx.fbcdn.net\/real_native_hd.mp4","browser_native_sd_url":"https:\/\/video.xx.fbcdn.net\/real_native_sd.mp4"}
	`
	native := extractFacebookBrowserNativeVideos(nativeHTML)
	if len(native) != 2 {
		t.Fatalf("expected 2 native videos, got %d", len(native))
	}
	if !strings.Contains(native[0].URL, "real_native_hd.mp4") {
		t.Fatalf("expected ad native URL to be filtered, got %+v", native[0])
	}
}

func TestFacebookSnapSaveSingleBestQuality(t *testing.T) {
	// Reject error_video_private / #alert
	if items := parseFacebookSnapSaveMedia(`<div id="alert">error_video_private</div>`); len(items) != 0 {
		t.Fatalf("expected 0 items on alert, got %+v", items)
	}

	// Skip render.php / get_progressApi and pick single best HD direct MP4
	tableHTML := `
	<table>
		<tr><td>1080p (HD)</td><td><a onclick="get_progressApi('/render.php?token=abc')">Render</a></td></tr>
		<tr><td>720p (HD)</td><td><a href="https://cdn.snapsave.app/video_hd.mp4">Download HD</a></td></tr>
		<tr><td>360p (SD)</td><td><a href="https://cdn.snapsave.app/video_sd.mp4">Download SD</a></td></tr>
	</table>`
	items := parseFacebookSnapSaveMedia(tableHTML)
	if len(items) != 1 {
		t.Fatalf("expected exactly 1 best item, got %d: %+v", len(items), items)
	}
	if items[0].Type != "video" || items[0].URL != "https://cdn.snapsave.app/video_hd.mp4" {
		t.Fatalf("unexpected best item: %+v", items[0])
	}

	// Detect image properly
	imgHTML := `<div class="download-items"><a href="https://scontent.fbcdn.net/photo_n.jpg">Download Photo</a></div>`
	imgItems := parseFacebookSnapSaveMedia(imgHTML)
	if len(imgItems) != 1 || imgItems[0].Type != "image" {
		t.Fatalf("expected 1 image item, got %+v", imgItems)
	}
}

func TestFacebookMetadataHygiene(t *testing.T) {
	// JPEG magic bytes with octet-stream header should become image/jpeg + .jpg
	jpegHeader := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	res := buildFacebookDownloadResult(jpegHeader, "application/octet-stream", "image", "https://example.com/a", "🎬 10K views | My Photo", true, 1)
	if res.MimeType != "image/jpeg" {
		t.Fatalf("expected image/jpeg, got %s", res.MimeType)
	}
	if !strings.HasSuffix(res.Filename, ".jpg") {
		t.Fatalf("expected .jpg filename, got %s", res.Filename)
	}
	if res.Caption != "My Photo" {
		t.Fatalf("expected cleaned caption 'My Photo', got %q", res.Caption)
	}
}
