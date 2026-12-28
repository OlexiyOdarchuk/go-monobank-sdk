"""Report new stable Laravel Go lines. Only --open-issue writes to GitHub.

Watch the current module path through v1. A future /v2 module needs
its own lookup and a migration of the SDK imports.
"""

import argparse
import json
from pathlib import Path
import re
import subprocess
import sys

MODULE = Path(__file__).resolve().parents[1] / "laravelmonobank" / "go.mod"
STABLE = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)")


def line_of(version):
    return version[:2] if version[0] == 0 else version[:1]


def pinned_line(text):
    """Read go.laravel.com in a single require directive or require block."""
    in_block = False
    for row in text.splitlines():
        fields = row.partition("//")[0].split()
        if fields == ["require", "("]:
            in_block = True
            continue
        if fields == [")"]:
            in_block = False
            continue
        if not in_block:
            if fields[:1] != ["require"]:
                continue
            fields = fields[1:]
        if len(fields) == 2 and fields[0] == "go.laravel.com":
            match = STABLE.fullmatch(fields[1])
            if match:
                return line_of(tuple(map(int, match.groups())))
    raise ValueError("expected a stable go.laravel.com requirement in laravelmonobank/go.mod")


def newer_lines(versions, pinned):
    best = {}
    for raw in versions:
        match = STABLE.fullmatch(raw)
        if not match:
            continue
        version = tuple(map(int, match.groups()))
        line = line_of(version)
        if line not in best or version > best[line][0]:
            best[line] = version, raw
    if not best:
        raise ValueError("no stable go.laravel.com versions returned")
    return [(line, best[line][1]) for line in sorted(best) if line > pinned]


def github_titles():
    # Read every page, including closed issues. Pull requests also appear
    # in the REST list and must not suppress an issue.
    result = subprocess.run(
        ["gh", "api", "--paginate", "repos/{owner}/{repo}/issues?state=all&per_page=100",
         "--jq", ".[] | select(.pull_request == null) | .title"],
        check=True, stdout=subprocess.PIPE, text=True, timeout=120,
    )
    return set(result.stdout.splitlines())


def report(found, write):
    titles = github_titles() if write and found else set()
    for line, version in found:
        name = ".".join(map(str, line))
        title = f"Check laravelmonobank compatibility with Laravel Go {name}"
        print(f"{version} — {title}", flush=True)
        if not write or title in titles:
            continue
        body = f"""Laravel Go {version} is available. Read the [upgrade guide](https://github.com/laravel/go-framework/blob/{version}/docs/upgrade.md).

- [ ] Check registration, configuration, error handling and webhook routes.
- [ ] Test the new dependency from `laravelmonobank/` and review the module diff.
- [ ] Check both READMEs and the release instructions for the supported version.

```sh
cd laravelmonobank
export GOWORK=off
go get go.laravel.com@{version}
go mod tidy
go vet ./...
go test -race ./...
```
"""
        subprocess.run(["gh", "issue", "create", "--title", title, "--body-file", "-"],
                       input=body, text=True, check=True, timeout=60)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--open-issue", action="store_true")
    args = parser.parse_args()
    pinned = pinned_line(MODULE.read_text(encoding="utf-8"))
    # The Go command filters retracted versions and understands the module proxy.
    result = subprocess.run(
        ["go", "list", "-m", "-versions", "-json", "go.laravel.com@latest"],
        cwd=MODULE.parent, stdout=subprocess.PIPE, text=True, check=True, timeout=90,
    )
    found = newer_lines(json.loads(result.stdout)["Versions"], pinned)
    print(f"New Laravel Go lines since {'.'.join(map(str, pinned))}: {len(found)}")
    report(found, args.open_issue)


if __name__ == "__main__":
    try:
        main()
    except (OSError, subprocess.SubprocessError, ValueError, KeyError, TypeError) as error:
        sys.exit(f"laravel-watch: {error}")
