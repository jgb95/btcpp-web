# Transcript search API

Public transcript search lives in API v1 and uses PostgreSQL full-text search.
Website clients, independent interfaces, and retrieval systems use the same
read-only contract.

## Website

The archive at `/watch`
uses `talks` for ranked results and `suggest` for native autocomplete.
Try `/watch?q=secp256k1`. Titles open the whole recording. Expand a match
to jump to its discussion. Standalone recordings open on YouTube.

On a recording page, `?t=548` starts the player at 9:08. The reader uses
the same video clock and requests `start_ms=533000` for 15 seconds of
context. It follows the returned cursor only when the reader selects
**Load more**. **Read from beginning** resets the transcript without
moving the player. Unavailable transcripts stay hidden.

The client requires JavaScript. All searches use the same-origin API.
To smoke-test locally, search for a topic, load another page and open a
title. Then expand a match and follow its time link. Check the player
offset and the highlighted passage under **Read transcript**. On a long
talk, verify a late jump needs just one transcript request before scrolling.

## Read endpoints

`GET /api/v1/transcripts?limit=20` lists public transcripts alphabetically
in `data.transcripts`. Filter by `conference`, `language` (default English)
or `talk_id` (website talk UUID). Follow each `transcript_url`. A talk can
have different recordings. Standalone channel videos have no talk ID.

The detail response includes optional `data.analysis` for the whole talk
with summary, topics, keywords and sections, even on a partial page.
Each chapter includes its title, summary, topics, inclusive ordinal range
and video-clock milliseconds. This is a view of the analysis for the
specific transcript revision, title and description. It is omitted if
missing or stale. Never carry timestamps to a different recording.

For a clip candidate, choose a section and request the transcript with
`start_ms` and/or `end_ms`. For example, append
`&start_ms=450000&end_ms=510000` to the returned URL for context around
8 minutes. Complete segments overlapping the half-open interval are returned
in order, including segments straddling a boundary. A gap returns an empty
list. Keep the bounds fixed when paging and verify the revision and audio.

`GET /api/v1/transcripts/search?q=BIP32&conference=berlin24&language=en&limit=20`
returns matching **passages**, including multiple matches from the same talk.
The optional conference filter is an exact tag; language defaults to `en`.
English web-search syntax supports quoted phrases, exclusions, and `OR`.
Search matches corrected segment text only. Use `/transcripts/talks` for
titles, speaker names and inferred topics. Migration 192 rebuilds the search
index with spelling normalization for BIP, BOLT, secp256k1 and libsecp256k1.
Search can match “secp 256 K1” while returning the existing caption verbatim.
The index preserves transcript text and revisions. Current coverage is English.

Each match contains public transcript metadata and a segment with `ordinal`,
`start_ms`, `end_ms`, corrected plain `text`, and a playable YouTube
`timestamp_url`. Millisecond times use the exact published video's clock,
including chapter-based talks. Render text as text, never as trusted HTML.
Recording and talk UUIDs are nullable for additional verified channel videos;
all entries have a stable transcript ID and a `transcript_url`.

`GET /api/v1/transcripts/{transcript_id}?language=en&limit=50` returns public
metadata and an ordered page of segments. IDs are recording UUIDs for linked
talks or `youtube:<video ID>` for additional verified channel videos. Follow
`transcript_url` from search rather than constructing IDs from titles.
The `revision` fingerprint changes when imported content or metadata changes.
Use `(id, language, revision, ordinal)` to identify a particular passage version.
`status` distinguishes `machine_corrected` from `reviewed`; machine-corrected
text is not a promise of human verification. Original recognition text,
correction logs, local source paths, and credentials are never returned.

These routes use the existing `{data, meta}` response envelope, request IDs,
ETags, public cache policy, error envelope, and public rate limits. No API key
is required. Browser GETs support anonymous CORS, including ETag preflights;
this exception does not extend to account or mutation endpoints.
Full schemas and synthetic examples are in `/api/v1/openapi.json`; the
interactive reference is `/developers/api#transcripts`.

Pagination defaults to 50 items, with a maximum of 100. Copy
`meta.next_cursor` to the next request's `cursor`, keeping query, filters,
transcript ID, and language unchanged. Its absence means the end. Cursors are
opaque continuation hints, not authorization tokens. Transcript cursors reject
changed revisions; restart from the first page after reprocessing. Search
ordering is deterministic while the index is unchanged, not a frozen snapshot;
restart searches after a corpus update. Offsets are capped at 100000; narrow
very broad searches. Database work is bounded by a five-second request context.

```sh
curl 'http://localhost:8894/api/v1/transcripts/search?q=BIP32&limit=2'
# Follow data.matches[0].transcript.transcript_url, then meta.next_cursor.
```

Verified public videos from the Bitcoin++ channel can also be indexed without
creating proposals or talk records. Their search results link directly to the
matching moment on YouTube. Imports require the channel ID, public visibility,
and a matching video ID/URL. Website-linked recordings retain the website's
publication and scheduling controls.

