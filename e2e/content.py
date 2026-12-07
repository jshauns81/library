"""Synthetic Books for the e2e stack. TEST ONLY.

Every title, author and Series below is invented. Audio is a synthetic voice
reading the chapter name followed by a quiet tone; ebook text is filler written
for this file. Nothing here is committed as a binary: seed.py calls build() to
make the files with ffmpeg at seed time.
"""

from __future__ import annotations

import hashlib
import json
import shutil
import subprocess
import uuid
import zipfile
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
    kind: str = "m4b"  # m4b (one file with chapters), mp3 or m4a (one file per chapter) or epub
    genres: list[str] = field(default_factory=lambda: ["Fantasy"])
    chapters: int = 3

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


def _epub(book: Book, target: Path, cover: Path) -> None:
    seed = int(hashlib.sha256(book.key.encode()).hexdigest(), 16)
    place, thing = PLACES[seed % len(PLACES)], THINGS[(seed // 7) % len(THINGS)]
    book_id = uuid.uuid5(NAMESPACE, book.key)
    numbers = list(range(1, book.chapters + 1))
    title, author = escape(book.title), escape(book.author)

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
        body = f'<section epub:type="chapter"><h1>Chapter {number}: {name}</h1>' + "".join(
            f"<p>{escape(p.format(title=book.title, place=place, thing=thing))}</p>" for p in paragraphs) + "</section>"
        chapters[f"chapter-{number}.xhtml"] = page(f"Chapter {number}", body)

    nav = page("Contents", '<nav epub:type="toc" id="toc"><h1>Contents</h1><ol>' + "".join(
        f'<li><a href="chapter-{n}.xhtml">Chapter {n}: {CHAPTER_NAMES[(n - 1) % len(CHAPTER_NAMES)]}</a></li>'
        for n in numbers) + "</ol></nav>")
    series = ""
    if book.series:
        series = (f'<meta property="belongs-to-collection" id="series">{escape(book.series)}</meta>'
                  '<meta refines="#series" property="collection-type">series</meta>'
                  f'<meta refines="#series" property="group-position">{book.position}</meta>'
                  f'<meta name="calibre:series" content="{escape(book.series)}"/>'
                  f'<meta name="calibre:series_index" content="{book.position}"/>')
    manifest = "".join(f'<item id="c{n}" href="chapter-{n}.xhtml" media-type="application/xhtml+xml"/>' for n in numbers)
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
           + manifest + f"</manifest><spine>{spine}</spine></package>\n")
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


def build_one(book: Book, target: Path) -> Path:
    """Make one Book's files in target, replacing whatever is there."""
    shutil.rmtree(target, ignore_errors=True)
    target.mkdir(parents=True)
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
