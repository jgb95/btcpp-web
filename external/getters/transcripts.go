package getters

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"btcpp-web/internal/config"
	"btcpp-web/internal/transcripts"
	"github.com/jackc/pgx/v5"
)

// ImportTranscript atomically replaces machine output; reviewed text requires
// explicit replacement. A row lock serializes imports for the same recording.
func ImportTranscript(ctx context.Context, app *config.AppContext, doc transcripts.Document, replaceReviewed bool) error {
	if err := doc.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(payload)
	contentHash := hex.EncodeToString(sum[:])
	tx, err := app.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, doc.Key()); err != nil {
		return err
	}
	if doc.RecordingID != "" {
		var video string
		err = tx.QueryRow(ctx, `SELECT youtube_url FROM recordings WHERE id=$1::uuid FOR UPDATE`, doc.RecordingID).Scan(&video)
		if err != nil {
			return err
		}
		if video != doc.VideoURL {
			return fmt.Errorf("published video changed for %s; reacquire captions", doc.RecordingID)
		}
	}
	var status, existingHash string
	err = tx.QueryRow(ctx, `SELECT status,content_sha256 FROM recording_transcripts WHERE id=$1 AND language=$2`, doc.Key(), doc.Language).Scan(&status, &existingHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if existingHash == contentHash {
		return tx.Commit(ctx)
	}
	if status == "reviewed" && !replaceReviewed {
		return fmt.Errorf("reviewed transcript protected: %s", doc.RecordingID)
	}
	_, err = tx.Exec(ctx, `INSERT INTO recording_transcripts(id,recording_id,language,video_url,source,source_sha256,glossary_sha256,status,corrections,channel_id,title,event_name,event_tag,content_sha256)
 VALUES($1,nullif($2,'')::uuid,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,$12,$13,$14)
 ON CONFLICT(id,language) DO UPDATE SET video_url=excluded.video_url,source=excluded.source,source_sha256=excluded.source_sha256,glossary_sha256=excluded.glossary_sha256,status=excluded.status,corrections=excluded.corrections,title=excluded.title,event_name=excluded.event_name,event_tag=excluded.event_tag,content_sha256=excluded.content_sha256,updated_at=now()`, doc.Key(), doc.RecordingID, doc.Language, doc.VideoURL, doc.Source, doc.SourceSHA256, doc.GlossarySHA256, doc.Status, string(doc.Corrections), doc.ChannelID, doc.Title, doc.EventName, doc.EventTag, contentHash)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM recording_transcript_segments WHERE transcript_id=$1 AND language=$2`, doc.Key(), doc.Language); err != nil {
		return err
	}
	rows := make([][]any, 0, len(doc.Segments))
	for i, s := range doc.Segments {
		rows = append(rows, []any{doc.Key(), doc.Language, i, s.StartMS, s.EndMS, s.OriginalText, s.Text, doc.Title + " " + strings.Join(doc.Speakers, " ")})
	}
	if _, err = tx.CopyFrom(ctx, pgx.Identifier{"recording_transcript_segments"}, []string{"transcript_id", "language", "ordinal", "start_ms", "end_ms", "original_text", "text", "metadata"}, pgx.CopyFromRows(rows)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Recheck publication and video identity at read time. Importing a transcript
// never grants public visibility to a draft, scheduled, or replaced recording.
const publicTranscriptTables = `
 LEFT JOIN recordings r ON r.id=t.recording_id
 LEFT JOIN conf_talks ct ON ct.id=r.conf_talk_id
 LEFT JOIN conferences c ON c.id=ct.conference_id
 LEFT JOIN conferences event_conf ON event_conf.tag=t.event_tag AND event_conf.publication_status='published'
 LEFT JOIN proposals p ON p.id=ct.proposal_id `

const publicTranscriptWhere = ` WHERE ((t.recording_id IS NULL AND t.channel_id='UCKGgp4Wk-OpTqH-2SQzR5_Q') OR
 (c.publication_status='published' AND ct.archived_at IS NULL
 AND (r.publish_at IS NULL OR r.publish_at<=now())
 AND r.youtube_url<>'' AND r.youtube_url=t.video_url)) `

const publicTranscriptJoins = ` JOIN recording_transcripts t ON t.id=s.transcript_id AND t.language=s.language ` + publicTranscriptTables + publicTranscriptWhere
