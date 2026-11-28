package downloader

import (
	"strings"
	"testing"
)

func TestInstagramNormalizeURL(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantURL   string
		wantCode  string
		wantKind  string
		wantShare bool
		wantErr   bool
	}{
		{
			name:     "reel with tracking params",
			raw:      "https://www.instagram.com/reel/DgRy63aJyoD/?utm_source=ig_web_copy_link&avpt=NTc4MTIwNjQ2YQ==",
			wantURL:  "https://www.instagram.com/reel/DgRy63aJyoD/",
			wantCode: "DgRy63aJyoD",
			wantKind: "reel",
		},
		{
			name:     "reels plural normalized to reel",
			raw:      "https://instagram.com/reels/DgQlxKAzqg8/?igsh=abc",
			wantURL:  "https://www.instagram.com/reel/DgQlxKAzqg8/",
			wantCode: "DgQlxKAzqg8",
			wantKind: "reel",
		},
		{
			name:     "post carousel with tracking params",
			raw:      "https://www.instagram.com/p/DgPUcZYkY21/?utm_source=ig_web_copy_link&lqvp=NTc4MTIwNjQ2YQ==",
			wantURL:  "https://www.instagram.com/p/DgPUcZYkY21/",
			wantCode: "DgPUcZYkY21",
			wantKind: "p",
		},
		{
			name:     "mobile instagram host",
			raw:      "https://m.instagram.com/p/DgNNq67TSbf/?hvrq=123",
			wantURL:  "https://www.instagram.com/p/DgNNq67TSbf/",
			wantCode: "DgNNq67TSbf",
			wantKind: "p",
		},
		{
			name:      "share reel link",
			raw:       "https://www.instagram.com/share/reel/BA1234xyz/",
			wantURL:   "https://www.instagram.com/share/reel/BA1234xyz/",
			wantCode:  "BA1234xyz",
			wantKind:  "reel",
			wantShare: true,
		},
		{
			name:    "non-instagram host",
			raw:     "https://www.tiktok.com/@user/video/123",
			wantErr: true,
		},
		{
			name:    "profile url unsupported",
			raw:     "https://www.instagram.com/instagram/",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeInstagramURL(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.URL != tc.wantURL || got.Shortcode != tc.wantCode || got.Kind != tc.wantKind || got.IsShare != tc.wantShare {
				t.Fatalf("got %+v, want url=%q code=%q kind=%q share=%v", got, tc.wantURL, tc.wantCode, tc.wantKind, tc.wantShare)
			}
		})
	}
}

func TestInstagramShortcodeToMediaID(t *testing.T) {
	id, err := shortcodeToMediaID("DgNNq67TSbf")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id == "" {
		t.Fatal("expected non-empty media ID")
	}
	if _, err := shortcodeToMediaID("bad!code"); err == nil {
		t.Fatal("expected error for invalid shortcode character")
	}
}

func TestInstagramParsePolarisHTML(t *testing.T) {
	carouselHTML := `<html><head></head><body><script type="application/json" data-sjs>
	{"require":[["RelayPrefetchedStreamCache","next",[],{"__bbox":{"result":{"data":{"xig_polaris_media":{"if_not_gated_logged_out":{
		"media_type":8,
		"caption":{"text":"Carousel caption"},
		"carousel_media":[
			{"media_type":1,"image_versions2":{"candidates":[{"url":"https://cdn.example.com/1_full.jpg","width":1080,"height":1350},{"url":"https://cdn.example.com/1_small.jpg","width":320,"height":400}]}},
			{"media_type":2,"video_versions":[{"url":"https://cdn.example.com/2_low.mp4","width":480,"height":600},{"url":"https://cdn.example.com/2_hd.mp4","width":1080,"height":1350}]},
			{"media_type":1,"image_versions2":{"candidates":[{"url":"https://cdn.example.com/3_full.jpg"}]}}
		]
	}}}}}}]]}
	</script></body></html>`

	items, caption, err := parseInstagramPolarisHTML(carouselHTML, "p")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if caption != "Carousel caption" {
		t.Fatalf("caption = %q, want %q", caption, "Carousel caption")
	}
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	if items[0].Type != "image" || items[0].URL != "https://cdn.example.com/1_full.jpg" {
		t.Fatalf("item[0] = %+v", items[0])
	}
	if items[1].Type != "video" || items[1].URL != "https://cdn.example.com/2_hd.mp4" {
		t.Fatalf("item[1] = %+v", items[1])
	}
	if items[2].Type != "image" || items[2].URL != "https://cdn.example.com/3_full.jpg" {
		t.Fatalf("item[2] = %+v", items[2])
	}

	// Reel without video_versions must fail rather than returning a thumbnail image.
	reelNoVideoHTML := `<script type="application/json" data-sjs>
	{"xig_polaris_media":{"if_not_gated_logged_out":{"media_type":1,"image_versions2":{"candidates":[{"url":"https://cdn.example.com/poster.jpg"}]}}}}
	</script>`
	if _, _, err := parseInstagramPolarisHTML(reelNoVideoHTML, "reel"); err == nil {
		t.Fatal("expected error when reel has no video_versions")
	}
}

