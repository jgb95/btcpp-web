-- Metadata contributes to talk discovery only. Count spoken hits for concentration.
WITH docs AS MATERIALIZED (
 SELECT d.id,a.analysis,
    (tsvector_to_array(to_tsvector('english',d.title)) &&
     tsvector_to_array(to_tsvector('english',$7))) AS title_overlap,
    (to_tsvector('english',translate(transcript_terms(d.title),'/',' ')) @@ q OR to_tsvector('english',d.title) @@ q) AS title_hit,
    (to_tsvector('english',d.description) @@ q OR EXISTS (
      SELECT FROM recording_transcript_segments m WHERE m.transcript_id=d.id AND m.language=d.language
      AND m.ordinal=0 AND to_tsvector('english',transcript_terms(m.metadata)) @@ q
    )) AS description_hit,
    coalesce(to_tsvector('english',transcript_terms(a.analysis->>'topics')) @@ q,false) AS topic_hit,
    coalesce(to_tsvector('english',concat(a.analysis->>'summary',' ',a.analysis->>'keywords')) @@ q,false) AS detail_hit
 FROM public_transcript_inputs d
 JOIN recording_transcripts t ON t.id=d.id AND t.language=d.language
 LEFT JOIN recordings r ON r.id=t.recording_id
 LEFT JOIN conf_talks ct ON ct.id=r.conf_talk_id
 LEFT JOIN conferences c ON c.id=ct.conference_id
 LEFT JOIN recording_transcript_analysis a ON a.transcript_id=d.id AND a.language=d.language
   AND a.revision=d.revision AND a.input_title=d.title AND a.input_description=d.description
 CROSS JOIN websearch_to_tsquery('english',transcript_terms($1)) q
 WHERE d.language=$3 AND ($2='' OR coalesce(c.tag,t.event_tag)=$2)
), spoken AS MATERIALIZED (
 SELECT s.transcript_id id,s.ordinal,s.start_ms,
   -- Prefer adjacent spoken words over a loose match within a segment.
   -- Never reinterpret web-search operators or single-term aliases.
   ($7 ~ '^[[:alnum:]]+( [[:alnum:]]+)+$' AND $7 !~* '\mor\M'
    AND s.search_document @@ phraseto_tsquery('english',transcript_terms($7))) AS phrase,
   lag(s.start_ms) OVER (PARTITION BY s.transcript_id ORDER BY s.ordinal) AS previous
 FROM recording_transcript_segments s
 WHERE s.language=$3 AND s.search_document @@ websearch_to_tsquery('english',transcript_terms($1))
), windows AS (
 SELECT id,ordinal,phrase,
   sum((previous IS NULL OR start_ms-previous>60000)::int) OVER (PARTITION BY id ORDER BY ordinal) AS cluster,
   count(*) OVER focus AS hits,max(ordinal) OVER focus AS last
 FROM spoken JOIN docs USING(id)
 WINDOW focus AS (PARTITION BY id ORDER BY start_ms RANGE BETWEEN CURRENT ROW AND 120000 FOLLOWING)
), spoken_by_talk AS (
 -- Collect once so each chapter only checks hits from its own recording.
 SELECT id,array_agg(ordinal) AS ordinals,array_agg(ordinal) FILTER (WHERE phrase) AS phrases FROM spoken GROUP BY id
), chapters AS (
 SELECT d.id,x.first_ordinal AS first,x.last_ordinal AS last,x.title,x.summary,
   4*(to_tsvector('english',fields.title) @@ original)::int
   + 2*(to_tsvector('english',fields.topics) @@ original)::int
   -- A repeated identifier in closing questions should not outweigh an
   -- equally relevant opening explanation in a dedicated recording.
   + evidence.spoken::int AS hits,'chapter' AS kind
 FROM docs d LEFT JOIN spoken_by_talk h ON h.id=d.id
 CROSS JOIN LATERAL jsonb_to_recordset(d.analysis->'sections')
 AS x(first_ordinal int,last_ordinal int,title text,summary text,topics jsonb)
 CROSS JOIN websearch_to_tsquery('english',transcript_terms($7)) original
 CROSS JOIN LATERAL (SELECT
   transcript_terms(x.title) AS title,
   transcript_terms(x.topics::text) AS topics) fields
 CROSS JOIN LATERAL (SELECT coalesce(
    int4range(x.first_ordinal,x.last_ordinal,'[]') @> ANY(h.ordinals),false
 )) AS evidence(spoken)
 WHERE ((d.title_hit OR d.topic_hit) AND evidence.spoken)
    OR to_tsvector('english',concat_ws(' ',fields.title,x.summary,fields.topics)) @@ websearch_to_tsquery('english',transcript_terms($1))
), peaks AS (
 SELECT DISTINCT ON(id,cluster) id,ordinal AS first,last,'' AS title,'' AS summary,hits,'passage' AS kind
 FROM windows ORDER BY id,cluster,phrase DESC,hits DESC,ordinal
), candidates AS (
 SELECT * FROM chapters
 UNION ALL
 SELECT * FROM peaks p WHERE NOT EXISTS
 (SELECT FROM chapters ch WHERE ch.id=p.id AND ch.first<=p.last AND ch.last>=p.first)
 UNION ALL
 SELECT id,0,0,'','',0,'intro' FROM docs
 WHERE $6 AND (title_hit OR description_hit OR topic_hit OR detail_hit)
), scored AS (
 SELECT k.*,d.analysis->>'summary' AS overview,
   (CASE WHEN $6 THEN 12*title_hit::int+10*topic_hit::int+4*description_hit::int+2*detail_hit::int ELSE 0 END
    + CASE kind WHEN 'chapter' THEN 5+hits WHEN 'passage' THEN least(hits,6)+1 ELSE 0 END
    + CASE WHEN int4range(k.first,k.last,'[]') @> ANY(h.phrases) THEN
        -- A phrase heard in a talk on the subject outweighs a passing
        -- reference in a chapter summary, even with a broader title.
        5 + 5*title_overlap::int ELSE 0 END
    + CASE WHEN NOT $6 AND title_hit THEN 4 ELSE 0 END) AS score
 FROM candidates k JOIN docs d USING(id) LEFT JOIN spoken_by_talk h USING(id)
), ranked AS (
 SELECT *,row_number() OVER(PARTITION BY id ORDER BY score DESC,first,kind) AS num FROM scored
), page AS MATERIALIZED (
 SELECT * FROM ranked WHERE NOT $6 OR num=1 ORDER BY score DESC,id,first,kind LIMIT $4 OFFSET $5
)
SELECT /* public columns */,k.first,k.last,b.start_ms,e.end_ms,k.kind,k.title,k.summary,coalesce(k.overview,''),left(b.text,320)
FROM page k JOIN recording_transcripts t ON t.id=k.id AND t.language=$3
JOIN recording_transcript_segments b ON b.transcript_id=k.id AND b.language=$3 AND b.ordinal=k.first
JOIN recording_transcript_segments e ON e.transcript_id=k.id AND e.language=$3 AND e.ordinal=k.last
/* tables */
ORDER BY k.score DESC,k.id,k.first,k.kind
