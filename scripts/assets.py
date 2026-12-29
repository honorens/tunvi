#!/usr/bin/env python3
"""Rebuild the fonts, flags and icons bundled with the graphical app.

Run "make assets" after changing internal/gui/locales: Chinese, Japanese and
Korean fonts contain only the characters that the app displays. Needs network
access, fonttools (pip install fonttools) and rsvg-convert (librsvg).
"""
import json
import subprocess
import tempfile
import urllib.request
from pathlib import Path

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib import instancer

ROOT = Path(__file__).resolve().parent.parent
GUI = ROOT / "internal" / "gui"
GOOGLE = "https://raw.githubusercontent.com/google/fonts/main/ofl/"
FLAGS = "https://raw.githubusercontent.com/HatScripts/circle-flags/gh-pages/"

LATIN = [(0x20, 0x7E), (0xA0, 0x24F), (0x2B0, 0x36F), (0x1E00, 0x1EFF), (0x2010, 0x2044),
         (0x20A0, 0x20BF), (0x2116, 0x2116), (0x2122, 0x2122), (0x2190, 0x2193)]
CYRILLIC = [(0x400, 0x52F)]
EVERYTHING = [(0x20, 0x10FFFF)]

# file, source, axes, characters (None: only those in the locale), center of
# the visible letters above the baseline in 1/1000 em.
FONTS = [
    ("overpass-regular", "overpass/Overpass%5Bwght%5D.ttf", {"wght": 400}, LATIN + CYRILLIC, 350),
    ("overpass-bold", "overpass/Overpass%5Bwght%5D.ttf", {"wght": 700}, LATIN + CYRILLIC, 350),
    ("overpass-mono", "overpassmono/OverpassMono%5Bwght%5D.ttf", {"wght": 400}, LATIN + CYRILLIC, 350),
    ("noto-arabic", "notosansarabic/NotoSansArabic%5Bwdth,wght%5D.ttf", {"wght": 500, "wdth": 100}, EVERYTHING, 300),
    ("noto-devanagari", "notosansdevanagari/NotoSansDevanagari%5Bwdth,wght%5D.ttf", {"wght": 500, "wdth": 100}, EVERYTHING, 320),
    ("noto-bengali", "notosansbengali/NotoSansBengali%5Bwdth,wght%5D.ttf", {"wght": 500, "wdth": 100}, EVERYTHING, 320),
    ("noto-thai", "notosansthai/NotoSansThai%5Bwdth,wght%5D.ttf", {"wght": 500, "wdth": 100}, EVERYTHING, 320),
    ("noto-zh", "notosanssc/NotoSansSC%5Bwght%5D.ttf", {"wght": 500}, None, 380),
    ("noto-ja", "notosansjp/NotoSansJP%5Bwght%5D.ttf", {"wght": 500}, None, 380),
    ("noto-ko", "notosanskr/NotoSansKR%5Bwght%5D.ttf", {"wght": 500}, None, 380),
]

# A flag stands for the language in the settings, not for a country of its speakers.
LANGUAGES = {
    "en": "gb", "zh": "cn", "hi": "in", "es": "es", "fr": "fr", "ar": "sa", "bn": "bd",
    "pt": "br", "ru": "ru", "ur": "pk", "id": "id", "de": "de", "ja": "jp", "tr": "tr",
    "vi": "vn", "ko": "kr", "fa": "ir", "it": "it", "th": "th", "pl": "pl",
}
NAMES = "简体中文 日本語 한국어"  # shown in every language


def download(url: str, target: Path) -> None:
    with urllib.request.urlopen(url, timeout=120) as response:
        target.write_bytes(response.read())


def center_line(font: TTFont, center: int) -> None:
    """Put the middle of the line box on the middle of the letters.

    Text layout centers the box from ascender to descender (plus the line
    gap), so uneven metrics make a label look too high in its button.
    """
    em = font["head"].unitsPerEm
    ascent, descent = round(em * (center + 633) / 1000), round(em * (center - 633) / 1000)
    hhea, os2 = font["hhea"], font["OS/2"]
    hhea.ascent, hhea.descent, hhea.lineGap = ascent, descent, 0
    os2.sTypoAscender, os2.sTypoDescender, os2.sTypoLineGap = ascent, descent, 0
    os2.usWinAscent, os2.usWinDescent = ascent, -descent


def build_font(source: Path, name: str, axes: dict, ranges, center: int) -> None:
    font = instancer.instantiateVariableFont(TTFont(source), axes)
    if ranges is None:
        locale = json.loads((GUI / "locales" / f"{name.removeprefix('noto-')}.json").read_text("utf-8"))
        characters = {ord(c) for c in "".join(locale.values()) + NAMES}
    else:
        characters = {c for first, last in ranges for c in range(first, min(last, 0x2FFFF) + 1)}
    options = subset.Options(layout_features=["*"], hinting=False, notdef_outline=True, name_IDs=[0, 1, 2, 13, 14])
    subsetter = subset.Subsetter(options)
    subsetter.populate(unicodes=characters)
    subsetter.subset(font)
    center_line(font, center)
    target = GUI / "fonts" / f"{name}.ttf"
    font.save(target)
    print(f"{target.name}: {target.stat().st_size // 1024} KB")


def render(svg: Path, side: int, target: Path) -> None:
    target.parent.mkdir(parents=True, exist_ok=True)
    subprocess.run(["rsvg-convert", "-w", str(side), "-h", str(side), "-o", target, svg], check=True)


def build_icons(work: Path) -> None:
    """Launcher icons for Android 7, which has no adaptive ones, and the web page."""
    icon = ROOT / "docs" / "images" / "icon.svg"
    rounded = work / "rounded.svg"
    rounded.write_text(
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024">'
        '<clipPath id="round"><rect x="40" y="40" width="944" height="944" rx="200"/></clipPath>'
        f'<g clip-path="url(#round)">{icon.read_text("utf-8")}</g></svg>', "utf-8")
    res = ROOT / "android" / "src" / "main" / "res"
    for density, side in {"mdpi": 48, "hdpi": 72, "xhdpi": 96, "xxhdpi": 144, "xxxhdpi": 192}.items():
        render(rounded, side, res / f"mipmap-{density}" / "ic_launcher.png")
    render(icon, 512, ROOT / "site" / "open" / "icon.png")


def main() -> None:
    with tempfile.TemporaryDirectory() as directory:
        work, sources = Path(directory), {}
        for name, path, axes, ranges, center in FONTS:
            if path not in sources:
                sources[path] = work / f"{len(sources)}.ttf"
                download(GOOGLE + path, sources[path])
            build_font(sources[path], name, axes, ranges, center)
        download(GOOGLE + "overpass/OFL.txt", GUI / "fonts" / "OFL.txt")
        download(GOOGLE + "notosans/OFL.txt", GUI / "fonts" / "OFL-Noto.txt")

        flags = GUI / "flags"
        flags.mkdir(exist_ok=True)
        download(FLAGS + "LICENSE.md", flags / "LICENSE.md")
        for language, country in LANGUAGES.items():
            svg = work / f"{country}.svg"
            download(f"{FLAGS}flags/{country}.svg", svg)
            render(svg, 96, flags / f"{language}.png")
        build_icons(work)


if __name__ == "__main__":
    main()
