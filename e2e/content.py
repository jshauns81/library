"""Synthetic Books for the e2e stack. TEST ONLY.

Every title, author and Series below is invented. Audio is a synthetic voice
reading the chapter name followed by a quiet tone; ebook text is filler written
for this file. Nothing here is committed as a binary: seed.py calls build() to
make the files with ffmpeg at seed time.
"""

from __future__ import annotations

import hashlib
import json
import re
import shutil
import struct
import subprocess
import textwrap
import uuid
import zipfile
import zlib
from dataclasses import dataclass, field
from html import escape
from pathlib import Path

FONT = "/usr/share/fonts/truetype/dejavu/DejaVuSerif-Bold.ttf"
CHAPTER_SECONDS = 60
NAMESPACE = uuid.UUID("6f1d3c1e-0000-4000-8000-00000000e2e0")


@dataclass
class Book:
    library: str  # key into AUDIO_LIBRARIES or EBOOK_LIBRARIES
    author: str
    title: str
    series: str | None = None
    position: int | None = None
    kind: str = "m4b"  # m4b (one file with chapters), mp3 or m4a (one file per chapter), epub or pdf
    genres: list[str] = field(default_factory=lambda: ["Fantasy"])
    chapters: int = 3
    awkward: bool = False  # an EPUB holding what the app's reader must strip or refuse; see _awkward()

    @property
    def key(self) -> str:
        return f"{self.library}/{self.author}/{self.title}/{self.kind}"

    @property
    def folder(self) -> Path:
        """Author/Series/Book N - Title, the layout Audiobookshelf expects."""
        parts = [self.author]
        if self.series:
            parts += [self.series, f"Book {self.position} - {self.title}"]
        else:
            parts.append(self.title)
        return Path(*parts)

    @property
    def colour(self) -> str:
        return "0x" + hashlib.sha256((self.series or self.title).encode()).hexdigest()[:6]


# Library key -> (display name, folder inside the Service's volume).
# The shape follows the deployment: one large library the household shares,
# an Admin's own library and one existing Reader's own library.
AUDIO_LIBRARIES = {
    "household": ("Household audiobooks", "/audiobooks/AudioBooks/Household"),
    "admin-reader": ("Admin Reader's audiobooks", "/audiobooks/AudioBooks/admin-reader"),
    "reader-one": ("Reader One's audiobooks", "/audiobooks/AudioBooks/reader-one"),
}
EBOOK_LIBRARIES = {
    "household": ("Household ebooks", "/books/Household"),
    "reader-one": ("Reader One's ebooks", "/books/reader-one"),
}


def _series(library, author, series, titles, genres, kinds=("m4b",), start=1):
    return [
        Book(library, author, title, series, start + i, kinds[i % len(kinds)], list(genres))
        for i, title in enumerate(titles)
    ]


AUDIOBOOKS: list[Book] = [
    # The household's shared collection.
    *_series("household", "Marrow Quill", "The Lantern Circuit",
             ["Ember Ledger", "Glass Tide", "The Salt Orchard", "Hollow Meridian"],
             ["Fantasy"], ("m4b", "mp3")),
    *_series("household", "Odalys Fenwick", "Tidewatch Chronicles",
             ["The Brine Almanac", "Keeper of Low Water", "A Harbour Unmoored"],
             ["Science Fiction"], ("m4b", "m4b", "mp3")),
    *_series("household", "Bram Ostrander", "Clockwork Almanac",
             ["The Brass Sparrow", "Winding the Sun", "Escapement"],
             ["Mystery"]),
    Book("household", "Ines Varga", "A Field Guide to Quiet Machines", genres=["Essays"]),
    Book("household", "Tovin Hale", "Northlight", kind="mp3", genres=["Mystery"]),
    # The Admin's own library.
    *_series("admin-reader", "Calder Wynn", "Iron Harbour",
             ["Rivet and Rope", "The Dredger's Oath", "Slack Water"],
             ["Thriller"], ("m4b", "mp3", "m4b")),
    Book("admin-reader", "Sable Rennick", "Ledger of Small Storms", genres=["Essays"]),
    # The existing Reader's own library: a dozen Books across three Series.
    *_series("reader-one", "Lysa Thorne", "Saffron Gate",
             ["The Spice Road Door", "Cinnamon Ash", "A Map of Warm Rooms", "The Ochre Key", "Last Light at the Gate"],
             ["Fantasy"], ("m4b", "mp3", "m4b")),
    *_series("reader-one", "Pell Arden", "The Cartographer's Apprentice",
             ["Ink Before Dawn", "The Folded Coast", "Compass Rose Thief", "Margins of the World"],
             ["Adventure"], ("m4b", "m4b", "mp3")),
    *_series("reader-one", "Mira Dunmore", "Starling Road",
             ["Murmuration", "The Hedge School", "Winter Roost"],
             ["Children"], ("mp3", "m4b")),
    # One file per chapter that is not MP3: the hub does not join these, so
    # Listen keeps the link to Audiobookshelf for this Book.
    Book("reader-one", "Orrin Vale", "The Quiet Ferry", kind="m4a", genres=["Essays"]),
]