## Vocabulary and corrections

`tools/transcripts/glossary.json` is the versioned terminology database. Entries
retain their public source URLs and kinds (Optech topic, speaker, organization).
Optech aliases are vocabulary, not automatic substitutions: historical names
can be intentional. Add safe spelling/capitalization rules to
`tools/transcripts/corrections.json`, then rebuild the glossary with `seed`.
Ambiguous homophones require listening; this pipeline does not rewrite speech
or label machine output as human-reviewed.

Automatic replacements are word-boundary-aware, idempotent, and optionally
restricted by the talk's title/description. Every change records its original
text, replacement, rule, and source time. Originals are retained separately.

## Backfill and resume

From the repository root, choose a durable directory outside the Git checkout:

```sh
python3 tools/transcripts/archive.py seed --output /path/to/transcript-archive
python3 tools/transcripts/archive.py acquire --output /path/to/transcript-archive
python3 tools/transcripts/archive.py boundaries --output /path/to/transcript-archive
python3 tools/transcripts/archive.py seed-channel --output /path/to/transcript-archive
python3 tools/transcripts/archive.py acquire-channel --output /path/to/transcript-archive
python3 tools/transcripts/archive.py existing --output /path/to/transcript-archive \
  --roots /path/to/existing/captions
python3 tools/transcripts/archive.py reprocess --output /path/to/transcript-archive
go run ./cmd/import-transcripts -file /path/to/transcript-archive/import.jsonl
python3 tools/transcripts/archive.py audit --output /path/to/transcript-archive
```

`seed` reads the public published-recording catalog, agendas, and Optech topics.
`seed-channel` reconciles additional public conference recordings against the
channel feeds and conference playlists. `--scope advent` also includes Advent;
`--scope all` includes every remaining public channel video. Existing public
inventory snapshots can be reused with `--inventory-dir`. Channel metadata is
verified again when captions are acquired.
Full-event livestreams are excluded by default to avoid duplicating individual
talks and verified chapter links. Add `--include-full-streams` to index them too;
their already acquired source files remain in the archive either way.
The initial scope is conference recordings. Advent/Insider inclusion and
full-event stream inclusion are explicit choices rather than inferred from
every item on the channel.
`acquire` uses the installed `yt-dlp` to retrieve original English captions;
translated subtitle variants are excluded. It never uploads, edits, or schedules
videos. Completed downloads are cached; re-running retries missing recordings.
Default concurrency is two; reduce `--workers` to one when rate-limited.

Each published recording gets its own folder with the downloaded original VTT,
a download log, corrected timed JSON, and corrected passage-level SRT. JSON
retains the original text and both source/glossary SHA-256 hashes. The corrected
SRT contains search passages, rather than two-line display subtitle cards.
`coverage.json` distinguishes successful downloads from missing/failed captions.
Inspect errors and retry before treating the backlog as complete. Captions that
do not exist need a separate audio transcription pass; a failed download is not
proof that a video has no captions.

`boundaries` verifies timestamped talk links against the video's published
chapters. `reprocess` applies current corrections and crops those talks to their
verified chapter ranges, preserving absolute video timestamps. Conflicting
recording URLs and unverified ranges are excluded from the import. Reprocessing
does not download media or modify human-reviewed documents.
Published chapters may include intermissions. Optional `boundary-overrides.json`
entries retain tighter reviewed ranges, the expected source video ID, and a hash
of their supporting cut notes or transcript evidence. Overrides must stay within
the published chapter and are rejected if the evidence changes.

For caption gaps, the official channel-authorized API is also supported:

```sh
go run ./cmd/download-transcripts -archive /path/to/transcript-archive
```

It uses the website's existing YouTube OAuth configuration and encrypted token
store. It never updates videos, and the local token cache is temporary. This
requires configured owner OAuth credentials; it cannot be used anonymously.

For videos with no usable captions, run the optional local audio fallback in an
environment with `mlx-whisper`, `ffmpeg`, and `yt-dlp` installed:

```sh
python tools/transcripts/transcribe_missing.py --output /path/to/transcript-archive \
  --model /path/to/cached/whisper-model --include-download-failures
```

Add `--channel` for gaps in the additional channel-video catalog.

The fallback caches the full original audio once per video, cuts verified
chapters locally, and retains raw recognition results and terminology hints.
This avoids inaccurate or stalled remote seeking. No paid transcription API is
required. Long event streams can take substantial processing time.

`existing` makes immutable source copies and corrected derivatives for readable
SRT files. It does not replace existing source files. These copies have an
unmapped clock and are excluded from website imports until someone verifies
which exact published video they match. Full-stream timestamps must never be
silently reused for a separately edited recording.

`export` includes only the current catalog's exact video URLs with mapped
published-video timestamps. `import-transcripts` defaults to validation only.
After reviewing validation and selecting the intended database, apply:

```sh
DATABASE_URL=… go run ./cmd/import-transcripts \
  -file /path/to/transcript-archive/import.jsonl -apply
```

