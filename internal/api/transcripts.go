package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"btcpp-web/external/getters"
	"btcpp-web/internal/transcripts"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

type transcriptDTO struct {
	ID            string  `json:"id"`
	RecordingID   *string `json:"recording_id"`
	TalkID        *string `json:"talk_id"`
	Title         string  `json:"title"`
	ConferenceTag string  `json:"conference_tag"`
	EventName     string  `json:"event_name"`
	Language      string  `json:"language"`
	Status        string  `json:"status"`
	Source        string  `json:"source"`
	Revision      string  `json:"revision"`
	UpdatedAt     string  `json:"updated_at"`
	VideoURL      string  `json:"video_url"`
	TranscriptURL string  `json:"transcript_url"`
}
type transcriptSegmentDTO struct {
	Ordinal      int    `json:"ordinal"`
	StartMS      int    `json:"start_ms"`
	EndMS        int    `json:"end_ms"`
	Text         string `json:"text"`
	TimestampURL string `json:"timestamp_url"`
}
type transcriptMatchDTO struct {
	Transcript transcriptDTO        `json:"transcript"`
	Segment    transcriptSegmentDTO `json:"segment"`
}
type transcriptSearchDTO struct {
	Query      string               `json:"query"`
	Conference string               `json:"conference"`
	Language   string               `json:"language"`
	Matches    []transcriptMatchDTO `json:"matches"`
}
type transcriptPageDTO struct {
	Analysis   *getters.TranscriptAnalysis `json:"analysis,omitempty"`
	Transcript transcriptDTO               `json:"transcript"`
	Segments   []transcriptSegmentDTO      `json:"segments"`
}

func transcriptFromPublic(t getters.PublicTranscriptInfo) transcriptDTO {
	return transcriptDTO{ID: t.ID, RecordingID: optionalString(t.RecordingID), TalkID: optionalString(t.TalkID), Title: t.Title, ConferenceTag: t.ConferenceTag, EventName: t.EventName,
		Language: t.Language, Status: t.Status, Source: t.Source, Revision: t.Revision, UpdatedAt: t.UpdatedAt.UTC().Format(time.RFC3339Nano), VideoURL: t.VideoURL,
		TranscriptURL: "/api/v1/transcripts/" + url.PathEscape(t.ID) + "?language=" + url.QueryEscape(t.Language)}
}
func transcriptSegmentFromPublic(p getters.PublicTranscriptPassage) transcriptSegmentDTO {
	u, _ := url.Parse(p.Transcript.VideoURL)
	video := u.Query().Get("v")
	if video == "" {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		video = parts[len(parts)-1]
	}
	return transcriptSegmentDTO{Ordinal: p.Ordinal, StartMS: p.StartMS, EndMS: p.EndMS, Text: p.Text, TimestampURL: "https://www.youtube.com/watch?v=" + url.QueryEscape(video) + "&t=" + strconv.Itoa(p.StartMS/1000)}
}

// Public read routes permit browser clients without granting credentialed CORS
// access to the site's account or mutation endpoints.
func transcriptCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Expose-Headers", "ETag, X-Request-ID, Retry-After")
}

func transcriptCORS(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		transcriptCORSHeaders(w)
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Accept, If-None-Match")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

func (s *server) transcriptMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Allow", "GET, OPTIONS")
	s.writeError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "Transcripts are read-only.")
}

type transcriptCursor struct {
	Version int    `json:"v"`
	Offset  int    `json:"offset"`
	Scope   string `json:"scope"`
}

func transcriptScope(parts ...string) string {
	raw, _ := json.Marshal(parts)
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}
func transcriptPageOffset(r *http.Request, scope string) (int, error) {
	raw := r.URL.Query().Get("cursor")
	if raw == "" {
		return 0, nil
	}
	if len(raw) > 1024 {
		return 0, fmt.Errorf("cursor is invalid")
	}
	bytes, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, fmt.Errorf("cursor is invalid")
	}
	var c transcriptCursor
	if json.Unmarshal(bytes, &c) != nil || c.Version != 1 || c.Scope != scope || c.Offset < 0 || c.Offset > 100000 {
		return 0, fmt.Errorf("cursor is invalid or belongs to another query or transcript revision")
	}
	return c.Offset, nil
}
func nextTranscriptCursor(offset int, scope string) string {
	raw, _ := json.Marshal(transcriptCursor{1, offset, scope})
	return base64.RawURLEncoding.EncodeToString(raw)
}

