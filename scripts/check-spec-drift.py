#!/usr/bin/env python3
"""Detect drift in the upstream monobank API specifications.

The SDK is written against published specs. When one of them changes,
the code silently stops matching the API — that is how the payslip
delete endpoints ended up expecting HTTP 200 for an endpoint documented
as 204. This script pins each spec by a content hash so the drift shows
up as a failing job instead of a bug report.

Four kinds of source:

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
    this way (its origin, u2.monobank.com.ua, answers 503 to the public).

Not covered: the acquiring pages on the portal
(monobank.ua/api-docs/acquiring) are rendered server-side from a spec
that is not published as a document. The ReDoc acquiring page pinned
here lags behind them (it has no subscriptions, monopay keys, split,
POS or T2P endpoints), so acquiring needs a manual re-check against the
portal.

Usage:  check-spec-drift.py [--update]

Exit code 1: a source could not be read or, without --update, a spec
changed or a source has no pin yet. With --update, a source that could
not be read keeps its old pin. A source is also unreadable if its
download exceeds 32 MiB or does not finish within 60 seconds in total.
"""
import hashlib
import http.client
import io
import json
import pathlib
import re
import socket
import sys
import threading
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
}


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


def digest(name: str) -> tuple[str, str]:
    url, kind = SOURCES[name]
    body = fetch(url)
    if kind == "raw":
        return hashlib.sha256(body).hexdigest(), ""
    if kind == "json":
        spec = json.loads(body)
    elif kind.startswith("portal:"):
        spec = portal_spec(body, kind.split(":", 1)[1])
    else:
        spec = redoc_spec(body.decode("utf-8", "replace"))
    canonical = json.dumps(spec, sort_keys=True, ensure_ascii=False).encode()
    return hashlib.sha256(canonical).hexdigest(), str(spec.get("info", {}).get("version", ""))


def main() -> int:
    update = "--update" in sys.argv
    known = json.loads(CHECKSUMS.read_text()) if CHECKSUMS.exists() else {}
    current, drifted, unpinned, failed = {}, [], [], []

    for name in SOURCES:
        try:
            sha, version = digest(name)
        except Exception as exc:  # noqa: BLE001 — any failure is worth reporting
            print(f"{name:12} ERROR  {describe(name, exc)}")
            failed.append(name)
            # A source that could not be read keeps its pin: dropping it
            # would make the next check record whatever it gets as new.
            if name in known:
                current[name] = known[name]
            continue
        current[name] = {"sha256": sha, "version": version}
        was = known.get(name, {})
        if update:
            print(f"{name:12} recorded  {sha[:16]}  version={version or 'n/a'}")
        elif not was:
            print(f"{name:12} NEW       {sha[:16]}  version={version or 'n/a'}")
            unpinned.append(name)
        elif was.get("sha256") != sha:
            print(f"{name:12} DRIFTED   {was.get('sha256', '')[:16]} -> {sha[:16]}"
                  f"  version {was.get('version') or 'n/a'} -> {version or 'n/a'}")
            drifted.append(name)
        else:
            print(f"{name:12} unchanged {sha[:16]}  version={version or 'n/a'}")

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
