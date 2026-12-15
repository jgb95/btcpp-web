package getters

import (
	"context"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"btcpp-web/internal/config"
	"btcpp-web/internal/transcripts"
	"github.com/jackc/pgx/v5"
)

// PublicTranscriptInfo contains only public metadata, never local source paths,
// original recognition text, correction logs, or provider credentials.
type PublicTranscriptInfo struct {
	ID, RecordingID, TalkID, Title, ConferenceTag, EventName string
	Language, Status, VideoURL, Source, Revision             string
	UpdatedAt                                                time.Time
	Analysis                                                 *TranscriptAnalysis
}

type PublicTranscriptPassage struct {
	Transcript              PublicTranscriptInfo
	Ordinal, StartMS, EndMS int
	Text                    string
}

const transcriptPublicColumns = `t.id,coalesce(r.id::text,''),coalesce(ct.id::text,''),
 coalesce(nullif(r.talk_name,''),p.title,t.title),coalesce(c.tag,t.event_tag),
 coalesce(c.description,event_conf.description,nullif(t.event_name,''),'bitcoin++ recordings'),
 t.language,t.status,t.video_url,t.source,t.content_sha256,t.updated_at`

func scanTranscriptInfo(row pgx.Row, t *PublicTranscriptInfo, rest ...any) error {
	args := []any{&t.ID, &t.RecordingID, &t.TalkID, &t.Title, &t.ConferenceTag, &t.EventName,
		&t.Language, &t.Status, &t.VideoURL, &t.Source, &t.Revision, &t.UpdatedAt}
	return row.Scan(append(args, rest...)...)
}

func validTranscriptPage(limit, offset int) bool {
	return limit >= 1 && limit <= 100 && offset >= 0 && offset <= 100000
}

