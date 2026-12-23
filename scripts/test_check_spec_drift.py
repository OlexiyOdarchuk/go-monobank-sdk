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

    def test_status_column_lines_up_for_long_names(self):
        self.write_pins({"a": pin("aaa"), "a-source-with-a-long-name": pin("bbb")})
        code, out = self.run_script({"a": "aaa", "a-source-with-a-long-name": "bbb"})
        self.assertEqual(code, 0, out)
        columns = {line.index("unchanged") for line in out.splitlines()}
        self.assertEqual(len(columns), 1, out)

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


class JsLiteralTest(unittest.TestCase):
    """js_literal() reads an object literal of a minified bundle as data.

    The expected values come from the JavaScript rules for literals, not from
    the implementation.
    """

    def parse(self, text: str):
        value, end = drift.js_literal(text, 0)
        self.assertEqual(end, len(text), "the literal must be read to its end")
        return value

    def test_objects_and_keys(self):
        self.assertEqual(self.parse("{}"), {})
        self.assertEqual(self.parse("{a:1,b:\"x\"}"), {"a": 1, "b": "x"})
        self.assertEqual(
            self.parse("{\"a-b\":1,'c':2,200:3,$x:4,_y:5,\u0436:6}"),
            {"a-b": 1, "c": 2, "200": 3, "$x": 4, "_y": 5, "\u0436": 6},
        )
        self.assertEqual(self.parse("{\n a : 1 ,\tb : [ 2 ] }"), {"a": 1, "b": [2]})
        self.assertEqual(self.parse("{a:1,}"), {"a": 1})  # a trailing comma is legal
        self.assertEqual(self.parse("{a:1,a:2}"), {"a": 2})  # the last duplicate wins
        self.assertEqual(self.parse("{__proto__:null}"), {"__proto__": None})

    def test_arrays(self):
        self.assertEqual(self.parse("[]"), [])
        self.assertEqual(self.parse("[1,\"a\",[2],{}]"), [1, "a", [2], {}])
        self.assertEqual(self.parse("[1,2,]"), [1, 2])

    def test_a_byte_order_mark_is_whitespace(self):
        # As in JavaScript, where U+FEFF is white space.
        self.assertEqual(drift.js_literal("\ufeff{a:1}", 0), ({"a": 1}, 6))
        self.assertEqual(self.parse("{a:\ufeff1\ufeff,\ufeffb:2}"), {"a": 1, "b": 2})

    def test_end_and_start_offsets(self):
        self.assertEqual(drift.js_literal("{a:1},rest", 0), ({"a": 1}, 5))
        self.assertEqual(drift.js_literal("var n={a:[1]};", 6), ({"a": [1]}, 13))

    def test_keywords_and_minified_booleans(self):
        self.assertEqual(self.parse("[true,false,null,!0,!1]"), [True, False, None, True, False])
        self.assertIs(self.parse("!0"), True)
        self.assertIs(self.parse("!1"), False)

    def test_whole_numbers_become_integers(self):
        # JavaScript has one number type, so 5e3, 5000 and 5000.0 are the same
        # value. Python would make the first and the last a float and print
        # 5000.0, which changes the hash of the same object.
        for text in ("5e3", "5000", "5000.0", "5E3", "50e2", "5000.00", "5000.", "0x1388"):
            with self.subTest(text=text):
                value = self.parse(text)
                self.assertEqual(value, 5000)
                self.assertIs(type(value), int)
        for text, expected in (("0", 0), ("0.0", 0), ("-3", -3), ("-3.0", -3), ("1e0", 1)):
            with self.subTest(text=text):
                value = self.parse(text)
                self.assertEqual(value, expected)
                self.assertIs(type(value), int)

    def test_fractions_stay_floats(self):
        for text, expected in (("1.5", 1.5), (".5", 0.5), ("25e-1", 2.5), ("-0.25", -0.25), ("1.5e1", 15)):
            with self.subTest(text=text):
                self.assertEqual(self.parse(text), expected)
        self.assertIs(type(self.parse("1.5")), float)
        self.assertIs(type(self.parse("1.5e1")), int)  # 15 is whole

    def test_same_object_with_every_spelling_of_a_number_has_one_form(self):
        forms = {
            json.dumps(self.parse("{a:{example:%s}}" % n), sort_keys=True)
            for n in ("5e3", "5000", "5000.0")
        }
        self.assertEqual(forms, {'{"a": {"example": 5000}}'})

    def test_string_escapes(self):
        cases = {
            r'"\n"': "\n", r'"\t\r\b\f\v"': "\t\r\b\f\v", r'"\0"': "\0",
            r'"\x41"': "A", r'"\u0041"': "A", r'"\u{1F600}"': "\U0001F600",
            r'"\ud83d\ude00"': "\U0001F600", r'"\\"': "\\", r'"\""': '"', r"'\''": "'",
            r'"\/"': "/", r'"\q"': "q", '"a\\\nb"': "ab", '"a\\\r\nb"': "ab",
            '"\u041f\u0440\u0438\u0432\u0456\u0442"': "\u041f\u0440\u0438\u0432\u0456\u0442",
            "'a\"b'": 'a"b', '"a\u2028b"': "a\u2028b",
        }
        for text, expected in cases.items():
            with self.subTest(text=text):
                self.assertEqual(self.parse(text), expected)

    def test_template_literals(self):
        cases = {
            "`a\nb`": "a\nb", "`a\r\nb`": "a\nb", "`a\rb`": "a\nb", r"`\``": "`",
            r"`\${x}`": "${x}", "`a$b`": "a$b", "`a{b}`": "a{b}", "``": "",
            "`a\\\nb`": "ab", '`"q" \'s\'`': "\"q\" 's'",
        }
        for text, expected in cases.items():
            with self.subTest(text=text):
                self.assertEqual(self.parse(text), expected)

    def test_values_that_are_not_data_are_refused(self):
        for text in (
            "{a:b}", "{a:1+2}", "{a:f()}", "{a:void 0}", "{a:undefined}", "{a:NaN}",
            "{a:-}", "{a:-x}", "{a:1/0}", "{...x}", "{a}", "{[a]:1}", "{a(){}}",
            "{get a(){return 1}}", "[...x]", "[1,,2]", "{a:1,,b:2}", '{"a":1 "b":2}', "{a 1}", "{a:1 b:2}",
            "{a:1", "[1", "{a:", "", "   ", "}", "{a:/re/}",
            '"abc', "'a\nb'", '"a\nb"', "`a${b}`", "`abc",
            "{a:01}", "{a:1_000}", "{a:1n}", "{a:1e}", "{a:0x}", "{a:1..2}",
            r'{a:"\u12"}', r'{a:"\x4"}', r'{a:"\u{110000}"}', r'{a:"\u{}"}',
            r'{a:"\ud83d"}', r'{a:"\ude00"}', r'{a:"\ud83dx"}', r'{a:"\1"}',
            r'{a:"\ud83d\u0041"}', r'{a:"\ud83d\ud83d"}',
            "{01:1}", "{1.5:1}", "{1e3:1}", "{a-b:1}", "{a b:1}",
            "{a:1e999}", "{a:-1e999}",
        ):
            with self.subTest(text=text), self.assertRaises(ValueError):
                drift.js_literal(text, 0)

    def test_a_literal_must_end_where_the_token_ends(self):
        # At top level nothing after the value checks that it is whole.
        for text in ("01", "1_000", "1n", "1e", "5x", "1..2", "1.5.2", "0x", "!0x", "!0.x", "!2", "truex", "nullx"):
            with self.subTest(text=text), self.assertRaises(ValueError):
                drift.js_literal(text, 0)
        self.assertEqual(drift.js_literal("5,", 0), (5, 1))
        self.assertEqual(drift.js_literal("!0,", 0), (True, 2))

    def test_the_error_names_the_offset(self):
        with self.assertRaisesRegex(ValueError, r"offset 3\b"):
            drift.js_literal("{a:b}", 0)

    def test_deep_nesting_is_an_error_not_a_crash(self):
        with self.assertRaises(ValueError):
            drift.js_literal("[" * 100000, 0)


