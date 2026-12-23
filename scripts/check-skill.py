"""Sync the skill's Go examples and check the SDK names its prose mentions.

What it checks:
  * Every relative link to a .md file in SKILL.md and references/*.md points at
    a file that exists.
  * Every Go block follows an `<!-- example: NAME -->` marker and is a copy of
    examples/skill/NAME_test.go (`--write` refreshes the copies), and every
    examples/skill/*_test.go is used by a block.
  * Every backtick span in the prose (Go blocks left out) that is exactly
    `pkg.Name` or `pkg.Name.Method` compiles. pkg is a lowercase package
    directly under the module root, or `monobank`, the root package. `pkg.Name`
    is a function, variable, constant or type; `pkg.Name.Method` is a method of
    Name, pointer receivers included. A field, or a method of an interface
    type such as `acquiring.API`, is reported as missing.

What it does not check:
  * Parameter lists, signatures, arguments or results. A span with a
    parenthesis, such as `pkg.Name(ctx)`, is not looked at at all.
  * Names written without a package, packages nested deeper than one level
    (`webhook/relay`) and packages of the standard library.
  * That the prose describes the behaviour correctly, and that the examples
    run: `go test ./examples/skill` does that.

It needs only Python 3 and the go tool.
"""

import argparse
import os
from pathlib import Path
import re
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
SKILL = ROOT / "skills/monobank"
EXAMPLES = ROOT / "examples/skill"
MODULE = (ROOT / "go.mod").read_text().split()[1]
BLOCK = re.compile(r"<!-- example: (\w+) -->\n```go\n(.*?)^```", re.M | re.S)
SYMBOL = re.compile(r"`([a-z]+)\.([A-Z]\w*)(?:\.([A-Z]\w*))?`")
# The line is ours, so only the position of an error matters, not its wording.
POSITION = re.compile(r"symbols\.go:(\d+):\d+: (.*)")
# A cold build of every package the skill mentions can take a while.
GO_TIMEOUT = 300


def import_path(pkg):
    return MODULE if pkg == "monobank" else f"{MODULE}/{pkg}"


def compile_symbols(symbols, as_type):
    """Compile one line per symbol; return {symbol: Go's first message} for those that failed.

    Output Go gives for anything else (an unknown package, a broken module)
    ends the run, with that output.
    """
    symbols = sorted(symbols)
    lines = ["package symbols", "import ("]
    lines += [f'{pkg} "{import_path(pkg)}"' for pkg in sorted({s[0] for s in symbols})]
    lines.append(")")
    first = len(lines) + 1
    for pkg, name, method in symbols:
        if method:
            # Let Go resolve the method, promoted ones too.
            lines.append(f"var _ = (*{pkg}.{name}).{method}")
        elif as_type:
            lines.append(f"var _ {pkg}.{name}")
        else:
            lines.append(f"var _ = {pkg}.{name}")
    with tempfile.TemporaryDirectory() as temp:
        source = Path(temp) / "symbols.go"
        source.write_text("\n".join(lines) + "\n")
        try:
            # -e: report every error, not the first ten.
            done = subprocess.run(
                ["go", "build", "-gcflags=-e", source], cwd=ROOT, text=True,
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                env={**os.environ, "GOWORK": "off"}, timeout=GO_TIMEOUT)
        except subprocess.TimeoutExpired:
            raise SystemExit(f"go build did not finish in {GO_TIMEOUT} s")
        except OSError as err:
            raise SystemExit(f"cannot run go: {err}")
    if done.returncode == 0:
        return {}
    errors = {}
    for number, message in POSITION.findall(done.stdout):
        index = int(number) - first
        if not 0 <= index < len(symbols):
            raise SystemExit(f"go build failed:\n{done.stdout}")
        errors.setdefault(symbols[index], message)
    if not errors:
        raise SystemExit(f"go build failed:\n{done.stdout}")
    return errors


def check_symbols(symbols):
    if not symbols:
        return
    errors = compile_symbols(symbols, as_type=False)
    # A type is not a value, so `var _ = money.Money` fails; look at what
    # failed once more as a type.
    types = [s for s in errors if not s[2]]
    errors = {s: m for s, m in errors.items() if s[2]}
    if types:
        errors.update(compile_symbols(types, as_type=True))
    if errors:
        report = "\n".join(f"{'.'.join(p for p in s if p)}: {m}" for s, m in sorted(errors.items()))
        raise SystemExit(f"SDK names that do not resolve:\n{report}")


def main():
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--write", action="store_true", help="refresh Go blocks")
    args = parser.parse_args()
    symbols = set()
    used = set()

    def sync(match):
        name = match[1] + "_test.go"
        used.add(name)
        code = (EXAMPLES / name).read_text()
        return f"<!-- example: {match[1]} -->\n```go\n{code}```"

    for path in [SKILL / "SKILL.md", *sorted((SKILL / "references").glob("*.md"))]:
        text = path.read_text()
        for target in re.findall(r"\]\(([^)]+\.md)\)", text):
            if not (path.parent / target).is_file():
                raise SystemExit(f"{path}: missing {target}")
        prose = BLOCK.sub("", text)
        if "```go" in prose:
            raise SystemExit(f"{path}: expected an example marker before each Go block")
        symbols.update(SYMBOL.findall(prose))
        updated = BLOCK.sub(sync, text)
        if updated != text:
            if not args.write:
                raise SystemExit(f"{path}: run python3 scripts/check-skill.py --write")
            path.write_text(updated)
    missing = {p.name for p in EXAMPLES.glob("*_test.go")} - used
    if missing:
        raise SystemExit(f"Missing skill examples: {sorted(missing)}")
    check_symbols(symbols)
    print(f"Checked {len(used)} examples and {len(symbols)} SDK symbols.")


if __name__ == "__main__":
    main()
