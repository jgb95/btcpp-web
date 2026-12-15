-- Normalize only for retrieval. Keep the displayed text, timestamps and
-- revision unchanged, including when rebuilding an existing archive.
CREATE FUNCTION transcript_terms(value text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
 SELECT regexp_replace(
   regexp_replace(value, '\m(BIP|BOLT)[ -]+([0-9]{1,4})\M', '\1\2', 'gi'),
   '\m((lib)[ -]?)?sec[ -]?p[ -]?256[ -]?k[ -]?1\M',
   '\2secp256k1', 'gi')
$$;

-- Rebuild only the derived column and its index. B is the existing spoken
-- text weight, also understood by older discovery clients during rollout.
ALTER TABLE recording_transcript_segments DROP COLUMN search_document;
ALTER TABLE recording_transcript_segments ADD COLUMN search_document tsvector
 GENERATED ALWAYS AS (setweight(to_tsvector('english', transcript_terms(text)), 'B')) STORED;
CREATE INDEX recording_transcript_segments_search_idx ON recording_transcript_segments USING gin(search_document);
