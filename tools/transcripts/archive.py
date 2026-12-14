#!/usr/bin/env python3
"""Resumable, local-first transcript acquisition. No writes to YouTube or Spaces.

Uses the standard library plus the existing yt-dlp/rclone executables. Originals
are immutable; derived JSON includes source hashes, edits, and a glossary hash.
"""
import argparse
import concurrent.futures
import hashlib
import html
from html.parser import HTMLParser
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time
import urllib.parse
import urllib.request
import unicodedata

HERE = Path(__file__).resolve().parent
PIPELINE_VERSION = 3
CHANNEL_ID = 'UCKGgp4Wk-OpTqH-2SQzR5_Q'


def catalog(args):
    rows = json.loads((args.output / 'recordings.json').read_text())
    extra = args.output / 'channel-recordings.json'
    if extra.exists():
        rows.extend(json.loads(extra.read_text()))
    return rows


def document_key(doc):
    return doc.get('recording_id') or 'youtube:' + doc['video_id']


def full_event_stream(title, duration=0):
    explicit = bool(re.search(r'\blivestream\b|^live\s*\||(?:main|poolin.?|workshop|talks?)\s*stage|bitcoin\+\+.*edition:\s*day\b|^bitcoin\+\+\s+atx\s+script\s+edition$', title, re.I))
    generic_long_event = duration > 7200 and bool(re.search(r'^(?:bitcoin|btc)\s*\+\+.*\bedition\s*(?:$|\(|,\s*(?:day|talks?\s+stage))', title, re.I))
    return explicit or generic_long_event


def seed_channel(args):
    """Reconcile public channel feeds and conference playlists without inventing talks."""
    def flat(url):
        proc = subprocess.run(['yt-dlp', '--ignore-config', '--flat-playlist', '--skip-download', '--no-warnings', '--dump-single-json', url], capture_output=True, text=True, timeout=120)
        if proc.returncode:
            raise RuntimeError('channel inventory failed: ' + url)
        return json.loads(proc.stdout)
    if args.inventory_dir:
        feeds = [json.loads((args.inventory_dir / ('youtube-channel-' + kind + '.json')).read_text()) for kind in ('videos', 'streams')]
        playlists = [json.loads(path.read_text()) for path in sorted((args.inventory_dir / 'youtube-playlist-inventories').glob('*.json'))]
    else:
        feeds = [flat('https://www.youtube.com/@btcplusplus/' + kind) for kind in ('videos', 'streams')]
        playlist_feed = flat('https://www.youtube.com/@btcplusplus/playlists')
        playlists = []
        for item in playlist_feed['entries']:
            title = item['title']
            if any(word in title.casefold() for word in ('insider', 'advent', 'virtual hackathon', 'lisa neigut')):
                continue
            url = item.get('url') or 'https://www.youtube.com/playlist?list=' + item['id']
            playlists.append({'source_title': title, 'source_url': url, 'playlist': flat(url)})
    existing = json.loads((args.output / 'recordings.json').read_text())
    conferences_path = args.output / 'conferences.json'
    conferences = json.loads(conferences_path.read_text()) if conferences_path.exists() else []
    def normalize(value):
        return ''.join(c for c in unicodedata.normalize('NFKD', value.casefold()) if not unicodedata.combining(c))
    mapped = {}
    for rec in existing:
        video, _ = video_reference(rec['youtube_url'])
        mapped.setdefault(video, set()).add(rec['conference_tag'])
    playlist_membership = {}
    for playlist in playlists:
        entries = playlist.get('playlist', {}).get('entries', [])
        known_tags = {tag for item in entries for tag in mapped.get(item['id'], set())}
        tag = next(iter(known_tags)) if len(known_tags) == 1 else ''
        for item in entries:
            playlist_membership.setdefault(item['id'], []).append({'title': playlist['source_title'], 'url': playlist['source_url'], 'conference_tag': tag})
    rows = {}
    for feed in feeds:
        if feed.get('channel_id') != CHANNEL_ID:
            raise ValueError('unexpected source channel')
        for item in feed['entries']:
            video = item['id']
            if video in mapped or video in rows:
                continue
            membership = playlist_membership.get(video, [])
            title = item['title']
            duration = item.get('duration') or 0
            info_path = args.output / 'published' / ('youtube:' + video) / 'source.info.json'
            if info_path.exists():
                duration = json.loads(info_path.read_text()).get('duration') or duration
            if not args.include_full_streams and full_event_stream(title, duration):
                continue
            advent = 'advent' in title.casefold()
            conference_title = bool(re.search(r'(?:bitcoin|btc)\s*\+\+.*(?:edition|202\d|conference)', title, re.I)) and not advent and 'insider' not in title.casefold()
            if args.scope == 'conference' and not membership and not conference_title:
                continue
            if args.scope == 'advent' and not membership and not conference_title and not advent:
                continue
            tags = {m['conference_tag'] for m in membership if m['conference_tag']}
            if not tags:
                for conf in conferences:
                    city = normalize(conf.get('location', '').split(',')[0].strip())
                    year = (conf.get('starts_at') or '')[:4]
                    if city and city in normalize(title) and year and year in title:
                        tags.add(conf['tag'])
            tag = next(iter(tags)) if len(tags) == 1 else ('advent' if advent else '')
            rows[video] = {'id': 'youtube:' + video, 'title': title, 'youtube_url': 'https://www.youtube.com/watch?v=' + video, 'channel_id': CHANNEL_ID, 'conference_tag': tag, 'event_name': membership[0]['title'] if membership else ('bitcoin++ Advent' if advent else 'bitcoin++ recordings'), 'source_playlists': membership}
    write_json(args.output / 'channel-recordings.json', list(rows.values()))
    print(json.dumps({'additional_channel_recordings': len(rows), 'scope': args.scope}), flush=True)


