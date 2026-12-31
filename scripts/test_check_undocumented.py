#!/usr/bin/env python3
"""Offline tests of check-undocumented.py."""
import contextlib
import importlib.util
import io
import json
import pathlib
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

sys.dont_write_bytecode = True
HERE = pathlib.Path(__file__).resolve().parent
_spec = importlib.util.spec_from_file_location("check_undocumented", HERE / "check-undocumented.py")
cu = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(cu)


def op(*statuses):
    return {"responses": {s: {} for s in statuses}}


class Routes(unittest.TestCase):
    def test_statuses_of_every_spec_are_joined(self):
        a = {"paths": {"/x/{id}": {"get": op("200", "404"), "parameters": []}, "/y": {"post": op("201")}}}
        b = {"paths": {"/x/{id}": {"get": op("400", "200"), "delete": op("204")}}}
        self.assertEqual(cu.routes([a, b]), {
            "GET /x/{id}": [200, 400, 404], "DELETE /x/{id}": [204], "POST /y": [201]})

    def test_a_query_in_the_path_is_dropped(self):
        spec = {"paths": {"/s?invoiceId={invoiceId}": {"get": op("200")}}}
        self.assertEqual(cu.routes([spec]), {"GET /s": [200]})

    def test_yaml_keys_may_be_numbers(self):
        self.assertEqual(cu.routes([{"paths": {"/s": {"get": {"responses": {200: {}}}}}}]), {"GET /s": [200]})

    def test_a_response_that_is_not_one_status_is_refused(self):
        for status in ("default", "4XX", "99", "600"):
            with self.subTest(status), self.assertRaises(ValueError):
                cu.routes([{"paths": {"/s": {"get": op("200", status)}}}])

    def test_an_operation_without_statuses_or_with_an_odd_path_is_refused(self):
        for paths in ({"/s": {"get": op()}}, {'/s"': {"get": op("200")}}, {"s": {"get": op("200")}}):
            with self.subTest(paths), self.assertRaises(ValueError):
                cu.routes([{"paths": paths}])


def answer(schema, status="200"):
    return {"responses": {status: {"content": {"application/json": {"schema": schema}}}}}


class Fields(unittest.TestCase):
    def test_every_place_of_a_field(self):
        row = {"properties": {"id": {}, "next": {"$ref": "#/components/schemas/Row"}}}
        spec = {"components": {"schemas": {"Row": row, "Rows": {"type": "array", "items": {"$ref": "#/components/schemas/Row"}}},
                               "responses": {"R": answer({"$ref": "#/components/schemas/Rows"})["responses"]["200"]}},
                "paths": {
                    "/list": {"get": {"responses": {"200": {"$ref": "#/components/responses/R"}}}},
                    "/all": {"get": answer({"allOf": [{"properties": {"a": {}}}, {"oneOf": [{"properties": {"b": {"items": {
                        "properties": {"c": {}}}}}}, {"properties": {"d": {}}}]}]}, "201")}}}
        self.assertEqual(cu.answers([spec]), {
            "GET /list": ["[].id", "[].next"], "GET /all": ["a", "b", "b[].c", "d"]})

    def test_the_fields_of_every_spec_are_joined(self):
        a = {"paths": {"/x": {"get": answer({"properties": {"a": {}}})}}}
        b = {"paths": {"/x?y={y}": {"get": {"responses": {200: {"schema": {"properties": {"b": {}}}}}}}}}
        self.assertEqual(cu.answers([a, b]), {"GET /x": ["a", "b"]})

    def test_errors_and_answers_without_fields_are_left_out(self):
        spec = {"paths": {"/x": {"get": answer({"properties": {"a": {}}}, "400")}, "/y": {"get": answer({"type": "string"})},
                          "/z": {"get": op("200")}, "/m": {"get": answer({"additionalProperties": {"properties": {"a": {}}}})}}}
        self.assertEqual(cu.answers([spec]), {})

    def test_an_odd_name_is_refused(self):
        for name in ('a"', "a.b", "", "a" * 65):
            with self.subTest(name), self.assertRaises(ValueError):
                cu.answers([{"paths": {"/x": {"get": answer({"properties": {name: {}}})}}}])