# A trimmed copy of what the portal serves: one file with several specs as
# `var n={...},s={...}` and the code that exports them. Written by hand from
# the structure of openapi-data-*.js, so every spec has a title, a path, a
# minified number (5e3), a boolean (!0), a template literal and a numeric key.
ACQUIRING_JS = (
    'n={openapi:"3.0.3",servers:[{url:"https://api.monobank.ua"}],'
    'info:{title:"Acquiring",version:"v2412",description:`First line\n\nSecond [link](https://example.invalid/a).`},'
    'paths:{"/api/merchant/invoice/create":{post:{operationId:"invoice-create",summary:"\u0421\u0442\u0432\u043e\u0440\u0435\u043d\u043d\u044f",'
    'parameters:[{name:"X-Token",in:"header",required:!0,schema:{type:"string"}}],'
    'requestBody:{content:{"application/json":{schema:{type:"object",properties:{amount:{type:"integer",format:"int64",example:%s}}}}}},'
    'responses:{200:{description:"OK"}}}},'
    '"/api/merchant/invoice/status?invoiceId={invoiceId}":{get:{deprecated:!1}}}}'
)
MONOBANK_JS = (
    'r={openapi:"3.0.3",servers:[{url:"https://api.monobank.ua"}],'
    'info:{title:"Monobank open API",version:"v2303"},'
    'paths:{"/bank/currency":{get:{summary:"Rates",responses:{200:{description:"OK"}}}}}}'
)
OTHER_JS = (
    's={openapi:"3.0.3",info:{title:"Checkout",version:"106"},'
    'paths:{"/personal/checkout/order":{post:{}}}}'
)
# The same title with another set of paths: an older Acquiring spec.
OLD_ACQUIRING_JS = 'o={openapi:"3.0.3",info:{title:"Acquiring",version:"v2410"},paths:{"/api/merchant/invoice/status":{get:{}}}}'
# What follows the specs in the file: code that is not a literal.
BUNDLE_TAIL = (
    ',t=n.openapi;const b=Object.freeze(Object.defineProperty({__proto__:null,default:t,paths:n.paths},'
    'Symbol.toStringTag,{value:"Module"}));export{s as a,r as b,n as d};'
)


def acquiring_js(example: str = "5e3") -> str:
    return ACQUIRING_JS % example


def bundle_js(example: str = "5e3", *specs: str) -> str:
    """One openapi-data file: Acquiring (unless specs are given), then the others."""
    parts = specs or (acquiring_js(example), OTHER_JS, MONOBANK_JS)
    return "var " + ",".join(parts) + BUNDLE_TAIL


# The same Acquiring spec as data. The 5e3 of the file is 5000 here, written
# without the help of the parser.
ACQUIRING_SPEC = {
    "openapi": "3.0.3",
    "servers": [{"url": "https://api.monobank.ua"}],
    "info": {
        "title": "Acquiring",
        "version": "v2412",
        "description": "First line\n\nSecond [link](https://example.invalid/a).",
    },
    "paths": {
        "/api/merchant/invoice/create": {"post": {
            "operationId": "invoice-create",
            "summary": "\u0421\u0442\u0432\u043e\u0440\u0435\u043d\u043d\u044f",
            "parameters": [{"name": "X-Token", "in": "header", "required": True, "schema": {"type": "string"}}],
            "requestBody": {"content": {"application/json": {"schema": {
                "type": "object",
                "properties": {"amount": {"type": "integer", "format": "int64", "example": 5000}},
            }}}},
            "responses": {"200": {"description": "OK"}},
        }},
        "/api/merchant/invoice/status?invoiceId={invoiceId}": {"get": {"deprecated": False}},
    },
}
MONOBANK_SPEC = {
    "openapi": "3.0.3",
    "servers": [{"url": "https://api.monobank.ua"}],
    "info": {"title": "Monobank open API", "version": "v2303"},
    "paths": {"/bank/currency": {"get": {"summary": "Rates", "responses": {"200": {"description": "OK"}}}}},
}


def canonical_sha(spec: dict) -> str:
    return hashlib.sha256(json.dumps(spec, sort_keys=True, ensure_ascii=False).encode()).hexdigest()


ACQUIRING_SELECTOR = ("Acquiring", "/api/merchant/invoice/create")
MONOBANK_SELECTOR = ("Monobank open API", "/bank/currency")


