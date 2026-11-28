package downloader

import (
	"testing"
)

func TestYouTubeExtractVideoIDAndNormalize(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{
			name: "watch with si",
			url:  "https://www.youtube.com/watch?v=iRzqqL5Pb_A&si=81p0UcT4r2YdL1vM",
			want: "iRzqqL5Pb_A",
		},
		{
			name: "watch with extra query before v",
			url:  "https://m.youtube.com/watch?feature=share&v=F9aY7Gwr908",
			want: "F9aY7Gwr908",
		},
		{
			name: "youtu.be short link",
			url:  "https://youtu.be/iRzqqL5Pb_A?si=81p0UcT4r2YdL1vM",
			want: "iRzqqL5Pb_A",
		},
		{
			name: "youtube shorts",
			url:  "https://youtube.com/shorts/F9aY7Gwr908?si=tm5hpdfppgnZyGRm",
			want: "F9aY7Gwr908",
		},
		{
			name: "youtube embed",
			url:  "https://www.youtube.com/embed/iRzqqL5Pb_A",
			want: "iRzqqL5Pb_A",
		},
		{
			name: "youtube v path",
			url:  "https://www.youtube.com/v/F9aY7Gwr908",
			want: "F9aY7Gwr908",
		},
		{
			name: "youtube live",
			url:  "https://www.youtube.com/live/iRzqqL5Pb_A?feature=share",
			want: "iRzqqL5Pb_A",
		},
		{
			name: "invalid url",
			url:  "https://example.com/watch?v=123",
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractYouTubeVideoID(tc.url)
			if got != tc.want {
				t.Fatalf("extractYouTubeVideoID(%q) = %q, want %q", tc.url, got, tc.want)
			}
			norm := normalizeYouTubeURL(tc.url)
			if tc.want == "" {
				if norm != tc.url {
					t.Fatalf("normalizeYouTubeURL(%q) = %q, want unchanged", tc.url, norm)
				}
			} else {
				wantNorm := "https://www.youtube.com/watch?v=" + tc.want
				if norm != wantNorm {
					t.Fatalf("normalizeYouTubeURL(%q) = %q, want %q", tc.url, norm, wantNorm)
				}
			}
		})
	}
}

func TestYouTubeTool77ParsePayload(t *testing.T) {
	singleLevel := []byte(`{
		"code": "success",
		"data": {
			"title": "Single Level Title",
			"normals": [{"name": "360x640</br>.mp4", "url": "abc", "extension": "mp4", "contentLength": null}],
			"videos": [{"name": "540x960</br>.mp4", "url": "def", "extension": "mp4", "contentLength": 306112}],
			"audios": [{"name": "m4a", "url": "ghi", "extension": "m4a", "contentLength": 65516}]
		}
	}`)

	p1, err := parseTool77Payload(singleLevel)
	if err != nil {
		t.Fatalf("parseTool77Payload(singleLevel) error: %v", err)
	}
	if p1.Title != "Single Level Title" || len(p1.Normals) != 1 || len(p1.Videos) != 1 || len(p1.Audios) != 1 {
		t.Fatalf("unexpected single-level payload: %+v", p1)
	}

	nested := []byte(`{
		"code": "success",
		"data": {
			"data": {
				"title": "Nested Title",
				"normals": [{"name": "640x360</br>.mp4", "url": "xyz", "extension": "mp4", "contentLength": 123456}]
			}
		}
	}`)

	p2, err := parseTool77Payload(nested)
	if err != nil {
		t.Fatalf("parseTool77Payload(nested) error: %v", err)
	}
	if p2.Title != "Nested Title" || len(p2.Normals) != 1 {
		t.Fatalf("unexpected nested payload: %+v", p2)
	}
}

func TestYouTubePickBestTool77Video(t *testing.T) {
	vSize := int64(306112)
	payload := &tool77Payload{
		Normals: []tool77Media{
			{Name: "360x640", URL: "normal-url", Extension: "mp4", ContentLength: nil},
		},
		Videos: []tool77Media{
			{Name: "540x960", URL: "video-only-url", Extension: "mp4", ContentLength: &vSize},
		},
	}

	chosen := pickBestTool77Video(payload)
	if chosen == nil {
		t.Fatal("expected chosen video, got nil")
	}
	if chosen.URL != "normal-url" {
		t.Fatalf("expected normals stream with nil length to be chosen, got %q", chosen.URL)
	}

	// When normals is empty, pickBestTool77Video must return nil (never a silent video-only stream).
	payloadNoNormals := &tool77Payload{
		Videos: payload.Videos,
	}
	if got := pickBestTool77Video(payloadNoNormals); got != nil {
		t.Fatalf("expected nil when normals is empty, got %+v", got)
	}
}
