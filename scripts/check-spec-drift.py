#!/usr/bin/env python3
"""Detect drift in the upstream monobank API specifications.

The SDK is written against published specs. When one of them changes,
the code silently stops matching the API — that is how the payslip
delete endpoints ended up expecting HTTP 200 for an endpoint documented
as 204. This script pins each spec by a content hash so the drift shows
up as a failing job instead of a bug report.

Five kinds of source:

  * a plain file (corp-api) — hashed as served;
  * an OpenAPI document served as JSON (corporate) — parsed and
    re-serialised canonically before hashing, so a change of key order
    or whitespace on the server is not reported as drift. The
    corporate page (corporate.html) stopped embedding the spec as
    ReDoc state in 2026-12; the same spec is published as
    corporate.json;
  * a ReDoc page, where the spec is embedded in the page — as
    `__redoc_state` (ReDoc 2), `__redoc_definition` (Redoc 3), or
    `window.__SPEC__` (the personal API documentation). The
    HTML wrapper changes for reasons that have nothing to do with the
    API, so the spec object is extracted and re-serialised canonically
    before hashing;
  * the monobank.ua docs portal, which serves its OpenAPI documents as
    JSON from one endpoint; the spec under the given key is extracted
    and hashed canonically. The Покупка Частинами spec is reachable only
    this way (its origin, u2.monobank.com.ua, answers 503 to the public);
  * a spec that the docs portal ships inside its JavaScript, in a file
    named openapi-data-<hash>.js. That is where the portal's acquiring
    spec (newer than the ReDoc page) and its monobank section (public
    rates) live; no endpoint serves them as a document. The page is
    only a starting point: the script follows the script references
    from it (index, main, pages-api_docs, openapi-data), because every
    file name carries a hash that changes with each deploy. The spec is
    then found by content, as the object literal whose info.title and
    one path match the source (never by file name or info.version),
    read as data and never executed, and hashed canonically. Numbers
    that are whole count as integers, because the minified file writes
    5000 as 5e3 and JavaScript has no integer/float split. If a hop or
    the object is missing the source is unreadable.

    Only a literal written as `= {` (`var n={...}`) is a candidate. One
    written as `=({...})`, `=/*c*/{...}`, `=JSON.parse(...)`, or one that
    is changed after it is assigned (`n.paths[x]=...`) is not seen; if it
    is the only copy of the spec the source is unreadable. A candidate
    that cannot be read as data (an identifier, a call, a comment, `${}`,
    a spread) is skipped, except that if its text holds the title or a path
    of the source in quotes the source is unreadable too: another copy that
    reads would otherwise stand in for a newer one that does not.

    A candidate is measured by its brackets, passing over strings, template
    literals (their `${ }` nested to any depth) and comments. At most
    MAX_UNREADABLE (200) candidates may fail to be read, in all the files
    together; one more makes the source unreadable. The real bundle has
    none today. Each is measured to the end of the file when its brackets never
    close, so the cap keeps the work to that many passes over the file.

    What the reader does not see. A newer copy that cannot be read is
    skipped when nothing in it shows as a mention, and then an older copy
    that reads is taken without a report. That happens with:

      * a spec cut into variables (`info:I,paths:Q`, with I and Q defined
        elsewhere): the candidate holds neither the title nor the path in
        quotes;
      * a title and a path that are both spelled so that no quoted string
        equals them, in a candidate that cannot be read: written with
        escapes (`"Acquirin\\u0067"`), joined from pieces
        (`"Acqui"+"ring"`), or with something more inside the quotes
        (`"Acquiring "`). Either one in plain quotes is enough to be seen.
        A copy that reads is decoded, so its escapes do not matter;
      * a regular expression literal: a bracket, quote, backtick or `//`
        inside one is read as code, so the measured text can end too early
        (a mention after it is missed, and the older copy is taken) or too
        late (a mention in a neighbouring copy makes the source
        unreadable, which is a false error).

Not covered: the static pages of the portal (for example the monopay
signature example) are not specs and are not hashed. The ReDoc acquiring
page stays as a source of its own; it lags behind the portal's spec (it
has no subscriptions, monopay keys, split, POS or T2P endpoints).

Usage:  check-spec-drift.py [--update]

Exit code 1: a source could not be read or, without --update, a spec
changed or a source has no pin yet. With --update, a source that could
not be read keeps its old pin. A source is also unreadable if one of its
downloads exceeds 32 MiB or does not finish within 60 seconds in total.
"""
import hashlib
import http.client
import io
import json
import math
import pathlib
import re
import socket
import sys
import threading
import urllib.parse
import urllib.request

