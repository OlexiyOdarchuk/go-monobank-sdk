#!/usr/bin/env python3
"""Tests for check-spec-drift.py.

No internet: downloads are stubbed or go to a server on 127.0.0.1, and the
pins file is in a temporary directory, so testdata/spec-checksums.json is
never read or written.

Usage:  python3 scripts/test_check_spec_drift.py
"""
import contextlib
import hashlib
import http.client
import http.server
import importlib.util
import io
import json
import pathlib
import re
import socket
import sys
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.request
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


class FetchTest(unittest.TestCase):
    """fetch() against a real local server: the limits are about sockets."""

    def setUp(self):
        # Set at cleanup so handlers that wait on it do not outlive the test.
        self.stop = threading.Event()
        self.addCleanup(self.stop.set)

    def serve(self, routes: dict) -> str:
        """Serve routes (path -> function(handler)); return the base URL."""

        class Handler(http.server.BaseHTTPRequestHandler):
            # HTTP/1.1 so that chunked bodies are allowed; every reply closes
            # the connection, which is also how an unsized body ends.
            protocol_version = "HTTP/1.1"

            def do_GET(self):
                routes[self.path](self)

            def log_message(self, format, *args):
                pass

        class Server(http.server.ThreadingHTTPServer):
            daemon_threads = True

            def handle_error(self, request, client_address):
                # The client is meant to hang up early in these tests.
                pass

        server = Server(("127.0.0.1", 0), Handler)
        # A short poll interval keeps shutdown() at cleanup from taking 0.5 s.
        threading.Thread(target=server.serve_forever, args=(0.01,), daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        return f"http://127.0.0.1:{server.server_port}"

    @staticmethod
    def head(h, *headers: tuple[str, str], status: int = 200):
        h.send_response(status)
        h.send_header("Connection", "close")
        for key, value in headers:
            h.send_header(key, value)
        h.end_headers()

    def sized(self, body: bytes, declared=None):
        def route(h):
            n = len(body) if declared is None else declared
            self.head(h, ("Content-Length", str(n)))
            h.wfile.write(body)

        return route

    def unsized(self, body: bytes):
        def route(h):
            self.head(h)
            h.wfile.write(body)

        return route

    def chunked(self, body: bytes, size: int = 7):
        def route(h):
            self.head(h, ("Transfer-Encoding", "chunked"))
            for i in range(0, len(body), size):
                piece = body[i:i + size]
                h.wfile.write(f"{len(piece):x}\r\n".encode() + piece + b"\r\n")
            h.wfile.write(b"0\r\n\r\n")

        return route

    def redirect(self, location: str):
        def route(h):
            self.head(h, ("Location", location), ("Content-Length", "0"), status=302)

        return route

    def fetch_within(self, url: str, *, max_bytes: int = 1024, timeout: float = 5.0) -> bytes:
        with (
            mock.patch.object(drift, "MAX_RESPONSE_BYTES", max_bytes),
            mock.patch.object(drift, "FETCH_TIMEOUT", timeout),
        ):
            return drift.fetch(url)

    def check_main(self, url: str, *args: str, pins=None,
                   max_bytes: int = 1024, timeout: float = 5.0) -> tuple[int, str, dict]:
        """Run main() with one source named test-source; return code, output, pins file."""
        out = io.StringIO()
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        path = pathlib.Path(tmp.name) / "spec-checksums.json"
        if pins is not None:
            path.write_text(json.dumps(pins))
        with (
            mock.patch.object(drift, "CHECKSUMS", path),
            mock.patch.object(drift, "SOURCES", {"test-source": (url, "raw")}),
            mock.patch.object(drift, "MAX_RESPONSE_BYTES", max_bytes),
            mock.patch.object(drift, "FETCH_TIMEOUT", timeout),
            mock.patch.object(sys, "argv", ["check-spec-drift.py", *args]),
            contextlib.redirect_stdout(out),
        ):
            code = drift.main()
        return code, out.getvalue(), json.loads(path.read_text()) if path.exists() else {}

    # A download that finishes inside the limits.

    def test_body_with_content_length(self):
        base = self.serve({"/spec": self.sized(b"hello spec")})
        self.assertEqual(self.fetch_within(base + "/spec"), b"hello spec")

    def test_chunked_body(self):
        body = bytes(range(256)) * 3
        base = self.serve({"/spec": self.chunked(body)})
        self.assertEqual(self.fetch_within(base + "/spec"), body)

    def test_body_without_length(self):
        base = self.serve({"/spec": self.unsized(b"until close")})
        self.assertEqual(self.fetch_within(base + "/spec"), b"until close")

    def test_empty_body(self):
        base = self.serve({"/spec": self.sized(b"")})
        self.assertEqual(self.fetch_within(base + "/spec"), b"")

    def test_redirect_is_followed(self):
        base = self.serve({"/old": self.redirect("/spec"), "/spec": self.sized(b"moved here")})
        self.assertEqual(self.fetch_within(base + "/old"), b"moved here")

    def test_body_of_exactly_the_limit(self):
        base = self.serve({"/spec": self.sized(b"x" * 8)})
        self.assertEqual(self.fetch_within(base + "/spec", max_bytes=8), b"x" * 8)

    def test_user_agent_is_sent(self):
        seen = []

        def route(h):
            seen.append(h.headers.get("User-Agent"))
            self.sized(b"ok")(h)

        base = self.serve({"/spec": route})
        self.fetch_within(base + "/spec")
        self.assertEqual(seen, [drift.UA])

    # A download that is cut off by the byte limit.

    def test_body_one_byte_over_the_limit(self):
        base = self.serve({"/spec": self.sized(b"x" * 9)})
        url = base + "/spec"
        with self.assertRaisesRegex(ValueError, r"exceeds 8 bytes") as caught:
            self.fetch_within(url, max_bytes=8)
        self.assertIn(url, str(caught.exception))

    def test_oversized_bodies_of_every_framing(self):
        body = b"x" * 100
        for name, route in (
            ("sized", self.sized(body)),
            ("chunked", self.chunked(body)),
            ("unsized", self.unsized(body)),
        ):
            base = self.serve({"/spec": route})
            with self.subTest(framing=name), self.assertRaisesRegex(ValueError, "exceeds 8 bytes"):
                self.fetch_within(base + "/spec", max_bytes=8)

    def test_reading_stops_at_the_limit(self):
        # The length check alone would also catch an oversized body, but only
        # after the whole body was read; with a body that never ends that
        # would be a wait for the deadline instead of an immediate failure.
        def endless(framing: str):
            def route(h):
                chunked = framing == "chunked"
                self.head(h, *([("Transfer-Encoding", "chunked")] if chunked else []))
                piece = b"x" * 512
                frame = b"200\r\n" + piece + b"\r\n" if chunked else piece
                while not self.stop.is_set():
                    h.wfile.write(frame)  # fails once the client hangs up

            return route

        for framing in ("unsized", "chunked"):
            base = self.serve({"/spec": endless(framing)})
            url = base + "/spec"
            with self.subTest(framing=framing):
                started = time.monotonic()
                with self.assertRaisesRegex(ValueError, "exceeds 1024 bytes"):
                    self.fetch_within(url, max_bytes=1024, timeout=2.0)
                self.assertLess(time.monotonic() - started, 1.5)

    def test_body_of_a_redirect_response_is_not_read(self):
        # urllib reads the body of a 3xx response before it follows Location,
        # with no limit of its own. Each code has its own handler method.
        total = 256 * 1024 * 1024
        # urllib follows 308 only from Python 3.11.
        codes = (301, 302, 303, 307) + ((308,) if sys.version_info >= (3, 11) else ())
        for code in codes:
            sent = []
            finished = threading.Event()

            def big_redirect(h, code=code, sent=sent, finished=finished):
                try:
                    self.head(h, ("Location", "/spec"), ("Content-Length", str(total)), status=code)
                    block = bytes(1024 * 1024)
                    sent.append(0)
                    for _ in range(total // len(block)):
                        h.wfile.write(block)
                        sent[0] += len(block)
                finally:
                    finished.set()

            base = self.serve({"/old": big_redirect, "/spec": self.sized(b"moved here")})
            with self.subTest(code=code):
                self.assertEqual(self.fetch_within(base + "/old"), b"moved here")
                self.assertTrue(finished.wait(10), "the server never noticed that the client hung up")
                # Socket buffers hold a few megabytes at most.
                self.assertLess(sent[0], total // 4)

    # A body that ends before the server said it would.

    def test_truncated_sized_body(self):
        base = self.serve({"/spec": self.sized(b"x" * 10, declared=200)})
        with self.assertRaises(http.client.IncompleteRead):
            self.fetch_within(base + "/spec")

    def test_truncated_chunked_body(self):
        def route(h):
            self.head(h, ("Transfer-Encoding", "chunked"))
            h.wfile.write(b"64\r\n" + b"x" * 10)  # promises 100 bytes, sends 10

        base = self.serve({"/spec": route})
        with self.assertRaises(http.client.IncompleteRead):
            self.fetch_within(base + "/spec")

    # The deadline covers the whole exchange, not one socket operation.

    def assert_deadline(self, url: str, timeout: float):
        started = time.monotonic()
        with self.assertRaisesRegex(TimeoutError, "deadline") as caught:
            self.fetch_within(url, timeout=timeout)
        self.assertLess(time.monotonic() - started, 5 * timeout + 2)
        self.assertIn(url, str(caught.exception))

    def test_slow_body_stops_at_the_deadline(self):
        # One byte every 50 ms never trips a per-read timeout of 300 ms.
        def route(h):
            self.head(h, ("Content-Length", "1000"))
            for _ in range(1000):
                h.wfile.write(b"x")
                if self.stop.wait(0.05):
                    return

        base = self.serve({"/spec": route})
        self.assert_deadline(base + "/spec", timeout=0.3)

    def test_slow_headers_stop_at_the_deadline(self):
        def route(h):
            h.wfile.write(b"HTTP/1.1 200 OK\r\n")
            for _ in range(90):  # http.client gives up after 100 header lines
                if self.stop.wait(0.05):
                    return
                h.wfile.write(b"X-Pad: 1\r\n")

        base = self.serve({"/spec": route})
        self.assert_deadline(base + "/spec", timeout=0.3)

    def test_slow_redirect_chain_stops_at_the_deadline(self):
        def hop(target: str):
            def route(h):
                if self.stop.wait(0.25):
                    return
                self.redirect(target)(h)

            return route

        base = self.serve({
            "/r0": hop("/r1"), "/r1": hop("/r2"), "/r2": hop("/r3"),
            "/r3": hop("/r4"), "/r4": hop("/spec"), "/spec": self.sized(b"ok"),
        })
        self.assert_deadline(base + "/r0", timeout=0.6)

    def test_stalled_body_times_out(self):
        def route(h):
            self.head(h, ("Content-Length", "1"))
            self.stop.wait(10)

        base = self.serve({"/spec": route})
        started = time.monotonic()
        # The socket timeout and the deadline are both FETCH_TIMEOUT, so
        # either may report first. Before Python 3.10 the socket one is
        # socket.timeout, which is not a TimeoutError.
        with self.assertRaisesRegex((TimeoutError, socket.timeout), "deadline|timed out"):
            self.fetch_within(base + "/spec", timeout=0.1)
        self.assertLess(time.monotonic() - started, 3)

    def test_timeout_that_is_not_the_deadline_keeps_its_own_message(self):
        # A connect or read timeout is a different failure from the total
        # deadline, and the report must not call it one.
        with (
            mock.patch.object(urllib.request.OpenerDirector, "open", side_effect=TimeoutError("timed out")),
            self.assertRaisesRegex(TimeoutError, "^timed out$"),
        ):
            drift.fetch("https://example.invalid/spec")

    # What main() reports when a download fails.

    def test_main_reports_oversized_response_and_keeps_the_pin(self):
        base = self.serve({"/spec": self.sized(b"x" * 9)})
        url = base + "/spec"
        pins = {"test-source": {"sha256": "aaa", "version": "v1"}}
        code, out, after = self.check_main(url, "--update", pins=pins, max_bytes=8)
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^test-source\s+ERROR\b")
        self.assertIn(url, out)
        self.assertIn("exceeds 8 bytes", out)
        self.assertIn("Could not read: test-source", out)
        self.assertEqual(after, pins)

    def test_main_reports_deadline_and_keeps_the_pin(self):
        def route(h):
            self.head(h, ("Content-Length", "1000"))
            for _ in range(1000):
                h.wfile.write(b"x")
                if self.stop.wait(0.05):
                    return

        base = self.serve({"/spec": route})
        url = base + "/spec"
        pins = {"test-source": {"sha256": "aaa", "version": "v1"}}
        code, out, after = self.check_main(url, "--update", pins=pins, timeout=0.3)
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^test-source\s+ERROR\b")
        self.assertIn("deadline", out)
        # The message already names the URL; the report must not add it again.
        self.assertEqual(out.count(url), 1, out)
        self.assertEqual(after, pins)

    def test_main_names_the_url_of_a_timeout_and_of_a_truncated_body(self):
        url = "https://example.invalid/spec"
        reasons = (
            TimeoutError("timed out"),
            socket.timeout("timed out"),
            urllib.error.URLError(socket.timeout("timed out")),
            http.client.IncompleteRead(b"x" * 10, 190),
        )
        for exc in reasons:
            with (
                self.subTest(exc=repr(exc)),
                mock.patch.object(urllib.request.OpenerDirector, "open", side_effect=exc),
            ):
                code, out, _ = self.check_main(url)
            self.assertEqual(code, 1, out)
            self.assertRegex(out, r"(?m)^test-source\s+ERROR\s+" + re.escape(url) + ": ")

    def test_main_keeps_the_text_of_other_errors(self):
        url = "https://example.invalid/spec"
        error = urllib.error.HTTPError(url, 404, "Not Found", {}, None)
        with mock.patch.object(urllib.request.OpenerDirector, "open", side_effect=error):
            code, out, _ = self.check_main(url)
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^test-source +ERROR {2}HTTP Error 404: Not Found$")

    def test_main_names_the_url_once_in_the_size_error(self):
        base = self.serve({"/spec": self.sized(b"x" * 9)})
        url = base + "/spec"
        _, out, _ = self.check_main(url, max_bytes=8)
        self.assertEqual(out.count(url), 1, out)

    def test_main_hashes_a_downloaded_source(self):
        base = self.serve({"/spec": self.chunked(b"spec bytes")})
        code, out, _ = self.check_main(base + "/spec", pins={"test-source": {
            "sha256": hashlib.sha256(b"spec bytes").hexdigest(), "version": ""}})
        self.assertEqual(code, 0, out)
        self.assertRegex(out, r"(?m)^test-source\s+unchanged\b")


if __name__ == "__main__":
    unittest.main(verbosity=2)
