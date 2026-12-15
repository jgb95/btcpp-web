import copy
import unittest

import analyze


class AnalysisTest(unittest.TestCase):
    def test_usage_cost(self):
        usage = dict(input_tokens=1000000, output_tokens=1000000)
        self.assertEqual(analyze.usage_cost(usage, (2, 10), True), 12)
        self.assertEqual(analyze.usage_cost(usage, (2, 10), False), 6)

    def test_request_identity_and_privacy(self):
        doc = dict(id="test", title="Test", revision="a", language="en",
                   description="A talk", segments=["Example"], original_text="SECRET")
        request = analyze.request(doc, "gpt-6-luna")
        self.assertNotIn("SECRET", analyze.encode(request))
        self.assertEqual(request, analyze.request(doc, "gpt-6-luna"))
        self.assertNotEqual(request["custom_id"], analyze.request(doc, "gpt-6.2-sol")["custom_id"])
        for field in ("title", "description", "revision", "segments"):
            changed = dict(doc)
            changed[field] += ["Changed"] if field == "segments" else "Changed"
            self.assertNotEqual(request["custom_id"], analyze.request(changed, "gpt-6-luna")["custom_id"])

    def test_ranges(self):
        value = dict(summary="Test", topics=["Bitcoin"], keywords=[], sections=[
            dict(title="A", summary="B", topics=["Bitcoin"], first_ordinal=0, last_ordinal=2)])
        analyze.validate(value, analyze.schema, 3)
        for patch in (dict(first_ordinal=-1), dict(last_ordinal=3), dict(first_ordinal=True),
                      dict(first_ordinal=2, last_ordinal=1), dict(topics=[]), dict(start_ms=0)):
            bad = copy.deepcopy(value)
            bad["sections"][0].update(patch)
            with self.assertRaises(ValueError):
                analyze.validate(bad, analyze.schema, 3)
        value["sections"] *= 2
        with self.assertRaises(ValueError):
            analyze.validate(value, analyze.schema, 3)