UA = "go-monobank-sdk spec-drift check (+https://github.com/OlexiyOdarchuk/go-monobank-sdk)"
MAX_RESPONSE_BYTES = 32 * 1024 * 1024
FETCH_TIMEOUT = 60.0
CHECKSUMS = pathlib.Path(__file__).resolve().parent.parent / "testdata" / "spec-checksums.json"

SOURCES = {
    "corp-api":   ("https://corp-api.monobank.ua/client-specification.yaml", "raw"),
    "personal":   ("https://api.monobank.ua/docs/index.html", "redoc"),
    "acquiring":  ("https://api.monobank.ua/docs/acquiring.html", "redoc"),
    "corporate":  ("https://api.monobank.ua/docs/corporate.json", "json"),
    "openbanking": ("https://ob.mono.bank/", "redoc"),
    "installment": ("https://monobank.ua/api-front/openapi/specs", "portal:chast"),
    # bundle:<info.title>:<a path of the spec>. The title must not contain ":".
    "acquiring-portal": ("https://monobank.ua/api-docs/acquiring",
                         "bundle:Acquiring:/api/merchant/invoice/create"),
    "monobank":   ("https://monobank.ua/api-docs/monobank", "bundle:Monobank open API:/bank/currency"),
}

# The script files between a portal page and the one with the specs, each
# with the pattern of its reference in the previous file. Only the file name is
# taken from a reference: it is fetched from the assets directory of the
# page's own host. A name must not continue a longer one (`pages-main-X.js`
# is not `main-X.js`) and must end at the extension (`main-X.json` is not a
# script).
BUNDLE_HOPS = (
    ("index", re.compile(r"/assets/(index-[\w-]+\.js)(?!\w)")),
    ("main", re.compile(r"(?<![\w-])(main-[\w-]+\.js)(?!\w)")),
    ("pages-api_docs", re.compile(r"(?<![\w-])(pages-api_docs-[\w-]+\.js)(?!\w)")),
    ("openapi-data", re.compile(r"(?<![\w-])(openapi-data-[\w-]+\.js)(?!\w)")),
)
# A pattern that matches this many files is too loose, or the page changed
# shape: stop instead of downloading them all.
MAX_HOP_FILES = 8
MAX_LITERAL_DEPTH = 200
# Candidates that cannot be read as data, all files together. The real bundles
# have none. Each one is measured, to the end of the file when its brackets
# never close, so without a limit a broken or hostile file costs the number of
# them times its size; with it, at most this many times.
MAX_UNREADABLE = 200


class _Redirects(urllib.request.HTTPRedirectHandler):
    """Follow redirects without reading the body of the redirect response.

    The stock handler calls fp.read() on that body, with no limit, before it
    follows Location: a redirect with a huge body would bypass
    MAX_RESPONSE_BYTES.
    """

    def http_error_302(self, req, fp, code, msg, headers):
        fp.close()
        return super().http_error_302(req, io.BytesIO(), code, msg, headers)

    http_error_301 = http_error_303 = http_error_307 = http_error_308 = http_error_302