EBOOKS: list[Book] = [
    # Ebook copies of two shared Series, so some Books exist in both Formats.
    *_series("household", "Marrow Quill", "The Lantern Circuit",
             ["Ember Ledger", "Glass Tide", "The Salt Orchard"], ["Fantasy"], ("epub",)),
    *_series("household", "Bram Ostrander", "Clockwork Almanac",
             ["The Brass Sparrow", "Winding the Sun"], ["Mystery"], ("epub",)),
    Book("household", "Ines Varga", "A Field Guide to Quiet Machines", kind="epub", genres=["Essays"]),
    # Held as an ebook only. Its contents list is nested three deep and its
    # first chapter carries a picture, a link to another chapter, a link out
    # of the Book, a script, an onclick and an inline style, so the app's
    # reader is tried on a real file.
    Book("household", "Juno Pellham", "The Understairs Atlas", kind="epub", chapters=4, awkward=True),
    # Held only as a PDF, which the app's reader does not open.
    Book("household", "Aldous Renn", "Notes on a Paper Engine", kind="pdf", genres=["Essays"]),
    *_series("reader-one", "Lysa Thorne", "Saffron Gate",
             ["The Spice Road Door", "Cinnamon Ash", "A Map of Warm Rooms"], ["Fantasy"], ("epub",)),
    *_series("reader-one", "Mira Dunmore", "Starling Road",
             ["Murmuration", "The Hedge School"], ["Children"], ("epub",)),
    Book("reader-one", "Pell Arden", "Ink Before Dawn", "The Cartographer's Apprentice", 1, "epub", ["Adventure"]),
]

CHAPTER_NAMES = ["The Arrival", "A Borrowed Lamp", "What the Tide Left", "The Long Way Round"]

# Original filler prose. {title}, {place} and {thing} are filled per Book so no
# two Books read the same.
PARAGRAPHS = [
    "Morning came to {place} the way it always did, slowly and from the wrong direction. "
    "Nobody remarked on it. The kettle was already on, and the {thing} sat on the table where "
    "it had been left the night before, patient as a stone.",
    "There is a rule, older than the walls, that a visitor must be offered bread before a "
    "question. The rule says nothing about the quality of the bread, which is how {place} has "
    "kept both its manners and its secrets for so long.",
    "She turned the {thing} over twice. It weighed less than she expected and more than it "
    "should. On the underside, in a hand she almost recognised, somebody had written the words "
    "of this very book, {title}, and then crossed them out.",
    "The road out of {place} is short if you know where you are going and endless if you do "
    "not. Most travellers find it endless. They arrive tired, they are given bread, and they "
    "leave by the short road without ever noticing that it is the same one.",
    "By evening the rain had settled the argument. Everyone agreed, once the roof began to "
    "leak, that the {thing} should stay indoors, and that whoever had moved it would be "
    "forgiven as soon as they owned up, which nobody did.",
    "None of this explains what happened next, and the chapter that follows will not explain "
    "it either. It is enough to say that the lamp was lit, the door was left on the latch, and "
    "that {place} slept more soundly than it had any right to.",
]
PLACES = ["Low Water", "the Orchard House", "Harrow Quay", "the Upper Stacks", "Saltmere", "the Hedge School"]
THINGS = ["ledger", "brass sparrow", "folded map", "ochre key", "lantern", "almanac"]


def _run(cmd: list[str]) -> None:
    subprocess.run(cmd, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)


def _say(text: str) -> str:
    """Escape text for the flite filter's text option."""
    return text.replace("\\", "").replace("'", "").replace(":", ",").replace(",", "\\,")