class SharedLists(unittest.TestCase):
    def test_good_lists(self):
        self.assertEqual(cu.shared_list("where.json", b'["GET /a/{id}", "webhook:statement"]'),
                         ["GET /a/{id}", "webhook:statement"])
        self.assertEqual(cu.shared_list("fields.json", b'["a_1", "b"]'), ["a_1", "b"])

    def test_bad_lists(self):
        bad = {
            "where.json": [b"{}", b"[]", b"[1]", b'["GET a"]', b'["TRACE /a"]', b'["GET /a\\"b"]', b'["GET /a\\nb"]',
                           b'["webhook:"]', b'["GET /b", "GET /a"]', b'["GET /a", "GET /a"]', b"nope"],
            "fields.json": [b'["a-b"]', b'["?"]', b'[""]', b'["' + b"a" * 65 + b'"]', b'["a\\n"]'],
        }
        for name, bodies in bad.items():
            for body in bodies:
                with self.subTest(body), self.assertRaises(ValueError):
                    cu.shared_list(name, body)


class Render(unittest.TestCase):
    def test_statuses_must_be_integers(self):
        for status in ("200", 200.0, True, None):
            with self.subTest(status), self.assertRaises(ValueError):
                cu.render({"GET /a": [status]}, ["GET /a"], ["id"])

    def test_a_spec_for_a_route_without_one_wins(self):
        self.assertIn('{"POST", "/api/handler", []int{200, 400}},',
                      cu.render({"POST /api/handler": [200, 400]}, ["GET /a"], ["id"]))