def fetch(url: str) -> bytes:
    """Download one source within a byte limit and a total wall-clock deadline.

    The timeout of urlopen bounds one socket operation, not the download: a
    server that sends a byte every few seconds, or trickles its headers, or
    answers with a slow chain of redirects, never trips it. So the whole
    exchange runs in a daemon thread and the caller stops waiting after
    FETCH_TIMEOUT. A thread that is given up on ends by itself: it reads at
    most MAX_RESPONSE_BYTES + 1 bytes of the final response, none of a
    redirect response, and each of its socket operations is bound by the
    same timeout.
    """
    # Read once: a thread that outlives the call must not see later changes.
    limit, timeout = MAX_RESPONSE_BYTES, FETCH_TIMEOUT
    req = urllib.request.Request(url, headers={"User-Agent": UA})
    outcome: dict = {}

    def download() -> None:
        try:
            with urllib.request.build_opener(_Redirects).open(req, timeout=timeout) as resp:
                body = resp.read(limit + 1)
                if len(body) > limit:
                    raise ValueError(f"response from {url} exceeds {limit} bytes")
                # Unlike read(), read(n) does not raise when the server closed
                # the connection early: it returns what arrived, and the
                # unread rest of Content-Length stays in resp.length.
                if resp.length:
                    raise http.client.IncompleteRead(body, resp.length)
                outcome["body"] = body
        except BaseException as exc:  # noqa: BLE001 — handed over to the caller
            outcome["error"] = exc

    worker = threading.Thread(target=download, daemon=True)
    worker.start()
    worker.join(timeout)
    if worker.is_alive():
        raise TimeoutError(f"download from {url} exceeded {timeout:g}s deadline")
    if "error" in outcome:
        raise outcome["error"]
    return outcome["body"]


def redoc_spec(html: str) -> dict:
    """Pull the OpenAPI document out of a ReDoc page."""
    m = re.search(r"\bwindow\.__SPEC__\s*=\s*", html)
    if m:
        # Decode only the assigned value. Later scripts contain other objects.
        spec, _ = json.JSONDecoder().raw_decode(html, m.end())
        if not isinstance(spec, dict) or not isinstance(spec.get("openapi"), str):
            raise ValueError("window.__SPEC__ does not contain an OpenAPI document")
        return spec
    m = re.search(r"__redoc_definition\s*=\s*", html)
    if m:
        # Redoc 3 embeds the bare definition.
        spec, _ = json.JSONDecoder().raw_decode(html, html.index("{", m.end()))
        return spec
    m = re.search(r"__redoc_state\s*=\s*", html)
    if not m:
        raise ValueError("no window.__SPEC__, __redoc_state or __redoc_definition in page")
    start = html.index("{", m.end())
    depth, in_str, esc, i = 0, False, False, start
    while i < len(html):
        c = html[i]
        if in_str:
            if esc:
                esc = False
            elif c == "\\":
                esc = True
            elif c == '"':
                in_str = False
        elif c == '"':
            in_str = True
        elif c == "{":
            depth += 1
        elif c == "}":
            depth -= 1
            if depth == 0:
                break
        i += 1
    return json.loads(html[start:i + 1])["spec"]["data"]


def portal_spec(body: bytes, key: str) -> dict:
    """Pick one spec out of the portal's spec listing."""
    for entry in json.loads(body)["result"]["specs"]:
        if entry.get("key") == key:
            return entry["spec"]
    raise ValueError(f"no spec with key {key!r} on the portal")


_SPACE = re.compile(r"[\s\ufeff]*")
_NAME = re.compile(r"(?:[^\W\d]|\$)[\w$]*")
_NUMBER = re.compile(
    r"0[xX][0-9a-fA-F]+|0[oO][0-7]+|0[bB][01]+"
    r"|(?:0|[1-9][0-9]*)(?:\.[0-9]*)?(?:[eE][+-]?[0-9]+)?|\.[0-9]+(?:[eE][+-]?[0-9]+)?"
)
_INDEX_KEY = re.compile(r"0|[1-9][0-9]*")
_DIGITS = frozenset("0123456789")
_ASSIGNED_LITERAL = re.compile(r"=\s*\{")
_HEX = {2: re.compile(r"[0-9a-fA-F]{2}"), 4: re.compile(r"[0-9a-fA-F]{4}")}
_BRACED_HEX = re.compile(r"\{([0-9a-fA-F]+)\}")
_PLAIN = {
    '"': re.compile(r'[^"\\\n\r]+'),
    "'": re.compile(r"[^'\\\n\r]+"),
    "`": re.compile(r"[^`\\$\r]+"),
}
_SIMPLE_ESCAPES = {"n": "\n", "t": "\t", "r": "\r", "b": "\b", "f": "\f", "v": "\v"}
_LINE_BREAKS = "\n\r\u2028\u2029"