var transcriptLanguage = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]+)*$`)
var standaloneTranscriptID = regexp.MustCompile(`^youtube:[A-Za-z0-9_-]{11}$`)

func transcriptReadLanguage(r *http.Request) (string, bool) {
	language := r.URL.Query().Get("language")
	if language == "" {
		language = "en"
	}
	return language, transcriptLanguage.MatchString(language) && len(language) <= 32
}

func transcriptPage[T any](rows []T, limit, offset int, scope string) ([]T, responseMeta) {
	meta := responseMeta{Limit: limit}
	if len(rows) > limit {
		rows = rows[:limit]
		if offset+limit <= 100000 {
			meta.NextCursor = nextTranscriptCursor(offset+limit, scope)
		}
	}
	return rows, meta
}

func (s *server) searchTranscripts(w http.ResponseWriter, r *http.Request) {
	q, conference := transcripts.NormalizeQuery(r.URL.Query().Get("q")), strings.TrimSpace(r.URL.Query().Get("conference"))
	language, validLanguage := transcriptReadLanguage(r)
	kind := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	talkID := r.URL.Query().Get("talk_id")
	if talkID != "" {
		parsed, err := uuid.Parse(talkID)
		if err != nil || kind != "transcripts" {
			s.writeError(w, r, 400, "invalid_query", "Use a talk UUID on the transcript catalog.")
			return
		}
		talkID = parsed.String()
	}
	catalog := kind == "transcripts"
	if (catalog && q != "") || (!catalog && q == "") || len([]rune(q)) > 200 || len(conference) > 100 || strings.ContainsRune(q+conference, 0) || !validLanguage {
		s.writeError(w, r, 400, "invalid_query", "Use q only for searches (1–200 characters) and valid language and conference filters.")
		return
	}
	limit, err := pageLimit(r)
	if err != nil {
		s.writeError(w, r, 400, "invalid_pagination", err.Error())
		return
	}
	scope := transcriptScope(kind, q, conference, language, talkID)
	offset, err := transcriptPageOffset(r, scope)
	if err != nil {
		s.writeError(w, r, 400, "invalid_pagination", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if catalog {
		if s.listTranscripts == nil {
			s.writeError(w, r, 503, "unavailable", "Transcript catalog is temporarily unavailable.")
			return
		}
		rows, err := s.listTranscripts(ctx, conference, language, talkID, limit, offset)
		if err != nil {
			s.internalError(w, r, "list transcripts", err)
			return
		}
		rows, meta := transcriptPage(rows, limit, offset, scope)
		items := make([]transcriptDTO, 0, len(rows))
		for _, t := range rows {
			items = append(items, transcriptFromPublic(t))
		}
		s.writePublicWithMeta(w, r, 200, map[string][]transcriptDTO{"transcripts": items}, meta)
		return
	}
	if kind == "suggest" {
		if s.suggest == nil {
			s.writeError(w, r, 503, "unavailable", "Suggestions unavailable.")
			return
		}
		terms := []string{}
		if len([]rune(q)) >= 2 {
			terms, err = s.suggest(ctx, q, conference, language)
			if err != nil {
				s.internalError(w, r, "suggest transcript terms", err)
				return
			}
			if terms == nil {
				terms = []string{}
			}
		}
		s.writePublic(w, r, 200, map[string][]string{"suggestions": terms})
		return
	}
	if kind != "search" {
		if s.discover == nil {
			s.writeError(w, r, 503, "unavailable", "Transcript discovery is temporarily unavailable.")
			return
		}
		rows, err := s.discover(ctx, q, conference, language, limit, offset, kind == "talks")
		if err != nil {
			s.internalError(w, r, "discover transcripts", err)
			return
		}
		rows, meta := transcriptPage(rows, limit, offset, scope)
		data := discoveryDTO{q, conference, language, make([]discoveryMatch, 0, len(rows))}
		for _, x := range rows {
			t := transcriptFromPublic(x.Transcript)
			id := transcriptScope(t.ID, t.Language, t.Revision, strconv.Itoa(x.First), strconv.Itoa(x.Last))
			link := transcriptSegmentFromPublic(getters.PublicTranscriptPassage{Transcript: x.Transcript, StartMS: x.StartMS}).TimestampURL
			data.Matches = append(data.Matches, discoveryMatch{t, x.Overview, sectionDTO{id, x.Kind, x.First, x.Last, x.StartMS, x.EndMS, link, x.Title, x.Summary, x.Excerpt}})
		}
		s.writePublicWithMeta(w, r, 200, data, meta)
		return
	}
	if s.searchTranscriptPassages == nil {
		s.writeError(w, r, 503, "unavailable", "Transcript search is temporarily unavailable.")
		return
	}
	rows, err := s.searchTranscriptPassages(ctx, q, conference, language, limit, offset)
	if err != nil {
		s.internalError(w, r, "search transcript passages", err)
		return
	}
	rows, meta := transcriptPage(rows, limit, offset, scope)
	data := transcriptSearchDTO{Query: q, Conference: conference, Language: language, Matches: make([]transcriptMatchDTO, 0, len(rows))}
	for _, row := range rows {
		data.Matches = append(data.Matches, transcriptMatchDTO{transcriptFromPublic(row.Transcript), transcriptSegmentFromPublic(row)})
	}
	s.writePublicWithMeta(w, r, 200, data, meta)
}

func (s *server) transcript(w http.ResponseWriter, r *http.Request) {
	id := mux.Vars(r)["transcriptID"]
	if parsed, err := uuid.Parse(id); err == nil {
		id = parsed.String()
	} else if !standaloneTranscriptID.MatchString(id) {
		s.writeError(w, r, 404, "not_found", "Transcript not found.")
		return
	}
	language, ok := transcriptReadLanguage(r)
	if !ok {
		s.writeError(w, r, 400, "invalid_query", "language is invalid.")
		return
	}
	limit, err := pageLimit(r)
	if err != nil {
		s.writeError(w, r, 400, "invalid_pagination", err.Error())
		return
	}
	var window getters.TranscriptWindow
	params := r.URL.Query()
	for name, dest := range map[string]*int{"start_ms": &window.StartMS, "end_ms": &window.EndMS} {
		if params.Has(name) {
			ms, err := strconv.ParseUint(params.Get(name), 10, 32)
			if err != nil || ms > 604800000 || len(params[name]) != 1 {
				s.writeError(w, r, 400, "invalid_query", "Time bounds must be integer milliseconds between 0 and 604800000.")
				return
			}
			*dest = int(ms)
		}
	}
	if params.Has("end_ms") && window.EndMS <= window.StartMS {
		s.writeError(w, r, 400, "invalid_query", "end_ms must be greater than start_ms.")
		return
	}
	// The initial read supplies the current revision; continuations must match it.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if s.readTranscriptPage == nil {
		s.writeError(w, r, 503, "unavailable", "Transcripts are temporarily unavailable.")
		return
	}
	// Decode the bounded offset first, then authenticate its scope against the
	// revision returned in the same statement as the requested passages.
	offset := 0
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		if len(raw) > 1024 {
			s.writeError(w, r, 400, "invalid_pagination", "cursor is invalid")
			return
		}
		b, e := base64.RawURLEncoding.DecodeString(raw)
		var c transcriptCursor
		if e != nil || json.Unmarshal(b, &c) != nil || c.Offset < 0 || c.Offset > 100000 {
			s.writeError(w, r, 400, "invalid_pagination", "cursor is invalid")
			return
		}
		offset = c.Offset
	}
	info, rows, err := s.readTranscriptPage(ctx, id, language, limit, offset, window)
	if err != nil {
		s.internalError(w, r, "read transcript", err)
		return
	}
	if info == nil {
		s.writeError(w, r, 404, "not_found", "Transcript not found.")
		return
	}
	scope := transcriptScope("transcript", id, language, info.Revision, strconv.Itoa(window.StartMS), strconv.Itoa(window.EndMS))
	if _, err := transcriptPageOffset(r, scope); err != nil {
		s.writeError(w, r, 400, "invalid_pagination", err.Error())
		return
	}
	rows, meta := transcriptPage(rows, limit, offset, scope)
	data := transcriptPageDTO{Analysis: info.Analysis, Transcript: transcriptFromPublic(*info), Segments: make([]transcriptSegmentDTO, 0, len(rows))}
	for _, row := range rows {
		data.Segments = append(data.Segments, transcriptSegmentFromPublic(row))
	}
	s.writePublicWithMeta(w, r, 200, data, meta)
}

type discoveryDTO struct {
	Query      string           `json:"query"`
	Conference string           `json:"conference"`
	Language   string           `json:"language"`
	Matches    []discoveryMatch `json:"matches"`
}
type discoveryMatch struct {
	Transcript transcriptDTO `json:"transcript"`
	Summary    string        `json:"summary"`
	Section    sectionDTO    `json:"section"`
}
type sectionDTO struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	First        int    `json:"first_ordinal"`
	Last         int    `json:"last_ordinal"`
	StartMS      int    `json:"start_ms"`
	EndMS        int    `json:"end_ms"`
	TimestampURL string `json:"timestamp_url"`
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	Excerpt      string `json:"excerpt"`
}
