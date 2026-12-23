#!/usr/bin/env python3
"""Tests for check-spec-drift.py.

No network: downloads are stubbed, and the pins file is in a temporary
directory, so testdata/spec-checksums.json is never read or written.

Usage:  python3 scripts/test_check_spec_drift.py
"""
import contextlib
import http.server
import importlib.util
import io
import json
import pathlib
import sys
import tempfile
import threading
import time
import unittest
from unittest import mock

# The file name has dashes, so it cannot be imported the usual way.
sys.dont_write_bytecode = True
_spec = importlib.util.spec_from_file_location(
    "check_spec_drift", pathlib.Path(__file__).resolve().with_name("check-spec-drift.py")
)
drift = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(drift)


def pin(sha: str) -> dict:
    return {"sha256": sha, "version": "v1"}


class SpecDriftTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.pins = pathlib.Path(tmp.name) / "spec-checksums.json"

    def run_script(self, served: dict, *args: str) -> tuple[int, str]:
        """Run main() with one source per key of served.

        A string value is the hash the source currently has; an exception
        is what downloading it raises.
        """

        def digest(name: str) -> tuple[str, str]:
            if isinstance(served[name], Exception):
                raise served[name]
            return served[name], "v1"

        out = io.StringIO()
        with (
            mock.patch.object(drift, "CHECKSUMS", self.pins),
            mock.patch.object(drift, "SOURCES", dict.fromkeys(served)),
            mock.patch.object(drift, "digest", digest),
            mock.patch.object(sys, "argv", ["check-spec-drift.py", *args]),
            contextlib.redirect_stdout(out),
        ):
            code = drift.main()
        return code, out.getvalue()

    def write_pins(self, pins: dict):
        self.pins.write_text(json.dumps(pins))

    def read_pins(self) -> dict:
        return json.loads(self.pins.read_text())

    def test_unchanged(self):
        self.write_pins({"one": pin("aaa"), "two": pin("bbb")})
        code, out = self.run_script({"one": "aaa", "two": "bbb"})
        self.assertEqual(code, 0, out)

    def test_drifted(self):
        self.write_pins({"one": pin("aaa")})
        code, out = self.run_script({"one": "ccc"})
        self.assertEqual(code, 1, out)
        self.assertIn("DRIFTED", out)
        self.assertEqual(self.read_pins(), {"one": pin("aaa")})

    def test_unreadable(self):
        self.write_pins({"one": pin("aaa")})
        code, out = self.run_script({"one": OSError("connection reset")})
        self.assertEqual(code, 1, out)
        self.assertIn("connection reset", out)
        self.assertNotIn("A published spec changed", out)

    def test_source_without_pin(self):
        self.write_pins({"one": pin("aaa")})
        code, out = self.run_script({"one": "aaa", "two": "bbb"})
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^two +NEW ")
        self.assertNotIn("recorded", out)
        self.assertEqual(self.read_pins(), {"one": pin("aaa")})

    def test_no_pins_file(self):
        code, out = self.run_script({"one": "aaa"})
        self.assertEqual(code, 1, out)
        self.assertFalse(self.pins.exists())

    def test_update_rewrites_pins(self):
        self.write_pins({"one": pin("aaa")})
        code, out = self.run_script({"one": "ccc", "two": "bbb"}, "--update")
        self.assertEqual(code, 0, out)
        self.assertEqual(self.read_pins(), {"one": pin("ccc"), "two": pin("bbb")})

    def test_update_keeps_pin_of_unreadable_source(self):
        self.write_pins({"one": pin("aaa"), "two": pin("bbb")})
        code, out = self.run_script(
            {"one": "ccc", "two": OSError("connection reset")}, "--update"
        )
        self.assertEqual(self.read_pins(), {"one": pin("ccc"), "two": pin("bbb")})
        self.assertEqual(code, 1, out)
        self.assertIn("Could not read: two", out)

    def test_update_with_unreadable_source_without_pin(self):
        self.write_pins({"one": pin("aaa")})
        code, out = self.run_script(
            {"one": "aaa", "two": OSError("connection reset")}, "--update"
        )
        self.assertEqual(self.read_pins(), {"one": pin("aaa")})
        self.assertEqual(code, 1, out)


