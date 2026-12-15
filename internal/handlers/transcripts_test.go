package handlers

import (
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"

	"btcpp-web/internal/config"
	"btcpp-web/internal/types"
)

func TestRecordingSearch(t *testing.T) {
	t.Chdir("../..")
	app := &config.AppContext{Env: &types.EnvConfig{}, Err: log.New(io.Discard, "", 0)}
	if err := loadTemplates(app); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	RecordingSearch(w, httptest.NewRequest("GET", "/watch?q=%3Cscript%3Ealert(1)%3C%2Fscript%3E", nil), app)
	out := w.Body
	if w.Code != 200 || !strings.Contains(out.String(), "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("missing escaped query")
	}
	if strings.Contains(out.String(), `<script>alert(1)</script>`) {
		t.Fatal("unescaped transcript")
	}
	if strings.Contains(out.String(), `name="mode"`) || strings.Contains(out.String(), "Copy timestamp") || strings.Contains(out.String(), "Advanced search") {
		t.Fatal("search should start with whole talks")
	}
	for _, fragment := range []string{"archive.js", `name="q"`, `id="suggestions"`, "id=\"results\""} {
		if !strings.Contains(out.String(), fragment) {
			t.Errorf("missing %s", fragment)
		}
	}
	for _, query := range []string{strings.Repeat("a", 201), "%00"} {
		w = httptest.NewRecorder()
		RecordingSearch(w, httptest.NewRequest("GET", "/watch?q="+query, nil), app)
		if w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
}

func TestPlaybackStart(t *testing.T) {
	const video = "https://youtu.be/abcdefghijk?t=1h2m3s"
	for input, want := range map[string]int{"": 3723, "548": 548, "0": 0, "-1": 3723, "abc": 3723, "604801": 3723} {
		if got := playbackStart(video, input); got != want {
			t.Errorf("t=%q: got %d, want %d", input, got, want)
		}
	}
}
