package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"btcpp-web/external/getters"
	"github.com/gorilla/mux"
)

func transcriptTestRouter(s *server) http.Handler {
	root := mux.NewRouter()
	s.source = &fakeSource{}
	s.now = time.Now
	s.register(root.PathPrefix("/api/v1").Subrouter())
	return root
}
func transcriptRequest(router http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Origin", "https://independent.example")
	router.ServeHTTP(w, r)
	return w
}
func transcriptFixture() getters.PublicTranscriptInfo {
	return getters.PublicTranscriptInfo{ID: "00000000-0000-4000-8000-000000000001", RecordingID: "00000000-0000-4000-8000-000000000001", TalkID: "00000000-0000-4000-8000-000000000002", Title: "Public talk", ConferenceTag: "example", EventName: "Example", Language: "en", Status: "machine_corrected", Source: "youtube_captions", Revision: strings.Repeat("a", 64), UpdatedAt: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC), VideoURL: "https://www.youtube.com/live/NCVA8N8JL9U?t=10s"}
}

func TestTranscriptSearchPaginationAndPublicContract(t *testing.T) {
	info := transcriptFixture()
	calls := 0
	s := &server{searchTranscriptPassages: func(ctx context.Context, q, conf, lang string, limit, offset int) ([]getters.PublicTranscriptPassage, error) {
		calls++
		if q != "BIP32" || conf != "example" || lang != "en" || limit != 1 {
			t.Fatalf("filters lost: %q %q %q %d", q, conf, lang, limit)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("search needs a bounded context")
		}
		rows := []getters.PublicTranscriptPassage{{Transcript: info, Ordinal: 0, StartMS: 12500, EndMS: 19000, Text: "BIP32 <script>plain text</script>"}, {Transcript: info, Ordinal: 1, StartMS: 22000, EndMS: 29000, Text: "BIP32 second passage"}}
		return rows[offset:], nil
	}}
	router := transcriptTestRouter(s)
	base := "/api/v1/transcripts/search?q=BIP+32&conference=example&limit=1"
	w := transcriptRequest(router, base)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var page struct {
		Data transcriptSearchDTO `json:"data"`
		Meta responseMeta        `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Data.Matches) != 1 || page.Meta.NextCursor == "" || page.Meta.RequestID == "" {
		t.Fatalf("bad first page: %+v", page)
	}
	match := page.Data.Matches[0]
	if match.Segment.TimestampURL != "https://www.youtube.com/watch?v=NCVA8N8JL9U&t=12" || match.Transcript.TalkID == nil || match.Transcript.TranscriptURL == "" {
		t.Fatalf("missing linkage: %+v", match)
	}
	if strings.Contains(w.Body.String(), "source_path") || strings.Contains(w.Body.String(), "original_text") || strings.Contains(w.Body.String(), "corrections") {
		t.Fatal("private provenance leaked")
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("public CORS incorrect")
	}
	next := page.Meta.NextCursor
	w = transcriptRequest(router, base+"&cursor="+url.QueryEscape(next))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	page.Meta = responseMeta{}
	_ = json.Unmarshal(w.Body.Bytes(), &page)
	if len(page.Data.Matches) != 1 || page.Data.Matches[0].Segment.Ordinal != 1 || page.Meta.NextCursor != "" {
		t.Fatalf("bad second page: %+v", page)
	}
	w = transcriptRequest(router, strings.Replace(base, "example", "other", 1)+"&cursor="+next)
	if w.Code != 400 || calls != 2 {
		t.Fatal("cursor was reused across filters", w.Code, calls)
	}
	r := httptest.NewRequest("GET", base, nil)
	first := transcriptRequest(router, base)
	r.Header.Set("If-None-Match", first.Header().Get("ETag"))
	w = httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != 304 {
		t.Fatal("ETag revalidation failed", w.Code)
	}
}

func TestTranscriptReadPaginationRevisionAndStandalone(t *testing.T) {
	info := transcriptFixture()
	info.ID = "youtube:NCVA8N8JL9U"
	info.RecordingID = ""
	info.TalkID = ""
	s := &server{readTranscriptPage: func(_ context.Context, id, lang string, limit, offset int, window getters.TranscriptWindow) (*getters.PublicTranscriptInfo, []getters.PublicTranscriptPassage, error) {
		if id != info.ID || lang != "en" || limit != 1 || window.StartMS != 11000 || (window.EndMS != 13000 && window.EndMS != 14000) {
			t.Fatal("wrong read parameters")
		}
		rows := []getters.PublicTranscriptPassage{{Transcript: info, Ordinal: 0, Text: "One", StartMS: 10000, EndMS: 12000}, {Transcript: info, Ordinal: 1, Text: "Two", StartMS: 12000, EndMS: 14000}}
		return &info, rows[offset:], nil
	}}
	router := transcriptTestRouter(s)
	path := "/api/v1/transcripts/youtube:NCVA8N8JL9U?limit=1&start_ms=11000&end_ms=13000"
	w := transcriptRequest(router, path)
	var page struct {
		Data transcriptPageDTO `json:"data"`
		Meta responseMeta      `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || page.Data.Transcript.RecordingID != nil || page.Data.Transcript.TalkID != nil || len(page.Data.Segments) != 1 || page.Meta.NextCursor == "" {
		t.Fatalf("standalone read: %d %+v", w.Code, page)
	}
	cursor := page.Meta.NextCursor
	w = transcriptRequest(router, path+"&cursor="+cursor)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, bad := range []string{"start_ms=-1", "end_ms=0", "start_ms=1&end_ms=1", "start_ms=0&start_ms=1", "end_ms=604800001", "start_ms=11000&end_ms=14000&cursor=" + cursor} {
		if w := transcriptRequest(router, "/api/v1/transcripts/"+info.ID+"?limit=1&"+bad); w.Code != 400 {
			t.Fatal(w.Code, bad)
		}
	}
	info.Revision = strings.Repeat("b", 64)
	w = transcriptRequest(router, path+"&cursor="+cursor)
	if w.Code != 400 {
		t.Fatal("stale revision accepted")
	}
	s.readTranscriptPage = func(context.Context, string, string, int, int, getters.TranscriptWindow) (*getters.PublicTranscriptInfo, []getters.PublicTranscriptPassage, error) {
		return nil, nil, nil
	}
	w = transcriptRequest(router, path)
	if w.Code != 404 {
		t.Fatal("missing/private transcript should be indistinguishable", w.Code)
	}
}

func TestTranscriptValidationCORSAndFailures(t *testing.T) {
	calls := 0
	s := &server{searchTranscriptPassages: func(context.Context, string, string, string, int, int) ([]getters.PublicTranscriptPassage, error) {
		calls++
		return nil, errors.New("source_path=private credentials must stay in logs")
	}}
	router := transcriptTestRouter(s)
	for _, path := range []string{"/api/v1/transcripts/search", "/api/v1/transcripts/search?q=" + strings.Repeat("a", 201), "/api/v1/transcripts/search?q=hi&limit=101", "/api/v1/transcripts/search?q=hi&cursor=bad", "/api/v1/transcripts/search?q=hi&language=English!"} {
		w := transcriptRequest(router, path)
		if w.Code != 400 {
			t.Fatal(path, w.Code)
		}
	}
	if calls != 0 {
		t.Fatal("invalid input reached database")
	}
	w := transcriptRequest(router, "/api/v1/transcripts/search?q=hi")
	if w.Code != 500 || strings.Contains(w.Body.String(), "credentials") {
		t.Fatal("database error leaked", w.Body.String())
	}
	s.searchTranscriptPassages = func(context.Context, string, string, string, int, int) ([]getters.PublicTranscriptPassage, error) {
		return nil, nil
	}
	w = transcriptRequest(router, "/api/v1/transcripts/search?q=hi")
	if !strings.Contains(w.Body.String(), `"matches":[]`) {
		t.Fatal("empty results should be an array")
	}
	r := httptest.NewRequest("OPTIONS", "/api/v1/transcripts/search", nil)
	r.Header.Set("Origin", "https://independent.example")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Methods") != "GET, OPTIONS" {
		t.Fatal("preflight failed", w.Code)
	}
	w = transcriptRequest(router, "/api/v1/bootstrap")
	if w.Header().Get("Access-Control-Allow-Origin") != "" || !strings.Contains(w.Body.String(), "transcript_search") {
		t.Fatal("CORS spread to other APIs or discovery missing")
	}
	r = httptest.NewRequest("POST", "/api/v1/transcripts/search", nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != 405 {
		t.Fatal("read endpoint accepted POST", w.Code)
	}
	r = httptest.NewRequest("GET", "/api/v1/transcripts/search?q=hi", nil)
	r.Header.Set("Accept", "text/xml")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != 406 || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("negotiation errors should be readable by browser clients", w.Code)
	}
}