class RedocTest(unittest.TestCase):
    def test_all_wrappers_produce_the_same_digest(self):
        spec = {"openapi": "3.0.3", "info": {"version": "v1"}, "paths": {"/a": {}}}
        doc = json.dumps(spec)
        state = json.dumps({"spec": {"data": spec}})
        with mock.patch.object(drift, "fetch", return_value=doc.encode()):
            expected = drift.digest("corporate")
        for assignment in (
            f"window.__SPEC__={doc}",
            f"window.__SPEC__ = \n {doc}",
            f"window.__redoc_definition = {doc}",
            f"window.__redoc_state = {state}",
        ):
            page = f"<script>{assignment}; init({{}});</script>".encode()
            with self.subTest(assignment=assignment), mock.patch.object(drift, "fetch", return_value=page):
                self.assertEqual(drift.digest("personal"), expected)

    def test_broken_assignment_does_not_pick_up_the_next_object(self):
        for value in ("null", "{}", "[]", "invalid", '{"openapi":'):
            with self.subTest(value=value), self.assertRaises(ValueError):
                drift.redoc_spec(f'window.__SPEC__={value}; other={{"openapi":"3.0.3"}}')


    def test_spec_assignment_must_hold_an_openapi_string(self):
        # A document whose "openapi" is not a string is not an OpenAPI
        # document, and it must not fall through to the other wrappers.
        for value in ('{"openapi":3}', '{"openapi":null}', '{"openapi":["3.0.3"]}', '{"info":{}}'):
            page = f'window.__SPEC__={value}; window.__redoc_definition={{"openapi":"3.0.3"}}'
            with self.subTest(value=value), self.assertRaises(ValueError):
                drift.redoc_spec(page)

    def test_only_the_window_spec_assignment_counts(self):
        real = {"openapi": "3.0.3", "info": {"version": "real"}}
        other = {"openapi": "3.0.3", "info": {"version": "other"}}
        # None of these is window.__SPEC__: another object, a longer
        # identifier that ends in "window", and a character in place of the dot.
        decoys = ("self.__SPEC__", "mywindow.__SPEC__", "windowX__SPEC__", "window__SPEC__")
        for decoy in decoys:
            with self.subTest(decoy=decoy):
                with self.assertRaises(ValueError):
                    drift.redoc_spec(f"{decoy} = {json.dumps(other)};")
                page = f"{decoy} = {json.dumps(other)}; window.__SPEC__ = {json.dumps(real)};"
                self.assertEqual(drift.redoc_spec(page), real)


class DigestTest(unittest.TestCase):
    def digest(self, body: bytes) -> tuple[str, str]:
        with (
            mock.patch.object(drift, "SOURCES", {"doc": ("https://example.invalid/doc.json", "json")}),
            mock.patch.object(drift, "fetch", lambda url: body),
        ):
            return drift.digest("doc")

    def test_json_source_is_hashed_canonically(self):
        compact = b'{"openapi":"3.0.3","info":{"version":"v261113"},"paths":{}}'
        spaced = b'{\n  "paths": {},\n  "info": {"version": "v261113"},\n  "openapi": "3.0.3"\n}\n'
        sha, version = self.digest(compact)
        self.assertEqual(version, "v261113")
        self.assertEqual(self.digest(spaced), (sha, version))

    def test_json_source_change_changes_hash(self):
        a, _ = self.digest(b'{"info":{"version":"v1"},"paths":{"/a":{}}}')
        b, _ = self.digest(b'{"info":{"version":"v1"},"paths":{"/b":{}}}')
        self.assertNotEqual(a, b)

    def test_json_source_not_json(self):
        with self.assertRaises(ValueError):
            self.digest(b"<!DOCTYPE html><html></html>")


class FetchLimitTest(unittest.TestCase):
    def serve(self, handler):
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), handler)
        server.daemon_threads = True
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        return f"http://127.0.0.1:{server.server_port}/spec"

    def run_fetch_check(self, url: str, *, max_bytes: int, timeout: float) -> tuple[int, str]:
        out = io.StringIO()
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        pins = pathlib.Path(tmp.name) / "spec-checksums.json"
        with (
            mock.patch.object(drift, "CHECKSUMS", pins),
            mock.patch.object(drift, "SOURCES", {"test-source": (url, "raw")}),
            mock.patch.object(drift, "MAX_RESPONSE_BYTES", max_bytes),
            mock.patch.object(drift, "FETCH_TIMEOUT", timeout),
            mock.patch.object(sys, "argv", ["check-spec-drift.py"]),
            contextlib.redirect_stdout(out),
        ):
            code = drift.main()
        return code, out.getvalue()

    def test_oversized_response_fails_with_source_name(self):
        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                body = b"x" * 9
                self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, format, *args):
                pass

        url = self.serve(Handler)
        code, out = self.run_fetch_check(url, max_bytes=8, timeout=1.0)
        self.assertEqual(code, 1, out)
        self.assertIn("test-source ERROR", out)
        self.assertIn(url, out)
        self.assertIn("exceeds 8 bytes", out)

    def test_stalled_response_fails_at_total_deadline(self):
        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(200)
                self.send_header("Content-Length", "1")
                self.end_headers()
                self.wfile.flush()
                time.sleep(0.3)

            def log_message(self, format, *args):
                pass

        url = self.serve(Handler)
        code, out = self.run_fetch_check(url, max_bytes=8, timeout=0.05)
        self.assertEqual(code, 1, out)
        self.assertIn("test-source ERROR", out)
        self.assertIn(url, out)
        self.assertIn("deadline", out)


if __name__ == "__main__":
    unittest.main(verbosity=2)