def _fail(reason: str, offset: int) -> ValueError:
    return ValueError(f"{reason} at offset {offset}")


def _code_unit(text: str, i: int) -> tuple[int, int]:
    """The four hex digits after \\u at text[i:]."""
    m = _HEX[4].match(text, i)
    if not m:
        raise _fail("bad \\u escape", i)
    return int(m.group(), 16), m.end()


def _escape(text: str, i: int) -> tuple[str, int]:
    """The text of the escape sequence after the backslash at text[i - 1]."""
    if i >= len(text):
        raise _fail("unterminated string", i)
    c = text[i]
    i += 1
    if c in _SIMPLE_ESCAPES:
        return _SIMPLE_ESCAPES[c], i
    if c == "0" and text[i:i + 1] not in _DIGITS:
        return "\0", i
    if c in _DIGITS:
        raise _fail("octal escape", i - 1)
    if c == "x":
        m = _HEX[2].match(text, i)
        if not m:
            raise _fail("bad \\x escape", i)
        return chr(int(m.group(), 16)), m.end()
    if c == "u":
        m = _BRACED_HEX.match(text, i)
        if m:
            point, i = int(m.group(1), 16), m.end()
            if point > 0x10FFFF or 0xD800 <= point <= 0xDFFF:
                raise _fail("bad code point", i)
            return chr(point), i
        unit, i = _code_unit(text, i)
        if 0xDC00 <= unit <= 0xDFFF:
            raise _fail("lone surrogate", i)
        if 0xD800 <= unit <= 0xDBFF:
            # Only a pair of escapes makes one character.
            if text[i:i + 2] != "\\u":
                raise _fail("lone surrogate", i)
            low, i = _code_unit(text, i + 2)
            if not 0xDC00 <= low <= 0xDFFF:
                raise _fail("lone surrogate", i)
            unit = 0x10000 + ((unit - 0xD800) << 10) + (low - 0xDC00)
        return chr(unit), i
    if c == "\r" and text[i:i + 1] == "\n":
        i += 1
    if c in _LINE_BREAKS:
        return "", i  # a line continuation
    return c, i


def _string(text: str, i: int) -> tuple[str, int]:
    quote = text[i]
    plain = _PLAIN[quote]
    start, i, out = i, i + 1, []
    while i < len(text):
        m = plain.match(text, i)
        if m:
            out.append(m.group())
            i = m.end()
            continue
        c = text[i]
        if c == quote:
            return "".join(out), i + 1
        if c == "\\":
            piece, i = _escape(text, i + 1)
            out.append(piece)
        elif c == "$":
            if text[i + 1:i + 2] == "{":
                raise _fail("template substitution", i)
            out.append(c)
            i += 1
        elif c == "\r" and quote == "`":
            # A template literal reads CR and CRLF as LF.
            i += 2 if text[i + 1:i + 2] == "\n" else 1
            out.append("\n")
        else:
            break  # a line break inside a quoted string
    raise _fail("unterminated string", start)


def _number(text: str, i: int) -> tuple[int | float, int]:
    m = _NUMBER.match(text, i)
    if not m or re.match(r"[\w$.]", text[m.end():m.end() + 1]):
        raise _fail("bad number", i)
    token = m.group()
    if token[:2].lower() in ("0x", "0o", "0b"):
        return int(token, 0), m.end()
    if token.isascii() and token.isdigit():
        return int(token), m.end()
    value = float(token)
    if not math.isfinite(value):
        raise _fail("number out of range", i)
    # JavaScript has one number type: 5e3, 5000 and 5000.0 are the same value.
    return (int(value) if value.is_integer() else value), m.end()


