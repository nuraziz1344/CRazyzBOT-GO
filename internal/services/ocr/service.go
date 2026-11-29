package ocr

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

func Recognize(imagePath string) (string, error) {
	return RecognizeContext(context.Background(), imagePath)
}

func RecognizeContext(ctx context.Context, imagePath string) (string, error) {
	// tesseract <image> stdout
	cmd := exec.CommandContext(ctx, "tesseract", imagePath, "stdout")
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("tesseract: %w (%v)", ctx.Err(), err)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
