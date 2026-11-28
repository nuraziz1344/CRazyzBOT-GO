package downloader

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"crazyzbot-go/internal/logutil"
)

// StartYtDlpUpdater checks for updates in the background and returns a channel
// that closes when the updater has stopped.
func StartYtDlpUpdater(ctx context.Context) <-chan struct{} {
	return startYtDlpUpdater(ctx, runYtDlpUpdate)
}

func startYtDlpUpdater(ctx context.Context, update func(context.Context) ([]byte, error)) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()

		for ctx.Err() == nil {
			updateCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			output, err := update(updateCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				logutil.Warn(ctx, "yt-dlp update check failed", "error", err, "output", strings.TrimSpace(string(output)))
			}

			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return done
}

func runYtDlpUpdate(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	executable, err := exec.LookPath("yt-dlp")
	if err != nil {
		return nil, err
	}
	target, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("yt-dlp executable is not a regular file: %s", target)
	}
	installed, err := os.ReadFile(target)
	if err != nil {
		return nil, err
	}

	// The zipapp rewrites itself in place. Stage it beside the resolved target
	// so publication can replace the executable atomically.
	updateDir, err := os.MkdirTemp(filepath.Dir(target), ".yt-dlp-update-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(updateDir)
	candidate := filepath.Join(updateDir, filepath.Base(target))
	if err := os.WriteFile(candidate, installed, 0700); err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, candidate, "--ignore-config", "--update")
	cmd.WaitDelay = time.Second
	output, err := cmd.CombinedOutput()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return output, ctxErr
	}
	if err != nil {
		return output, err
	}
	updated, err := os.ReadFile(candidate)
	if err != nil {
		return output, err
	}
	if bytes.Equal(updated, installed) {
		return output, nil
	}
	if err := os.Chmod(candidate, info.Mode().Perm()); err != nil {
		return output, err
	}
	if err := ctx.Err(); err != nil {
		return output, err
	}
	return output, os.Rename(candidate, target)
}