def _key(text: str, i: int) -> tuple[str, int]:
    if text[i:i + 1] in ('"', "'"):
        return _string(text, i)
    m = _NAME.match(text, i) or _INDEX_KEY.match(text, i)
    if not m:
        raise _fail("bad property name", i)
    return m.group(), m.end()


def _literal(text: str, i: int, depth: int) -> tuple[object, int]:
    if depth > MAX_LITERAL_DEPTH:
        raise _fail("literal nested too deeply", i)
    i = _SPACE.match(text, i).end()
    c = text[i:i + 1]
    if c in ('"', "'", "`"):
        return _string(text, i)
    if c in ("{", "["):
        closing, container = ("}", {}) if c == "{" else ("]", [])
        i += 1
        while True:
            i = _SPACE.match(text, i).end()
            if text[i:i + 1] == closing:
                return container, i + 1
            if c == "{":
                key, i = _key(text, i)
                i = _SPACE.match(text, i).end()
                if text[i:i + 1] != ":":
                    raise _fail("expected ':'", i)
                container[key], i = _literal(text, i + 1, depth + 1)
            else:
                item, i = _literal(text, i, depth + 1)
                container.append(item)
            i = _SPACE.match(text, i).end()
            if text[i:i + 1] == ",":
                i += 1
            elif text[i:i + 1] != closing:
                raise _fail(f"expected ',' or {closing!r}", i)
    if c == "-":
        value, end = _number(text, i + 1)
        return -value, end
    if c in _DIGITS or c == ".":
        return _number(text, i)
    if c == "!" and text[i + 1:i + 2] in ("0", "1") and not re.match(r"[\w$.]", text[i + 2:i + 3]):
        return text[i + 1] == "0", i + 2  # minified true and false
    m = _NAME.match(text, i)
    if m and m.group() in ("true", "false", "null"):
        return {"true": True, "false": False, "null": None}[m.group()], m.end()
    raise _fail("not a literal", i)


def js_literal(text: str, start: int = 0) -> tuple[object, int]:
    """Read one JavaScript literal at text[start:] as data; return it and its end.

    Only literals are accepted (objects, arrays, strings, template literals
    without substitutions, numbers, true/false/null and the minified !0/!1).
    Anything that would need running code is a ValueError, so a bundle can
    never make this execute anything. A whole number comes out as int whatever
    its spelling (see the module docstring).
    """
    return _literal(text, start, 0)


def _quoted_end(text: str, i: int) -> int:
    """The index after the quoted string that opens at text[i], or the length of the text."""
    quote, n = text[i], len(text)
    i += 1
    while i < n and text[i] != quote:
        i += 2 if text[i] == "\\" else 1
    return min(i + 1, n)


def _template_text(text: str, i: int) -> tuple[int, bool]:
    """Read the text of a template literal from text[i], just after its opening
    backtick or after the `}` that closed a substitution.

    Returns the index after the closing backtick and False, or the index after
    the next `${` and True. The end of the text counts as the closing backtick.
    """
    n = len(text)
    while i < n:
        c = text[i]
        if c == "`":
            return i + 1, False
        if c == "\\":
            i += 2
        elif c == "$" and text.startswith("{", i + 1):
            return i + 2, True
        else:
            i += 1
    return n, False


