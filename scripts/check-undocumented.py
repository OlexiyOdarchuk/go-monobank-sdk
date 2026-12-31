#!/usr/bin/env python3
"""Keep the endpoint table of internal/undoc in step with its sources.

A report of undocumented API behaviour names an endpoint and says that a
status is not in the spec. Both come from internal/undoc/endpoints_gen.go,
which this script writes from the files:

  * testdata/undocumented/endpoints.json: every route of the published
    specs with its documented statuses, the hash of each spec it was
    read from and the hash of answers.json. The specs are the SOURCES of
    check-spec-drift.py; a route in several specs has the statuses of all
    of them;
  * testdata/undocumented/answers.json, written with it: every field that the
    specs give for the successful answers of a route. A test of internal/undoc
    checks that the models know them all, so that none is reported as new;
  * testdata/undocumented/shared/where.json and fields.json: the endpoints,
    webhooks and JSON names the report server accepts, copied byte for byte
    from edge/report/ of monobank-rs, which owns them.

Usage:  check-undocumented.py             offline, run by CI: the Go file is
                                          what the three files give, the
                                          hashes are those of
                                          testdata/spec-checksums.json, and
                                          answers.json has its own
        check-undocumented.py --upstream  the shared lists are those on the
                                          main branch of monobank-rs; run weekly
        check-undocumented.py --update    download the lists and the specs
                                          and write all the files; needs PyYAML

--update reads only specs whose hash is pinned. When one has changed, it
updates the lists, keeps the old statuses and exits 1: check the package
against the new spec and pin it with check-spec-drift.py --update first.

The offline check compares files with files. Statuses edited by hand in
endpoints.json, with the Go file written to match, pass it; only --update
reads the specs again, and its diff shows the edit.
"""
import argparse
import hashlib
import importlib.util
import json
import pathlib
import re
import sys

sys.dont_write_bytecode = True
ROOT = pathlib.Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location(
    "check_spec_drift", pathlib.Path(__file__).resolve().with_name("check-spec-drift.py"))
drift = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(drift)

UPSTREAM = "https://raw.githubusercontent.com/OlexiyOdarchuk/monobank-rs/main/edge/report/"
SHARED = "testdata/undocumented/shared"
ENDPOINTS = "testdata/undocumented/endpoints.json"
ANSWERS = "testdata/undocumented/answers.json"
PINS = "testdata/spec-checksums.json"
GO_FILE = "internal/undoc/endpoints_gen.go"

METHODS = ("get", "post", "put", "patch", "delete")
# Public jars: the SDK calls them, no spec describes them, so they have no
# documented statuses.
WITHOUT_SPEC = ("GET /bank/jar/{longJarId}", "POST /api/handler")

# What each list may hold. The entries go into Go source, so nothing that
# needs an escape may pass.
ROUTE = re.compile(r"(?:GET|POST|PUT|PATCH|DELETE) (?:/[A-Za-z0-9_.{}-]+)+")
FIELD = re.compile(r"[A-Za-z0-9_-]{1,64}")
SHARED_ENTRY = {
    "where.json": re.compile(ROUTE.pattern + r"|webhook:[a-z]+"),
    "fields.json": re.compile(r"[A-Za-z0-9_]{1,64}"),
}


def routes(specs: list[dict]) -> dict[str, list[int]]:
    """Every "METHOD /path" of the specs with its documented statuses."""
    found: dict[str, set[int]] = {}
    for spec in specs:
        for path, operations in spec["paths"].items():
            for method in METHODS:
                if method not in operations:
                    continue
                # The acquiring spec writes a query into some paths.
                route = f"{method.upper()} {path.split('?')[0]}"
                if not ROUTE.fullmatch(route):
                    raise ValueError(f"unexpected route {route!r}")
                statuses = [str(s) for s in operations[method]["responses"]]
                # "default" or "4XX" would document statuses the table cannot
                # list. No spec has one; decide what it means when one does.
                if not statuses or not all(re.fullmatch(r"[1-5][0-9]{2}", s) for s in statuses):
                    raise ValueError(f"{route}: unexpected responses {statuses}")
                found.setdefault(route, set()).update(map(int, statuses))
    return {route: sorted(found[route]) for route in sorted(found)}


