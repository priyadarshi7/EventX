"""Build the eventX course site: docs/course/*.md -> docs/guide/index.html (one offline file).

    python docs/build_guide.py

Chapter files are named NN-slug.md and start with metadata:

    Title: Chapter title
    Part: Name of the part (chapters with the same Part are grouped in the sidebar)
    Time: 90 min
    Summary: One sentence shown under the title and in search.

Admonitions use  !!! note|tip|warning|try "Title"  followed by an indented block.
Print the page (Ctrl+P -> Save as PDF) to get the whole course as one PDF.
"""
import html
import json
import pathlib
import re

import markdown

HERE = pathlib.Path(__file__).parent
COURSE = HERE / "course"
OUT = HERE / "guide"

chapters = []
for f in sorted(COURSE.glob("*.md")):
    md = markdown.Markdown(
        extensions=["tables", "fenced_code", "admonition", "meta", "sane_lists", "attr_list", "codehilite", "toc"],
        extension_configs={"codehilite": {"guess_lang": False, "css_class": "hl", "noclasses": False}},
    )
    body = md.convert(f.read_text(encoding="utf-8"))
    meta = {k: " ".join(v) for k, v in md.Meta.items()}
    cid = re.sub(r"^\d+-", "", f.stem)

    # Make heading ids unique across chapters and collect them for the in-page contents.
    def fix(m):
        lvl, hid, text = m.group(1), m.group(2), m.group(3)
        return f'<h{lvl} id="{cid}--{hid}">{text}</h{lvl}>'

    body = re.sub(r'<h([23]) id="([^"]+)">(.*?)</h\1>', fix, body)
    plain = html.unescape(re.sub(r"<[^>]+>", " ", body))
    chapters.append(
        {
            "id": cid,
            "n": f.stem.split("-")[0],
            "title": meta.get("title", cid),
            "part": meta.get("part", "Course"),
            "time": meta.get("time", ""),
            "summary": meta.get("summary", ""),
            "html": body,
            "text": re.sub(r"\s+", " ", plain)[:6000],
        }
    )

# Sidebar structure (kept in source order).
parts = []
for c in chapters:
    if not parts or parts[-1][0] != c["part"]:
        parts.append((c["part"], []))
    parts[-1][1].append(c)

nav = []
for pname, items in parts:
    nav.append(f'<div class="part">{html.escape(pname)}</div>')
    for c in items:
        nav.append(
            f'<a class="navlink" href="#/{c["id"]}" data-id="{c["id"]}"><span class="num">{c["n"]}</span>'
            f'<span class="t">{html.escape(c["title"])}</span><span class="done" aria-hidden="true"></span></a>'
        )

articles = []
for c in chapters:
    articles.append(
        f'<article class="chapter" id="ch-{c["id"]}" data-id="{c["id"]}" hidden>'
        f'<header class="chead"><p class="eyebrow">{html.escape(c["part"])} · Chapter {c["n"]}'
        f'{" · " + html.escape(c["time"]) if c["time"] else ""}</p>'
        f'<h1>{html.escape(c["title"])}</h1><p class="lede">{html.escape(c["summary"])}</p></header>'
        f'<div class="prose">{c["html"]}</div>'
        f'<footer class="cfoot"><button class="btn mark" data-mark="{c["id"]}">Mark chapter complete</button>'
        f'<nav class="pager" aria-label="Chapter navigation"></nav></footer></article>'
    )

index = [{"id": c["id"], "title": c["title"], "part": c["part"], "text": c["text"]} for c in chapters]
order = [c["id"] for c in chapters]
titles = {c["id"]: c["title"] for c in chapters}

css = (HERE / "guide_assets" / "guide.css").read_text(encoding="utf-8")
js = (HERE / "guide_assets" / "guide.js").read_text(encoding="utf-8")
pyg = (HERE / "guide_assets" / "pygments.css").read_text(encoding="utf-8")

page = f"""<!doctype html>
<html lang="en" data-theme="auto"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Build eventX: an event-booking platform from scratch</title>
<meta name="description" content="A hands-on course: build a BookMyShow-style booking system with Go, Postgres, Redis, Kafka and Next.js.">
<style>{css}{pyg}</style></head>
<body>
<a class="skip" href="#main">Skip to content</a>
<header class="top">
  <button class="icon" id="menu" aria-label="Open menu" aria-expanded="false" aria-controls="side">☰</button>
  <a class="brand" href="#/{order[0]}"><b>event</b>X <span>course</span></a>
  <div class="search"><input id="q" type="search" placeholder="Search the course  ( / )" autocomplete="off" aria-label="Search"><div id="results" role="listbox" hidden></div></div>
  <button class="icon" id="theme" aria-label="Toggle theme" title="Toggle theme">◐</button>
  <button class="icon" id="printall" aria-label="Print or save whole course as PDF" title="Save whole course as PDF">⎙</button>
</header>
<div class="shell">
  <aside id="side" class="side"><div class="progress"><div class="bar"><i id="bar"></i></div><small id="pct">0% complete</small></div>
  <nav aria-label="Chapters">{''.join(nav)}</nav></aside>
  <div class="scrim" id="scrim" hidden></div>
  <main id="main" tabindex="-1">{''.join(articles)}</main>
  <aside class="toc" id="toc" aria-label="On this page"></aside>
</div>
<script>window.COURSE={json.dumps({"index": index, "order": order, "titles": titles}, ensure_ascii=False)};</script>
<script>{js}</script>
</body></html>"""

OUT.mkdir(exist_ok=True)
(OUT / "index.html").write_text(page, encoding="utf-8")
words = sum(len(c["text"].split()) for c in chapters)
print(f"wrote {OUT / 'index.html'}: {len(chapters)} chapters, {len(page) // 1024} KB")
