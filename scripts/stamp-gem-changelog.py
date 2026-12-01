#!/usr/bin/env python3
"""Point the shipped gem changelog at the version in VERSION.

The top `- unreleased` entry is renamed; if the version already has an entry the
script is a no-op. Used by `just version` so a bump cannot leave the gem
changelog naming an older release.
"""

import pathlib
import re
import sys

root = pathlib.Path(__file__).resolve().parent.parent
version = (root / "VERSION").read_text().strip()
path = root / "gems" / "emb" / "CHANGELOG.md"
text = path.read_text()

if re.search(rf"^## \[{re.escape(version)}\]", text, re.M):
    sys.exit(0)

unreleased = re.search(r"^## \[[^\]]+\] - unreleased$", text, re.M)
if unreleased:
    text = text[: unreleased.start()] + f"## [{version}] - unreleased" + text[unreleased.end() :]
else:
    first = re.search(r"^## \[", text, re.M)
    section = f"## [{version}] - unreleased\n\n### Changed\n\n- Release {version}.\n\n"
    if first:
        text = text[: first.start()] + section + text[first.start() :]
    else:
        text = text.rstrip() + "\n\n" + section

path.write_text(text)
print(f"updated {path.relative_to(root)} for {version}")