def _chapter_inputs(book: Book, numbers: list[int]) -> tuple[list[str], str]:
    """ffmpeg inputs and a filter graph that speaks each chapter name over a tone."""
    inputs: list[str] = []
    graph: list[str] = []
    for slot, number in enumerate(numbers):
        name = CHAPTER_NAMES[(number - 1) % len(CHAPTER_NAMES)]
        spoken = _say(f"{book.title}. Chapter {number}. {name}. This is synthetic test audio.")
        tone = 220 + 55 * number
        inputs += ["-f", "lavfi", "-i", f"flite=text='{spoken}':voice=slt",
                   "-f", "lavfi", "-i", f"sine=frequency={tone}:sample_rate=22050:duration={CHAPTER_SECONDS}"]
        graph.append(f"[{2 * slot}:a]aresample=22050,volume=1.5[v{slot}];[{2 * slot + 1}:a]volume=0.04[t{slot}];"
                     f"[v{slot}][t{slot}]concat=n=2:v=0:a=1,atrim=0:{CHAPTER_SECONDS},asetpts=N/SR/TB[c{slot}]")
    joined = "".join(f"[c{slot}]" for slot in range(len(numbers)))
    graph.append(f"{joined}concat=n={len(numbers)}:v=0:a=1[out]")
    return inputs, ";".join(graph)


def _tags(book: Book) -> dict[str, str]:
    tags = {
        "title": book.title, "artist": book.author, "album_artist": book.author, "album": book.title,
        "genre": ", ".join(book.genres), "date": "2020", "language": "eng",
        "comment": "Synthetic test audio generated for the Book Hoard e2e stack.",
    }
    if book.series:
        # Audiobookshelf reads the Series from "series"/"show" and its sequence
        # from "series-part"/"episode_id"; "grouping" is the common fallback.
        tags |= {"series": book.series, "series-part": str(book.position),
                 "show": book.series, "episode_id": str(book.position),
                 "grouping": f"{book.series} #{book.position}"}
    return tags


def _cover(book: Book, target: Path) -> None:
    """An ebook gets a Book cover, 600 by 900. An audiobook gets a square one,
    as audiobooks have, on purpose: Book Hoard must never show it."""
    size = "600x900" if book.kind == "epub" else "500x500"

    def text(value: str) -> str:
        return value.replace("\\", "").replace("'", "’").replace(":", "\\:").replace("%", "")

    words, lines, line = book.title.split(), [], ""
    for word in words:
        if len(line) + len(word) > 14 and line:
            lines.append(line)
            line = word
        else:
            line = f"{line} {word}".strip()
    lines.append(line)
    draw = [f"drawtext=fontfile={FONT}:text='{text(l)}':fontcolor=white:fontsize=44:x=(w-text_w)/2:y={150 + 60 * i}"
            for i, l in enumerate(lines)]
    draw.append(f"drawtext=fontfile={FONT}:text='{text(book.author)}':fontcolor=white@0.85:fontsize=26:x=(w-text_w)/2:y=h-110")
    if book.series:
        draw.append(f"drawtext=fontfile={FONT}:text='{text(book.series)} {book.position}':fontcolor=white@0.7:"
                    "fontsize=20:x=(w-text_w)/2:y=60")
    _run(["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi",
          "-i", f"color=c={book.colour}:s={size}", "-vf", ",".join(draw), "-frames:v", "1",
          "-map_metadata", "-1", str(target)])


def _audiobook(book: Book, target: Path) -> None:
    numbers = list(range(1, book.chapters + 1))
    tags = _tags(book)
    if book.kind == "m4b":
        meta = target / "chapters.ffmeta"
        lines = [";FFMETADATA1"]
        for number in numbers:
            lines += ["[CHAPTER]", "TIMEBASE=1/1000", f"START={(number - 1) * CHAPTER_SECONDS * 1000}",
                      f"END={number * CHAPTER_SECONDS * 1000}",
                      f"title=Chapter {number}: {CHAPTER_NAMES[(number - 1) % len(CHAPTER_NAMES)]}"]
        meta.write_text("\n".join(lines) + "\n")
        inputs, graph = _chapter_inputs(book, numbers)
        cmd = ["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", *inputs, "-i", str(meta),
               "-filter_complex", graph, "-map", "[out]", "-map_chapters", str(2 * len(numbers)),
               "-ac", "1", "-c:a", "aac", "-b:a", "32k", "-movflags", "+faststart+use_metadata_tags"]
        for key, value in tags.items():
            cmd += ["-metadata", f"{key}={value}"]
        _run([*cmd, "-f", "mp4", str(target / f"{book.title}.m4b")])
        meta.unlink()
        return
    codec = ["-c:a", "aac", "-b:a", "32k"] if book.kind == "m4a" else \
        ["-c:a", "libmp3lame", "-b:a", "32k", "-id3v2_version", "4"]
    for number in numbers:
        inputs, graph = _chapter_inputs(book, [number])
        cmd = ["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", *inputs, "-filter_complex", graph,
               "-map", "[out]", "-ac", "1", *codec]
        for key, value in (tags | {"track": f"{number}/{len(numbers)}"}).items():
            cmd += ["-metadata", f"{key}={value}"]
        _run([*cmd, str(target / f"{book.title} - {number:02d}.{book.kind}")])


