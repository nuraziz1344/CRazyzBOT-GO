package downloader

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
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

func TestYtDlpUpdaterRetriesAndStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		attempts := make(chan context.Context, 2)
		done := startYtDlpUpdater(ctx, func(ctx context.Context) ([]byte, error) {
			attempts <- ctx
			<-ctx.Done()
			return nil, ctx.Err()
		})

		synctest.Wait()
		if count := len(attempts); count != 1 {
			t.Fatalf("startup attempts = %d, want 1", count)
		}
		first := <-attempts
		if err := first.Err(); err != nil {
			t.Fatalf("startup waited for the first attempt: %v", err)
		}

		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if err := first.Err(); err != context.DeadlineExceeded {
			t.Fatalf("expected the first attempt to time out; got %v", err)
		}

		time.Sleep(24*time.Hour - 2*time.Minute - time.Second)
		synctest.Wait()
		if len(attempts) != 0 {
			t.Fatal("updater retried before the 24-hour interval")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if count := len(attempts); count != 1 {
			t.Fatalf("retries at 24 hours = %d, want 1", count)
		}
		second := <-attempts

		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("updater did not stop after cancellation")
		}
		if err := second.Err(); err != context.Canceled {
			t.Fatalf("expected cancellation of the in-flight attempt; got %v", err)
		}
	})
}

func TestRunYtDlpUpdatePublication(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("fake yt-dlp executable requires /bin/sh")
	}
	const fakeRelease = `#!/bin/sh
{
    printf '%s\n' "$@" >&2
    printf '%s' "$YTDLP_TEST_REPLACEMENT" > "$0" || exit 2
    printf 'rewrote executable\n' >&2
    exit "$YTDLP_TEST_EXIT_CODE"
}
`
	const updatedRelease = "#!/bin/sh\nexit 0\n"
	tests := []struct {
		name        string
		replacement string
		exitCode    string
		publish     bool
	}{
		{name: "partial failure", replacement: "partial update", exitCode: "1"},
		{name: "successful update", replacement: updatedRelease, exitCode: "0", publish: true},
		{name: "no change", replacement: fakeRelease, exitCode: "0"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			installDir := t.TempDir()
			target := filepath.Join(installDir, "yt-dlp-release")
			if err := os.WriteFile(target, []byte(fakeRelease), 0755); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			link := filepath.Join(bin, "yt-dlp")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			t.Setenv("YTDLP_TEST_REPLACEMENT", tc.replacement)
			t.Setenv("YTDLP_TEST_EXIT_CODE", tc.exitCode)

			output, err := runYtDlpUpdate(t.Context())
			if (err != nil) != (tc.exitCode != "0") || string(output) != "--ignore-config\n--update\nrewrote executable\n" {
				t.Fatalf("unexpected result from fake updater: output %q, error %v", output, err)
			}
			if destination, err := os.Readlink(link); err != nil || destination != target {
				t.Fatalf("installation symlink = %q, error %v; want %q", destination, err, target)
			}
			want := fakeRelease
			if tc.publish {
				want = tc.replacement
			}
			if contents, err := os.ReadFile(link); err != nil || string(contents) != want {
				t.Fatalf("live executable = %q, error %v; want %q", contents, err, want)
			}
			after, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			if replaced := !os.SameFile(before, after); replaced != tc.publish {
				t.Fatalf("executable replaced = %t, want %t", replaced, tc.publish)
			}
			if after.Mode().Perm() != before.Mode().Perm() {
				t.Fatalf("executable permissions = %o, want %o", after.Mode().Perm(), before.Mode().Perm())
			}
			if entries, err := os.ReadDir(installDir); err != nil || len(entries) != 1 {
				t.Fatalf("expected only the installed executable after cleanup; got %v, error %v", entries, err)
			}
		})
	}
}
