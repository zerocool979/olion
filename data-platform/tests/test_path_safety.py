import unittest

from path_safety import validate_pipeline_date


class PipelineDateValidationTests(unittest.TestCase):
    def test_accepts_canonical_date(self):
        self.assertEqual(validate_pipeline_date("2026-12-05"), "2026-12-05")

    def test_accepts_leap_day(self):
        self.assertEqual(validate_pipeline_date("2024-02-29"), "2024-02-29")

    def test_rejects_invalid_calendar_date(self):
        with self.assertRaises(ValueError):
            validate_pipeline_date("2026-02-30")

    def test_rejects_non_canonical_date(self):
        for value in ("2026-2-5", "20261205", "2026-12-05T00:00:00Z"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                validate_pipeline_date(value)

    def test_rejects_path_traversal_and_sql_injection_payloads(self):
        payloads = (
            "../2026-12-05",
            "../../etc/passwd",
            "2026-12-05' OR 1=1 --",
            "2026-12-05; DROP TABLE events",
            "2026/12/05",
        )
        for value in payloads:
            with self.subTest(value=value), self.assertRaises(ValueError):
                validate_pipeline_date(value)

    def test_rejects_non_string_values(self):
        for value in (None, 20261205, b"2026-12-05"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                validate_pipeline_date(value)


if __name__ == "__main__":
    unittest.main()