def video_reference(url):
    parsed = urllib.parse.urlparse(url)
    query = urllib.parse.parse_qs(parsed.query)
    video = query.get('v', [parsed.path.rstrip('/').split('/')[-1]])[0]
    raw = query.get('t', query.get('start', ['0']))[0]
    if raw.isdigit():
        start = int(raw)
    else:
        parts = re.fullmatch(r'(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?', raw)
        if not parts:
            raise ValueError('invalid video start timestamp')
        start = sum(int(v or 0) * scale for v, scale in zip(parts.groups(), [3600, 60, 1]))
    return video, start


def boundaries(args):
    recordings = json.loads((args.output / 'recordings.json').read_text())
    groups = {}
    for recording in recordings:
        video, start = video_reference(recording['youtube_url'])
        groups.setdefault(video, []).append((recording, start))
    mappings = {}
    for video, group in groups.items():
        starts = [start for _, start in group]
        if len(starts) != len(set(starts)):
            metadata_path = args.output / 'video-metadata' / (video + '.json')
            if not metadata_path.exists():
                proc = subprocess.run(['yt-dlp', '--ignore-config', '--no-warnings', '--skip-download', '--no-playlist', '--dump-single-json', 'https://www.youtube.com/watch?v=' + video], capture_output=True, text=True, timeout=120)
                if proc.returncode == 0:
                    data = json.loads(proc.stdout)
                    write_json(metadata_path, {k: data.get(k) for k in ['id', 'title', 'duration', 'chapters']})
            source_title = json.loads(metadata_path.read_text()).get('title', '') if metadata_path.exists() else ''
            normalize = lambda value: re.sub(r'\W+', '', value).casefold()
            matching = [r['id'] for r, _ in group if normalize(r['title']) in normalize(source_title)]
            for recording, _ in group:
                status = 'ambiguous_recording_mapping'
                if len(matching) == 1:
                    status = 'verified_video_title' if recording['id'] == matching[0] else 'recording_url_mismatch'
                mappings[recording['id']] = {'status': status, 'video_id': video, 'source_title': source_title}
            continue
        if not any(starts):
            continue
        path = args.output / 'video-metadata' / (video + '.json')
        if not path.exists():
            proc = subprocess.run(['yt-dlp', '--ignore-config', '--no-warnings', '--skip-download', '--no-playlist', '--dump-single-json', 'https://www.youtube.com/watch?v=' + video], capture_output=True, text=True, timeout=120)
            if proc.returncode:
                for recording, _ in group:
                    mappings[recording['id']] = {'status': 'chapter_metadata_unavailable', 'video_id': video}
                continue
            data = json.loads(proc.stdout)
            write_json(path, {k: data.get(k) for k in ['id', 'title', 'duration', 'chapters']})
        data = json.loads(path.read_text())
        for recording, start in group:
            chapter = next((c for c in data.get('chapters') or [] if abs(c['start_time'] - start) <= 3), None)
            if chapter is None:
                normalized_title = re.sub(r'\W+', '', recording['title']).casefold()
                chapter = next((c for c in data.get('chapters') or [] if c['start_time'] <= start < c['end_time'] and re.sub(r'\W+', '', c.get('title', '')).casefold() == normalized_title), None)
            if chapter:
                mappings[recording['id']] = {'status': 'verified_chapter', 'video_id': video, 'range_start_ms': round(start * 1000), 'range_end_ms': round(chapter['end_time'] * 1000), 'chapter_title': chapter.get('title', '')}
            else:
                mappings[recording['id']] = {'status': 'chapter_boundary_review', 'video_id': video, 'start_seconds': start}
        print(json.dumps({'video': video, 'chapters': len(data.get('chapters') or [])}), flush=True)
    overrides_path = args.output / 'boundary-overrides.json'
    if overrides_path.exists():
        for rid, override in json.loads(overrides_path.read_text()).items():
            mapping = mappings.get(rid, {})
            if mapping.get('status') != 'verified_chapter' or mapping.get('video_id') != override['expected_video_id']:
                raise ValueError('boundary override no longer matches published chapter: ' + rid)
            begin, end = override['range_start_ms'], override['range_end_ms']
            if not mapping['range_start_ms'] <= begin < end <= mapping['range_end_ms']:
                raise ValueError('boundary override extends beyond published chapter: ' + rid)
            evidence = Path(override['evidence_path'])
            if not evidence.is_file() or file_digest(evidence) != override['evidence_sha256']:
                raise ValueError('boundary override evidence changed: ' + rid)
            mapping.update(published_range_start_ms=mapping['range_start_ms'], published_range_end_ms=mapping['range_end_ms'], range_start_ms=begin, range_end_ms=end, boundary_evidence=override)
    write_json(args.output / 'boundaries.json', mappings)