// ListPublicTranscripts uses the same visibility checks as individual reads.
func ListPublicTranscripts(ctx context.Context, app *config.AppContext, conference, language, talkID string, limit, offset int) ([]PublicTranscriptInfo, error) {
	if !validTranscriptPage(limit, offset) {
		return nil, fmt.Errorf("invalid transcript page")
	}
	rows, err := app.DB.Query(ctx, `SELECT `+transcriptPublicColumns+`
 FROM recording_transcripts t `+publicTranscriptTables+publicTranscriptWhere+`
 AND t.language=$1 AND ($2='' OR coalesce(c.tag,t.event_tag)=$2)
 AND ($3='' OR ct.id::text=$3)
 ORDER BY lower(coalesce(nullif(r.talk_name,''),p.title,t.title)),t.id LIMIT $4 OFFSET $5`, language, conference, talkID, limit+1, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []PublicTranscriptInfo
	for rows.Next() {
		var t PublicTranscriptInfo
		if err := scanTranscriptInfo(rows, &t); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

// SearchPublicTranscriptPassages returns limit+1 rows so callers can paginate
// without loading the corpus. Multiple matching passages from one talk are useful
// to both ordinary search clients and retrieval systems.
func SearchPublicTranscriptPassages(ctx context.Context, app *config.AppContext, query, conference, language string, limit, offset int) ([]PublicTranscriptPassage, error) {
	query = transcripts.NormalizeQuery(query)
	if query == "" || len([]rune(query)) > 200 || len(conference) > 100 || !validTranscriptPage(limit, offset) {
		return nil, fmt.Errorf("invalid transcript search")
	}
	rows, err := app.DB.Query(ctx, `SELECT `+transcriptPublicColumns+`,s.ordinal,s.start_ms,s.end_ms,s.text
 FROM recording_transcript_segments s `+publicTranscriptJoins+`
 AND s.language=$3 AND ($2='' OR coalesce(c.tag,t.event_tag)=$2)
 AND s.search_document @@ websearch_to_tsquery('english',transcript_terms($1))
 ORDER BY ts_rank_cd(s.search_document,websearch_to_tsquery('english',transcript_terms($1))) DESC,t.id,s.ordinal
 LIMIT $4 OFFSET $5`, query, strings.TrimSpace(conference), language, limit+1, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PublicTranscriptPassage, 0)
	for rows.Next() {
		var p PublicTranscriptPassage
		if err := scanTranscriptInfo(rows, &p.Transcript, &p.Ordinal, &p.StartMS, &p.EndMS, &p.Text); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TranscriptWindow selects overlapping segments. Zero EndMS means unbounded.
type TranscriptWindow struct{ StartMS, EndMS int }

// Explicit public fields keep model inputs and provider metadata private.
type TranscriptAnalysis struct {
	Summary  string              `json:"summary"`
	Topics   []string            `json:"topics"`
	Keywords []string            `json:"keywords"`
	Sections []TranscriptChapter `json:"sections"`
}
type TranscriptChapter struct {
	Title   string   `json:"title"`
	Summary string   `json:"summary"`
	Topics  []string `json:"topics"`
	First   int      `json:"first_ordinal"`
	Last    int      `json:"last_ordinal"`
	StartMS int      `json:"start_ms"`
	EndMS   int      `json:"end_ms"`
}

// ReadPublicTranscriptPage uses one SQL statement so metadata, revision, and
// passages come from the same database snapshot, even during a reimport.
// A missing or nonpublic transcript returns nil with no distinguishing detail.
func ReadPublicTranscriptPage(ctx context.Context, app *config.AppContext, id, language string, limit, offset int, window TranscriptWindow) (*PublicTranscriptInfo, []PublicTranscriptPassage, error) {
	if !validTranscriptPage(limit, offset) {
		return nil, nil, fmt.Errorf("invalid transcript page")
	}
	rows, err := app.DB.Query(ctx, `SELECT `+transcriptPublicColumns+`,s.ordinal,s.start_ms,s.end_ms,s.text,
 CASE WHEN row_number() OVER (ORDER BY s.ordinal)=1 THEN (
   SELECT a.analysis || jsonb_build_object('sections',coalesce((
     SELECT jsonb_agg(ch || jsonb_build_object('start_ms',b.start_ms,'end_ms',e.end_ms) ORDER BY b.ordinal)
     FROM jsonb_array_elements(a.analysis->'sections') ch
     JOIN recording_transcript_segments b ON b.transcript_id=t.id AND b.language=t.language AND b.ordinal=(ch->>'first_ordinal')::int
     JOIN recording_transcript_segments e ON e.transcript_id=t.id AND e.language=t.language AND e.ordinal=(ch->>'last_ordinal')::int
   ),'[]'::jsonb))
   FROM recording_transcript_analysis a
   WHERE a.transcript_id=t.id AND a.language=t.language AND a.revision=t.content_sha256
    AND a.input_title=coalesce(nullif(r.talk_name,''),p.title,t.title)
    AND a.input_description=coalesce(p.description,'')
 ) END
 FROM recording_transcripts t `+publicTranscriptTables+`
 LEFT JOIN LATERAL (SELECT ordinal,start_ms,end_ms,text FROM recording_transcript_segments
 WHERE transcript_id=t.id AND language=t.language
 AND end_ms>$5 AND ($6::int=0 OR start_ms<$6)
 ORDER BY ordinal LIMIT $3 OFFSET $4) s ON true
 `+publicTranscriptWhere+` AND t.id=$1 AND t.language=$2 ORDER BY s.ordinal`, id, language, limit+1, offset, window.StartMS, window.EndMS)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var info *PublicTranscriptInfo
	out := make([]PublicTranscriptPassage, 0)
	for rows.Next() {
		var t PublicTranscriptInfo
		var ordinal, start, end *int
		var body *string
		if err := scanTranscriptInfo(rows, &t, &ordinal, &start, &end, &body, &t.Analysis); err != nil {
			return nil, nil, err
		}
		if info == nil {
			info = &t
		}
		if ordinal != nil {
			out = append(out, PublicTranscriptPassage{Transcript: t, Ordinal: *ordinal, StartMS: *start, EndMS: *end, Text: *body})
		}
	}
	return info, out, rows.Err()
}

//go:embed discovery.sql
var discoverySQL string

type PublicSection struct {
	Transcript                              PublicTranscriptInfo
	First, Last, StartMS, EndMS             int
	Kind, Title, Summary, Overview, Excerpt string
}

// Expand only unambiguous whole-query aliases. Never expand related concepts
// or rewrite quoted/negated web searches.
func discoveryQuery(q string) string {
	q = transcripts.NormalizeQuery(q)
	for _, group := range [][]string{{"BIP32", "HD wallets", "hierarchical deterministic wallets"}, {"PSBT", "partially signed bitcoin transaction"}, {"RBF", "replace by fee"}, {"HTLC", "hash time locked contract"}} {
		for _, name := range group {
			if strings.EqualFold(name, q) {
				return `"` + strings.Join(group, `" OR "`) + `"`
			}
		}
	}
	return q
}

func DiscoverTranscripts(ctx context.Context, app *config.AppContext, q, conference, language string, limit, offset int, talks bool) ([]PublicSection, error) {
	if !validTranscriptPage(limit, offset) || len([]rune(q)) > 200 || strings.TrimSpace(q) == "" {
		return nil, fmt.Errorf("invalid discovery query")
	}
	sql := strings.NewReplacer("/* public columns */", transcriptPublicColumns, "/* tables */", publicTranscriptTables).Replace(discoverySQL)
	// Common terms and rare identifiers need very different index plans.
	// Replan per search instead of reusing a generic prepared plan.
	rows, err := app.DB.Query(ctx, sql, pgx.QueryExecModeExec, discoveryQuery(q), conference, language, limit+1, offset, talks, transcripts.NormalizeQuery(q))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicSection{}
	for rows.Next() {
		var x PublicSection
		if err := scanTranscriptInfo(rows, &x.Transcript, &x.First, &x.Last, &x.StartMS, &x.EndMS, &x.Kind, &x.Title, &x.Summary, &x.Overview, &x.Excerpt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// SuggestTranscriptTerms only scans public titles and current topic metadata.
// A literal substring avoids special query syntax while the visitor is typing.
func SuggestTranscriptTerms(ctx context.Context, app *config.AppContext, q, conference, language string) ([]string, error) {
	rows, err := app.DB.Query(ctx, `
 WITH candidates AS (
 SELECT d.title,a.analysis
 FROM public_transcript_inputs d JOIN recording_transcripts t ON t.id=d.id AND t.language=d.language
 LEFT JOIN recordings r ON r.id=t.recording_id
 LEFT JOIN conf_talks ct ON ct.id=r.conf_talk_id
 LEFT JOIN conferences c ON c.id=ct.conference_id
 LEFT JOIN recording_transcript_analysis a ON a.transcript_id=d.id AND a.language=d.language
  AND a.revision=d.revision AND a.input_title=d.title AND a.input_description=d.description
 WHERE d.language=$3 AND ($2='' OR coalesce(c.tag,t.event_tag)=$2)
 ), terms AS (
 SELECT title term FROM candidates
 UNION ALL SELECT jsonb_array_elements_text(analysis->'topics') FROM candidates
 UNION ALL SELECT jsonb_array_elements_text(analysis->'keywords') FROM candidates
 UNION ALL SELECT (regexp_matches(title,'\m(?:BIP|BOLT)[0-9]{1,4}\M','gi'))[1] FROM candidates
 )
 SELECT min(term) FROM terms WHERE strpos(lower(term),lower($1))>0 AND length(term)<=200
 GROUP BY lower(term) ORDER BY starts_with(lower(term),lower($1)) DESC,count(*) DESC,length(lower(term)),lower(term) LIMIT 6`, q, conference, language)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
