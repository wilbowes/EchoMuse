"""User guides keep docs/style-guide.md's GitHub layout rules.

github.com sizes every table's columns from its own content, so prose in table
cells makes each table wrap differently, and a few Markdown slips render as
junk only on GitHub (an empty header row draws a blank strip; Markdown right
after <summary> shows as raw text; an alert inside a list item is a plain
quote). These are the rules a script can check. How the page LOOKS is checked
by eye with docs/screens/gh_preview.py before a docs change merges.

A page joins STYLED once it has been through the style guide; the rest of
docs/ joins as the manual is brought into line.
"""
import pathlib
import re

import pytest

ROOT = pathlib.Path(__file__).resolve().parents[2]
STYLED = ["README.md", "docs/README.md", "docs/glossary.md", "docs/device-card.md",
          "docs/fixing-problems.md", "docs/talking.md", "docs/ring-and-buttons.md",
          "docs/music.md", "docs/migrate-to-addon.md"]
ALERTS = {"NOTE", "TIP", "IMPORTANT", "WARNING", "CAUTION"}


def _lines(page):
    """The page's lines outside fenced code blocks, with line numbers."""
    out, fenced = [], False
    for n, line in enumerate((ROOT / page).read_text().splitlines(), 1):
        if line.lstrip().startswith("```"):
            fenced = not fenced
            continue
        if not fenced:
            out.append((n, line))
    return out


def _cells(line):
    return [c.strip() for c in line.strip().strip("|").split("|")]


@pytest.mark.parametrize("page", STYLED)
def test_tables_are_short_lookups(page):
    lines = _lines(page)
    for i, (n, line) in enumerate(lines[:-1]):
        nxt = lines[i + 1][1]
        if line.lstrip().startswith("|") and re.fullmatch(r"\s*\|?(\s*:?-+:?\s*\|)+\s*:?-*:?\s*\|?\s*", nxt):
            cells = _cells(line)
            assert len(cells) <= 3, f"{page}:{n}: a table has {len(cells)} columns; at most 3 (style guide)"
            assert any(cells), f"{page}:{n}: empty table header row; GitHub draws it as a blank strip"


@pytest.mark.parametrize("page", STYLED)
def test_details_have_a_blank_line_after_summary(page):
    lines = _lines(page)
    for i, (n, line) in enumerate(lines[:-1]):
        if "</summary>" in line and not line.rstrip().endswith("</summary>"):
            pytest.fail(f"{page}:{n}: put nothing after </summary> on its line")
        if line.rstrip().endswith("</summary>"):
            assert lines[i + 1][1].strip() == "", (
                f"{page}:{n}: leave a blank line after </summary>, or GitHub shows the Markdown raw")


@pytest.mark.parametrize("page", STYLED)
def test_alerts_are_known_and_not_in_lists(page):
    for n, line in _lines(page):
        m = re.match(r"(\s*)>\s*\[!(\w+)\]", line)
        if m:
            assert m.group(2) in ALERTS, f"{page}:{n}: unknown alert [!{m.group(2)}]"
            assert m.group(1) == "", f"{page}:{n}: an alert inside a list item renders as a plain quote"


@pytest.mark.parametrize("page", [p for p in STYLED if p.startswith("docs/")])
def test_guide_screenshots_have_a_width(page):
    for n, line in _lines(page):
        assert not re.search(r"!\[[^\]]*\]\(images/", line), (
            f"{page}:{n}: use <img src=… width=\"720\" alt=…> for screenshots (style guide)")
        for tag in re.findall(r"<img\b[^>]*>", line):
            assert "width=" in tag and "alt=" in tag, f"{page}:{n}: <img> needs width and alt"


MANUAL_LINK = re.compile(r"\]\(([\w./-]+\.md)(#[\w-]+)?\)")


def _anchors(page):
    """Heading anchors as GitHub makes them."""
    out = set()
    for _, line in _lines(page):
        m = re.match(r"#{1,6}\s+(.*)", line)
        if m:
            text = re.sub(r"\[([^\]]*)\]\([^)]*\)", r"\1", m.group(1)).lower().strip()
            slug = base = re.sub(r"[^\w\- ]", "", text).replace(" ", "-")
            n = 0
            while slug in out:
                n += 1
                slug = f"{base}-{n}"
            out.add(slug)
    return out


@pytest.mark.parametrize("page", ["README.md"] + sorted(
    f"docs/{p.name}" for p in (ROOT / "docs").glob("*.md")))
def test_links_between_pages_resolve(page):
    """Sections move between pages as the manual is reorganised."""
    for n, line in _lines(page):
        for anchor in re.findall(r"\]\(#([\w-]+)\)", line):
            assert anchor in _anchors(page), f"{page}:{n}: no heading #{anchor} on this page"
        for target, anchor in MANUAL_LINK.findall(line):
            path = ((ROOT / page).parent / target).resolve()
            assert path.is_file(), f"{page}:{n}: no page {target}"
            if anchor:
                rel = str(path.relative_to(ROOT))
                assert anchor[1:] in _anchors(rel), f"{page}:{n}: {target} has no heading {anchor}"