def write_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile('w', dir=path.parent, prefix=path.name + '.', suffix='.tmp', delete=False) as output:
        output.write(json.dumps(value, ensure_ascii=False, indent=2) + '\n')
        temporary = Path(output.name)
    temporary.replace(path)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def file_digest(path):
    result = hashlib.sha256()
    with path.open('rb') as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b''):
            result.update(chunk)
    return result.hexdigest()


def fetch_json(url):
    request = urllib.request.Request(url, headers={'User-Agent': 'bitcoinplusplus-transcripts/1.0'})
    with urllib.request.urlopen(request, timeout=60) as response:
        return json.load(response)


def collection(base, endpoint):
    rows, cursor = [], None
    while True:
        query = {'limit': 100}
        if cursor:
            query['cursor'] = cursor
        result = fetch_json(base + '/' + endpoint + '?' + urllib.parse.urlencode(query))
        rows.extend(result['data'])
        cursor = result.get('meta', {}).get('next_cursor')
        if not cursor:
            return rows


class Topics(HTMLParser):
    def __init__(self):
        super().__init__()
        self.href, self.parts, self.terms = None, [], []

    def handle_starttag(self, tag, attrs):
        if tag == 'a':
            href = dict(attrs).get('href', '')
            if re.search(r'/en/topics/[^/]+/', href):
                self.href, self.parts = urllib.parse.urljoin('https://bitcoinops.org', href), []

    def handle_data(self, data):
        if self.href:
            self.parts.append(data)

    def handle_endtag(self, tag):
        if tag == 'a' and self.href:
            name = ''.join(self.parts).strip()
            if name:
                self.terms.append({'term': name, 'source': self.href, 'kind': 'topic'})
            self.href = None


