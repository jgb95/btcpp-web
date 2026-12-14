import json
from pathlib import Path
import tempfile
import unittest
from types import SimpleNamespace

import archive


class CaptionsTest(unittest.TestCase):
    def test_rolling_captions_do_not_repeat_previous_words(self):
        source = '''WEBVTT

00:00:01.000 --> 00:00:03.000
<c>Bitcoin</c><00:00:02.000><c> Core</c>

00:00:03.000 --> 00:00:03.010
Bitcoin Core

00:00:03.010 --> 00:00:04.000
<c>Bitcoin Core</c><00:00:03.000><c> development</c>

00:00:04.000 --> 00:00:05.000
<c>development</c>
'''
        cues = archive.parse_captions(source)
        self.assertEqual(' '.join(c['text'] for c in cues), 'Bitcoin Core development')

    def test_plain_vtt_preserves_repeated_speech(self):
        cues = archive.parse_captions('WEBVTT\n\n00:00:01.000 --> 00:00:02.000\nYes.\n\n00:00:02.000 --> 00:00:03.000\nYes.\n')
        self.assertEqual([c['text'] for c in cues], ['Yes.', 'Yes.'])

    def test_srt_preserves_repeated_speech_and_source_clock(self):
        cues = archive.parse_captions('1\n01:01:01,500 --> 01:01:02,000\nYes.\n\n2\n01:01:02,000 --> 01:01:03,000\nYes.\n')
        self.assertEqual([c['text'] for c in cues], ['Yes.', 'Yes.'])
        self.assertEqual(cues[0]['start_ms'], 3661500)

    def test_contextual_corrections_and_audit(self):
        glossary = {'corrections': json.loads((Path(__file__).parent / 'corrections.json').read_text())}
        cues = [{'start_ms': 7000, 'end_ms': 9000, 'text': 'Rest Lightning uses BIP 32 and op cat.'}]
        corrected, edits = archive.correct(cues, glossary, 'Implementing Lightning')
        self.assertEqual(corrected[0]['text'], 'Rust Lightning uses BIP32 and OP_CAT.')
        self.assertEqual(corrected[0]['original_text'], cues[0]['text'])
        self.assertEqual(len(edits), 3)
        corrected, _ = archive.correct(cues, glossary, 'Unrelated talk')
        self.assertTrue(corrected[0]['text'].startswith('Rest Lightning'))

    def test_corrections_are_idempotent_and_respect_word_boundaries(self):
        glossary = {'corrections': json.loads((Path(__file__).parent / 'corrections.json').read_text())}
        cues = [{'start_ms': 0, 'end_ms': 1000, 'text': 'bitcoin cashu fedi mint BIP-32 cashup'}]
        first, _ = archive.correct(cues, glossary)
        second, edits = archive.correct(first, glossary)
        self.assertEqual(first[0]['text'], second[0]['text'])
        self.assertEqual(edits, [])
        self.assertIn('cashup', first[0]['text'])

    def test_no_empty_or_backwards_cues(self):
        self.assertEqual(archive.parse_captions('1\n00:00:03,000 --> 00:00:02,000\nOops\n'), [])

    def test_chapter_crop_keeps_absolute_video_clock(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / 'original.srt'
            source.write_text('1\n00:00:01,000 --> 00:00:03,000\nBefore\n\n2\n00:00:12,000 --> 00:00:15,000\nInside\n\n3\n00:00:20,000 --> 00:00:22,000\nAfter\n')
            archive.derived(source, root / 'derived.json', b'{"corrections": []}', {'range_start_ms': 10000, 'range_end_ms': 18000})
            doc = json.loads((root / 'derived.json').read_text())
            self.assertEqual(doc['segments'], [{'start_ms': 12000, 'end_ms': 15000, 'text': 'Inside', 'original_text': 'Inside'}])
            self.assertTrue(source.read_text().startswith('1\n00:00:01'))

    def test_video_start_units(self):
        self.assertEqual(archive.video_reference('https://www.youtube.com/live/abcdefghijk?t=1h2m3s'), ('abcdefghijk', 3723))
        self.assertEqual(archive.video_reference('https://youtu.be/abcdefghijk?t=499s'), ('abcdefghijk', 499))

    def test_full_events_are_separate_from_long_individual_workshops(self):
        self.assertTrue(archive.full_event_stream('Bitcoin++ Floripa 2026: Exploits Edition', 36000))
        self.assertTrue(archive.full_event_stream('bitcoin++ Economics Edition, Talks Stage (Vienna)', 20000))
        self.assertFalse(archive.full_event_stream('BTC++ Privacy Edition: FROST Workshop | Nick Farrow', 9000))

    def test_technical_misrecognitions_are_corrected_with_context(self):
        glossary = {'corrections': json.loads((Path(__file__).parent / 'corrections.json').read_text())}
        cues = [{'start_ms': 0, 'end_ms': 1000, 'text': 'HMAC shot 512 and upcat are in these two bibs.'}]
        corrected, edits = archive.correct(cues, glossary, 'Script Restoration')
        self.assertEqual(corrected[0]['text'], 'HMAC-SHA512 and OP_CAT are in these two BIPs.')
        self.assertEqual(len(edits), 3)

    def test_boundary_overrides_require_unchanged_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            archive.write_json(root / 'recordings.json', [{'id': 'talk', 'title': 'Talk', 'youtube_url': 'https://youtu.be/abcdefghijk?t=5s'}])
            archive.write_json(root / 'video-metadata/abcdefghijk.json', {'chapters': [{'start_time': 5, 'end_time': 20, 'title': 'Talk'}]})
            proof = root / 'proof.txt'
            proof.write_text('Reviewed cut evidence')
            archive.write_json(root / 'boundary-overrides.json', {'talk': {'expected_video_id': 'abcdefghijk', 'range_start_ms': 5000, 'range_end_ms': 12000, 'evidence_path': str(proof), 'evidence_sha256': archive.file_digest(proof)}})
            archive.boundaries(SimpleNamespace(output=root))
            first = json.loads((root / 'boundaries.json').read_text())
            self.assertEqual(first['talk']['range_end_ms'], 12000)
            self.assertEqual(first['talk']['published_range_end_ms'], 20000)
            proof.write_text('Changed evidence')
            with self.assertRaises(ValueError):
                archive.boundaries(SimpleNamespace(output=root))
            self.assertEqual(json.loads((root / 'boundaries.json').read_text()), first)


if __name__ == '__main__':
    unittest.main()
