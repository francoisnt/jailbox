"""Check the image guide and links to it in both documentation layouts."""

from pathlib import Path
import re
import sys


def check(root):
    docs = root / "docs"
    guide = docs / "image-compatibility.md"
    assert guide.read_text().startswith("# Designing a development image for jailbox\n")
    for page in (
        root / "README.md",
        docs / "development.md",
        docs / "security.md",
        docs / "automation.md",
        guide,
    ):
        reached = False
        for link in re.findall(r"\]\(([^)]+)\)", page.read_text()):
            if page != guide and "image-compatibility.md" not in link:
                continue
            path, _, anchor = link.partition("#")
            target = page.parent / path if path else page
            if target == guide:
                reached = True
            assert target.is_file(), link
            if anchor:
                headings = re.findall(r"^#+ (.+)$", target.read_text(), re.M)
                assert anchor in [title.lower().replace(" ", "-") for title in headings], link
        assert reached or page == guide, page.name


for directory in sys.argv[1:]:
    check(Path(directory))
