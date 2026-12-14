// download-transcripts fills local caption gaps through the official YouTube
// API and the website's existing channel OAuth grant. It never updates videos.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"btcpp-web/external/spaces"
	"btcpp-web/external/tokens"
	"btcpp-web/external/youtube"
	"btcpp-web/internal/envconfig"
)

type recording struct {
	ID  string `json:"id"`
	URL string `json:"youtube_url"`
}
type coverage struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}
type outcome struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Kind   string `json:"track_kind,omitempty"`
	Error  string `json:"error,omitempty"`
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	root := flag.String("archive", "", "local transcript archive directory")
	envFile := flag.String("env", ".env", "environment file")
	limit := flag.Int("limit", 0, "maximum missing recordings to try; zero means all")
	flag.Parse()
	if *root == "" {
		return fmt.Errorf("-archive is required")
	}
	read := func(name string, destination any) error {
		b, err := os.ReadFile(filepath.Join(*root, name))
		if err != nil {
			return err
		}
		return json.Unmarshal(b, destination)
	}
	var recordings []recording
	var states []coverage
	if err := read("recordings.json", &recordings); err != nil {
		return err
	}
	if err := read("coverage.json", &states); err != nil {
		return err
	}
	env, err := envconfig.Load(*envFile)
	if err != nil {
		return err
	}
	if env.YouTube.ClientID == "" || env.YouTube.ClientSecret == "" {
		return fmt.Errorf("YouTube OAuth credentials are not configured")
	}
	spaces.Init(env.Spaces)
	private, err := os.MkdirTemp("", "btcpp-transcript-oauth-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(private)
	if err := tokens.Init(filepath.Join(private, "youtube-tokens.bolt")); err != nil {
		return err
	}
	if err := tokens.InitRemote(env.Recordings.YouTubeTokenObject, env.Recordings.EncryptionKey); err != nil {
		return err
	}
	youtube.Init(env.YouTube.ClientID, env.YouTube.ClientSecret, env.YouTube.RedirectURL, false)
	byID := map[string]recording{}
	for _, r := range recordings {
		byID[r.ID] = r
	}
	type cached struct {
		data []byte
		kind string
		err  error
	}
	cache := map[string]cached{}
	var outcomes []outcome
	for _, state := range states {
		if state.Status == "ready" {
			continue
		}
		folder := filepath.Join(*root, "published", state.ID)
		if _, err := os.Stat(filepath.Join(folder, "transcript.json")); err == nil {
			continue
		}
		rec, ok := byID[state.ID]
		if !ok {
			return fmt.Errorf("unknown recording %s", state.ID)
		}
		parsed, err := url.Parse(rec.URL)
		if err != nil {
			return err
		}
		video := parsed.Query().Get("v")
		if video == "" {
			parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
			video = parts[len(parts)-1]
		}
		result, ok := cache[video]
		if !ok {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			result.data, result.kind, result.err = youtube.DownloadEnglishCaptions(ctx, video)
			cancel()
			cache[video] = result
		}
		out := outcome{ID: state.ID, Status: "downloaded", Kind: result.kind}
		if result.err != nil {
			out.Status = "unavailable"
			out.Error = result.err.Error()
		} else {
			if err := os.WriteFile(filepath.Join(folder, "source.en.official.vtt"), result.data, 0644); err != nil {
				return err
			}
		}
		outcomes = append(outcomes, out)
		fmt.Printf("%s: %s\n", out.ID, out.Status)
		if *limit > 0 && len(outcomes) >= *limit {
			break
		}
	}
	data, err := json.MarshalIndent(outcomes, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(*root, "official-caption-coverage.json"), append(data, '\n'), 0644)
}