class SourceEndTest(unittest.TestCase):
    """_source_end(): where the bracket that opens at text[start] closes."""

    def check(self, text: str, end: int | None = None, start: int = 0):
        """The bracket at text[start] closes at end; None means at the very end of the text."""
        self.assertEqual(drift._source_end(text, start), len(text) if end is None else end, text)

    def test_the_end_is_the_index_after_the_closing_bracket(self):
        self.check("{a:[1,(2)],b:{}}x", 16)
        self.check("[{}]", 4)
        self.check("({})", 4)
        self.check("x{y}z", 4, start=1)

    def test_a_bracket_that_never_closes_ends_at_the_end_of_the_text(self):
        for text in ("{", "{a:[1", "{a:", "{a:(}"):
            with self.subTest(text=text):
                self.check(text)

    def test_brackets_in_strings_do_not_count(self):
        self.check('{a:"}",b:\'}\',c:"\\"}"}')
        self.check("{a:'\\'}'}")
        self.check('{a:"{{{"}')

    def test_template_literals(self):
        self.check("{a:`}`}")
        self.check("{a:`\\`}`}")
        self.check("{a:`$}`}")
        self.check("{a:`$}`}x", 8)
        self.check("{a:`${1}`}")
        self.check("{a:`${1}`}x", 10)
        self.check("{a:`${{b:1}.b}x`,c:2}")

    def test_a_template_in_a_substitution_of_a_template(self):
        # The inner template closes with the second backtick, not the first
        # one after `${`; the brackets between belong to the code of the
        # substitution.
        self.check("{a:`${f(`}`)}`}")
        self.check("{a:`x${`${`}`}`}y`}")
        self.check("{a:`${`}`}`,b:1}")
        self.check("{a:`${'`'}`}")
        self.check('{a:`${"`"}`,b:`}`}')
        self.check("{a:`${/* ` */ 1}`}")
        self.check("{a:`${ // `\n1}`}")

    def test_a_template_with_several_substitutions(self):
        self.check("{a:`${1}${f(`}`)}`}")
        self.check("{a:`x${1}y${2}z`,b:{c:2}}")

    def test_brackets_of_a_substitution_are_counted_in_it(self):
        # The `}` that ends `{b:1}` is code of the substitution, not its end:
        # the template after it, with a `}` in it, is still inside.
        self.check("{a:`${{b:1}.b+`}`}`,c:1}")
        self.check("{a:`${[1].map(x=>(x))}`,b:[2]}")

    def test_a_substitution_that_never_closes_ends_at_the_end_of_the_text(self):
        self.check("{a:`${ f(")
        self.check("{a:`${ f(`}`)")

    def test_deeply_nested_substitutions_are_not_a_crash(self):
        depth = 20000
        self.check("{a:" + "`${" * depth + "1" + "}`" * depth + "}")
        self.check("{a:" + "`${" * depth)

    def test_a_block_comment_hides_its_brackets(self):
        self.check("{/* } */a:1}")
        self.check("{/** } **/a:1}")
        self.check("{/* ` */a:1}")

    def test_a_block_comment_that_never_closes_ends_at_the_end_of_the_text(self):
        self.check("{/* never closed }")
        self.check("{/*")
        self.check("{a:1}/* closed after the bracket", 5)

    def test_a_block_comment_does_not_close_on_its_own_slash(self):
        # `/*/` is a comment that has only started: its `*` is not the one
        # of a closing `*/`.
        self.check("{/*/ } */}")
        self.check("{/*/ */}")

    def test_a_line_comment_hides_its_brackets_up_to_the_line_break(self):
        self.check("{// }\n}")
        self.check("{// }\r\n}")
        self.check("{// `\n}")

    def test_a_line_comment_that_never_ends_runs_to_the_end_of_the_text(self):
        self.check("{// never ended }")
        self.check("{//")
        self.check("{a:1}// no line break", 5)

    def test_a_slash_that_starts_no_comment_is_code(self):
        self.check("{a:4/2,b:6/ 3}")
        # The slash that closes a comment is not the start of the next one.
        self.check("{a:4/*c*//2}x", 12)


