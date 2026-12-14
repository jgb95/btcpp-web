-- Shared public inputs for offline analysis and discovery. Only current published
-- recording links and verified standalone channel imports are eligible.
CREATE VIEW public_transcript_inputs AS
SELECT t.id,t.language,t.content_sha256 AS revision,
 coalesce(nullif(r.talk_name,''),p.title,t.title) AS title,
 coalesce(p.description,'') AS description
FROM recording_transcripts t
LEFT JOIN recordings r ON r.id=t.recording_id
LEFT JOIN conf_talks ct ON ct.id=r.conf_talk_id
LEFT JOIN conferences c ON c.id=ct.conference_id
LEFT JOIN proposals p ON p.id=ct.proposal_id
WHERE (t.recording_id IS NULL AND t.channel_id='UCKGgp4Wk-OpTqH-2SQzR5_Q')
 OR (c.publication_status='published' AND ct.archived_at IS NULL
 AND (r.publish_at IS NULL OR r.publish_at<=now())
 AND r.youtube_url<>'' AND r.youtube_url=t.video_url);

CREATE TABLE recording_transcript_analysis (
 transcript_id text NOT NULL,
 language text NOT NULL,
 revision text NOT NULL,
 input_hash text NOT NULL CHECK(length(input_hash)=64),
 model text NOT NULL,
 prompt_version text NOT NULL,
 input_title text NOT NULL,
 input_description text NOT NULL,
 analysis jsonb NOT NULL CHECK(jsonb_typeof(analysis->'sections')='array'),
 PRIMARY KEY(transcript_id,language),
 FOREIGN KEY(transcript_id,language) REFERENCES recording_transcripts(id,language) ON DELETE CASCADE
);
