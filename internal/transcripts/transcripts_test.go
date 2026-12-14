package transcripts

import (
	"encoding/json"
	"strings"
	"testing"
)

func validDocument() Document {
	return Document{RecordingID: "975da6ce-0dad-59c6-8004-6c685ab3bf24", Language: "en", VideoURL: "https://youtu.be/NCVA8N8JL9U", Clock: "published_video", Source: "youtube_captions", SourceSHA256: strings.Repeat("a", 64), GlossarySHA256: strings.Repeat("b", 64), Status: "machine_corrected", Corrections: json.RawMessage(`[]`), Segments: []Segment{{StartMS: 5000, EndMS: 6000, Text: "Bitcoin Core", OriginalText: "bitcoin core"}}}
}

func TestDocumentValidation(t *testing.T) {
	if err := validDocument().Validate(); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		change func(*Document)
	}{
		{"unmapped clock", func(d *Document) { d.Clock = "livestream" }},
		{"wrong host", func(d *Document) { d.VideoURL = "https://youtu.be.evil.test/foo" }},
		{"missing source hash", func(d *Document) { d.SourceSHA256 = "" }},
		{"missing originals", func(d *Document) { d.Segments[0].OriginalText = "" }},
		{"bad timestamps", func(d *Document) { d.Segments[0].EndMS = 100 }},
		{"unordered", func(d *Document) {
			d.Segments = append(d.Segments, Segment{StartMS: 0, EndMS: 10, Text: "a", OriginalText: "a"})
		}},
		{"null audit", func(d *Document) { d.Corrections = json.RawMessage(`null`) }},
		{"whitespace null audit", func(d *Document) { d.Corrections = json.RawMessage(` null `) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := validDocument()
			tt.change(&d)
			if d.Validate() == nil {
				t.Fatal("accepted invalid transcript")
			}
		})
	}
}

func TestNormalizeQuery(t *testing.T) {
	if got := NormalizeQuery(` BIP 32 "BOLT-12" `); got != `BIP32 "BOLT12"` {
		t.Fatalf("got %q", got)
	}
}

func TestVideoChapterValidation(t *testing.T) {
	for raw, want := range map[string]int{"499s": 499, "1h2m3s": 3723, "200": 200} {
		got, err := VideoStartSeconds("https://youtu.be/abcdefghijk?t=" + raw)
		if err != nil || got != want {
			t.Fatalf("%s: %d %v", raw, got, err)
		}
	}
	d := validDocument()
	d.VideoURL += "?t=5s"
	if d.Validate() == nil {
		t.Fatal("accepted timestamped talk without chapter bounds")
	}
	begin, end := 5000, 6000
	d.RangeStartMS = &begin
	d.RangeEndMS = &end
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	d.Segments[0].EndMS = 6001
	if d.Validate() == nil {
		t.Fatal("accepted passage beyond chapter boundary")
	}
}

func TestUnlinkedChannelDocumentValidation(t *testing.T) {
	d := validDocument()
	d.RecordingID = ""
	d.VideoID = "NCVA8N8JL9U"
	d.ChannelID = BitcoinPlusPlusChannel
	d.Visibility = "public"
	d.Title = "Bitcoin talk"
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.Key() != "youtube:NCVA8N8JL9U" {
		t.Fatal(d.Key())
	}
	d.ChannelID = "someone-else"
	if d.Validate() == nil {
		t.Fatal("accepted another channel")
	}
	d.ChannelID = BitcoinPlusPlusChannel
	d.Visibility = "private"
	if d.Validate() == nil {
		t.Fatal("accepted private video")
	}
	d.Visibility = "public"
	d.VideoID = "abcdefghijk"
	if d.Validate() == nil {
		t.Fatal("accepted mismatched video id")
	}
}