func TestTranscriptDiscovery(t *testing.T) {
	router := transcriptTestRouter(&server{discover: func(_ context.Context, q, c, l string, limit, offset int, talks bool) ([]getters.PublicSection, error) {
		if q != "BIP32" || c != "example" || l != "en" || limit != 1 || offset != 0 {
			t.Fatal("wrong filters")
		}
		x := getters.PublicSection{Transcript: transcriptFixture(), First: 5, Last: 7, StartMS: 12500, EndMS: 34000, Kind: "chapter"}
		if talks {
			return []getters.PublicSection{x, x}, nil
		}
		return []getters.PublicSection{x}, nil
	}})
	var cursor, id string
	for _, kind := range []string{"talks", "sections"} {
		path := "/api/v1/transcripts/" + kind + "?q=BIP-32&conference=example&limit=1"
		w := transcriptRequest(router, path)
		var result struct {
			Data discoveryDTO
			Meta responseMeta
		}
		if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "*" || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Data.Matches) != 1 {
			t.Fatal(w.Body.String())
		}
		x := result.Data.Matches[0].Section
		if len(x.ID) != 64 || x.EndMS != 34000 || !strings.HasSuffix(x.TimestampURL, "&t=12") {
			t.Fatal(x)
		}
		if kind == "talks" {
			cursor = result.Meta.NextCursor
			id = x.ID
			continue
		}
		if x.ID != id || cursor == "" || transcriptRequest(router, path+"&cursor="+cursor).Code != 400 {
			t.Fatal("section identity or cursor scope")
		}
	}
}

