#!/usr/bin/env python3
"""Fill caption gaps from the published video's audio using local MLX Whisper.

Run with a Python environment that already has mlx-whisper installed. Acquires
only missing recordings, clips verified livestream chapters, and retains audio,
raw recognition output, and terminology hints for reproducibility.
"""
import argparse
import json
from pathlib import Path
import re
import subprocess

import archive


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--glossary', type=Path, default=archive.HERE / 'glossary.json')
    parser.add_argument('--model', default='mlx-community/whisper-large-v3-turbo')
    parser.add_argument('--include-download-failures', action='store_true')
    parser.add_argument('--channel', action='store_true', help='process additional channel videos instead of website-linked recordings')
    args = parser.parse_args()
    import mlx_whisper
    recordings = {r['id']: r for r in archive.catalog(args)}
    talks = json.loads((args.output / 'talks.json').read_text())
    mappings = json.loads((args.output / 'boundaries.json').read_text())
    glossary_bytes = args.glossary.read_bytes()
    glossary = json.loads(glossary_bytes)
    outcomes = []
    report_path = args.output / ('asr-channel-coverage.json' if args.channel else 'asr-coverage.json')
    for failure in json.loads((args.output / ('channel-coverage.json' if args.channel else 'coverage.json')).read_text()):
        if failure['status'] == 'ready' or (not args.include_download_failures and 'There are no subtitles' not in failure.get('detail', '')):
            continue
        rid = failure['id']
        if rid not in recordings:
            continue
        folder = args.output / 'published' / rid
        if (folder / 'transcript.json').exists():
            continue
        rec = recordings[rid]
        if rec.get('channel_id'):
            info_path = folder / 'source.info.json'
            info = json.loads(info_path.read_text()) if info_path.exists() else {}
            if info.get('channel_id') != archive.CHANNEL_ID or info.get('availability') != 'public':
                outcomes.append({'id': rid, 'status': 'channel_verification_required'})
                continue
        mapping = mappings.get(rid, {})
        video, start = archive.video_reference(rec['youtube_url'])
        if mapping.get('status') not in (None, 'verified_chapter', 'verified_video_title') or (start and mapping.get('status') != 'verified_chapter'):
            outcomes.append({'id': rid, 'status': 'mapping_review_required'})
            continue
        begin = mapping.get('range_start_ms', 0)
        end = mapping.get('range_end_ms')
        audio_folder = args.output / 'audio-originals'
        audio_folder.mkdir(exist_ok=True)
        audio = next((p for p in audio_folder.glob(video + '.*') if p.suffix in ('.m4a', '.webm', '.opus', '.mp3', '.ogg')), None)
        if audio is None:
            command = ['yt-dlp', '--ignore-config', '--no-playlist', '--no-warnings', '-f', 'bestaudio', '--socket-timeout', '30', '--retries', '2', '-o', str(audio_folder / (video + '.%(ext)s'))]
            command.append('https://www.youtube.com/watch?v=' + video)
            print(json.dumps({'id': rid, 'status': 'downloading_audio', 'video': video}), flush=True)
            with (folder / 'audio-download.log').open('w') as log:
                proc = subprocess.run(command, stdout=log, stderr=subprocess.STDOUT, text=True, timeout=600)
            audio = next((p for p in audio_folder.glob(video + '.*') if p.suffix in ('.m4a', '.webm', '.opus', '.mp3', '.ogg')), None)
            if proc.returncode or audio is None:
                outcomes.append({'id': rid, 'status': 'audio_download_failed'})
                archive.write_json(report_path, outcomes)
                continue
        wav = folder / 'asr-input.wav'
        if not wav.exists():
            command = ['ffmpeg', '-v', 'error', '-ss', str(begin / 1000), '-i', str(audio)]
            if end is not None:
                command.extend(['-t', str((end - begin) / 1000)])
            command.extend(['-vn', '-ac', '1', '-ar', '16000', str(wav)])
            subprocess.run(command, check=True)
        talk = talks.get(rec.get('talk_id', ''), {})
        context = rec['title'] + ' ' + talk.get('description', '')
        hint_terms = [s['name'] for s in talk.get('speakers', [])]
        for term in glossary['terms']:
            value = term['term']
            if re.search(r'(?<!\w)' + re.escape(value) + r'(?!\w)', context, re.I) and value not in hint_terms:
                hint_terms.append(value)
        prompt = ', '.join(hint_terms)[:600]
        settings_path = folder / 'asr-settings.json'
        if not settings_path.exists():
            archive.write_json(settings_path, {'model': args.model, 'initial_prompt': prompt, 'range_start_ms': begin, 'range_end_ms': end})
        raw_path = folder / 'asr-original.json'
        if not raw_path.exists():
            print(json.dumps({'id': rid, 'title': rec['title'], 'status': 'transcribing', 'source_start_ms': begin}), flush=True)
            raw = mlx_whisper.transcribe(str(wav), path_or_hf_repo=args.model, language='en', initial_prompt=prompt or None, condition_on_previous_text=False, word_timestamps=True, verbose=None)
            archive.write_json(raw_path, raw)
        raw = json.loads(raw_path.read_text())
        def tc(ms):
            seconds, millis = divmod(ms, 1000)
            minutes, seconds = divmod(seconds, 60)
            hours, minutes = divmod(minutes, 60)
            return f'{hours:02}:{minutes:02}:{seconds:02},{millis:03}'
        srt = folder / 'asr-original.srt'
        srt.write_text(''.join(f"{i+1}\n{tc(begin + round(s['start'] * 1000))} --> {tc(begin + round(s['end'] * 1000))}\n{s['text'].strip()}\n\n" for i, s in enumerate(raw['segments'])))
        metadata = {'recording_id': rid, 'talk_id': rec.get('talk_id', ''), 'video_url': rec['youtube_url'], 'title': rec['title'], 'conference_tag': rec['conference_tag'], 'speakers': [s['name'] for s in talk.get('speakers', [])], 'source': 'local_whisper', 'source_path': str(srt), 'audio_sha256': archive.file_digest(audio), 'model': json.loads(settings_path.read_text())['model'], 'clock': 'published_video'}
        if rec.get('channel_id'):
            metadata.update(recording_id=None, video_id=video, channel_id=archive.CHANNEL_ID, visibility='public', event_name=rec.get('event_name', 'bitcoin++ recordings'))
        if end is not None:
            metadata.update(range_start_ms=begin, range_end_ms=end)
        segments, edits = archive.derived(srt, folder / 'transcript.json', glossary_bytes, metadata, context, args.output)
        outcomes.append({'id': rid, 'status': 'ready', 'segments': segments, 'edits': edits})
        archive.write_json(report_path, outcomes)
        print(json.dumps(outcomes[-1]), flush=True)
    archive.export(args)


if __name__ == '__main__':
    main()
