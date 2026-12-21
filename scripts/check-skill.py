"""Sync the skill's Go examples and compile its qualified SDK references."""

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


def check_symbols(symbols):
    # Let Go resolve package functions, values and method expressions.
    imports = sorted({pkg for pkg, _, _ in symbols})
    lines = ["package symbols", "import ("]
    for pkg in imports:
        path = MODULE if pkg == "monobank" else f"{MODULE}/{pkg}"
        lines.append(f'{pkg} "{path}"')
    lines.append(")")
    for pkg, name, method in sorted(symbols):
        expr = f"(*{pkg}.{name}).{method}" if method else f"{pkg}.{name}"
        lines.append(f"var _ = {expr}")
    with tempfile.TemporaryDirectory() as temp:
        source = Path(temp) / "symbols.go"
        source.write_text("\n".join(lines) + "\n")
        subprocess.run(["go", "build", source], cwd=ROOT, check=True,
                       env={**os.environ, "GOWORK": "off"})


def main():
    parser = argparse.ArgumentParser(description=__doc__)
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