def seed(args):
    root = args.output
    recordings = collection(args.api, 'recordings')
    conferences = collection(args.api, 'conferences')
    talks = {}
    for conf in conferences:
        tag = conf['tag']
        agenda = fetch_json(args.api + '/conferences/' + urllib.parse.quote(tag, safe='') + '/agenda')
        for talk in agenda['data']['talks']:
            talks[talk['id']] = dict(talk, conference_tag=tag)
    write_json(root / 'recordings.json', recordings)
    write_json(root / 'conferences.json', conferences)
    write_json(root / 'talks.json', talks)
    request = urllib.request.Request('https://bitcoinops.org/en/topics/', headers={'User-Agent': 'bitcoinplusplus-transcripts/1.0'})
    with urllib.request.urlopen(request, timeout=60) as response:
        source = response.read()
    (root / 'sources').mkdir(parents=True, exist_ok=True)
    (root / 'sources/optech-topics.html').write_bytes(source)
    parser = Topics()
    parser.feed(source.decode())
    terms = parser.terms
    for talk in talks.values():
        for speaker in talk.get('speakers', []):
            if speaker.get('name'):
                terms.append({'term': speaker['name'], 'source': args.api + '/conferences/' + talk['conference_tag'] + '/agenda', 'kind': 'speaker'})
            company = speaker.get('company', '').strip()
            if company:
                terms.append({'term': company, 'source': args.api + '/conferences/' + talk['conference_tag'] + '/agenda', 'kind': 'organization'})
    # Keep topic aliases as independent vocabulary: an alias is not necessarily a
    # safe replacement (e.g. a protocol's historical name may be intentional).
    unique = {(t['term'].casefold(), t['source']): t for t in terms}
    write_json(args.glossary, {'version': 1, 'terms': sorted(unique.values(), key=lambda t: (t['term'].casefold(), t['source'])), 'corrections': json.loads((HERE / 'corrections.json').read_text())})
    print(json.dumps({'recordings': len(recordings), 'talks': len(talks), 'vocabulary_entries': len(unique)}), flush=True)


def timestamp(value):
    values = value.replace(',', '.').split(':')
    if len(values) not in (2, 3):
        raise ValueError('invalid timestamp: ' + value)
    seconds = 0.0
    for piece in values:
        seconds = seconds * 60 + float(piece)
    return round(seconds * 1000)


def parse_captions(source):
    """Accept SRT and VTT; de-duplicate YouTube's rolling word captions."""
    cues = []
    previous = []
    previous_end = -1000
    rolling = source.lstrip().startswith('WEBVTT') and bool(re.search(r'<\d\d:\d\d:', source))
    for block in re.split(r'\n\s*\n', source.replace('\r\n', '\n')):
        lines = block.splitlines()
        timing = next((i for i, line in enumerate(lines) if '-->' in line), None)
        if timing is None:
            continue
        start, end = lines[timing].split('-->', 1)
        start, end = timestamp(start.strip()), timestamp(end.strip().split()[0])
        raw = ' '.join(lines[timing + 1:])
        text = html.unescape(re.sub(r'<[^>]*>', '', raw)).strip()
        words = text.split()
        # Only rolling VTT is de-duplicated, never repeated speech in SRT.
        if rolling:
            if start - previous_end > 50:
                previous = []
            overlap = 0
            for count in range(min(len(previous), len(words)), 0, -1):
                if previous[-count:] == words[:count]:
                    overlap = count
                    break
            previous = words
            previous_end = end
            words = words[overlap:]
        text = ' '.join(words)
        if text and end > start >= 0:
            cues.append({'start_ms': start, 'end_ms': end, 'text': text})
    return sorted(cues, key=lambda c: (c['start_ms'], c['end_ms']))


def group_cues(cues):
    """Small searchable passages, preserving their source-video clock."""
    groups = []
    for cue in cues:
        if groups and cue['end_ms'] - groups[-1]['start_ms'] <= 20000 and cue['start_ms'] - groups[-1]['end_ms'] < 3000:
            groups[-1]['text'] += ' ' + cue['text']
            groups[-1]['end_ms'] = max(groups[-1]['end_ms'], cue['end_ms'])
        else:
            groups.append(dict(cue))
    return groups