def resolve(spec: dict, node: dict) -> dict:
    """What the $ref of node leads to, or node itself."""
    while "$ref" in node:
        at, node = node["$ref"], spec
        for key in at.removeprefix("#/").split("/"):
            node = node[key.replace("~1", "/").replace("~0", "~")]
    return node


def field_paths(spec: dict, schema: dict, path: str, above: frozenset, found: set[str]) -> None:
    """Add the paths of the fields under schema, written as a report does. A
    schema inside itself is walked once."""
    if schema.get("$ref") in above:
        return
    above |= {schema["$ref"]} if "$ref" in schema else set()
    schema = resolve(spec, schema)
    for part in (part for key in ("allOf", "oneOf", "anyOf") for part in schema.get(key, [])):
        field_paths(spec, part, path, above, found)
    for name, value in (schema.get("properties") or {}).items():
        if not FIELD.fullmatch(name):
            raise ValueError(f"unexpected field {name!r}")
        at = f"{path}.{name}" if path else name
        found.add(at)
        field_paths(spec, value, at, above, found)
    if "items" in schema:
        field_paths(spec, schema["items"], path + "[]", above, found)


def answers(specs: list[dict]) -> dict[str, list[str]]:
    """The fields of the successful answers of every route that has some."""
    found: dict[str, set[str]] = {}
    for spec in specs:
        for path, operations in spec["paths"].items():
            for method in METHODS:
                fields = found.setdefault(f"{method.upper()} {path.split('?')[0]}", set())
                for status, response in operations.get(method, {}).get("responses", {}).items():
                    if not str(status).startswith("2"):
                        continue
                    response = resolve(spec, response)
                    for body in (response, *(response.get("content") or {}).values()):
                        field_paths(spec, body.get("schema") or {}, "", frozenset(), fields)
    return {route: sorted(found[route]) for route in sorted(found) if found[route]}


def shared_list(name: str, body: bytes) -> list[str]:
    """The entries of a shared list; ValueError when it is not one."""
    entries = json.loads(body)
    if not isinstance(entries, list) or not entries:
        raise ValueError(f"{name}: not a list of names")
    for entry in entries:
        if not isinstance(entry, str) or not SHARED_ENTRY[name].fullmatch(entry):
            raise ValueError(f"{name}: unexpected entry {entry!r}")
    if entries != sorted(set(entries)):
        raise ValueError(f"{name}: not sorted, or an entry repeats")
    return entries


def render(table: dict[str, list[int]], where: list[str], fields: list[str]) -> str:
    """The Go file, as gofmt writes it."""
    rows = {route: [] for route in WITHOUT_SPEC} | table
    out = ["// Code generated by scripts/check-undocumented.py --update. DO NOT EDIT.", "", "package undoc", "",
           "// endpointRows are the endpoints the SDK's clients may call, with the",
           "// statuses the published specs list; nil for an endpoint without a spec.",
           "var endpointRows = []endpointRow{"]
    for route in sorted(rows):
        method, path = route.split(" ")
        if not all(type(s) is int for s in rows[route]) or not ROUTE.fullmatch(route):
            raise ValueError(f"unexpected row {route!r}")
        statuses = f"[]int{{{', '.join(map(str, rows[route]))}}}" if rows[route] else "nil"
        out.append(f'\t{{"{method}", "{path}", {statuses}}},')
    out.append("}")
    for name, doc, entries in (
            ("sharedWhere", "is every where the report server accepts.", where),
            ("sharedFields", "is every JSON name the report server accepts.", fields)):
        out += ["", f"// {name} {doc}", f"var {name} = []string{{", *(f'\t"{e}",' for e in entries), "}"]
    return "\n".join(out) + "\n"


def read_shared() -> dict[str, list[str]]:
    return {name: shared_list(name, (ROOT / SHARED / name).read_bytes()) for name in SHARED_ENTRY}


def pins() -> dict[str, str]:
    return {name: pin["sha256"] for name, pin in json.loads((ROOT / PINS).read_text()).items()}