Run normal database migrations first, including `190_recording_transcripts.sql`.
The importer does not run migrations or
change publication settings. Each recording is replaced in one transaction;
re-running cannot duplicate its passages. It verifies that the database's video
URL still matches the downloaded captions. Reviewed transcripts are protected
unless `-replace-reviewed` is explicitly supplied. Keep the original archive
and correction logs as the durable provenance record.

## Review and publication

Machine output is labeled `machine_corrected`. Review technical terms, speaker
names, negations, numbers, and selected timestamp links against the audio before
marking an exported document `reviewed`. A glossary improves terminology; it
does not establish transcript accuracy or speaker attribution.
`review-queue.json` collects ambiguous recognitions (for example, “bibs” versus
“BIPs”) with their timestamps and candidate corrections. These flags do not
automatically change the speech.
`audit.json` reports selected/indexed entries, unique source videos, timed
passages, corrections, remaining gaps, and verification of original source
hashes. Each glossary revision is retained by SHA-256 in the archive.

Public reads recheck conference publication, talk archival state, recording
schedule, and exact video identity. A transcript import cannot make an
unpublished recording searchable. Both transcript endpoints apply these checks
on every read. Missing and nonpublic transcripts return the same 404 response.

## Checks

```sh
python3 -m unittest discover -s tools/transcripts -v
go test ./internal/transcripts ./internal/handlers ./external/getters ./cmd/import-transcripts
BTCPP_POSTGRES_SMOKE=1 DATABASE_URL=… go test ./external/getters -run TestDatabaseSmokeTranscript -v
```

Use an isolated local database for smoke tests. They create and clean up their
own fixtures and verify search, timestamps, review protection, repeat imports,
and exclusion of draft, scheduled, archived, and replaced recordings.

## Discover talks and sections

Use `GET /api/v1/transcripts/talks?q=BIP32` for one result per recording or
`GET /api/v1/transcripts/sections?q=BIP32` for multiple useful ranges.
Both use the same filters and pagination as passage search. Cursors are endpoint-specific.
Each match includes transcript metadata, an optional generated overview (empty
string when unavailable), and a section. The section ID fingerprints transcript
identity, language, revision and inclusive ordinal range. Save these fields
with the video URL for future editing. Times are playback hints, not frame-accurate cuts.

* `chapter` is an inferred section with a generated title and summary.
* `passage` is a spoken hit or a cluster of nearby hits. Within a cluster
  separated by gaps of at most one minute, prefer the densest two minutes.
* `intro` is a recording-level match only, excluded from section search.

Discovery normalizes slash-separated titles and a small list of equivalent
Bitcoin terms. Talk scores combine title, primary topics, description and
summary/keywords with the best chapter or spoken window. Section search
requires evidence in a chapter or the transcript itself. Excerpts come from
corrected captions. Review generated descriptions and timestamps before reuse.
Only analysis matching the current revision, title and description is used.

## Offline analysis pilot

Apply migration 191. Configure psql through PGDATABASE, PGHOST, PGPORT and
PGUSER for an isolated database with public recordings. From the repository root run

    python3 tools/transcripts/analyze.py

This writes a content-addressed Responses Batch JSONL file to ignored
`artifacts/analysis/`. No network requests are made except to PostgreSQL.
The default is a fixed 20-talk pilot with gpt-6-luna. Use
`--model gpt-6.2-sol` to compare. The hash covers the public inputs, transcript
revision, model, prompt, output schema and generation parameters. Re-running
skips current imports. Preparing the same file twice does not check for pending
remote jobs. Never submit a file twice.

Verify available credits for the intended API organization and the combined
$2 pilot cap before uploading. Submit the file as a Batch input for
`/v1/responses` with a 24h completion window. Save results under artifacts.
Validate before importing, using the same model and scope flags throughout.

    python3 tools/transcripts/analyze.py --results artifacts/analysis/results.jsonl
    python3 tools/transcripts/analyze.py --results artifacts/analysis/results.jsonl --apply

For standard Responses results in the same JSONL envelope, pass
`--standard` with `--results` to skip the Batch discount in the estimate.
Check the Batch error file separately. The usage estimate covers completed
responses in the supplied file only. Check the provider bill before retrying.
Review section boundaries against playback, especially nonce reuse in House
of Cards around 9m08s, the BIP32 explanation in Lifeboat around 23m09s and
the BIP324 negative control. Compare top-five results for the same queries
before and after import. Only expand to `--all` after review and verifying
the eligible public English dataset. Generated results, request files and
keys must stay outside version control. Search never calls a model.

Plain multiword searches give extra weight to adjacent spoken terms
within a segment. Separated matches remain eligible. Quoted searches,
OR and exclusions retain PostgreSQL web search semantics.

## Autocomplete

`GET /api/v1/transcripts/suggest?q=BIP3&conference=atx22` returns up to six
strings in `data.suggestions` from public titles, numbered terms and current
analysis topics and keywords. Send two or more characters. The language
defaults to English. No transcript body scan or external inference is needed.