class Tree(unittest.TestCase):
    """The commands over a copy of the vendored files."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        self.spec = {"paths": {"/a": {"get": answer({"properties": {"id": {}}})}}}
        self.sha = {"one": "h1"}
        self.where, self.fields = b'[\n  "GET /a"\n]\n', b'[\n  "id"\n]\n'
        for path in ("testdata/undocumented", "internal/undoc"):
            (self.root / path).mkdir(parents=True)
        self.pins({"one": "h1"})
        patches = [
            mock.patch.object(cu, "ROOT", self.root),
            mock.patch.object(cu.drift, "SOURCES", {"one": ("https://x.invalid/", "json")}),
            mock.patch.object(cu.drift, "load", lambda name: (self.sha[name], b"", self.spec)),
            mock.patch.object(cu.drift, "fetch", self.fetch),
        ]
        for p in patches:
            p.start()
            self.addCleanup(p.stop)
        self.assertEqual(self.run_main("--update")[0], 0)

    def pins(self, pins):
        (self.root / "testdata/spec-checksums.json").write_text(
            json.dumps({k: {"sha256": v, "version": ""} for k, v in pins.items()}))

    def fetch(self, url):
        self.assertTrue(url.startswith(cu.UPSTREAM))
        return self.where if url.endswith("/where.json") else self.fields

    def run_main(self, *args):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            code = cu.main(list(args))
        return code, out.getvalue()

    def go(self):
        return (self.root / cu.GO_FILE).read_text()

    def test_the_offline_check_uses_no_network(self):
        with mock.patch.object(cu.drift, "fetch", side_effect=AssertionError), \
                mock.patch.object(cu.drift, "load", side_effect=AssertionError):
            self.assertEqual(self.run_main()[0], 0)

    def test_the_table_has_the_routes_without_a_spec(self):
        self.assertIn('{"GET", "/a", []int{200}},', self.go())
        self.assertIn('{"POST", "/api/handler", nil},', self.go())
        self.assertIn('\t"GET /a",\n', self.go())
        self.assertIn('\t"id",\n', self.go())

    def test_the_documented_fields_are_written(self):
        path = self.root / cu.ANSWERS
        self.assertEqual(json.loads(path.read_text()), {"GET /a": ["id"]})
        self.spec, self.sha = {"paths": {"/a": {"get": answer({"properties": {"b": {}}})}}}, {"one": "h2"}
        self.assertEqual(self.run_main("--update")[0], 1)  # not pinned
        self.assertEqual(json.loads(path.read_text()), {"GET /a": ["id"]})
        self.pins(self.sha)
        self.assertEqual(self.run_main("--update")[0], 0)
        self.assertEqual(json.loads(path.read_text()), {"GET /a": ["b"]})

    def test_every_edit_by_hand_fails_the_check(self):
        for name in (cu.GO_FILE, cu.SHARED + "/where.json", cu.SHARED + "/fields.json", cu.ENDPOINTS, cu.ANSWERS):
            path = self.root / name
            old = path.read_text()
            new = old.replace("/a", "/b").replace('"id"', '"ib"')
            self.assertNotEqual(old, new)
            path.write_text(new)
            with self.subTest(name):
                self.assertEqual(self.run_main()[0], 1)
            path.write_text(old)
            self.assertEqual(self.run_main()[0], 0)

    def test_emptied_answers_fail_the_check(self):
        (self.root / cu.ANSWERS).write_text("{}\n")
        code, out = self.run_main()
        self.assertEqual(code, 1)
        self.assertIn(cu.ANSWERS, out)

    def test_a_new_pin_needs_a_new_table(self):
        self.pins({"one": "h2"})
        code, out = self.run_main()
        self.assertEqual(code, 1)
        self.assertIn("one", out)
        self.pins({"one": "h1", "two": "h1"})
        self.assertEqual(self.run_main()[0], 1)

    def test_a_spec_that_is_not_pinned_fails_the_check(self):
        path = self.root / cu.ENDPOINTS
        table = json.loads(path.read_text())
        table["specs"]["extra"] = "h1"
        path.write_text(json.dumps(table))
        code, out = self.run_main()
        self.assertEqual(code, 1)
        self.assertIn("extra", out)

    def test_upstream(self):
        self.assertEqual(self.run_main("--upstream")[0], 0)
        self.where = b'[\n  "GET /a",\n  "POST /api/handler"\n]\n'
        code, out = self.run_main("--upstream")
        self.assertEqual(code, 1)
        self.assertIn("+ POST /api/handler", out)
        # An update of the list alone brings it into the Go file.
        self.assertEqual(self.run_main("--update")[0], 0)
        self.assertIn('\t"POST /api/handler",\n', self.go())
        self.assertEqual(self.run_main("--upstream")[0], 0)
        self.assertEqual(self.run_main()[0], 0)

    def test_upstream_that_cannot_be_read(self):
        with mock.patch.object(cu.drift, "fetch", side_effect=OSError("down")):
            self.assertEqual(self.run_main("--upstream")[0], 1)
            before = self.go()
            self.assertEqual(self.run_main("--update")[0], 1)
            self.assertEqual(self.go(), before)

    def test_a_bad_shared_list_is_not_written(self):
        self.where = b'["GET /a\\"; panic(1)"]'
        before = self.go()
        self.assertEqual(self.run_main("--update")[0], 1)
        self.assertEqual(self.go(), before)
        self.assertEqual(self.run_main()[0], 0)

    def test_a_drifted_spec_keeps_the_old_statuses_but_not_the_old_list(self):
        self.sha = {"one": "h2"}
        self.spec = {"paths": {"/a": {"get": op("200", "409")}}}
        self.where = b'[\n  "GET /a",\n  "webhook:x"\n]\n'
        code, out = self.run_main("--update")
        self.assertEqual(code, 1)
        self.assertIn("check-spec-drift.py --update", out)
        self.assertNotIn("409", self.go())
        self.assertIn('\t"webhook:x",\n', self.go())
        self.assertEqual(self.run_main()[0], 0)
        self.pins({"one": "h2"})
        self.assertEqual(self.run_main("--update")[0], 0)
        self.assertIn("[]int{200, 409}", self.go())

    def test_unknown_arguments(self):
        with self.assertRaises(SystemExit), contextlib.redirect_stderr(io.StringIO()):
            self.run_main("--updaet")


class Repository(unittest.TestCase):
    def test_the_files_of_this_repository(self):
        done = subprocess.run([sys.executable, str(HERE / "check-undocumented.py")], capture_output=True, text=True, check=False)
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)


if __name__ == "__main__":
    unittest.main()
