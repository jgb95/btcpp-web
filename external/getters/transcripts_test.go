package getters

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"btcpp-web/internal/transcripts"
)

func TestDatabaseSmokeTranscriptImportAndVisibility(t *testing.T) {
	app := databaseSmokeContext(t)
	ctx := context.Background()
	confID, tag := insertSmokeConference(t, app)
	if _, err := app.DB.Exec(ctx, `UPDATE conferences SET publication_status='published' WHERE id=$1::uuid`, confID); err != nil {
		t.Fatal(err)
	}
	var talkID, recordingID string
	if err := app.DB.QueryRow(ctx, `INSERT INTO conf_talks(conference_id) VALUES($1::uuid) RETURNING id::text`, confID).Scan(&talkID); err != nil {
		t.Fatal(err)
	}
	video := "https://youtu.be/NCVA8N8JL9U"
	if err := app.DB.QueryRow(ctx, `INSERT INTO recordings(conf_talk_id,talk_name,youtube_url) VALUES($1::uuid,'Transcript fixture',$2) RETURNING id::text`, talkID, video).Scan(&recordingID); err != nil {
		t.Fatal(err)
	}
	doc := transcripts.Document{RecordingID: recordingID, Language: "en", VideoURL: video, Source: "youtube_captions", SourceSHA256: strings.Repeat("a", 64), GlossarySHA256: strings.Repeat("b", 64), Status: "machine_corrected", Clock: "published_video", Corrections: json.RawMessage(`[]`), Segments: []transcripts.Segment{{StartMS: 12000, EndMS: 19000, Text: "TranscriptFixtureToken BIP32 secp 256 K1 channels <script>alert(1)</script>", OriginalText: "transcriptfixturetoken BIP 32"}}}
	for i := 0; i < 2; i++ {
		if err := ImportTranscript(ctx, app, doc, false); err != nil {
			t.Fatal(err)
		}
	}
	doc.Title = "UniqueTranscriptTitleFixture"
	doc.Speakers = []string{"UniqueTranscriptSpeakerFixture"}
	if err := ImportTranscript(ctx, app, doc, false); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{doc.Title, doc.Speakers[0]} {
		matches, err := SearchPublicTranscriptPassages(ctx, app, query, tag, "en", 10, 0)
		if err != nil || len(matches) != 0 {
			t.Fatalf("metadata leaked into passages %q: %+v %v", query, matches, err)
		}
	}
	talks, err := DiscoverTranscripts(ctx, app, doc.Speakers[0], tag, "en", 10, 0, true)
	if err != nil || len(talks) != 1 || talks[0].Transcript.ID != recordingID {
		t.Fatalf("speaker discovery: %v %v", talks, err)
	}
	doc.Title = "UniqueTranscriptFixture Detailed Title"
	doc.Segments = append(doc.Segments, transcripts.Segment{StartMS: 30000, EndMS: 35000, Text: "Detailed title", OriginalText: "Detailed title"})
	if err := ImportTranscript(ctx, app, doc, false); err != nil {
		t.Fatal(err)
	}
	titleMatches, titleErr := SearchPublicTranscriptPassages(ctx, app, doc.Title, tag, "en", 10, 0)
	if titleErr != nil || len(titleMatches) != 0 {
		t.Fatalf("title-only matches leaked: %+v %v", titleMatches, titleErr)
	}
	for _, term := range []string{"secp256k1", "sec p256 k 1", "BIP-32", "channel", "channel -UniqueTranscriptFixture"} {
		hits, e := SearchPublicTranscriptPassages(ctx, app, term, tag, "en", 10, 0)
		if e != nil || len(hits) != 1 || hits[0].Ordinal != 0 {
			t.Fatalf("%s: %v %v", term, hits, e)
		}
	}
	for _, w := range []TranscriptWindow{{StartMS: 19000, EndMS: 30000}, {StartMS: 35000}} {
		tInfo, rows, e := ReadPublicTranscriptPage(ctx, app, recordingID, "en", 10, 0, w)
		if e != nil || tInfo == nil || len(rows) != 0 {
			t.Fatalf("gap: %v %v", rows, e)
		}
	}
	_, rows, e := ReadPublicTranscriptPage(ctx, app, recordingID, "en", 10, 0, TranscriptWindow{StartMS: 30500, EndMS: 31000})
	if e != nil || len(rows) != 1 || rows[0].Ordinal != 1 {
		t.Fatalf("overlap: %v %v", rows, e)
	}
	catalog, e := ListPublicTranscripts(ctx, app, tag, "en", talkID, 10, 0)
	if e != nil || len(catalog) != 1 || catalog[0].ID != recordingID {
		t.Fatalf("catalog: %v %v", catalog, e)
	}
	firstInfo, firstPage, err := ReadPublicTranscriptPage(ctx, app, recordingID, "en", 1, 0, TranscriptWindow{})
	if err != nil || firstInfo == nil || firstInfo.TalkID != talkID || len(firstInfo.Revision) != 64 || len(firstPage) != 2 || firstPage[0].Ordinal != 0 {
		t.Fatalf("metadata and lookahead: %+v %+v %v", firstInfo, firstPage, err)
	}
	_, secondPage, err := ReadPublicTranscriptPage(ctx, app, recordingID, "en", 1, 1, TranscriptWindow{})
	if err != nil || len(secondPage) != 1 || secondPage[0].Ordinal != 1 {
		t.Fatalf("ordered continuation: %+v %v", secondPage, err)
	}
	_, emptyPage, err := ReadPublicTranscriptPage(ctx, app, recordingID, "en", 1, 2, TranscriptWindow{})
	if err != nil || len(emptyPage) != 0 {
		t.Fatalf("end of transcript: %+v %v", emptyPage, err)
	}
	foreign, err := SearchPublicTranscriptPassages(ctx, app, doc.Title, tag, "fr", 10, 0)
	if err != nil || len(foreign) != 0 {
		t.Fatalf("language filter leaked: %+v %v", foreign, err)
	}
	foreign, err = SearchPublicTranscriptPassages(ctx, app, doc.Title, tag+"-other", "en", 10, 0)
	if err != nil || len(foreign) != 0 {
		t.Fatalf("event filter leaked: %+v %v", foreign, err)
	}
	doc.Segments = doc.Segments[:1]
	if err := ImportTranscript(ctx, app, doc, false); err != nil {
		t.Fatal(err)
	}
	matches, err := SearchPublicTranscriptPassages(ctx, app, "TranscriptFixtureToken BIP 32", tag, "en", 10, 0)
	if err != nil || len(matches) != 1 || matches[0].StartMS != 12000 {
		t.Fatalf("search: %+v, %v", matches, err)
	}
	info, segments, err := ReadPublicTranscriptPage(ctx, app, recordingID, "en", 10, 0, TranscriptWindow{})
	if err != nil || len(segments) != 1 || info == nil || info.Status != "machine_corrected" {
		t.Fatalf("transcript: %+v %+v %v", segments, info, err)
	}
	for _, change := range []struct{ name, sql, reset string }{
		{"draft", `UPDATE conferences SET publication_status='draft' WHERE id=$1::uuid`, `UPDATE conferences SET publication_status='published' WHERE id=$1::uuid`},
		{"scheduled", `UPDATE recordings SET publish_at=now()+interval '1 day' WHERE conf_talk_id IN(SELECT id FROM conf_talks WHERE conference_id=$1::uuid)`, `UPDATE recordings SET publish_at=NULL WHERE conf_talk_id IN(SELECT id FROM conf_talks WHERE conference_id=$1::uuid)`},
		{"archived", `UPDATE conf_talks SET archived_at=now() WHERE conference_id=$1::uuid`, `UPDATE conf_talks SET archived_at=NULL WHERE conference_id=$1::uuid`},
		{"replaced video", `UPDATE recordings SET youtube_url='https://youtu.be/abcdefghijk' WHERE conf_talk_id IN(SELECT id FROM conf_talks WHERE conference_id=$1::uuid)`, `UPDATE recordings SET youtube_url='https://youtu.be/NCVA8N8JL9U' WHERE conf_talk_id IN(SELECT id FROM conf_talks WHERE conference_id=$1::uuid)`},
	} {
		t.Run(change.name, func(t *testing.T) {
			if _, err := app.DB.Exec(ctx, change.sql, confID); err != nil {
				t.Fatal(err)
			}
			items, e := ListPublicTranscripts(ctx, app, tag, "en", talkID, 10, 0)
			if e != nil || len(items) != 0 {
				t.Fatalf("hidden transcript listed: %v %v", items, e)
			}
			sections, err := DiscoverTranscripts(ctx, app, "TranscriptFixtureToken", tag, "en", 10, 0, false)
			if err != nil || len(sections) != 0 {
				t.Fatalf("visibility: %v %v", sections, err)
			}
			matches, err := SearchPublicTranscriptPassages(ctx, app, "TranscriptFixtureToken", tag, "en", 10, 0)
			if err != nil || len(matches) != 0 {
				t.Fatalf("hidden recording leaked: %+v %v", matches, err)
			}
			info, segments, err := ReadPublicTranscriptPage(ctx, app, recordingID, "en", 10, 0, TranscriptWindow{})
			if err != nil || len(segments) != 0 || info != nil {
				t.Fatalf("hidden transcript leaked: %+v %v", segments, err)
			}
			if _, err := app.DB.Exec(ctx, change.reset, confID); err != nil {
				t.Fatal(err)
			}
		})
	}
	doc.Status = "reviewed"
	if err := ImportTranscript(ctx, app, doc, false); err != nil {
		t.Fatal(err)
	}
	if err := ImportTranscript(ctx, app, doc, false); err != nil {
		t.Fatalf("unchanged reviewed import was not idempotent: %v", err)
	}
	doc.Segments[0].Text = "Reviewed replacement"
	if ImportTranscript(ctx, app, doc, false) == nil {
		t.Fatal("overwrote reviewed transcript")
	}
	if err := ImportTranscript(ctx, app, doc, true); err != nil {
		t.Fatal(err)
	}
	_, segments, err = ReadPublicTranscriptPage(ctx, app, recordingID, "en", 10, 0, TranscriptWindow{})
	if err != nil || segments[0].Text != "Reviewed replacement" {
		t.Fatalf("explicit replacement failed: %+v %v", segments, err)
	}
	doc.VideoURL = "https://youtu.be/abcdefghijk"
	if ImportTranscript(ctx, app, doc, true) == nil {
		t.Fatal("imported captions for wrong video")
	}
	channelDoc := doc
	channelDoc.RecordingID = ""
	channelDoc.VideoID = "abcdefghijk"
	channelDoc.ChannelID = transcripts.BitcoinPlusPlusChannel
	channelDoc.Visibility = "public"
	channelDoc.Title = "Unlinked channel fixture"
	channelDoc.EventTag = tag
	channelDoc.Status = "machine_corrected"
	channelDoc.Segments[0].Text = "UnlinkedTranscriptSearchFixture"
	t.Cleanup(func() {
		_, _ = app.DB.Exec(context.Background(), `DELETE FROM recording_transcripts WHERE id=$1`, channelDoc.Key())
	})
	if err := ImportTranscript(ctx, app, channelDoc, false); err != nil {
		t.Fatal(err)
	}
	matches, err = SearchPublicTranscriptPassages(ctx, app, "UnlinkedTranscriptSearchFixture", tag, "en", 10, 0)
	if err != nil || len(matches) != 1 || matches[0].Transcript.RecordingID != "" || matches[0].Transcript.VideoURL != channelDoc.VideoURL {
		t.Fatalf("unlinked video search: %+v %v", matches, err)
	}
	info, segments, err = ReadPublicTranscriptPage(ctx, app, channelDoc.Key(), "en", 10, 0, TranscriptWindow{})
	if err != nil || info == nil || info.RecordingID != "" || len(segments) != 1 {
		t.Fatalf("standalone retrieval: %+v %+v %v", info, segments, err)
	}
	channelDoc.Title = "UniqueTranscriptRankingToken"
	channelDoc.Segments = []transcripts.Segment{
		{StartMS: 1000, EndMS: 2000, Text: "Opening metadata match only home wireless mining", OriginalText: "Opening metadata match only home wireless mining"},
		{StartMS: 3000, EndMS: 4000, Text: "UniqueTranscriptRankingToken home mining", OriginalText: "UniqueTranscriptRankingToken home mining"},
	}
	if err := ImportTranscript(ctx, app, channelDoc, false); err != nil {
		t.Fatal(err)
	}
	matches, err = SearchPublicTranscriptPassages(ctx, app, "UniqueTranscriptRankingToken", tag, "en", 10, 0)
	if err != nil || len(matches) != 1 || matches[0].Ordinal != 1 {
		t.Fatalf("only spoken matches are passages: %+v %v", matches, err)
	}

	find := func(query string, talks bool, n int) []PublicSection {
		t.Helper()
		rows, err := DiscoverTranscripts(ctx, app, query, tag, "en", 5, 0, talks)
		if err != nil || len(rows) != n {
			t.Fatalf("%s: %v %v", query, rows, err)
		}
		return rows
	}
	if got := find("home mining", true, 1)[0]; got.First != 1 {
		t.Fatalf("adjacent phrase should lead: %+v", got)
	}
	if find(channelDoc.Title, true, 1)[0].StartMS != 3000 {
		t.Fatal("expected spoken match")
	}
	_, err = app.DB.Exec(ctx, `INSERT INTO recording_transcript_analysis
 SELECT id,language,revision,repeat('f',64),'fixture','1',title,description,
 '{"topics":["DeepTopic"],"summary":"Example","sections":[{"title":"Nonce reuse","topics":["Nonce reuse"],"summary":"Example","first_ordinal":0,"last_ordinal":1}]}'
 FROM public_transcript_inputs WHERE id=$1`, channelDoc.Key())
	if err != nil {
		t.Fatal(err)
	}
	readAnalysis := func() *TranscriptAnalysis {
		t.Helper()
		item, _, err := ReadPublicTranscriptPage(ctx, app, channelDoc.Key(), "en", 10, 0, TranscriptWindow{})
		if err != nil || item == nil {
			t.Fatalf("read analysis: %v", err)
		}
		return item.Analysis
	}
	if a := readAnalysis(); a == nil || len(a.Sections) != 1 || a.Sections[0].EndMS != 4000 {
		t.Fatalf("analysis: %+v", a)
	}
	find("DeepTopic", true, 1)
	find("DeepTopic", false, 0)
	x := find("nonce reuse", false, 1)[0]
	if x.Kind != "chapter" || x.StartMS != 1000 || x.EndMS != 4000 {
		t.Fatal(x)
	}
	channelDoc.Title = "BIP32/BIP44/BIP39"
	if err := ImportTranscript(ctx, app, channelDoc, false); err != nil {
		t.Fatal(err)
	}
	if readAnalysis() != nil {
		t.Fatal("stale analysis")
	}
	find("nonce reuse", false, 0)
	find("BIP 32", true, 1)
	find("BIP324", true, 0)
	find("HD wallets", true, 1)
	terms, err := SuggestTranscriptTerms(ctx, app, "BIP3", tag, "en")
	if err != nil || len(terms) == 0 || terms[0] != "BIP32" {
		t.Fatalf("numbered terms %v %v", terms, err)
	}
	_, err = app.DB.Exec(ctx, `UPDATE recording_transcript_analysis a SET revision=d.revision,input_title=d.title,
 analysis='{"topics":["BIP 32"],"sections":[{"title":"Overview","first_ordinal":0,"last_ordinal":0,"topics":["key derivation"],"summary":"BIP32 keys"},{"title":"BIP 32 explained","first_ordinal":1,"last_ordinal":1,"topics":["BIP 32"],"summary":"Child keys"}]}'
 FROM public_transcript_inputs d WHERE a.transcript_id=d.id AND a.language=d.language AND d.id=$1`, channelDoc.Key())
	if err != nil {
		t.Fatal(err)
	}
	if got := find("BIP32", true, 1)[0]; got.Kind != "chapter" || got.First != 1 {
		t.Fatal(got)
	}
	find("BIP324", false, 0)
}
