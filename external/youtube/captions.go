package youtube

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"google.golang.org/api/option"
	youtubeapi "google.golang.org/api/youtube/v3"
)

// DownloadEnglishCaptions uses the channel's existing OAuth grant. These are
// GET-only calls, available even when YouTube updates are disabled.
func DownloadEnglishCaptions(ctx context.Context, videoID string) ([]byte, string, error) {
	client, err := httpClient(ctx)
	if err != nil {
		return nil, "", err
	}
	service, err := youtubeapi.NewService(ctx, option.WithHTTPClient(client))
	if err != nil {
		return nil, "", err
	}
	tracks, err := service.Captions.List([]string{"snippet"}, videoID).Context(ctx).Do()
	if err != nil {
		return nil, "", err
	}
	sort.SliceStable(tracks.Items, func(i, j int) bool {
		return tracks.Items[i].Snippet != nil && tracks.Items[j].Snippet != nil && tracks.Items[i].Snippet.TrackKind != "ASR" && tracks.Items[j].Snippet.TrackKind == "ASR"
	})
	for _, track := range tracks.Items {
		if track.Snippet == nil || (track.Snippet.Language != "en" && !strings.HasPrefix(track.Snippet.Language, "en-")) || track.Snippet.IsDraft {
			continue
		}
		response, err := service.Captions.Download(track.Id).Tfmt("vtt").Context(ctx).Download()
		if err != nil {
			return nil, "", err
		}
		defer response.Body.Close()
		data, err := io.ReadAll(io.LimitReader(response.Body, 32<<20+1))
		if err != nil {
			return nil, "", err
		}
		if len(data) > 32<<20 {
			return nil, "", fmt.Errorf("caption track exceeds 32 MiB")
		}
		return data, track.Snippet.TrackKind, nil
	}
	return nil, "", fmt.Errorf("no English caption track for %s", videoID)
}
