-- Search stays in Postgres; no search service or vector database is needed.
CREATE TABLE recording_transcripts (
  id text NOT NULL,
  recording_id uuid REFERENCES recordings(id) ON DELETE CASCADE,
  channel_id text NOT NULL DEFAULT '',
  title text NOT NULL DEFAULT '',
  event_name text NOT NULL DEFAULT '',
  event_tag text NOT NULL DEFAULT '',
  language text NOT NULL CHECK (language ~ '^[a-z]{2,3}(-[A-Za-z0-9]+)*$'),
  video_url text NOT NULL,
  source text NOT NULL,
  source_sha256 text NOT NULL CHECK (source_sha256 ~ '^[0-9a-f]{64}$'),
  glossary_sha256 text NOT NULL CHECK (glossary_sha256 ~ '^[0-9a-f]{64}$'),
  content_sha256 text NOT NULL CHECK (content_sha256 ~ '^[0-9a-f]{64}$'),
  status text NOT NULL CHECK (status IN ('machine_corrected', 'reviewed')),
  corrections jsonb NOT NULL DEFAULT '[]',
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (id, language),
  UNIQUE (recording_id, language),
  CHECK (recording_id IS NOT NULL OR channel_id='UCKGgp4Wk-OpTqH-2SQzR5_Q')
);

CREATE TABLE recording_transcript_segments (
  transcript_id text NOT NULL,
  language text NOT NULL,
  ordinal integer NOT NULL CHECK (ordinal >= 0),
  start_ms integer NOT NULL CHECK (start_ms >= 0),
  end_ms integer NOT NULL CHECK (end_ms > start_ms),
  original_text text NOT NULL,
  text text NOT NULL CHECK (length(text) BETWEEN 1 AND 10000),
  metadata text NOT NULL DEFAULT '' CHECK (length(metadata) <= 10000),
  search_document tsvector GENERATED ALWAYS AS (
    setweight(to_tsvector('english', metadata), 'A') || setweight(to_tsvector('english', text), 'B')
  ) STORED,
  PRIMARY KEY (transcript_id, language, ordinal),
  FOREIGN KEY (transcript_id, language) REFERENCES recording_transcripts(id, language) ON DELETE CASCADE
);

CREATE INDEX recording_transcript_segments_search_idx ON recording_transcript_segments USING gin(search_document);
