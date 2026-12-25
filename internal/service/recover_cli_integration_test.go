//go:build integration

package service_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"stash/internal/handler"
	"stash/internal/model"
	"stash/internal/service"
)

func TestDesktopRecoveryCLI(t *testing.T) {
	db, svc := service.TelegramFixture(t)
	mux := http.NewServeMux()
	handler.New(svc).Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("image.jpg", "fixture image")
	write("movie.mp4", "fixture movie")
	// Exercise real decoders when ffmpeg is available on the test host.
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err == nil {
		for _, name := range []string{"image.jpg", "movie.mp4"} {
			args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "color=red:s=64x64:d=0.2"}
			if name == "image.jpg" {
				args = append(args, "-frames:v", "1")
			}
			if result, err := exec.Command(ffmpeg, append(args, filepath.Join(dir, name))...).CombinedOutput(); err != nil {
				t.Fatalf("ffmpeg: %s", result)
			}
		}
	}
	write("result.json", `{"type":"bot_chat","id":9,"messages":[
 {"type":"message","from_id":"user9","id":1,"photo":"../ignore"},
 {"type":"message","from_id":"user7","id":2,"photo":"image.jpg","date_unixtime":"1700000000","grouped_id":42,"text":["test ",{"type":"hashtag","text":"#метка"}]},
 {"type":"message","from_id":"user7","id":3,"file":"movie.mp4","date_unixtime":"1700000001","grouped_id":42,"media_type":"video_file","file_name":"видео.mp4"},
 {"type":"message","from_id":"user7","id":4,"photo":"image.jpg","date_unixtime":"1700000002"},
 {"type":"message","from_id":"user7","id":5,"photo":"missing.jpg","date_unixtime":"1700000003"},
 {"type":"message","from_id":"user7","id":6,"file":"movie.mp4","file_size":999999,"date_unixtime":"1700000004"}
 ]}`)
	run := func(fail bool, args ...string) string {
		t.Helper()
		base := []string{"../../scripts/recover_telegram.py", filepath.Join(dir, "result.json"), "--bot", "9", "--owner", "7", "--port", strings.TrimPrefix(srv.URL, "http://127.0.0.1:")}
		out, err := exec.Command("python3", append(base, args...)...).CombinedOutput()
		if fail != (err != nil) {
			t.Fatalf("CLI %v %s", err, out)
		}
		return string(out)
	}
	plan := filepath.Join(dir, "plan")
	dry := run(false, "--plan", plan)
	for _, key := range []string{`"candidate": 3`, `"repeat_sends": 1`, `"unavailable": 1`, `"incomplete": 1`} {
		if !strings.Contains(dry, key) {
			t.Fatalf("dry run %s", dry)
		}
	}
	check := func(wantItems, wantEvents int) {
		t.Helper()
		var items, events int
		if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM items), count(*) FROM telegram_receipts WHERE recovered_at > sent_at AND origin IN ('desktop_export','telegram_web')`).Scan(&items, &events); err != nil || items != wantItems || events != wantEvents {
			t.Fatalf("items %d events %d err %v", items, events, err)
		}
	}
	check(0, 0)
	raw, err := os.ReadFile(plan)
	if err != nil {
		t.Fatal(err)
	}
	var events []json.RawMessage
	if err := json.Unmarshal(raw, &events); err != nil {
		t.Fatal(err)
	}
	write("first", "["+string(events[0])+"]")
	webPlan := filepath.Join(dir, "web")
	run(false, "--web", "--plan", webPlan)
	webRaw, err := os.ReadFile(webPlan)
	if err != nil {
		t.Fatal(err)
	}
	var webEvents []json.RawMessage
	if err = json.Unmarshal(webRaw, &webEvents); err != nil {
		t.Fatal(err)
	}
	write("web-first", "["+string(webEvents[0])+"]")
	run(false, "--web", "--apply", filepath.Join(dir, "web-first"))
	run(false, "--apply", filepath.Join(dir, "first"))
	var origin string
	if err = db.QueryRow(t.Context(), "SELECT origin FROM telegram_receipts").Scan(&origin); err != nil || origin != "telegram_web" {
		t.Fatal("origin", err)
	}
	check(1, 1)
	if out := run(false); !strings.Contains(out, `"partial_groups": 1`) {
		t.Fatal(out)
	}
	run(false, "--apply", plan)
	run(false, "--apply", plan)
	check(2, 3)
	var group int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM telegram_receipts WHERE media_group_id='42'`).Scan(&group); err != nil || group != 2 {
		t.Fatal("album", err)
	}
	page, err := svc.SearchPage(t.Context(), model.SearchQuery{Tags: []string{"метка"}, Limit: 10})
	if err != nil || page.Total != 1 || page.Items[0].OriginalCaption != "test #метка" || page.Items[0].SentAt.Unix() != 1700000000 {
		t.Fatal("search", err)
	}
	page, err = svc.SearchPage(t.Context(), model.SearchQuery{Limit: 10})
	if err != nil || page.Total != 2 {
		t.Fatal("page", err)
	}
	if ffmpeg != "" {
		for _, it := range page.Items {
			if out, err := exec.Command(ffmpeg, "-v", "error", "-i", srv.URL+"/items/"+it.ID+"/file", "-f", "null", "-").CombinedOutput(); err != nil {
				t.Fatalf("decode: %s", out)
			}
		}
	}
	write("image.jpg", "different")
	run(true, "--apply", plan)
	check(2, 3)
	run(true, "--bot", "10")
}
