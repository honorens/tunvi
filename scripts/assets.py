#!/usr/bin/env python3
"""Rebuild the fonts, country names, flags and icons bundled with the graphical app.

Run "make assets" after changing internal/gui/locales: Chinese, Japanese and
Korean fonts contain only the characters that the app displays. Needs network
access, fonttools (pip install fonttools) and rsvg-convert (librsvg).
"""
import json
import subprocess
import tempfile
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib import instancer

ROOT = Path(__file__).resolve().parent.parent
GUI = ROOT / "internal" / "gui"
COUNTRY = ROOT / "internal" / "country"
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

CLDR = "https://raw.githubusercontent.com/unicode-org/cldr-json/48.0.0/cldr-json/cldr-localenames-full/main/"
# ISO 3166-1 alpha-2, without uninhabited territories.
COUNTRIES = """
    ad ae af ag ai al am ao ar as at au aw ax az ba bb bd be bf bg bh bi bj bl bm bn bo bq br bs bt bw by bz
    ca cc cd cf cg ch ci ck cl cm cn co cr cu cv cw cx cy cz de dj dk dm do dz ec ee eg eh er es et fi fj fk fm fo fr
    ga gb gd ge gf gg gh gi gl gm gn gp gq gr gt gu gw gy hk hn hr ht hu id ie il im in io iq ir is it je jm jo jp
    ke kg kh ki km kn kp kr kw ky kz la lb lc li lk lr ls lt lu lv ly ma mc md me mf mg mh mk ml mm mn mo mp mq mr ms
    mt mu mv mw mx my mz na nc ne nf ng ni nl no np nr nu nz om pa pe pf pg ph pk pl pm pn pr ps pt pw py qa
    re ro rs ru rw sa sb sc sd se sg sh si sj sk sl sm sn so sr ss st sv sx sy sz tc td tg th tj tk tl tm tn to tr tt
    tv tw tz ua ug us uy uz va vc ve vg vi vn vu wf ws xk ye yt za zm zw
""".split()
LANGUAGES = "en zh hi es fr ar bn pt ru ur id de ja tr vi ko fa it th pl".split()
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
        countries = json.loads((COUNTRY / "names" / f"{name.removeprefix('noto-')}.json").read_text("utf-8"))
        characters = {ord(c) for c in "".join([*locale.values(), *countries.values(), NAMES])}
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


def build_names(work: Path) -> None:
    """The names that people use, in every language of the app."""
    short = {"HK", "MO", "PS"}  # their full names are official designations
    target = COUNTRY / "names"
    target.mkdir(parents=True, exist_ok=True)
    download("https://www.unicode.org/license.txt", target / "LICENSE")
    for language in LANGUAGES:
        source = work / f"{language}.json"
        download(f"{CLDR}{language}/territories.json", source)
        territories = json.loads(source.read_text("utf-8"))["main"][language]["localeDisplayNames"]["territories"]
        names = {c: territories.get(f"{c}-alt-short", territories[c]) if c in short else territories[c]
                 for c in map(str.upper, COUNTRIES)}
        (target / f"{language}.json").write_text(json.dumps(names, ensure_ascii=False, indent=1) + "\n", "utf-8")


def build_flags(work: Path) -> None:
    target = COUNTRY / "flags"
    target.mkdir(parents=True, exist_ok=True)
    download(FLAGS + "LICENSE.md", target / "LICENSE.md")

    def build(country: str) -> None:
        svg = work / f"{country}.svg"
        download(f"{FLAGS}flags/{country}.svg", svg)
        if (alias := svg.read_text("utf-8").strip()).endswith(".svg"):  # a symbolic link
            download(f"{FLAGS}flags/{alias}", svg)
        render(svg, 96, target / f"{country}.png")

    with ThreadPoolExecutor(8) as pool:
        list(pool.map(build, COUNTRIES))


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
        build_names(work)  # before the fonts, which contain their characters
        build_flags(work)
        for name, path, axes, ranges, center in FONTS:
            if path not in sources:
                sources[path] = work / f"{len(sources)}.ttf"
                download(GOOGLE + path, sources[path])
            build_font(sources[path], name, axes, ranges, center)
        download(GOOGLE + "overpass/OFL.txt", GUI / "fonts" / "OFL.txt")
        download(GOOGLE + "notosans/OFL.txt", GUI / "fonts" / "OFL-Noto.txt")

        build_icons(work)


if __name__ == "__main__":
    main()
