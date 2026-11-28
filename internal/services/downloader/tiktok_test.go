package downloader

import (
	"strings"
	"testing"
)

func TestTikTokBuildMusicalDownFormPreservesHiddenInputs(t *testing.T) {
	sampleHTML := `
	<form action="/download" method="POST">
		<input type="hidden" name="csrf_token" value="secret-abc-123">
		<input id="link_url" type="text" name="url" placeholder="Paste TikTok link">
		<input type="hidden" name="verify" value="1">
	</form>`

	targetURL := "https://www.tiktok.com/@nanaa_clipp/video/7707540581077224724"
	for i := 0; i < 100; i++ {
		values, ok := buildMusicalDownForm(sampleHTML, targetURL)
		if !ok {
			t.Fatalf("iteration %d: buildMusicalDownForm returned ok=false", i)
		}
		if got := values.Get("url"); got != targetURL {
			t.Fatalf("iteration %d: url = %q, want %q", i, got, targetURL)
		}
		if got := values.Get("csrf_token"); got != "secret-abc-123" {
			t.Fatalf("iteration %d: csrf_token overwritten: %q", i, got)
		}
		if got := values.Get("verify"); got != "1" {
			t.Fatalf("iteration %d: verify overwritten: %q", i, got)
		}
	}
}

func TestTikTokParseTikWMResponseVideoAndSlideshow(t *testing.T) {
	videoJSON := []byte(`{
		"code": 0,
		"msg": "success",
		"data": {
			"id": "7707540581077224724",
			"title": "Sample video",
			"hdplay": "/video/media/hdplay/123.mp4",
			"play": "https://cdn.example.com/play.mp4",
			"music": "https://cdn.example.com/music.mp3"
		}
	}`)
	vData, err := parseTikWMResponse(videoJSON)
	if err != nil {
		t.Fatalf("parseTikWMResponse(video) error = %v", err)
	}
	if vData.ID != "7707540581077224724" || vData.Hdplay == "" || vData.Play == "" {
		t.Fatalf("unexpected parsed video data: %+v", vData)
	}

	slideJSON := []byte(`{
		"code": 0,
		"msg": "success",
		"data": {
			"id": "999",
			"title": "Sample slideshow",
			"images": [
				"https://cdn.example.com/1.jpg",
				"https://cdn.example.com/2.webp"
			],
			"music": "https://cdn.example.com/music.mp3"
		}
	}`)
	sData, err := parseTikWMResponse(slideJSON)
	if err != nil {
		t.Fatalf("parseTikWMResponse(slideshow) error = %v", err)
	}
	if len(sData.Images) != 2 {
		t.Fatalf("len(Images) = %d, want 2", len(sData.Images))
	}

	errJSON := []byte(`{"code": -1, "msg": "Url parsing is failed!"}`)
	if _, err := parseTikWMResponse(errJSON); err == nil {
		t.Fatalf("expected error for code=-1, got nil")
	}
}

func TestTikTokNormalizeMimeAndFilename(t *testing.T) {
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	if got := normalizeTikTokMimeType("image", "application/octet-stream", jpegBytes); got != "image/jpeg" {
		t.Fatalf("jpeg mime = %q, want image/jpeg", got)
	}

	if got := normalizeTikTokMimeType("video", "application/octet-stream", []byte("random-mp4-bytes")); got != "video/mp4" {
		t.Fatalf("video fallback mime = %q, want video/mp4", got)
	}

	if got := normalizeTikTokMimeType("audio", "", []byte("random-audio-bytes")); got != "audio/mpeg" {
		t.Fatalf("audio fallback mime = %q, want audio/mpeg", got)
	}

	if got := normalizeTikTokFilename("My: Video/Title", "video", "video/mp4", 1, 1); got != "My_ Video_Title.mp4" {
		t.Fatalf("video filename = %q", got)
	}

	slideName := normalizeTikTokFilename("Slideshow", "image", "image/webp", 3, 14)
	if !strings.HasSuffix(slideName, "_3.webp") {
		t.Fatalf("slide filename = %q, want suffix _3.webp", slideName)
	}
}