def correct(cues, glossary, context=''):
    edits = []
    result = []
    for cue in group_cues(cues):
        cue = dict(cue)
        original = cue['text']
        for rule in glossary['corrections']:
            if rule.get('context') and not re.search(rule['context'], context, re.I):
                continue
            def replace(match):
                replacement = rule['to']
                if match.group() != replacement:
                    edits.append({'start_ms': cue['start_ms'], 'from': match.group(), 'to': replacement, 'rule': rule['id']})
                return replacement
            cue['text'] = re.sub(rule['pattern'], replace, cue['text'], flags=re.I)
        cue['original_text'] = original
        result.append(cue)
    return result, edits


def derived(source, destination, glossary_bytes, metadata, context='', archive_root=None):
    raw = source.read_bytes()
    if archive_root is not None:
        snapshot = archive_root / 'glossaries' / (digest(glossary_bytes) + '.json')
        if not snapshot.exists():
            snapshot.parent.mkdir(parents=True, exist_ok=True)
            snapshot.write_bytes(glossary_bytes)
    cues = parse_captions(raw.decode('utf-8-sig'))
    if metadata.get('range_start_ms') is not None:
        begin, end = metadata['range_start_ms'], metadata['range_end_ms']
        cues = [dict(c, start_ms=max(begin, c['start_ms']), end_ms=min(end, c['end_ms'])) for c in cues if c['end_ms'] > begin and c['start_ms'] < end]
    if not cues:
        raise ValueError('no timed caption text: ' + str(source))
    corrected, edits = correct(cues, json.loads(glossary_bytes), context)
    flags = []
    review_rules = json.loads((HERE / 'review-rules.json').read_text())
    for cue in corrected:
        for rule in review_rules:
            if re.search(rule['pattern'], cue['text'], re.I):
                flags.append(dict(rule, start_ms=cue['start_ms'], end_ms=cue['end_ms'], text=cue['text']))
    doc = dict(metadata, pipeline_version=PIPELINE_VERSION, language='en', status='machine_corrected', source_sha256=digest(raw), glossary_sha256=digest(glossary_bytes), segments=corrected, corrections=edits, review_flags=flags)
    write_json(destination, doc)
    def srt_time(ms):
        seconds, millis = divmod(ms, 1000)
        minutes, seconds = divmod(seconds, 60)
        hours, minutes = divmod(minutes, 60)
        return f'{hours:02}:{minutes:02}:{seconds:02},{millis:03}'
    destination.with_suffix('.corrected.srt').write_text(''.join(
        f"{i + 1}\n{srt_time(s['start_ms'])} --> {srt_time(s['end_ms'])}\n{s['text']}\n\n"
        for i, s in enumerate(corrected)))
    return len(corrected), len(edits)