func TestTranscriptSuggestions(t *testing.T) {
	router := transcriptTestRouter(&server{suggest: func(_ context.Context, q, c, l string) ([]string, error) {
		if q != "BIP3" || c != "atx22" || l != "en" {
			t.Fatal("filters")
		}
		return []string{"BIP32"}, nil
	}})
	for q, want := range map[string]string{"BIP+3": `["BIP32"]`, "B": `[]`} {
		w := transcriptRequest(router, "/api/v1/transcripts/suggest?conference=atx22&q="+q)
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) || w.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Fatal(w.Body.String())
		}
	}
}

func TestTranscriptCatalog(t *testing.T) {
	info := transcriptFixture()
	s := &server{listTranscripts: func(ctx context.Context, conf, lang, talk string, limit, offset int) ([]getters.PublicTranscriptInfo, error) {
		if conf != "example" || lang != "en" || talk != info.TalkID || limit != 1 {
			t.Fatal("catalog filters lost")
		}
		return []getters.PublicTranscriptInfo{info, info}[offset:], nil
	}}
	router := transcriptTestRouter(s)
	path := "/api/v1/transcripts?conference=example&limit=1&talk_id=" + info.TalkID
	w := transcriptRequest(router, path)
	var page struct {
		Data struct {
			Transcripts []transcriptDTO `json:"transcripts"`
		} `json:"data"`
		Meta responseMeta `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "*" || len(page.Data.Transcripts) != 1 || page.Data.Transcripts[0].ID != info.ID || page.Meta.NextCursor == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = transcriptRequest(router, path+"&cursor="+page.Meta.NextCursor); w.Code != 200 || strings.Contains(w.Body.String(), "next_cursor") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, bad := range []string{"?talk_id=no", "?q=a", "?cursor=" + page.Meta.NextCursor} {
		if w := transcriptRequest(router, "/api/v1/transcripts"+bad); w.Code != 400 {
			t.Fatal(w.Code, bad)
		}
	}
}