def _source_end(text: str, start: int) -> int:
    """Where the bracket that opens at text[start] closes, reading text as source.

    js_literal cannot say how long a literal is that it refuses, so this walks
    the brackets the way a reader of the code would: quoted strings, template
    literals (with the code of their `${ }` substitutions, nested to any depth)
    and comments are passed over. A regular expression literal is not
    recognised: a bracket in one counts, so the end can come too early or too
    late. Returns the length of the text if the bracket never closes.
    """
    # The bracket depth of each stretch of code: the literal itself, then one
    # more for every `${` that is open.
    depths = [0]
    i, n = start, len(text)
    while i < n:
        c = text[i]
        if c in "\"'":
            i = _quoted_end(text, i)
            continue
        if c == "`":
            i, opened = _template_text(text, i + 1)
            if opened:
                depths.append(0)
            continue
        if text.startswith("/*", i):
            i = text.find("*/", i + 2)
            if i < 0:
                return n
            i += 2
            continue
        if text.startswith("//", i):
            i = text.find("\n", i)
            if i < 0:
                return n
            continue
        if c in "{[(":
            depths[-1] += 1
        elif c in "}])":
            if depths[-1] == 0 and len(depths) > 1:
                # The end of a substitution: back to the text of its template.
                depths.pop()
                i, opened = _template_text(text, i + 1)
                if opened:
                    depths.append(0)
                continue
            depths[-1] -= 1
            if depths[-1] == 0 and len(depths) == 1:
                return i + 1
        i += 1
    return n


def bundle_spec(files: list[str], title: str, path: str) -> dict:
    """Pick the spec with this info.title and this path out of bundle files.

    The candidates are the object literals assigned with `=` (`var n={...}`).
    One that cannot be read as data is skipped, and reported if nothing else
    matches, unless its text holds the title or the path in quotes: then it
    may be a copy of the spec, and the source is unreadable even if another
    copy matches. More than MAX_UNREADABLE of them, in all the files, is an
    error as well. Two different matches are an error too: picking one would
    hide the other.
    """
    found: dict[str, dict] = {}
    unreadable: list[str] = []
    mention = re.compile("|".join(f"{q}{re.escape(what)}{q}" for what in (title, path) for q in "\"'`"))
    for text in files:
        pos = 0
        while m := _ASSIGNED_LITERAL.search(text, pos):
            try:
                value, pos = js_literal(text, m.end() - 1)
            except ValueError as exc:
                if len(unreadable) >= MAX_UNREADABLE:
                    raise ValueError(f"more than {MAX_UNREADABLE} object literals could not be read as data, "
                                     f"the first: {unreadable[0]}") from exc
                if mention.search(text, m.end() - 1, _source_end(text, m.end() - 1)):
                    raise ValueError(f"an object literal that mentions info.title {title!r} or path {path!r} "
                                     f"could not be read as data: {exc}") from exc
                unreadable.append(str(exc))
                pos = m.end()
                continue
            info, paths = (value.get("info"), value.get("paths")) if isinstance(value, dict) else (None, None)
            if isinstance(info, dict) and info.get("title") == title and isinstance(paths, dict) and path in paths:
                found[json.dumps(value, sort_keys=True, ensure_ascii=False)] = value
    where = f"info.title {title!r} and path {path!r}"
    if not found:
        hint = ""
        if unreadable:
            hint = f"; {len(unreadable)} object literal(s) could not be read as data, the first: {unreadable[0]}"
        raise ValueError(f"no object with {where} in {len(files)} bundle file(s){hint}")
    if len(found) > 1:
        raise ValueError(f"more than one different object with {where}")
    return next(iter(found.values()))


def _download(url: str) -> str:
    """One script of the chain, as text. A failure names this URL: describe()
    knows only the URL of the source, which is the page."""
    try:
        return fetch(url).decode("utf-8", "replace")
    except Exception as exc:  # re-raised below with the URL
        text = str(exc)
        raise OSError(text if url in text else f"{url}: {text}") from exc


def follow_bundle(page_url: str, page: str) -> list[str]:
    """Follow the script references from a portal page to openapi-data-*.js.

    Returns the text of the files of the last hop. Each hop downloads every
    file the previous ones refer to by its pattern, so a neighbouring chunk
    with a similar name does not hide the right one.
    """
    assets = urllib.parse.urljoin(page_url, "/assets/")
    texts, source = [page], "the page"
    for name, pattern in BUNDLE_HOPS:
        refs = list(dict.fromkeys(ref for text in texts for ref in pattern.findall(text)))
        if not refs:
            raise ValueError(f"no reference to {name}-*.js in {source}")
        if len(refs) > MAX_HOP_FILES:
            raise ValueError(f"{len(refs)} references to {name}-*.js in {source}; expected at most {MAX_HOP_FILES}")
        texts = [_download(assets + ref) for ref in refs]
        source = f"{name}-*.js"
    return texts