def acquire_one(recording, args, glossary_bytes, talks):
    rid = recording['id']
    folder = args.output / 'published' / rid
    folder.mkdir(parents=True, exist_ok=True)
    result = folder / 'transcript.json'
    if result.exists():
        old = json.loads(result.read_text())
        if old.get('status') == 'reviewed':
            if old.get('video_url') != recording.get('youtube_url'):
                return {'id': rid, 'status': 'reviewed_video_changed'}
            return {'id': rid, 'status': 'ready', 'cached': True, 'reviewed': True}
        if old.get('pipeline_version') == PIPELINE_VERSION and old.get('glossary_sha256') == digest(glossary_bytes) and old.get('video_url') == recording.get('youtube_url'):
            return {'id': rid, 'status': 'ready', 'cached': True}
    url = recording.get('youtube_url')
    if not url:
        return {'id': rid, 'status': 'missing_video'}
    parsed = urllib.parse.urlparse(url)
    if parsed.scheme != 'https' or parsed.hostname not in ('youtube.com', 'www.youtube.com', 'youtu.be'):
        return {'id': rid, 'status': 'invalid_video_url'}
    caption = next(iter(sorted(folder.glob('source.en*.vtt'))), None)
    if caption is None:
        command = ['yt-dlp', '--ignore-config', '--skip-download', '--no-playlist', '--no-warnings', '--write-subs', '--write-auto-subs', '--sub-langs', 'en-orig,en', '--sub-format', 'vtt', '--extractor-args', 'youtube:skip=translated_subs;player_client=default', '--retries', '2', '--socket-timeout', '20', '-o', str(folder / 'source.%(ext)s'), url]
        if recording.get('channel_id'):
            command.insert(1, '--write-info-json')
        try:
            proc = subprocess.run(command, capture_output=True, text=True, timeout=150)
            (folder / 'download.log').write_text(proc.stdout + proc.stderr)
        except subprocess.TimeoutExpired:
            return {'id': rid, 'status': 'download_timeout'}
        caption = next(iter(sorted(folder.glob('source.en-orig.vtt'))), None) or next(iter(sorted(folder.glob('source.en.vtt'))), None)
        if caption is None:
            log = folder / 'download.log'
            return {'id': rid, 'status': 'captions_unavailable', 'detail': log.read_text()[-600:] if log.exists() else ''}
    talk = talks.get(recording.get('talk_id', ''), {})
    context = recording.get('title', '') + ' ' + talk.get('description', '')
    metadata = {'recording_id': rid, 'talk_id': recording.get('talk_id', ''), 'video_url': url, 'title': recording.get('title', ''), 'conference_tag': recording.get('conference_tag', ''), 'speakers': [s['name'] for s in talk.get('speakers', [])], 'source': 'youtube_captions', 'source_path': str(caption), 'clock': 'published_video'}
    if recording.get('channel_id'):
        info_path = folder / 'source.info.json'
        if not info_path.exists():
            proc = subprocess.run(['yt-dlp', '--ignore-config', '--skip-download', '--no-playlist', '--no-warnings', '--dump-single-json', url], capture_output=True, text=True, timeout=120)
            if proc.returncode:
                return {'id': rid, 'status': 'channel_verification_missing'}
            info = json.loads(proc.stdout)
            write_json(info_path, {k: info.get(k) for k in ('id', 'channel_id', 'availability', 'title', 'duration')})
        info = json.loads(info_path.read_text())
        if info.get('channel_id') != CHANNEL_ID or info.get('availability') != 'public':
            return {'id': rid, 'status': 'not_verified_public_channel_video'}
        metadata.update(recording_id=None, video_id=info['id'], channel_id=CHANNEL_ID, visibility='public', event_name=recording.get('event_name', 'bitcoin++ recordings'))
    try:
        segments, edits = derived(caption, result, glossary_bytes, metadata, context, args.output)
        return {'id': rid, 'status': 'ready', 'segments': segments, 'edits': edits}
    except (ValueError, UnicodeError) as exc:
        return {'id': rid, 'status': 'invalid_captions', 'detail': str(exc)}


def acquire(args):
    channel = args.command == 'acquire-channel'
    recordings = json.loads((args.output / ('channel-recordings.json' if channel else 'recordings.json')).read_text())
    talks = json.loads((args.output / 'talks.json').read_text())
    glossary_bytes = args.glossary.read_bytes()
    if args.limit:
        recordings = recordings[:args.limit]
    outcomes = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=args.workers) as pool:
        tasks = [pool.submit(acquire_one, r, args, glossary_bytes, talks) for r in recordings]
        for task in concurrent.futures.as_completed(tasks):
            try:
                result = task.result()
            except Exception as exc:
                result = {'status': 'error', 'detail': type(exc).__name__ + ': ' + str(exc)}
            outcomes.append(result)
            write_json(args.output / ('channel-coverage.json' if channel else 'coverage.json'), outcomes)
            print(json.dumps(result), flush=True)
    export(args)


