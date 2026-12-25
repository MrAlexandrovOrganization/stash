package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"
)

const (
	previewPrefix   = 4 << 20
	previewTail     = 1 << 20
	maxPreviewBytes = 512 << 10
)

var errPreview = errors.New("cannot decode preview")

// Preview extracts one JPEG from a bounded sample of a private object. Only
// the unlinked descriptor is passed to ffmpeg. Never follow URLs or playlists.
func Preview(ctx context.Context, r io.Reader, size int64) ([]byte, error) {
	file, err := os.CreateTemp("", "stash-preview-*")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if err := os.Remove(file.Name()); err != nil {
		return nil, err
	}
	if err := samplePreview(file, r, size); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg",
		"-v", "error", "-nostdin", "-max_alloc", "67108864",
		"-protocol_whitelist", "fd",
		"-format_whitelist", "jpeg_pipe,mjpeg,png_pipe,gif,gif_pipe,webp_pipe,bmp_pipe,mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi",
		"-threads", "1", "-max_pixels", "16777216", "-probesize", "1048576", "-analyzeduration", "1000000",
		"-i", "fd:", "-map", "0:v:0", "-map_metadata", "-1",
		"-filter_threads", "1", "-vf", "scale=w='min(iw,480)':h='min(ih,480)':force_original_aspect_ratio=decrease",
		"-frames:v", "1", "-threads", "1", "-q:v", "4", "-f", "mjpeg", "pipe:1")
	cmd.Stdin = file
	var out previewBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || !bytes.HasPrefix(out, []byte{0xff, 0xd8}) {
		return nil, errPreview
	}
	return out, nil
}

// Preserve MP4 offsets in a sparse file so a trailing moov atom remains
// seekable. MinIO Seek skips the intervening video without transferring it.
func samplePreview(file *os.File, r io.Reader, size int64) error {
	if size <= 0 || size > 1<<30 {
		return errPreview
	}
	if _, err := io.CopyN(file, r, min(size, previewPrefix)); err != nil {
		return err
	}
	if size > previewPrefix {
		if src, ok := r.(io.Seeker); ok {
			offset := max(size-previewTail, previewPrefix)
			if _, err := src.Seek(offset, io.SeekStart); err != nil {
				return err
			}
			if _, err := file.Seek(offset, io.SeekStart); err != nil {
				return err
			}
			if _, err := io.CopyN(file, r, size-offset); err != nil {
				return err
			}
		}
	}
	_, err := file.Seek(0, io.SeekStart)
	return err
}

type previewBuffer []byte

func (b *previewBuffer) Write(p []byte) (int, error) {
	if len(p) > maxPreviewBytes-len(*b) {
		return 0, errPreview
	}
	*b = append(*b, p...)
	return len(p), nil
}
