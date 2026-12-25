package handler

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/gif"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"stash/internal/model"
	"stash/internal/repository"
	"stash/internal/service"
)

type testObject struct {
	*bytes.Reader
	read   int
	closed bool
}

func (o *testObject) Close() error { o.closed = true; return nil }

func (o *testObject) Read(p []byte) (int, error) {
	n, err := o.Reader.Read(p)
	o.read += n
	return n, err
}

type fileService struct {
	service.Service
	kind model.MediaType
	obj  *testObject
}

func (s fileService) GetFile(_ context.Context, id string) (io.ReadCloser, *model.Item, error) {
	if id != "fixture" {
		return nil, nil, repository.ErrNotFound
	}
	return s.obj, &model.Item{Type: s.kind, ContentType: "video/mp4", Size: s.obj.Size(), FileName: "movie.mp4"}, nil
}

func serveMedia(t *testing.T, data []byte, kind model.MediaType, method, path, byteRange string) (*httptest.ResponseRecorder, int) {
	t.Helper()
	mux := http.NewServeMux()
	obj := &testObject{Reader: bytes.NewReader(data)}
	New(fileService{obj: obj, kind: kind}).Register(mux)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, nil)
	if byteRange != "" {
		r.Header.Set("Range", byteRange)
	}
	mux.ServeHTTP(w, r)
	if path != "/items/missing/preview" && !obj.closed {
		t.Fatal("object not closed")
	}
	return w, obj.read
}

func TestFileRangeAndTelegramDownload(t *testing.T) {
	for _, tt := range []struct {
		method, byteRange  string
		status             int
		body, contentRange string
	}{
		{"GET", "", 200, "0123456789", ""},
		{"HEAD", "", 200, "", ""},
		{"GET", "bytes=0-1", 206, "01", "bytes 0-1/10"},
		{"GET", "bytes=6-", 206, "6789", "bytes 6-9/10"},
		{"GET", "bytes=-2", 206, "89", "bytes 8-9/10"},
		{"GET", "bytes=10-", 416, "", "bytes */10"},
		{"GET", "bytes=0-1,4-5", 416, "", ""},
	} {
		w, read := serveMedia(t, []byte("0123456789"), model.MediaTypeVideo, tt.method, "/items/fixture/file", tt.byteRange)
		if w.Code != tt.status || w.Header().Get("Content-Range") != tt.contentRange ||
			read != len(tt.body) || (tt.status < 400 && (w.Body.String() != tt.body || w.Header().Get("Accept-Ranges") != "bytes")) {
			t.Fatalf("%s %q: %d %v body %q, read %d", tt.method, tt.byteRange, w.Code, w.Header(), w.Body, read)
		}
	}
}

func TestPreviewMissingOrDocument(t *testing.T) {
	for path, status := range map[string]int{"/items/missing/preview": 404, "/items/fixture/preview": 415} {
		w, read := serveMedia(t, []byte("secret"), model.MediaTypeDocument, "GET", path, "")
		if w.Code != status || read != 0 {
			t.Fatalf("%s: %d, read %d", path, w.Code, read)
		}
	}
}

func TestPreviewWithFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg from the server image")
	}
	frame := image.NewRGBA(image.Rect(0, 0, 960, 540))
	check := func(kind model.MediaType, data []byte) {
		t.Helper()
		w, read := serveMedia(t, data, kind, "GET", "/items/fixture/preview", "")
		cfg, err := jpeg.DecodeConfig(w.Body)
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" ||
			err != nil || cfg.Width != 480 || cfg.Height != 270 || read > 5<<20 {
			t.Fatalf("%s: status=%d size=%dx%d read=%d error=%v", kind, w.Code, cfg.Width, cfg.Height, read, err)
		}
	}
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, frame, nil); err != nil {
		t.Fatal(err)
	}
	check(model.MediaTypeImage, picture.Bytes())
	picture.Reset()
	if err := gif.Encode(&picture, frame, nil); err != nil {
		t.Fatal(err)
	}
	check(model.MediaTypeGIF, picture.Bytes())

	// Move moov beyond the prefix without changing the chunk offsets in mdat.
	path := filepath.Join(t.TempDir(), "sample.mp4")
	if err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=size=960x540", "-c:v", "mpeg4", "-frames:v", "2", path).Run(); err != nil {
		t.Fatal(err)
	}
	video, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	offset := bytes.Index(video, []byte("moov")) - 4
	if offset < 0 {
		t.Fatal("missing moov")
	}
	padding := make([]byte, 8<<20)
	binary.BigEndian.PutUint32(padding, uint32(len(padding)))
	copy(padding[4:], "free")
	check(model.MediaTypeVideo, bytes.Join([][]byte{video[:offset], padding, video[offset:]}, nil))

	playlist := []byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nfixture.ts\n#EXT-X-ENDLIST\n")
	w, _ := serveMedia(t, playlist, model.MediaTypeVideo, "GET", "/items/fixture/preview", "")
	if w.Code != 422 || bytes.Contains(w.Body.Bytes(), []byte("fixture.ts")) {
		t.Fatalf("unexpected playlist response %d", w.Code)
	}
}