def existing(args):
    """Correct copies of readable existing captions, never the source files."""
    glossary_bytes = args.glossary.read_bytes()
    sources = []
    for root in args.roots:
        for pattern in ('*.subs.srt', 'transcript.srt'):
            sources.extend(root.rglob(pattern))
    edits = 0
    for source in sorted(set(sources)):
        key = digest(str(source.resolve()).encode())[:20]
        prior = args.output / 'existing' / key / 'original.srt'
        raw = source.read_bytes()
        if prior.exists() and prior.read_bytes() != raw:
            key = digest((str(source.resolve()) + ':' + digest(raw)).encode())[:20]
        folder = args.output / 'existing' / key
        folder.mkdir(parents=True, exist_ok=True)
        original = folder / 'original.srt'
        if not original.exists():
            original.write_bytes(raw)
        metadata = {'source': 'existing_caption', 'source_path': str(source.resolve()), 'clock': 'unmapped_source', 'recording_id': None}
        destination = folder / 'transcript.json'
        if destination.exists() and json.loads(destination.read_text()).get('status') == 'reviewed':
            continue
        _, count = derived(original, destination, glossary_bytes, metadata, source.stem, args.output)
        edits += count
    print(json.dumps({'existing_sources': len(set(sources)), 'edits': edits}), flush=True)


def export(args):
    # Only transcripts obtained against the exact published video enter search.
    # Unmapped render/livestream clocks are deliberately excluded.
    current = {r['id']: r for r in catalog(args)}
    mapping_path = args.output / 'boundaries.json'
    mappings = json.loads(mapping_path.read_text()) if mapping_path.exists() else {}
    paths = sorted((args.output / 'published').glob('*/transcript.json'))
    count = 0
    glossary_hash = digest(args.glossary.read_bytes())
    target = args.output / 'import.jsonl'
    with tempfile.NamedTemporaryFile('w', dir=target.parent, prefix='import.', suffix='.tmp', delete=False) as output:
        temporary = Path(output.name)
        for path in paths:
            doc = json.loads(path.read_text())
            if doc.get('status') != 'reviewed' and (doc.get('glossary_sha256') != glossary_hash or doc.get('pipeline_version') != PIPELINE_VERSION):
                continue
            rec = current.get(document_key(doc))
            mapping = mappings.get(document_key(doc), {})
            _, start = video_reference(doc['video_url'])
            mapped = mapping.get('status') == 'verified_chapter' and doc.get('range_start_ms') == mapping['range_start_ms'] and doc.get('range_end_ms') == mapping['range_end_ms']
            safe = mapped or (not start and (not mapping or mapping.get('status') == 'verified_video_title'))
            if rec and safe and doc['video_url'] == rec.get('youtube_url') and doc['clock'] == 'published_video':
                output.write(json.dumps(doc, ensure_ascii=False) + '\n')
                count += 1
    temporary.replace(target)
    print(json.dumps({'importable_recordings': count, 'path': str(target)}), flush=True)
    queue = []
    for path in sorted(args.output.glob('*/**/transcript.json')):
        if path.parts[-3] not in ('published', 'existing'):
            continue
        doc = json.loads(path.read_text())
        for flag in doc.get('review_flags', []):
            queue.append(dict(flag, transcript=str(path), recording_id=doc.get('recording_id'), video_url=doc.get('video_url')))
    write_json(args.output / 'review-queue.json', queue)


def reprocess(args):
    glossary_bytes = args.glossary.read_bytes()
    talks = json.loads((args.output / 'talks.json').read_text())
    mapping_path = args.output / 'boundaries.json'
    mappings = json.loads(mapping_path.read_text()) if mapping_path.exists() else {}
    current = {r['id']: r for r in catalog(args)}
    count = 0
    for path in sorted((args.output / 'published').glob('*/transcript.json')):
        doc = json.loads(path.read_text())
        if doc.get('status') == 'reviewed':
            continue
        talk = talks.get(doc['talk_id'], {})
        source = Path(doc['source_path'])
        metadata = {k: v for k, v in doc.items() if k not in ('segments', 'corrections')}
        rec = current.get(document_key(doc), {})
        for key in ('title', 'conference_tag', 'event_name'):
            if key in rec:
                metadata[key] = rec[key]
        mapping = mappings.get(document_key(doc), {})
        if mapping.get('status') == 'verified_chapter':
            metadata.update(mapping)
            metadata['status'] = 'machine_corrected'
        derived(source, path, glossary_bytes, metadata, doc.get('title', '') + ' ' + talk.get('description', ''), args.output)
        count += 1
    print(json.dumps({'reprocessed': count}), flush=True)
    export(args)