def sha256(path: str) -> str:
    return hashlib.sha256((ROOT / path).read_bytes()).hexdigest()


def go_source() -> str:
    shared = read_shared()
    table = json.loads((ROOT / ENDPOINTS).read_text())["routes"]
    return render(table, shared["where.json"], shared["fields.json"])


def check() -> int:
    problems = []
    hashes = json.loads((ROOT / ENDPOINTS).read_text())["specs"]
    pinned = pins()
    for name in sorted(hashes.keys() | pinned.keys()):
        if hashes.get(name) != pinned.get(name):
            problems.append(f"{ENDPOINTS} was not read from the {name} spec pinned in {PINS}")
    if json.loads((ROOT / ENDPOINTS).read_text()).get("answers") != sha256(ANSWERS):
        problems.append(f"{ANSWERS} is not the file that was written with {ENDPOINTS}")
    if go_source() != (ROOT / GO_FILE).read_text():
        problems.append(f"{GO_FILE} is not what {ENDPOINTS} and {SHARED}/ give")
    for problem in problems:
        print(problem)
    if problems:
        print("\nRun python3 scripts/check-undocumented.py --update and read the diff.")
    return 1 if problems else 0


def download_shared() -> dict[str, bytes]:
    bodies = {name: drift.fetch(UPSTREAM + name) for name in SHARED_ENTRY}
    for name, body in bodies.items():
        shared_list(name, body)
    return bodies


def upstream() -> int:
    current, differs = read_shared(), False
    for name, body in download_shared().items():
        theirs = shared_list(name, body)
        lines = [f"  + {e}" for e in theirs if e not in current[name]]
        lines += [f"  - {e}" for e in current[name] if e not in theirs]
        if body != (ROOT / SHARED / name).read_bytes():
            differs = True
            print(f"{name} differs from monobank-rs:", *(lines or ["  only in its formatting"]), sep="\n")
    if differs:
        print("\nRun python3 scripts/check-undocumented.py --update and read the diff.")
    else:
        print("the shared lists are those of monobank-rs")
    return 1 if differs else 0


def download_specs() -> dict:
    pinned, hashes, specs = pins(), {}, []
    for name in drift.SOURCES:
        sha, body, spec = drift.load(name)
        if sha != pinned.get(name):
            raise ValueError(f"the {name} spec is not the pinned one: check the package against it, "
                             "then run check-spec-drift.py --update and this again")
        if spec is None:
            import yaml  # only here: the checks need nothing beyond Python

            spec = yaml.safe_load(body)
        hashes[name] = sha
        specs.append(spec)
    return {"specs": hashes, "routes": routes(specs), "answers": answers(specs)}


def update() -> int:
    code = 0
    bodies = download_shared()
    (ROOT / SHARED).mkdir(parents=True, exist_ok=True)
    for name, body in bodies.items():
        (ROOT / SHARED / name).write_bytes(body)
    try:
        table = download_specs()
        lines = ",\n".join(f"    {json.dumps(r)}: {json.dumps(s)}" for r, s in table["routes"].items())
        (ROOT / ANSWERS).write_text(json.dumps(table["answers"], indent=1) + "\n")
        (ROOT / ENDPOINTS).write_text(
            f'{{\n  "specs": {json.dumps(table["specs"], indent=4)[:-1]}  }},\n'
            f'  "answers": "{sha256(ANSWERS)}",\n  "routes": {{\n{lines}\n  }}\n}}\n')
    except Exception as exc:  # noqa: BLE001 — any failure keeps the old statuses
        print(f"the statuses are kept as they were: {exc}")
        code = 1
    (ROOT / GO_FILE).write_text(go_source())
    print(f"wrote {GO_FILE}")
    return code


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Check or rewrite the endpoint table of internal/undoc.")
    group = parser.add_mutually_exclusive_group()
    group.add_argument("--upstream", action="store_true", help="compare the shared lists with monobank-rs")
    group.add_argument("--update", action="store_true", help="download everything and rewrite the files")
    args = parser.parse_args(argv)
    try:
        return update() if args.update else upstream() if args.upstream else check()
    except (OSError, ValueError, KeyError) as exc:
        print(f"ERROR  {exc}")
        return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
