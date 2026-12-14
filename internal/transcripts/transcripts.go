// Package transcripts defines the portable, timed transcript import format.
package transcripts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Segment struct {
	StartMS      int    `json:"start_ms"`
	EndMS        int    `json:"end_ms"`
	Text         string `json:"text"`
	OriginalText string `json:"original_text"`
}

type Document struct {
	VideoID        string          `json:"video_id"`
	ChannelID      string          `json:"channel_id"`
	Visibility     string          `json:"visibility"`
	EventName      string          `json:"event_name"`
	EventTag       string          `json:"conference_tag"`
	Title          string          `json:"title"`
	Speakers       []string        `json:"speakers"`
	RangeStartMS   *int            `json:"range_start_ms"`
	RangeEndMS     *int            `json:"range_end_ms"`
	RecordingID    string          `json:"recording_id"`
	Language       string          `json:"language"`
	VideoURL       string          `json:"video_url"`
	Source         string          `json:"source"`
	SourceSHA256   string          `json:"source_sha256"`
	GlossarySHA256 string          `json:"glossary_sha256"`
	Status         string          `json:"status"`
	Clock          string          `json:"clock"`
	Corrections    json.RawMessage `json:"corrections"`
	Segments       []Segment       `json:"segments"`
}

var checksum = regexp.MustCompile(`^[0-9a-f]{64}$`)
var language = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]+)*$`)
var numberedTerm = regexp.MustCompile(`(?i)\b(BIP|BOLT)[ -]+([0-9]{1,4})\b`)
var videoID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

const BitcoinPlusPlusChannel = "UCKGgp4Wk-OpTqH-2SQzR5_Q"

func (d Document) Key() string {
	if d.RecordingID != "" {
		if id, err := uuid.Parse(d.RecordingID); err == nil {
			return id.String()
		}
		return d.RecordingID
	}
	return "youtube:" + d.VideoID
}

func NormalizeQuery(query string) string {
	return numberedTerm.ReplaceAllString(strings.TrimSpace(query), "${1}${2}")
}

func VideoStartSeconds(rawURL string) (int, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0, err
	}
	raw := u.Query().Get("t")
	if raw == "" {
		raw = u.Query().Get("start")
	}
	if raw == "" {
		return 0, nil
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil {
		duration, parseErr := time.ParseDuration(raw)
		if parseErr != nil {
			return 0, fmt.Errorf("invalid video start timestamp")
		}
		seconds = int(duration.Seconds())
	}
	if seconds < 0 || seconds > 7*24*60*60 {
		return 0, fmt.Errorf("invalid video start timestamp")
	}
	return seconds, nil
}

func (d Document) Validate() error {
	if utf8.RuneCountInString(d.Title+strings.Join(d.Speakers, " ")) > 10000 || strings.ContainsRune(d.Title+strings.Join(d.Speakers, " "), 0) {
		return fmt.Errorf("invalid transcript metadata")
	}
	if len(d.EventTag) > 100 || len([]rune(d.EventName)) > 1000 || strings.ContainsRune(d.EventTag+d.EventName, 0) {
		return fmt.Errorf("invalid event metadata")
	}
	if d.RecordingID != "" {
		if _, err := uuid.Parse(d.RecordingID); err != nil {
			return fmt.Errorf("invalid recording id")
		}
	} else if d.ChannelID != BitcoinPlusPlusChannel || d.Visibility != "public" || !videoID.MatchString(d.VideoID) || strings.TrimSpace(d.Title) == "" {
		return fmt.Errorf("unlinked transcript requires a verified public Bitcoin++ video")
	}
	u, err := url.Parse(d.VideoURL)
	if err != nil || u.Scheme != "https" || (u.Host != "www.youtube.com" && u.Host != "youtube.com" && u.Host != "youtu.be") {
		return fmt.Errorf("invalid video URL")
	}
	if d.RecordingID == "" {
		id := u.Query().Get("v")
		if id == "" {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			id = parts[len(parts)-1]
		}
		if id != d.VideoID {
			return fmt.Errorf("video ID does not match source URL")
		}
	}
	if d.Clock != "published_video" {
		return fmt.Errorf("transcript must use the published video clock")
	}
	start, err := VideoStartSeconds(d.VideoURL)
	if err != nil {
		return err
	}
	if start > 0 && (d.RangeStartMS == nil || d.RangeEndMS == nil) {
		return fmt.Errorf("timestamped talk requires verified chapter bounds")
	}
	if (d.RangeStartMS == nil) != (d.RangeEndMS == nil) {
		return fmt.Errorf("both chapter bounds are required")
	}
	if d.RangeStartMS != nil && (*d.RangeStartMS < start*1000 || *d.RangeEndMS <= *d.RangeStartMS) {
		return fmt.Errorf("invalid chapter bounds")
	}
	if !language.MatchString(d.Language) || !checksum.MatchString(d.SourceSHA256) || !checksum.MatchString(d.GlossarySHA256) {
		return fmt.Errorf("invalid transcript language or checksums")
	}
	if d.Status != "machine_corrected" && d.Status != "reviewed" {
		return fmt.Errorf("invalid review status")
	}
	if d.Source == "" || len(d.Source) > 100 {
		return fmt.Errorf("invalid transcript source")
	}
	if len(d.Segments) == 0 || len(d.Segments) > 50000 {
		return fmt.Errorf("invalid segment count")
	}
	var edits []json.RawMessage
	trimmed := bytes.TrimSpace(d.Corrections)
	if len(trimmed) == 0 || trimmed[0] != '[' || json.Unmarshal(trimmed, &edits) != nil {
		return fmt.Errorf("corrections must be an array")
	}
	previous := -1
	for _, s := range d.Segments {
		if d.RangeStartMS != nil && (s.StartMS < *d.RangeStartMS || s.EndMS > *d.RangeEndMS) {
			return fmt.Errorf("passage extends outside verified chapter")
		}
		if s.StartMS < 0 || s.StartMS < previous || s.EndMS <= s.StartMS || s.EndMS > 7*24*60*60*1000 {
			return fmt.Errorf("invalid or unordered timestamps")
		}
		if strings.TrimSpace(s.Text) == "" || utf8.RuneCountInString(s.Text) > 10000 || utf8.RuneCountInString(s.OriginalText) > 10000 || s.OriginalText == "" || !utf8.ValidString(s.Text) || !utf8.ValidString(s.OriginalText) || strings.ContainsRune(s.Text+s.OriginalText, 0) {
			return fmt.Errorf("invalid segment text")
		}
		previous = s.StartMS
	}
	return nil
}