class BundleSpecTest(unittest.TestCase):
    """bundle_spec(): pick one spec out of the text of openapi-data-*.js."""

    def test_picks_the_spec_by_title_and_path(self):
        files = [bundle_js()]
        self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)
        self.assertEqual(drift.bundle_spec(files, *MONOBANK_SELECTOR), MONOBANK_SPEC)

    def test_position_and_declaration_do_not_matter(self):
        reordered = bundle_js("5e3", OTHER_JS, MONOBANK_JS, acquiring_js())
        self.assertEqual(drift.bundle_spec([reordered], *ACQUIRING_SELECTOR), ACQUIRING_SPEC)
        self.assertEqual(drift.bundle_spec([reordered.replace("var ", "const ", 1)], *ACQUIRING_SELECTOR),
                         ACQUIRING_SPEC)
        spaced = bundle_js().replace("n={", "n = {", 1)
        self.assertEqual(drift.bundle_spec([spaced], *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def test_the_version_does_not_select(self):
        newer = bundle_js().replace("v2412", "v9999")
        spec = drift.bundle_spec([newer], *ACQUIRING_SELECTOR)
        self.assertEqual(spec["info"]["version"], "v9999")

    def test_a_spec_found_in_one_of_several_files(self):
        files = ["export const x={a:1};", bundle_js(), "let y=2;"]
        self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def test_title_alone_or_path_alone_does_not_match(self):
        # The old spec has the title but not the path; the checkout spec has
        # neither; a decoy has the path under another title.
        decoy = (
            'd={openapi:"3.0.3",info:{title:"Something else",version:"1"},'
            'paths:{"/api/merchant/invoice/create":{post:{}}}}'
        )
        only_old = bundle_js("5e3", OLD_ACQUIRING_JS, OTHER_JS, decoy)
        with self.assertRaisesRegex(ValueError, "Acquiring"):
            drift.bundle_spec([only_old], *ACQUIRING_SELECTOR)
        with_both = bundle_js("5e3", OLD_ACQUIRING_JS, decoy, acquiring_js())
        self.assertEqual(drift.bundle_spec([with_both], *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def test_title_and_path_are_read_from_the_top_level_only(self):
        # A title or a path of a nested object, or the words inside a string,
        # do not make a spec.
        nested = (
            'n={openapi:"3.0.3",info:{title:"Other"},components:{info:{title:"Acquiring"}},'
            'paths:{"/x":{post:{description:"/api/merchant/invoice/create",paths:{"/api/merchant/invoice/create":{}}}}}}'
        )
        with self.assertRaises(ValueError):
            drift.bundle_spec([bundle_js("5e3", nested)], *ACQUIRING_SELECTOR)

    def test_missing_object_is_an_error_that_names_the_selector(self):
        for files in ([], [""], ["export{};"], [bundle_js("5e3", OTHER_JS, MONOBANK_JS)]):
            with self.subTest(files=files), self.assertRaises(ValueError) as caught:
                drift.bundle_spec(files, *ACQUIRING_SELECTOR)
            self.assertIn("Acquiring", str(caught.exception))
            self.assertIn("/api/merchant/invoice/create", str(caught.exception))

    def test_a_literal_that_is_not_data_is_skipped_but_reported(self):
        # The target is the literal that cannot be read: nothing is guessed.
        broken = acquiring_js().replace("example:5e3", "example:compute()")
        with self.assertRaisesRegex(ValueError, r"could not be read as data"):
            drift.bundle_spec([bundle_js("5e3", broken, OTHER_JS)], *ACQUIRING_SELECTOR)
        # An unrelated literal that is not data does not hide the target.
        unrelated = "u={a:compute()}"
        files = [bundle_js("5e3", unrelated, acquiring_js())]
        self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    # Ways for a newer copy of the spec to stop being plain data.
    UNREADABLE_EDITS = {
        "identifier": ("servers:[", "x:SHARED,servers:["),
        "comment": ("n={openapi", "n={/*c*/openapi"),
        "line comment": ("n={openapi", "n={//c\nopenapi"),
        "substitution": ("First line", "First ${line}"),
        "spread": ("n={openapi", "n={...rest,openapi"),
        "shorthand": ("n={openapi", "n={shorthand,openapi"),
        "call": ("example:%s", "example:Number(5)"),
    }

    def newer_copy(self, edit: str) -> str:
        old, new = self.UNREADABLE_EDITS[edit]
        text = acquiring_js().replace("v2412", "v2500")
        old = old.replace("%s", "5e3")
        new = new.replace("%s", "5e3")
        self.assertEqual(text.count(old), 1, edit)
        return "x=" + text.replace(old, new)[2:]

    def test_an_unreadable_copy_of_the_spec_is_an_error_even_if_another_copy_reads(self):
        # The readable copy is the older one: reporting it would hide the newer.
        for edit in self.UNREADABLE_EDITS:
            newer = self.newer_copy(edit)
            for order in ((acquiring_js(), newer), (newer, acquiring_js())):
                with self.subTest(edit=edit, newer_first=order[0] is newer):
                    with self.assertRaisesRegex(ValueError, r"mentions .*could not be read as data"):
                        drift.bundle_spec([bundle_js("5e3", *order)], *ACQUIRING_SELECTOR)

    def test_an_unreadable_copy_in_another_file_is_an_error_too(self):
        with self.assertRaisesRegex(ValueError, "could not be read as data"):
            drift.bundle_spec([bundle_js(), "var " + self.newer_copy("identifier")], *ACQUIRING_SELECTOR)

    def test_the_title_or_the_path_alone_is_enough_to_mention_the_spec(self):
        by_title = 'u={a:compute(),info:{title:"Acquiring"}}'
        by_path = 'u={a:compute(),paths:{"/api/merchant/invoice/create":{}}}'
        for literal in (by_title, by_path, by_title.replace('"', "'"), by_title.replace('"', "`"),
                        by_path.replace('"', "'")):
            with self.subTest(literal=literal), self.assertRaisesRegex(ValueError, "mentions"):
                drift.bundle_spec([bundle_js("5e3", acquiring_js(), literal)], *ACQUIRING_SELECTOR)

    def test_an_unreadable_literal_that_does_not_mention_the_spec_is_skipped(self):
        unrelated = (
            'u={a:compute()}',
            'u={a:compute(),description:"About Acquiring in general"}',
            'u={a:compute(),note:"/api/merchant/invoice/create is described elsewhere"}',
            'u={a:compute(),other:"Acquiring2",paths:{"/api/merchant/invoice/create2":{}}}',
        )
        for literal in unrelated:
            for order in ((literal, acquiring_js()), (acquiring_js(), literal)):
                with self.subTest(literal=literal):
                    files = [bundle_js("5e3", *order)]
                    self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def test_where_an_unreadable_literal_ends_is_read_as_source(self):
        # Brackets in strings, templates and comments do not count. If they
        # did, this literal would run into the spec after it, and the spec
        # would look like part of it.
        noisy = ('u={a:compute(),s:"{{{(",t:\'[[[\',c:`}`,/* { */d:1,// {\n'
                 'e:"\\"{",f:`\\`{`}')
        files = [bundle_js("5e3", noisy, acquiring_js())]
        self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)
        # And in the other direction: brackets in strings must not cut the
        # literal short, before the title it mentions.
        cut_short = 'u={s:"}}})",a:compute(),/* ) */info:{title:"Acquiring"}}'
        with self.assertRaisesRegex(ValueError, "mentions"):
            drift.bundle_spec([bundle_js("5e3", cut_short, acquiring_js())], *ACQUIRING_SELECTOR)

    def test_a_literal_that_never_closes_is_read_to_the_end_of_the_file(self):
        # Nothing is known about where it stops, so what follows may be part
        # of it; the spec after it counts as mentioned.
        files = ["var u={a:compute()," + acquiring_js()]
        with self.assertRaisesRegex(ValueError, "mentions"):
            drift.bundle_spec(files, *ACQUIRING_SELECTOR)

    def test_a_template_in_a_substitution_does_not_cut_the_literal_short(self):
        # The `}` inside the inner template is text. If it closed the literal,
        # the title after it would be out of reach and the copy skipped.
        literal = 'u={a:compute(),t:`${f(`}`)}`,info:{title:"Acquiring"}}'
        with self.assertRaisesRegex(ValueError, "mentions"):
            drift.bundle_spec([bundle_js("5e3", acquiring_js(), literal)], *ACQUIRING_SELECTOR)

    def test_a_comment_that_never_ends_hides_the_rest_of_the_file(self):
        # What the comment covers is part of the literal as far as anyone can
        # tell, so a mention in it counts.
        for opening in ("/*", "//"):
            literal = 'u={a:compute(),' + opening + ' info:{title:"Acquiring"}}'
            with self.subTest(opening=opening), self.assertRaisesRegex(ValueError, "mentions"):
                drift.bundle_spec(["var " + acquiring_js() + "," + literal], *ACQUIRING_SELECTOR)

    def test_a_block_comment_opened_with_a_slash_star_slash_is_not_closed_by_it(self):
        literal = 'u={a:compute(),/*/ } */info:{title:"Acquiring"}}'
        with self.assertRaisesRegex(ValueError, "mentions"):
            drift.bundle_spec([bundle_js("5e3", acquiring_js(), literal)], *ACQUIRING_SELECTOR)

    def escaped_acquiring_js(self) -> str:
        """The Acquiring spec with its title and the path written with escapes."""
        text = (acquiring_js().replace('"Acquiring"', '"\\u0041cquiring"')
                .replace('"/api/merchant/invoice/create"', '"/api/merchant/invoice/\\u0063reate"'))
        self.assertNotIn('"Acquiring"', text)
        self.assertNotIn('"/api/merchant/invoice/create"', text)
        return text

    def test_the_scan_resumes_after_the_start_of_an_unreadable_literal(self):
        # A spec assigned inside a literal that cannot be read is found. The
        # title and the path are written with escapes, which the mention rule
        # does not see (documented), so the outer literal is not an error.
        outer = "u={a:compute(),s:" + self.escaped_acquiring_js() + "}"
        self.assertEqual(drift.bundle_spec(["var " + outer], *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def unreadable_literals(self, count: int) -> list[str]:
        return [f"u{i}={{a:compute()}}" for i in range(count)]

    def test_up_to_the_cap_of_unreadable_literals_are_skipped(self):
        files = [bundle_js("5e3", acquiring_js(), *self.unreadable_literals(drift.MAX_UNREADABLE))]
        self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def test_more_unreadable_literals_than_the_cap_are_an_error(self):
        cap, many = drift.MAX_UNREADABLE, self.unreadable_literals(drift.MAX_UNREADABLE + 1)
        half = self.unreadable_literals(cap // 2 + 1)
        for name, files in {
            "after the spec": [bundle_js("5e3", acquiring_js(), *many)],
            "before the spec": [bundle_js("5e3", *many, acquiring_js())],
            "in no spec's file": [bundle_js(), "var " + ",".join(many)],
            "in two files": [bundle_js("5e3", acquiring_js(), *half), "var " + ",".join(half)],
        }.items():
            with self.subTest(name), self.assertRaisesRegex(ValueError, rf"more than {cap} object literals"):
                drift.bundle_spec(files, *ACQUIRING_SELECTOR)

    def test_the_header_names_the_cap(self):
        self.assertIn(f"MAX_UNREADABLE ({drift.MAX_UNREADABLE})", drift.__doc__)
        self.assertTrue(100 <= drift.MAX_UNREADABLE <= 1000, "a few hundred")

    def test_the_work_on_unreadable_literals_is_bounded_by_the_cap(self):
        # Every literal that cannot be read and never closes is measured to the
        # end of the file; without the cap that is the number of them times
        # the size of the file.
        cap = drift.MAX_UNREADABLE
        hostile = "var " + "a={x:y," * (cap * 3) + "z" * 2000
        with (mock.patch.object(drift, "_source_end", wraps=drift._source_end) as measured,
              self.assertRaisesRegex(ValueError, "more than")):
            drift.bundle_spec([hostile], *ACQUIRING_SELECTOR)
        self.assertLessEqual(measured.call_count, cap)

    # The reader has limits that leave a newer copy unseen, so an older
    # readable copy is returned. They are listed in the header of the script;
    # these tests pin what the header says.
    def test_documented_limit_a_regular_expression_can_end_the_measure_too_early(self):
        # A bracket, a quote or a backtick in a regular expression is read as
        # code and cuts the literal short, before the title that follows it.
        for name, literal in (
            ("bracket", 'u={a:compute(),r:/[}]/,info:{title:"Acquiring"}}'),
            ("quote", 'u={a:compute(),r:/"/,x:"}",info:{title:"Acquiring"}}'),
            ("backtick", 'u={a:compute(),r:/`/,x:`}`,info:{title:"Acquiring"}}'),
        ):
            with self.subTest(name):
                files = [bundle_js("5e3", acquiring_js(), literal)]
                self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def test_documented_limit_a_regular_expression_can_end_the_measure_too_late(self):
        # An opening bracket in a regular expression, or a `//` in one (as in
        # `/a\//`: an escaped slash, then the closing one), is read as code, so
        # the measure runs on into the copy next to it, whose title counts as
        # a mention.
        for name, regex in (("bracket", "/[{]/"), ("double slash", r"/a\//")):
            literal = "u={a:compute(),r:" + regex + "}"
            with self.subTest(name), self.assertRaisesRegex(ValueError, "mentions"):
                drift.bundle_spec([bundle_js("5e3", literal, acquiring_js())], *ACQUIRING_SELECTOR)

    def test_documented_limit_a_spec_split_across_variables_is_not_seen(self):
        literal = 'x={openapi:"3.0.3",info:I,paths:Q}'
        files = [bundle_js("5e3", acquiring_js(), literal)]
        self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def test_documented_limit_escapes_hide_a_copy_that_cannot_be_read_only(self):
        # A copy that reads is decoded, so its escaped title and path match
        # as usual, and two different ones are as ambiguous as any two.
        escaped = self.escaped_acquiring_js()
        self.assertEqual(drift.bundle_spec(["var " + escaped], *ACQUIRING_SELECTOR), ACQUIRING_SPEC)
        newer = "x=" + escaped.replace("v2412", "v2413")[2:]
        with self.assertRaisesRegex(ValueError, "more than one"):
            drift.bundle_spec([bundle_js("5e3", acquiring_js(), newer)], *ACQUIRING_SELECTOR)

    def test_documented_limit_spellings_the_mention_rule_does_not_see(self):
        for name, title, path in (
            ("escapes", r'"\u0041cquiring"', r'"/api/merchant/invoice/\u0063reate"'),
            ("pieces", '"Acqui"+"ring"', '"/api/merchant/invoice/"+"create"'),
            ("a space inside the quotes", '"Acquiring "', '"/api/merchant/invoice/create "'),
        ):
            literal = "x={a:compute(),info:{title:" + title + "},paths:{" + path + ":{}}}"
            with self.subTest(name):
                files = [bundle_js("5e3", acquiring_js(), literal)]
                self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def test_the_scan_does_not_resume_inside_a_literal_it_read(self):
        # A string of a readable literal that looks like a spec assignment is
        # text, not a spec.
        inner = ('n={openapi:"3.0.3",info:{title:"Acquiring"},paths:{"/api/merchant/invoice/create":{}}}')
        outer = 's={openapi:"3.0.3",info:{title:"Other",version:"1"},paths:{},description:`' + inner + '`}'
        with self.assertRaisesRegex(ValueError, "no object"):
            drift.bundle_spec([bundle_js("5e3", outer)], *ACQUIRING_SELECTOR)

    def test_paths_must_be_an_object(self):
        # `path in paths` is also true for a list that holds the path and for
        # a string that contains it.
        for paths in ('["/api/merchant/invoice/create"]', '"/api/merchant/invoice/create"', "null"):
            decoy = 'd={openapi:"3.0.3",info:{title:"Acquiring"},paths:%s}' % paths
            with self.subTest(paths=paths), self.assertRaisesRegex(ValueError, "no object"):
                drift.bundle_spec([bundle_js("5e3", decoy)], *ACQUIRING_SELECTOR)

    def test_two_different_specs_are_ambiguous(self):
        other = acquiring_js().replace("v2412", "v2413")
        with self.assertRaisesRegex(ValueError, "more than one"):
            drift.bundle_spec([bundle_js("5e3", acquiring_js(), "x=" + other[2:])], *ACQUIRING_SELECTOR)

    def test_the_same_spec_twice_is_not_ambiguous(self):
        files = [bundle_js("5e3", acquiring_js(), "x=" + acquiring_js()[2:])]
        self.assertEqual(drift.bundle_spec(files, *ACQUIRING_SELECTOR), ACQUIRING_SPEC)
        self.assertEqual(drift.bundle_spec([bundle_js(), bundle_js()], *ACQUIRING_SELECTOR), ACQUIRING_SPEC)

    def test_braces_inside_strings_do_not_confuse_the_reader(self):
        # "{invoiceId}" in a path and "={" in a description.
        tricky = acquiring_js().replace("First line", "a={b} and \\\"{\\\"")
        spec = drift.bundle_spec([bundle_js("5e3", tricky)], *ACQUIRING_SELECTOR)
        self.assertEqual(spec["info"]["description"].split("\n")[0], 'a={b} and "{"')


class FakePortal:
    """The files of the portal by URL, and a fetch() that serves them."""

    HOST = "https://portal.invalid"
    PAGE = HOST + "/api-docs/acquiring"

    def __init__(self, bundle: str | None = None, *, page: str | None = None, index: str | None = None,
                 main: str | None = None, pages: str | None = None):
        self.files = {
            self.PAGE: page if page is not None else (
                '<html><head><link rel="preload" as="style" href="/assets/index-B64D_BmN.css">'
                '<script async type="module" src="/assets/index-Cxfofzp2.js"></script></head></html>'),
            self.HOST + "/assets/index-Cxfofzp2.js": index if index is not None else (
                'import{a as at}from"./main-6wa22j_I.js";const x=1;'),
            self.HOST + "/assets/main-6wa22j_I.js": main if main is not None else (
                'const r=[{name:"api-docs",path:"api-docs/:category(.*)*",'
                'component:()=>u(()=>import("./pages-api_docs-CKoSwvtK.js").then(d=>d.I),__vite__mapDeps([0,15]))}];'),
            self.HOST + "/assets/pages-api_docs-CKoSwvtK.js": pages if pages is not None else (
                'import{d as ca}from"./openapi-data-CWrRQ-LF.js";import{M as ua}from"./modal-base-BZpbHa-5.js";'),
            self.HOST + "/assets/openapi-data-CWrRQ-LF.js": bundle if bundle is not None else bundle_js(),
        }
        # The monobank section is another page of the same application.
        self.files[self.HOST + "/api-docs/monobank"] = self.files[self.PAGE]
        self.requested: list[str] = []

    def fetch(self, url: str) -> bytes:
        self.requested.append(url)
        if url not in self.files:
            raise urllib.error.HTTPError(url, 404, "Not Found", {}, None)
        return self.files[url].encode()


class FollowBundleTest(unittest.TestCase):
    """The hops from the portal page to openapi-data-*.js."""

    def follow(self, portal: FakePortal) -> list[str]:
        with mock.patch.object(drift, "fetch", portal.fetch):
            page = portal.fetch(portal.PAGE).decode()
            return drift.follow_bundle(portal.PAGE, page)

    def test_follows_page_index_main_pages_openapi_data(self):
        portal = FakePortal()
        self.assertEqual(self.follow(portal), [portal.files[portal.HOST + "/assets/openapi-data-CWrRQ-LF.js"]])
        self.assertEqual(portal.requested, [
            portal.PAGE,
            portal.HOST + "/assets/index-Cxfofzp2.js",
            portal.HOST + "/assets/main-6wa22j_I.js",
            portal.HOST + "/assets/pages-api_docs-CKoSwvtK.js",
            portal.HOST + "/assets/openapi-data-CWrRQ-LF.js",
        ])

    def test_a_missing_hop_is_an_error_that_names_it(self):
        cases = {
            "index": FakePortal(page="<html>no script</html>"),
            "main": FakePortal(index="const x=1;"),
            "pages-api_docs": FakePortal(main="const x=1;"),
            "openapi-data": FakePortal(pages="const x=1;"),
        }
        for hop, portal in cases.items():
            with self.subTest(hop=hop), self.assertRaises(ValueError) as caught:
                self.follow(portal)
            self.assertIn(hop, str(caught.exception))

    def test_stylesheets_and_other_scripts_are_not_followed(self):
        page = ('<link href="/assets/index-B64D_BmN.css"><script src="/assets/other-X.js"></script>'
                '<script src="/assets/index-Cxfofzp2.js"></script>')
        portal = FakePortal(page=page, index='import"./main-6wa22j_I.js";import"./main-X.css";import"./main-Y.json";')
        self.follow(portal)
        self.assertEqual([u.rsplit("/", 1)[1] for u in portal.requested[1:3]],
                         ["index-Cxfofzp2.js", "main-6wa22j_I.js"])

    def test_a_name_that_only_ends_or_contains_the_pattern_is_not_a_hop(self):
        # A longer chunk name that contains "main-X.js" and a longer extension
        # are other files. Each hop has its own decoy; none may be requested.
        decoys = {
            "page": '<script src="/assets/index-Other123.json"></script><script src="/assets/xindex-Q.js"></script>',
            "index": 'import"./pages-main-AAAAAAAA.js";import"./main-Y.json";import"./xmain-Z.js";',
            "main": 'import"./pages-api_docs-ZZZZ.json";import"./xpages-api_docs-ZZZZ.js";',
            "pages": 'import"./openapi-data-ZZZZ.json";import"./myopenapi-data-ZZZZ.js";',
        }
        base = FakePortal()
        portal = FakePortal(
            page=base.files[base.PAGE] + decoys["page"],
            index=base.files[base.HOST + "/assets/index-Cxfofzp2.js"] + decoys["index"],
            main=base.files[base.HOST + "/assets/main-6wa22j_I.js"] + decoys["main"],
            pages=base.files[base.HOST + "/assets/pages-api_docs-CKoSwvtK.js"] + decoys["pages"],
        )
        self.assertEqual(self.follow(portal), [portal.files[portal.HOST + "/assets/openapi-data-CWrRQ-LF.js"]])
        self.assertEqual(portal.requested, [
            portal.PAGE, portal.HOST + "/assets/index-Cxfofzp2.js", portal.HOST + "/assets/main-6wa22j_I.js",
            portal.HOST + "/assets/pages-api_docs-CKoSwvtK.js", portal.HOST + "/assets/openapi-data-CWrRQ-LF.js",
        ])

    def test_every_candidate_of_a_hop_is_tried(self):
        # A neighbouring chunk with a longer name matches the same pattern; the
        # one that leads to the data must still be found.
        main = ('import("./pages-api_docs-components-Bnc-zecL.js");'
                'import("./pages-api_docs-CKoSwvtK.js");')
        portal = FakePortal(main=main)
        portal.files[portal.HOST + "/assets/pages-api_docs-components-Bnc-zecL.js"] = "const unrelated=1;"
        self.assertEqual(self.follow(portal), [portal.files[portal.HOST + "/assets/openapi-data-CWrRQ-LF.js"]])

    def test_a_chunk_listed_twice_is_downloaded_once(self):
        main = 'import("./pages-api_docs-CKoSwvtK.js");import("./pages-api_docs-CKoSwvtK.js");'
        portal = FakePortal(main=main)
        self.follow(portal)
        self.assertEqual(sum(u.endswith("pages-api_docs-CKoSwvtK.js") for u in portal.requested), 1)

    def test_too_many_candidates_is_an_error(self):
        main = "".join(f'import("./pages-api_docs-chunk{i}-AAAAAAAA.js");' for i in range(drift.MAX_HOP_FILES + 1))
        portal = FakePortal(main=main)
        with self.assertRaisesRegex(ValueError, "pages-api_docs"):
            self.follow(portal)
        # Nothing was downloaded for the hop that was refused.
        self.assertEqual(len(portal.requested), 3)

    def test_references_stay_on_the_host_of_the_page(self):
        # Only the file name is taken from a reference; the host is the page's.
        page = '<script src="https://other.invalid/assets/index-Cxfofzp2.js"></script>'
        portal = FakePortal(page=page)
        self.follow(portal)
        self.assertTrue(all(u.startswith(portal.HOST + "/") for u in portal.requested), portal.requested)

    def test_a_cap_of_exactly_the_limit_is_allowed(self):
        refs = "".join(f'import("./pages-api_docs-chunk{i}-AAAAAAAA.js");' for i in range(drift.MAX_HOP_FILES - 1))
        portal = FakePortal(main=refs + 'import("./pages-api_docs-CKoSwvtK.js");')
        for i in range(drift.MAX_HOP_FILES - 1):
            portal.files[f"{portal.HOST}/assets/pages-api_docs-chunk{i}-AAAAAAAA.js"] = "const unrelated=1;"
        self.assertEqual(self.follow(portal), [portal.files[portal.HOST + "/assets/openapi-data-CWrRQ-LF.js"]])

    def test_a_failed_hop_download_names_the_url_of_the_hop(self):
        hop = "/assets/openapi-data-CWrRQ-LF.js"
        reasons = {
            "not found": urllib.error.HTTPError(FakePortal.HOST + hop, 404, "Not Found", {}, None),
            "short body": http.client.IncompleteRead(b"x" * 10, 190),
            "timeout": TimeoutError("timed out"),
            "deadline": TimeoutError(f"download from {FakePortal.HOST + hop} exceeded 60s deadline"),
        }
        for name, reason in reasons.items():
            portal = FakePortal()

            def fetch(url, portal=portal, reason=reason):
                if url.endswith(hop):
                    raise reason
                return portal.fetch(url)

            with self.subTest(reason=name), mock.patch.object(drift, "fetch", fetch):
                with self.assertRaises(OSError) as caught:
                    drift.follow_bundle(portal.PAGE, portal.files[portal.PAGE])
            message = str(caught.exception)
            if name != "deadline":  # that message names the URL itself, inside the text
                self.assertTrue(message.startswith(portal.HOST + hop + ": "), message)
            self.assertEqual(message.count(portal.HOST + hop), 1, message)
            self.assertNotIn(portal.PAGE, message)


class BundleSourceTest(unittest.TestCase):
    """A bundle source end to end: digest() and main() over a fake portal."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.pins = pathlib.Path(tmp.name) / "spec-checksums.json"

    def sources(self) -> dict:
        # The real selectors, a fake host.
        return {
            "acq": (FakePortal.PAGE, drift.SOURCES["acquiring-portal"][1]),
            "mono": (FakePortal.HOST + "/api-docs/monobank", drift.SOURCES["monobank"][1]),
        }

    def run_main(self, portal: FakePortal, *args: str) -> tuple[int, str]:
        out = io.StringIO()
        with (
            mock.patch.object(drift, "CHECKSUMS", self.pins),
            mock.patch.object(drift, "SOURCES", self.sources()),
            mock.patch.object(drift, "fetch", portal.fetch),
            mock.patch.object(sys, "argv", ["check-spec-drift.py", *args]),
            contextlib.redirect_stdout(out),
        ):
            code = drift.main()
        return code, out.getvalue()

    def pinned(self, **shas: str):
        self.pins.write_text(json.dumps({k: {"sha256": v, "version": "v1"} for k, v in shas.items()}))

    def test_sources_of_the_portal_bundle(self):
        self.assertEqual(drift.SOURCES["acquiring-portal"], (
            "https://monobank.ua/api-docs/acquiring", "bundle:Acquiring:/api/merchant/invoice/create"))
        self.assertEqual(drift.SOURCES["monobank"], (
            "https://monobank.ua/api-docs/monobank", "bundle:Monobank open API:/bank/currency"))
        # The ReDoc page stays: it is a different document.
        self.assertEqual(drift.SOURCES["acquiring"], ("https://api.monobank.ua/docs/acquiring.html", "redoc"))

    def test_digest_is_the_canonical_hash_of_the_spec(self):
        with mock.patch.object(drift, "SOURCES", self.sources()), mock.patch.object(drift, "fetch", FakePortal().fetch):
            self.assertEqual(drift.digest("acq"), (canonical_sha(ACQUIRING_SPEC), "v2412"))
            self.assertEqual(drift.digest("mono"), (canonical_sha(MONOBANK_SPEC), "v2303"))

    def test_digest_does_not_depend_on_how_a_number_is_written(self):
        shas = set()
        for example in ("5e3", "5000", "5000.0"):
            portal = FakePortal(bundle_js(example))
            with mock.patch.object(drift, "SOURCES", self.sources()), mock.patch.object(drift, "fetch", portal.fetch):
                shas.add(drift.digest("acq"))
        self.assertEqual(shas, {(canonical_sha(ACQUIRING_SPEC), "v2412")})

    def test_digest_changes_with_the_content(self):
        for example in ("5001", "4999.5"):
            portal = FakePortal(bundle_js(example))
            with mock.patch.object(drift, "SOURCES", self.sources()), mock.patch.object(drift, "fetch", portal.fetch):
                self.assertNotEqual(drift.digest("acq")[0], canonical_sha(ACQUIRING_SPEC), example)

    def test_unchanged_exits_zero(self):
        self.pinned(acq=canonical_sha(ACQUIRING_SPEC), mono=canonical_sha(MONOBANK_SPEC))
        code, out = self.run_main(FakePortal())
        self.assertEqual(code, 0, out)
        self.assertRegex(out, r"(?m)^acq\s+unchanged\b")
        self.assertRegex(out, r"(?m)^mono\s+unchanged\b")

    def test_changed_spec_is_drift(self):
        self.pinned(acq=canonical_sha(ACQUIRING_SPEC), mono=canonical_sha(MONOBANK_SPEC))
        before = self.pins.read_text()
        code, out = self.run_main(FakePortal(bundle_js("6000")))
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^acq\s+DRIFTED\b")
        self.assertRegex(out, r"(?m)^mono\s+unchanged\b")
        self.assertIn("A published spec changed", out)
        self.assertEqual(self.pins.read_text(), before)

    def test_source_without_a_pin_fails_and_writes_nothing(self):
        self.pinned(acq=canonical_sha(ACQUIRING_SPEC))
        before = self.pins.read_text()
        code, out = self.run_main(FakePortal())
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^mono\s+NEW\b")
        self.assertIn("No pin yet: mono", out)
        self.assertEqual(self.pins.read_text(), before)

    def test_missing_hop_is_unreadable_and_keeps_the_pin_on_update(self):
        pins = {"acq": {"sha256": "aaa", "version": "v1"}, "mono": {"sha256": "bbb", "version": "v1"}}
        self.pins.write_text(json.dumps(pins))
        code, out = self.run_main(FakePortal(main="const x=1;"), "--update")
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^acq\s+ERROR\b.*pages-api_docs")
        self.assertIn("Could not read: acq, mono", out)
        self.assertEqual(json.loads(self.pins.read_text()), pins)

    def test_missing_spec_in_the_bundle_is_unreadable(self):
        self.pinned(acq=canonical_sha(ACQUIRING_SPEC), mono=canonical_sha(MONOBANK_SPEC))
        code, out = self.run_main(FakePortal(bundle_js("5e3", OTHER_JS, MONOBANK_JS)))
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^acq\s+ERROR\b.*Acquiring")
        self.assertRegex(out, r"(?m)^mono\s+unchanged\b")
        self.assertNotIn("A published spec changed", out)

    def test_download_failure_is_unreadable(self):
        self.pinned(acq=canonical_sha(ACQUIRING_SPEC), mono=canonical_sha(MONOBANK_SPEC))
        portal = FakePortal()
        del portal.files[portal.HOST + "/assets/openapi-data-CWrRQ-LF.js"]
        code, out = self.run_main(portal)
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^acq\s+ERROR\s+" + re.escape(portal.HOST + "/assets/openapi-data-CWrRQ-LF.js")
                         + ": HTTP Error 404")

    def test_a_short_body_of_a_hop_names_the_hop_not_the_page(self):
        self.pinned(acq=canonical_sha(ACQUIRING_SPEC), mono=canonical_sha(MONOBANK_SPEC))
        portal = FakePortal()
        hop = portal.HOST + "/assets/main-6wa22j_I.js"

        def fetch(url):
            if url == hop:
                raise http.client.IncompleteRead(b"x" * 10, 190)
            return portal.fetch(url)

        out = io.StringIO()
        with (
            mock.patch.object(drift, "CHECKSUMS", self.pins),
            mock.patch.object(drift, "SOURCES", self.sources()),
            mock.patch.object(drift, "fetch", fetch),
            mock.patch.object(sys, "argv", ["check-spec-drift.py"]),
            contextlib.redirect_stdout(out),
        ):
            code = drift.main()
        self.assertEqual(code, 1, out.getvalue())
        line = next(line for line in out.getvalue().splitlines() if line.startswith("acq "))
        self.assertIn(hop + ": ", line)
        self.assertNotIn(portal.PAGE, line)

    def test_an_unreadable_newer_copy_of_the_spec_is_unreadable_not_unchanged(self):
        # The older copy still reads and matches the pin; the newer one is
        # the one that counts.
        self.pinned(acq=canonical_sha(ACQUIRING_SPEC), mono=canonical_sha(MONOBANK_SPEC))
        newer = "x=" + acquiring_js().replace("v2412", "v2500").replace("servers:[", "x:SHARED,servers:[")[2:]
        code, out = self.run_main(FakePortal(bundle_js("5e3", acquiring_js(), newer, OTHER_JS, MONOBANK_JS)))
        self.assertEqual(code, 1, out)
        self.assertRegex(out, r"(?m)^acq\s+ERROR\b.*could not be read as data")
        self.assertRegex(out, r"(?m)^mono\s+unchanged\b")

    def test_update_records_the_bundle_sources(self):
        self.pinned(acq="old")
        code, out = self.run_main(FakePortal(), "--update")
        self.assertEqual(code, 0, out)
        self.assertEqual(json.loads(self.pins.read_text()), {
            "acq": {"sha256": canonical_sha(ACQUIRING_SPEC), "version": "v2412"},
            "mono": {"sha256": canonical_sha(MONOBANK_SPEC), "version": "v2303"},
        })

    def test_the_other_kinds_hash_as_before(self):
        # Guard: reading bundles must not change what an existing kind does,
        # in particular a float written as 5000.0 still prints as 5000.0.
        body = b'{"info":{"version":"v1"},"paths":{},"x":5000.0}'
        with (
            mock.patch.object(drift, "SOURCES", {"doc": ("https://example.invalid/doc.json", "json")}),
            mock.patch.object(drift, "fetch", lambda url: body),
        ):
            sha, _ = drift.digest("doc")
        expected = json.dumps({"info": {"version": "v1"}, "paths": {}, "x": 5000.0}, sort_keys=True, ensure_ascii=False)
        self.assertEqual(sha, hashlib.sha256(expected.encode()).hexdigest())
        self.assertIn("5000.0", expected)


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