func TestInstagramParseSnapSaveDownloadItems(t *testing.T) {
	// Must prefer full-res <a href> over <img src="/thumb?token=..."> and keep all carousel items.
	html := `
	<div class="download-items">
		<div class="download-items__thumb"><img src="https://d.rapidcdn.app/thumb?token=lowres1" alt="thumb1"></div>
		<div class="download-items__btn"><a href="https://d.rapidcdn.app/v2?token=fullres1" class="abutton">Download Photo</a></div>
	</div></div>
	<div class="download-items">
		<div class="download-items__thumb"><img src="https://d.rapidcdn.app/thumb?token=lowres2" alt="thumb2"></div>
		<div class="download-items__btn"><a href="https://d.rapidcdn.app/v2?token=fullres2" class="abutton">Download Video</a></div>
	</div></div>
	<div class="download-items">
		<div class="download-items__thumb"><img src="https://d.rapidcdn.app/thumb?token=lowres3" alt="thumb3"></div>
		<div class="download-items__btn"><a href="https://d.rapidcdn.app/v2?token=fullres3" class="abutton">Download Photo</a></div>
	</div></div>`

	items := parseInstagramMedia(html)
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3: %+v", len(items), items)
	}
	for i, it := range items {
		if strings.Contains(it.URL, "/thumb?") {
			t.Fatalf("item[%d] unexpectedly used thumb URL: %s", i, it.URL)
		}
	}
	if items[0].Type != "image" || !strings.Contains(items[0].URL, "fullres1") {
		t.Fatalf("unexpected item[0]: %+v", items[0])
	}
	if items[1].Type != "video" || !strings.Contains(items[1].URL, "fullres2") {
		t.Fatalf("unexpected item[1]: %+v", items[1])
	}
	if items[2].Type != "image" || !strings.Contains(items[2].URL, "fullres3") {
		t.Fatalf("unexpected item[2]: %+v", items[2])
	}
}

func TestInstagramExtractSnapSaveAlert(t *testing.T) {
	js := `document.getElementById("alert").innerHTML = "Error: Unable to connect to Instagram server";`
	if got := extractSnapSaveAlert(js); got != "Error: Unable to connect to Instagram server" {
		t.Fatalf("got %q", got)
	}
}

func TestInstagramNormalizeDetectedMIME(t *testing.T) {
	if got := normalizeDetectedMIME("video", "video/mp4", "application/octet-stream"); got != "video/mp4" {
		t.Fatalf("got %q, want video/mp4", got)
	}
	if got := normalizeDetectedMIME("video", "application/octet-stream", "application/octet-stream"); got != "video/mp4" {
		t.Fatalf("got %q, want video/mp4", got)
	}
	if got := normalizeDetectedMIME("image", "image/jpeg", "application/octet-stream"); got != "image/jpeg" {
		t.Fatalf("got %q, want image/jpeg", got)
	}
	if ext := extensionFromMIME("video", "video/mp4"); ext != ".mp4" {
		t.Fatalf("got %q, want .mp4", ext)
	}
}
