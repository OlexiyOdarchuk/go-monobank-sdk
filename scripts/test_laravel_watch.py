"""Offline checks for the Laravel Go release watch."""

import subprocess
import unittest
from unittest.mock import patch

from scripts import laravel_watch as watch


class PinnedLineTests(unittest.TestCase):
    def test_require_block(self):
        text = """module example.org/project

go 1.27.0

require (
    github.com/OlexiyOdarchuk/go-monobank-sdk/v2 v2.3.0
    go.laravel.com v0.4.17
)
"""
        self.assertEqual(watch.pinned_line(text), (0, 4))

    def test_single_require_after_v1(self):
        text = "require go.laravel.com v1.12.3\n"
        self.assertEqual(watch.pinned_line(text), (1,))

    def test_missing_or_unreadable_pin(self):
        for text in (
            "",
            "module example.org/project",
            "// require go.laravel.com v0.4.0",
            "require go.laravel.com/other v0.4.0",
            "require go.laravel.com latest",
            "require go.laravel.com v0.4",
        ):
            with self.subTest(text=text), self.assertRaises(ValueError):
                watch.pinned_line(text)


class NewerLinesTests(unittest.TestCase):
    def test_numeric_order_and_latest_patch_per_minor(self):
        versions = iter([
            "v0.10.0", "v0.7.12", "v0.7.2", "v0.7.12", "v0.7.13-rc.1",
            "v0.4.99", "v0.3.1", "v0.5.1", "v0.6.0-beta.1",
        ])
        self.assertEqual(
            watch.newer_lines(versions, (0, 4)),
            [((0, 5), "v0.5.1"), ((0, 7), "v0.7.12"), ((0, 10), "v0.10.0")],
        )

    def test_transition_to_major_lines(self):
        versions = ["v2.0.0", "v1.9.99", "v0.12.3", "v1.10.0", "v1.10.4"]
        self.assertEqual(
            watch.newer_lines(versions, (0, 11)),
            [((0, 12), "v0.12.3"), ((1,), "v1.10.4"), ((2,), "v2.0.0")],
        )

    def test_only_new_majors_after_v1(self):
        versions = ["v0.99.0", "v1.99.99", "v10.0.0", "v2.2.1", "v2.1.5"]
        self.assertEqual(
            watch.newer_lines(versions, (1,)),
            [((2,), "v2.2.1"), ((10,), "v10.0.0")],
        )

    def test_no_new_stable_line(self):
        versions = ["v0.4.12", "v0.3.0", "v0.5.0-rc.2", "v1.0.0-beta"]
        self.assertEqual(watch.newer_lines(versions, (0, 4)), [])

    def test_no_usable_versions(self):
        for versions in (
            [],
            ["v1.0.0-rc.1", "v0.5.0-beta"],
            ["v0.0.0-20240102123456-abcdef123456"],
            ["not-a-version", "v0.7"],
        ):
            with self.subTest(versions=versions), self.assertRaises(ValueError):
                watch.newer_lines(versions, (0, 4))


class ReportingTests(unittest.TestCase):
    found = [((0, 6), "v0.6.1"), ((0, 7), "v0.7.0")]

    @patch("scripts.laravel_watch.subprocess.run")
    def test_offline_dry_run_and_no_updates(self, run):
        watch.report(self.found, False)
        watch.report([], True)
        run.assert_not_called()

    @patch("scripts.laravel_watch.subprocess.run")
    def test_skip_closed_and_open_issues_but_not_similar_titles(self, run):
        existing = "Check laravelmonobank compatibility with Laravel Go 0.6"
        run.return_value.stdout = existing + "\n" + existing[:-1] + "70\n"
        watch.report(self.found, True)
        lookup, create = run.call_args_list
        self.assertIn("--paginate", lookup.args[0])
        self.assertIn("state=all", " ".join(lookup.args[0]))
        self.assertEqual(create.args[0][:3], ["gh", "issue", "create"])
        self.assertIn("Check laravelmonobank compatibility with Laravel Go 0.7", create.args[0])
        self.assertIn("/v0.7.0/docs/upgrade.md", create.kwargs["input"])

        run.reset_mock()
        run.return_value.stdout += "Check laravelmonobank compatibility with Laravel Go 0.7\n"
        watch.report(self.found, True)
        run.assert_called_once()

    @patch("scripts.laravel_watch.subprocess.run")
    def test_failed_lookup_never_creates_issues(self, run):
        run.side_effect = subprocess.CalledProcessError(1, "gh")
        with self.assertRaises(subprocess.CalledProcessError):
            watch.report(self.found, True)
        run.assert_called_once()


if __name__ == "__main__":
    unittest.main()