def describe(name: str, exc: Exception) -> str:
    """The text for the report: a timeout or a short body does not say which
    download it was, so the URL goes in front of it."""
    # URLError wraps the error that urllib's own code ran into.
    cause = getattr(exc, "reason", exc)
    text = str(exc)
    if isinstance(cause, (TimeoutError, socket.timeout, http.client.IncompleteRead)):
        url = SOURCES[name][0]
        if url not in text:
            return f"{url}: {text}"
    return text


def load(name: str) -> tuple[str, bytes, dict | None]:
    """Download one source: its hash, the body as served, and the spec read
    from it, which is None for a source hashed as served."""
    url, kind = SOURCES[name]
    body = fetch(url)
    if kind == "raw":
        return hashlib.sha256(body).hexdigest(), body, None
    if kind == "json":
        spec = json.loads(body)
    elif kind.startswith("portal:"):
        spec = portal_spec(body, kind.split(":", 1)[1])
    elif kind.startswith("bundle:"):
        _, title, path = kind.split(":", 2)
        spec = bundle_spec(follow_bundle(url, body.decode("utf-8", "replace")), title, path)
    else:
        spec = redoc_spec(body.decode("utf-8", "replace"))
    canonical = json.dumps(spec, sort_keys=True, ensure_ascii=False).encode()
    return hashlib.sha256(canonical).hexdigest(), body, spec


def digest(name: str) -> tuple[str, str]:
    sha, _, spec = load(name)
    return sha, str((spec or {}).get("info", {}).get("version", ""))


def main() -> int:
    update = "--update" in sys.argv
    known = json.loads(CHECKSUMS.read_text()) if CHECKSUMS.exists() else {}
    current, drifted, unpinned, failed = {}, [], [], []
    width = max(map(len, SOURCES), default=0) + 1

    for name in SOURCES:
        try:
            sha, version = digest(name)
        except Exception as exc:  # noqa: BLE001 — any failure is worth reporting
            print(f"{name:{width}} ERROR  {describe(name, exc)}")
            failed.append(name)
            # A source that could not be read keeps its pin: dropping it
            # would make the next check record whatever it gets as new.
            if name in known:
                current[name] = known[name]
            continue
        current[name] = {"sha256": sha, "version": version}
        was = known.get(name, {})
        if update:
            print(f"{name:{width}} recorded  {sha[:16]}  version={version or 'n/a'}")
        elif not was:
            print(f"{name:{width}} NEW       {sha[:16]}  version={version or 'n/a'}")
            unpinned.append(name)
        elif was.get("sha256") != sha:
            print(f"{name:{width}} DRIFTED   {was.get('sha256', '')[:16]} -> {sha[:16]}"
                  f"  version {was.get('version') or 'n/a'} -> {version or 'n/a'}")
            drifted.append(name)
        else:
            print(f"{name:{width}} unchanged {sha[:16]}  version={version or 'n/a'}")

    if update:
        CHECKSUMS.parent.mkdir(parents=True, exist_ok=True)
        CHECKSUMS.write_text(json.dumps(current, indent=2, ensure_ascii=False) + "\n")
        print(f"\nwrote {CHECKSUMS}")

    if failed:
        print(f"\nCould not read: {', '.join(failed)}.", end=" ")
        if update:
            print("Their previous pins are kept; run --update again once they load.")
        else:
            print("Run the check again later.")
    if unpinned:
        print(f"\nNo pin yet: {', '.join(unpinned)}. Check the package against the spec,")
        print("then add the pin with: python3 scripts/check-spec-drift.py --update")
    if drifted:
        print("\nA published spec changed. Re-check the affected package against it,")
        print("then refresh the pins with: python3 scripts/check-spec-drift.py --update")
    return 1 if failed or unpinned or drifted else 0


if __name__ == "__main__":
    sys.exit(main())