SCRIPTED = ' properties="scripted"'


def _awkward() -> dict[int, str]:
    """Markup added after the heading of a chapter of the awkward EPUB, by chapter number.

    Each line says what it tries, so a test can look for the words. The link
    out of the Book goes to example.org, a name reserved for examples.
    """
    return {
        1: ('<figure><img src="images/plate.png" alt="Four squares of colour" width="240" height="160"/>'
            "<figcaption>Plate 1: four squares of colour.</figcaption></figure>"
            '<p>The lamp turns up <a href="chapter-2.xhtml#lamp">in the next chapter</a>, and the notes '
            'are kept <a href="https://example.org/book-hoard-e2e/notes">outside this Book</a>.</p>'
            "<p id=\"tapped\" onclick=\"document.title='onclick ran'\">Tapping this line should do nothing.</p>"
            '<p id="styled" style="color:#c00;position:fixed;top:0">This line asks to be red and fixed to '
            "the top of the screen.</p>"
            "<script>document.documentElement.setAttribute('data-script-ran', 'yes');</script>"),
        2: '<p id="lamp">This is the borrowed lamp the first chapter and the contents list point at.</p>',
    }


def _ncx(book_id: uuid.UUID, title: str, contents: str) -> str:
    """The same contents list in the older form. Grimmory 3.5.1 takes a nested
    list from here; from the EPUB 3 list alone it answers one flat entry for
    each chapter, named by the chapter's page title."""
    out, order = [], 0
    for piece in re.split(r"(<li>|</li>)", contents):
        if piece == "</li>":
            out.append("</navPoint>")
        link = re.search(r'<a href="([^"]+)">([^<]+)</a>', piece)
        if link:
            order += 1
            out.append(f'<navPoint id="n{order}" playOrder="{order}"><navLabel><text>{link[2]}</text></navLabel>'
                       f'<content src="{link[1]}"/>')
    return ('<?xml version="1.0" encoding="utf-8"?>\n'
            '<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1" xml:lang="en"><head>'
            f'<meta name="dtb:uid" content="urn:uuid:{book_id}"/><meta name="dtb:depth" content="3"/></head>'
            f"<docTitle><text>{title}</text></docTitle><navMap>{''.join(out)}</navMap></ncx>\n")


def _png(width: int, height: int) -> bytes:
    """A small picture in four flat colours, made here so no binary is committed."""
    colours = [(0xB5, 0x44, 0x3A), (0x2F, 0x6F, 0x8F), (0xD9, 0xA4, 0x41), (0x3F, 0x7D, 0x5A)]
    rows = b"".join(
        b"\x00" + b"".join(bytes(colours[(x * 2 >= width) + 2 * (y * 2 >= height)]) for x in range(width))
        for y in range(height))

    def chunk(kind: bytes, data: bytes) -> bytes:
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(rows, 9)) + chunk(b"IEND", b""))