def audit(args):
    selected = catalog(args)
    imported_path = args.output / 'import.jsonl'
    imported = [json.loads(line) for line in imported_path.read_text().splitlines()] if imported_path.exists() else []
    indexed = {document_key(doc): doc for doc in imported}
    mapping_path = args.output / 'boundaries.json'
    mappings = json.loads(mapping_path.read_text()) if mapping_path.exists() else {}
    outcomes = {}
    for filename in ('coverage.json', 'channel-coverage.json', 'asr-coverage.json', 'asr-channel-coverage.json'):
        path = args.output / filename
        if path.exists():
            outcomes.update({row['id']: row for row in json.loads(path.read_text()) if row.get('id')})
    pending = []
    issues_path = args.output / 'source-issues.json'
    issues = {row['recording_id']: row for row in json.loads(issues_path.read_text())} if issues_path.exists() else {}
    for rec in selected:
        if rec['id'] not in indexed:
            mapping = mappings.get(rec['id'], {})
            evidence = outcomes.get(rec['id'], {})
            if mapping.get('status') not in (None, 'verified_chapter', 'verified_video_title'):
                evidence = mapping
            elif (args.output / 'published' / rec['id'] / 'transcript.json').exists():
                evidence = {'status': 'derived_transcript_refresh_required'}
            issue = issues.get(rec['id'], {})
            pending.append({'id': rec['id'], 'title': rec['title'], 'video_url': rec['youtube_url'], 'reason': issue.get('status', evidence.get('status', 'not_indexed')), 'detail': issue.get('evidence', evidence.get('detail', '')), 'replacement_video_id': issue.get('replacement_video_id')})
    existing_docs = [json.loads(path.read_text()) for path in (args.output / 'existing').glob('*/transcript.json')]
    invalid_sources = []
    for doc in [*imported, *existing_docs]:
        source = Path(doc['source_path'])
        if not source.is_file() or file_digest(source) != doc['source_sha256']:
            invalid_sources.append(str(source))
    result = {
        'website_recording_entries': len(json.loads((args.output / 'recordings.json').read_text())),
        'additional_channel_entries': len(selected) - len(json.loads((args.output / 'recordings.json').read_text())),
        'selected_entries': len(selected), 'indexed_entries': len(imported),
        'unique_indexed_videos': len({video_reference(doc['video_url'])[0] for doc in imported}),
        'search_passages': sum(len(doc['segments']) for doc in imported),
        'indexed_corrections': sum(len(doc['corrections']) for doc in imported),
        'indexed_review_flags': sum(len(doc.get('review_flags', [])) for doc in imported),
        'local_whisper_entries': sum(doc['source'] == 'local_whisper' for doc in imported),
        'existing_transcript_copies': len(existing_docs),
        'existing_corrections': sum(len(doc['corrections']) for doc in existing_docs),
        'invalid_source_hashes': invalid_sources, 'pending': pending,
    }
    write_json(args.output / 'audit.json', result)
    print(json.dumps({k: v for k, v in result.items() if k != 'pending'}), flush=True)
    print(json.dumps({'pending_entries': len(pending), 'audit': str(args.output / 'audit.json')}), flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('command', choices=['seed', 'seed-channel', 'acquire', 'acquire-channel', 'existing', 'export', 'reprocess', 'boundaries', 'audit'])
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--glossary', type=Path, default=HERE / 'glossary.json')
    parser.add_argument('--api', default='https://btcpp.dev/api/v1')
    parser.add_argument('--workers', type=int, choices=range(1, 5), default=2)
    parser.add_argument('--limit', type=int, default=0)
    parser.add_argument('--roots', type=Path, nargs='*', default=[])
    parser.add_argument('--inventory-dir', type=Path, help='reuse an existing public channel inventory')
    parser.add_argument('--scope', choices=['conference', 'advent', 'all'], default='conference')
    parser.add_argument('--include-full-streams', action='store_true', help='also index full-event livestreams alongside individual talks')
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=True)
    globals()[{'acquire-channel': 'acquire', 'seed-channel': 'seed_channel'}.get(args.command, args.command)](args)


if __name__ == '__main__':
    main()