def _pdf(book: Book, target: Path) -> None:
    """Two pages of filler text as a PDF, written out by hand."""
    seed = int(hashlib.sha256(book.key.encode()).hexdigest(), 16)
    place, thing = PLACES[seed % len(PLACES)], THINGS[(seed // 7) % len(THINGS)]

    def text(value: str) -> str:
        return value.replace("\\", "").replace("(", "\\(").replace(")", "\\)")

    pages = []
    for number in (1, 2):
        lines: list[str] = []
        for i in range(5):
            paragraph = PARAGRAPHS[(seed + number * 3 + i) % len(PARAGRAPHS)]
            lines += textwrap.wrap(paragraph.format(title=book.title, place=place, thing=thing), 84) + [""]
        heading = book.title if number == 1 else f"{book.title}, page {number}"
        pages.append(f"BT /F1 18 Tf 72 730 Td ({text(heading)}) Tj ET\nBT /F1 11 Tf 72 696 Td 15 TL\n"
                     + "\n".join(f"({text(line)}) Tj T*" for line in lines) + "\nET\n")

    kids = " ".join(f"{4 + 2 * i} 0 R" for i in range(len(pages)))
    objects = ["<< /Type /Catalog /Pages 2 0 R >>",
               f"<< /Type /Pages /Kids [{kids}] /Count {len(pages)} >>",
               "<< /Type /Font /Subtype /Type1 /BaseFont /Times-Roman /Encoding /WinAnsiEncoding >>"]
    for i, stream in enumerate(pages):
        objects.append("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] "
                       f"/Resources << /Font << /F1 3 0 R >> >> /Contents {5 + 2 * i} 0 R >>")
        objects.append(f"<< /Length {len(stream.encode('latin-1'))} >>\nstream\n{stream}endstream")
    objects.append(f"<< /Title ({text(book.title)}) /Author ({text(book.author)}) "
                   "/Subject (Synthetic filler text generated for the Book Hoard e2e stack.) "
                   f"/Keywords ({text(', '.join(book.genres))}) /Producer (Book Hoard e2e fixtures) "
                   "/CreationDate (D:20200101000000Z) >>")
    out = bytearray(b"%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
    offsets = []
    for number, body in enumerate(objects, start=1):
        offsets.append(len(out))
        out += f"{number} 0 obj\n{body}\nendobj\n".encode("latin-1")
    start = len(out)
    out += f"xref\n0 {len(objects) + 1}\n0000000000 65535 f \n".encode()
    out += "".join(f"{offset:010d} 00000 n \n" for offset in offsets).encode()
    out += (f"trailer\n<< /Size {len(objects) + 1} /Root 1 0 R /Info {len(objects)} 0 R >>\n"
            f"startxref\n{start}\n%%EOF\n").encode()
    (target / f"{book.title} - {book.author}.pdf").write_bytes(bytes(out))


def _epub(book: Book, target: Path, cover: Path) -> None:
    seed = int(hashlib.sha256(book.key.encode()).hexdigest(), 16)
    place, thing = PLACES[seed % len(PLACES)], THINGS[(seed // 7) % len(THINGS)]
    book_id = uuid.uuid5(NAMESPACE, book.key)
    numbers = list(range(1, book.chapters + 1))
    title, author = escape(book.title), escape(book.author)
    extra = _awkward() if book.awkward else {}

    def page(heading: str, body: str) -> str:
        return ('<?xml version="1.0" encoding="utf-8"?>\n<!DOCTYPE html>\n'
                '<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" '
                'lang="en" xml:lang="en">\n'
                f'<head><meta charset="utf-8"/><title>{heading}</title>'
                '<link rel="stylesheet" type="text/css" href="style.css"/></head>\n'
                f"<body>{body}</body>\n</html>\n")

    chapters = {}
    for number in numbers:
        name = CHAPTER_NAMES[(number - 1) % len(CHAPTER_NAMES)]
        paragraphs = [PARAGRAPHS[(seed + number * 3 + i) % len(PARAGRAPHS)] for i in range(18)]
        body = f'<section epub:type="chapter"><h1>Chapter {number}: {name}</h1>' + extra.get(number, "") + "".join(
            f"<p>{escape(p.format(title=book.title, place=place, thing=thing))}</p>" for p in paragraphs) + "</section>"
        chapters[f"chapter-{number}.xhtml"] = page(f"Chapter {number}", body)

    def entry(n: int, inner: str = "") -> str:
        return (f'<li><a href="chapter-{n}.xhtml">Chapter {n}: {CHAPTER_NAMES[(n - 1) % len(CHAPTER_NAMES)]}</a>'
                f"{inner}</li>")

    contents = "".join(entry(n) for n in numbers)
    if book.awkward:
        # Two parts, their chapters, and one place inside a chapter: three deep.
        contents = ('<li><a href="chapter-1.xhtml">Part One: Downstairs</a><ol>' + entry(1)
                    + entry(2, '<ol><li><a href="chapter-2.xhtml#lamp">The borrowed lamp itself</a></li></ol>')
                    + '</ol></li><li><a href="chapter-3.xhtml">Part Two: Upstairs</a><ol>'
                    + "".join(entry(n) for n in numbers[2:]) + "</ol></li>")
    nav = page("Contents", f'<nav epub:type="toc" id="toc"><h1>Contents</h1><ol>{contents}</ol></nav>')
    series = ""
    if book.series:
        series = (f'<meta property="belongs-to-collection" id="series">{escape(book.series)}</meta>'
                  '<meta refines="#series" property="collection-type">series</meta>'
                  f'<meta refines="#series" property="group-position">{book.position}</meta>'
                  f'<meta name="calibre:series" content="{escape(book.series)}"/>'
                  f'<meta name="calibre:series_index" content="{book.position}"/>')
    manifest = "".join(f'<item id="c{n}" href="chapter-{n}.xhtml" media-type="application/xhtml+xml"'
                       f'{SCRIPTED if book.awkward and n == 1 else ""}/>' for n in numbers)
    if book.awkward:
        manifest += ('<item id="plate" href="images/plate.png" media-type="image/png"/>'
                     '<item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>')
    spine = "".join(f'<itemref idref="c{n}"/>' for n in numbers)
    opf = ('<?xml version="1.0" encoding="utf-8"?>\n'
           '<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="book-id" xml:lang="en">'
           '<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">'
           f'<dc:identifier id="book-id">urn:uuid:{book_id}</dc:identifier>'
           f"<dc:title>{title}</dc:title><dc:creator>{author}</dc:creator><dc:language>en</dc:language>"
           "<dc:publisher>Book Hoard e2e fixtures</dc:publisher><dc:date>2020-01-01</dc:date>"
           "<dc:description>Synthetic filler text generated for the Book Hoard e2e stack.</dc:description>"
           + "".join(f"<dc:subject>{escape(g)}</dc:subject>" for g in book.genres)
           + '<meta property="dcterms:modified">2020-01-01T00:00:00Z</meta>'
           '<meta name="cover" content="cover"/>' + series + "</metadata>"
           '<manifest><item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>'
           '<item id="css" href="style.css" media-type="text/css"/>'
           '<item id="cover" href="cover.jpg" media-type="image/jpeg" properties="cover-image"/>'
           + manifest + f"</manifest><spine{' toc=\"ncx\"' if book.awkward else ''}>{spine}</spine></package>\n")
    container = ('<?xml version="1.0" encoding="utf-8"?>\n'
                 '<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles>'
                 '<rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>'
                 "</rootfiles></container>\n")
    with zipfile.ZipFile(target / f"{book.title} - {book.author}.epub", "w") as archive:
        # The mimetype entry must come first and be stored uncompressed.
        archive.writestr(zipfile.ZipInfo("mimetype"), "application/epub+zip", zipfile.ZIP_STORED)
        deflated = {"compress_type": zipfile.ZIP_DEFLATED}
        archive.writestr("META-INF/container.xml", container, **deflated)
        archive.writestr("OEBPS/content.opf", opf, **deflated)
        archive.writestr("OEBPS/nav.xhtml", nav, **deflated)
        archive.writestr("OEBPS/style.css", "body{font-family:serif;line-height:1.5}h1{font-size:1.4em}", **deflated)
        archive.write(cover, "OEBPS/cover.jpg", **deflated)
        for name, text in chapters.items():
            archive.writestr(name if "/" in name else f"OEBPS/{name}", text, **deflated)
        if book.awkward:
            archive.writestr("OEBPS/images/plate.png", _png(240, 160), **deflated)
            archive.writestr("OEBPS/toc.ncx", _ncx(book_id, title, contents), **deflated)


def build_one(book: Book, target: Path) -> Path:
    """Make one Book's files in target, replacing whatever is there."""
    shutil.rmtree(target, ignore_errors=True)
    target.mkdir(parents=True)
    if book.kind == "pdf":
        _pdf(book, target)
        return target
    cover = target / "cover.jpg"
    _cover(book, cover)
    if book.kind == "epub":
        _epub(book, target, cover)
        cover.unlink()
    else:
        _audiobook(book, target)
    return target


def build(root: Path) -> dict[str, Path]:
    """Make every Book under root/<audio|ebook>/<library>/ and return key -> folder.

    A Book with a marker under root/.done is left alone, so a second run costs
    nothing and the files keep their identity.
    """
    built: dict[str, Path] = {}
    (root / ".done").mkdir(parents=True, exist_ok=True)
    for kind, books in (("audio", AUDIOBOOKS), ("ebook", EBOOKS)):
        for book in books:
            target = root / kind / book.library / book.folder
            built[book.key] = target
            marker = root / ".done" / hashlib.sha256(book.key.encode()).hexdigest()[:24]
            if marker.exists():
                continue
            build_one(book, target)
            marker.write_text(json.dumps({"key": book.key}) + "\n")
    return built


if __name__ == "__main__":
    import sys

    out = build(Path(sys.argv[1]))
    print(f"{len(out)} Books under {sys.argv[1]}")
