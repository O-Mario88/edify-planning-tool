#!/usr/bin/env python3
"""Build the ready-made lists of places that "Add a country" fills in.

    python3 -I scripts/build_country_places.py <folder of downloads>

The folder holds, for each country below, the UN's administrative boundaries
from the Humanitarian Data Exchange (https://data.humdata.org/dataset/cod-ab-<iso>)
as <iso>.xlsx, and for the two countries whose lowest level the UN does not
publish:

    ken_admin2.geojson   from the UN's cod-ab-ken GeoJSON
    KEN-ADM3.geojson     wards, https://www.geoboundaries.org (gbOpen, KEN, ADM3)
    RWA-ADM2.geojson ... RWA-ADM4.geojson, the same (RWA)

Each list is written to platform/web/src/data/places/<CODE>.json. What is
corrected, left out or renamed is written below, never done by hand in the
lists. Sources, dates and limits: docs/migration/203-separate-country-copies.md.
"""

import collections
import json
import pathlib
import re
import sys

import openpyxl

OUT = pathlib.Path(__file__).resolve().parent.parent / "platform/web/src/data/places"
UN = "UN OCHA, Common Operational Datasets"


def rows(folder, iso, level):
    """The names of every unit at a level, each with its parents."""
    sheet = openpyxl.load_workbook(folder / f"{iso}.xlsx", read_only=True)[f"{iso}_admin{level}"]
    lines = sheet.iter_rows(values_only=True)
    head = next(lines)
    at = [head.index(f"adm{i}_name") for i in range(1, level + 1)]
    return [[" ".join(str(line[i] or "").split()) for i in at] for line in lines]


# ---- Which unit another lies in, for lists that give no parents ------------


def shapes(path, name="shapeName"):
    out = []
    for feature in json.loads(path.read_text())["features"]:
        g = feature["geometry"]
        polygons = [g["coordinates"]] if g["type"] == "Polygon" else g["coordinates"]
        points = [q for p in polygons for q in p[0]]
        xs, ys = [q[0] for q in points], [q[1] for q in points]
        label = name(feature["properties"]) if callable(name) else feature["properties"][name]
        out.append({"name": label, "polygons": polygons, "box": (min(xs), min(ys), max(xs), max(ys))})
    return out


def in_ring(x, y, ring):
    inside, b = False, ring[-1]
    for a in ring:
        if (a[1] > y) != (b[1] > y) and x < (b[0] - a[0]) * (y - a[1]) / (b[1] - a[1]) + a[0]:
            inside = not inside
        b = a
    return inside


def contains(shape, x, y):
    x0, y0, x1, y1 = shape["box"]
    return x0 <= x <= x1 and y0 <= y <= y1 and any(
        in_ring(x, y, p[0]) and not any(in_ring(x, y, hole) for hole in p[1:]) for p in shape["polygons"]
    )


def parent(shape, above):
    """The unit above that holds most of a grid of points inside the shape."""
    x0, y0, x1, y1 = shape["box"]
    points = []
    for n in (7, 25, 70):
        grid = [(x0 + (x1 - x0) * (i + 0.5) / n, y0 + (y1 - y0) * (j + 0.5) / n) for i in range(n) for j in range(n)]
        points = [p for p in grid if contains(shape, *p)]
        if len(points) >= 5:
            break
    votes = collections.Counter(next((i for i, up in enumerate(above) if contains(up, *p)), None) for p in points)
    votes.pop(None, None)
    return above[votes.most_common(1)[0][0]]


# ---- One country at a time -------------------------------------------------


def rwanda(folder):
    levels = [shapes(folder / f"RWA-ADM{n}.geojson") for n in (2, 3, 4)]
    province = {d: p for p, d in rows(folder, "rwa", 2)}
    district = {id(s): parent(s, levels[0])["name"] for s in levels[1]}
    out = []
    for cell in levels[2]:
        sector = parent(cell, levels[1])
        # "Rukiri ii", "Rango b"
        cell["name"] = re.sub(r" (i{1,3}|[ab])$", lambda m: m[0].upper(), cell["name"])
        out.append([province[district[id(sector)]].replace("Kigali City", "City of Kigali"), district[id(sector)], sector["name"], cell["name"]])
    return out


KENYA_REGIONS = {
    "Central": "Kiambu, Kirinyaga, Murang'a, Nyandarua, Nyeri",
    "Coast": "Kilifi, Kwale, Lamu, Mombasa, Taita Taveta, Tana River",
    "Eastern": "Embu, Isiolo, Kitui, Machakos, Makueni, Marsabit, Meru, Tharaka-Nithi",
    "Nairobi": "Nairobi",
    "North Eastern": "Garissa, Mandera, Wajir",
    "Nyanza": "Homa Bay, Kisii, Kisumu, Migori, Nyamira, Siaya",
    "Rift Valley": "Baringo, Bomet, Elgeyo-Marakwet, Kajiado, Kericho, Laikipia, Nakuru, Nandi, Narok, Samburu, "
    "Trans Nzoia, Turkana, Uasin Gishu, West Pokot",
    "Western": "Bungoma, Busia, Kakamega, Vihiga",
}
# The electoral commission's names, where the UN's file has old or misspelt ones.
KENYA_NAMES = {
    "Dagoretti": "Dagoretti South", "Kilimani": "Dagoretti North", "Langata": "Lang'ata", "Cental Imenti": "Central Imenti",
    "Gachoka": "Mbeere South", "Siakago": "Mbeere North", "Nithi": "Chuka/Igambang'ombe", "Mukurweni": "Mukurweini", "Dujis": "Garissa Township",
    "Mwingi East": "Mwingi Central", "Homa Bay": "Homa Bay Town", "Mt. Elgon": "Mount Elgon", "Buret": "Bureti",
    # The file has these two the wrong way round.
    "Laikipia East": "Laikipia West", "Laikipia West": "Laikipia East",
}
# Wards that the shapes put in a neighbour, by the commission's gazetted list.
KENYA_MOVES = {
    "Mombasa": {"Jomvu": ["Miritini"]},
    "Taita Taveta": {"Voi": ["Kasigau"]},
    "Wajir": {"Tarbaj": ["Sarman"]},
    "Mandera": {"Lafey": ["Libehia"]},
    "Meru": {"Buuri": ["Kibirichia"], "South Imenti": ["Nkuene"]},
    "Kitui": {"Mwingi Central": ["Central"]},
    "Makueni": {"Kibwezi West": ["Nguu/Masumba", "Emali/Mulala"]},
    "Nyandarua": {"Kinangop": ["Murungaru", "North Kinangop"], "Ol Kalou": ["Kanjuiri Ridge", "Mirangine"]},
    "Kirinyaga": {"Mwea": ["Mutithi"], "Kirinyaga Central": ["Inoi"]},
    "Murang'a": {"Kiharu": ["Murarandia"]},
    "Kiambu": {"Ruiru": ["Gitothua", "Biashara"], "Kiambaa": ["Ndenderu"], "Kabete": ["Nyadhuna", "Uthiru"]},
    "Laikipia": {"Laikipia East": ["Umande"]},
    "Kajiado": {"Kajiado North": ["Oloolua", "Ngong"]},
    "Kakamega": {"Mumias West": ["Mumias North"]},
    "Kisumu": {"Kisumu Central": ["Nyalenda B", "Shaurimoyo Kaloleni"], "Kisumu East": ["Nyalenda 'A'", "Manyatta 'B'"]},
    "Migori": {"Kuria East": ["Gokeharaka/Getambwega"]},
    "Nairobi": {
        "Kibra": ["Laini Saba"], "Ruaraka": ["Mathare North"], "Embakasi North": ["Dandora Area I"],
        "Mathare": ["Mlango Kubwa", "Mabatini"], "Kamukunji": ["Eastleigh South"],
    },
}
KENYA_NOT_WARDS = {"Lake Nakuru National Park", "Shimba Hills National Reserve"}
KENYA_SPELLING = {
    "Bukira Centrl/Ikerege": "Bukira Central/Ikerege", "Gombatobongwe": "Gombato Bongwe", "Pongwekikoneni": "Pongwe/Kikoneni", "Mackinnon-Road": "Mackinnon Road",
    "Kachien'g": "Kachieng", "Embobut /Embulot": "Embobut/Embulot", "Nyalenda 'A'": "Nyalenda A", "Manyatta 'B'": "Manyatta B",
    "Township (Kiambu)": "Township", "Township (Thika)": "Township", "Tindiret": "Tinderet",
}


def kenya(folder):
    region = {county: r for r, counties in KENYA_REGIONS.items() for county in counties.split(", ")}
    above = shapes(folder / "ken_admin2.geojson", lambda p: (p["adm1_name"], p["adm2_name"]))
    moved = {(county, ward): to for county, moves in KENYA_MOVES.items() for to, wards in moves.items() for ward in wards}
    found = []
    for shape in shapes(folder / "KEN-ADM3.geojson"):
        ward = " ".join(shape["name"].split())
        if ward in KENYA_NOT_WARDS:
            continue
        county, sub = parent(shape, above)["name"]
        # Kibish lies along the disputed Ilemi border. The commission has it in Turkana North.
        if ward == "Kibish":
            county, sub = "Turkana", "Turkana North"
        sub = moved.get((county, ward), KENYA_NAMES.get(sub, sub))
        # "Moi'S Bridge", "Dandora Area Iii": capitals lost or gained in the file.
        ward = KENYA_SPELLING.get(ward, ward)
        ward = re.sub(r"(?<=[a-z]')[A-Z]", lambda m: m[0].lower(), ward)
        ward = re.sub(r"\b(Ii|Iii|Iv)$", lambda m: m[0].upper(), ward)
        place = [region[county], county, sub, ward]
        if place in found:
            # Two shapes named Mwiki, in Nairobi and across the line in Ruiru, and one ward drawn twice.
            if ward == "Mwiki":
                place = ["Central", "Kiambu", "Ruiru", ward]
            elif ward == "Tarakwa":
                continue
            else:
                raise SystemExit(f"Kenya: {place} is there twice")
        found.append(place)
    found.append(["Coast", "Taita Taveta", "Wundanyi", "Wumingu/Kishushe"])  # not in the file
    return found


def tanzania(folder):
    out = []
    for region, district, ward in rows(folder, "tza", 3):
        # Ng`ambo, Dule "B", and KiruaVunjo without its space.
        ward = re.sub(r"(?<=[a-z])(?=[A-Z])", " ", ward.replace("`", "'").replace('"', ""))
        out.append([region.replace("Dar-es-salaam", "Dar es Salaam"), district, re.sub(r" '(\w)'$", r" \1", ward)])
    return out


def burundi(folder):
    return [r for r in rows(folder, "bdi", 4) if not any(name.startswith("Parc ") for name in r)]


def south_sudan(folder):
    return [r for r in rows(folder, "ssd", 3) if r[0] != "Ilemi Triangle"]


def ethiopia(folder):
    out = []
    for region, zone, woreda in rows(folder, "eth", 3):
        # Areas in dispute are left for the administrator to place.
        if region == "Contested" or woreda == "Gambela National Park":
            continue
        # Both regions have a "Central" and a "Southern", and a name is used once.
        if region in ("Sidama", "Tigray") and re.match(r"(Central|\w+ern|\w+ \w+ern)$", zone):
            zone = f"{zone} {region}"
        zone = {"Region 14": "Addis Ababa", "North Shewa (AM)": "North Shewa (Amhara)", "North Shewa (OR)": "North Shewa (Oromia)", "Mao-komo Special": "Mao-Komo Special"}.get(zone, zone)
        zone = re.sub(r" /(Zone \d)$", r" (\1)", zone).replace("town Admin", "Town Administration")
        # "Bure (AM)", "Kersa (Jimma)": told apart by the zone they are in.
        out.append([region, zone, re.sub(r" \([^)]*\)$", "", woreda)])
    return out


def somalia(folder):
    return [r for r in rows(folder, "som", 2) if r[1] != "Unspecified"]


def dr_congo(folder):
    return rows(folder, "cod", 2)


def djibouti(folder):
    names = {
        "Ras Dika & Boulhaos 1Er": "1st arrondissement (Ras Dika, Boulaos)", "Boulhoas 2Eme": "2nd arrondissement (Boulaos)", "Boulhoas 3Eme": "3rd arrondissement (Boulaos)",
        "Balbala 4Eme": "4th arrondissement (Balbala)", "Balbala 5Eme": "5th arrondissement (Balbala)", "Dickil": "Dikhil",
    }
    return [[{"Dikhill": "Dikhil"}.get(r, r), names.get(d, d)] for r, d in rows(folder, "dji", 2)]


def eritrea(folder):
    return rows(folder, "eri", 2)


# code: how it is read, its levels, its source, the date the list describes,
# how many there are at each level, and what an administrator should know.
COUNTRIES = {
    "RW": (rwanda, ("Province", "District", "Sector", "Cell"), f"National Institute of Statistics of Rwanda ({UN}); cells from geoBoundaries", "2018", (5, 30, 416, 2147), ""),
    "KE": (kenya, ("Region", "County", "Sub-county", "Ward"), f"Independent Electoral and Boundaries Commission ({UN}); wards from geoBoundaries, checked against the Kenya Gazette", "2025", (8, 47, 290, 1450),
           "The sub-counties are the 290 constituencies, which county governments follow. The national administration draws some differently."),
    "TZ": (tanzania, ("Region", "District", "Ward", "Village"), f"National Bureau of Statistics ({UN})", "2018", (31, 170, 3643), "Districts and wards made since 2018 are not in it. Add them if you need them."),
    "BI": (burundi, ("Province", "Commune", "Zone", "Colline"), f"Bureau de Centralisation Géomatique ({UN})", "2026", (5, 42, 451, 3046), "This is the new map of 5 provinces and 42 communes."),
    "SS": (south_sudan, ("State", "County", "Payam", "Boma"), f"National Bureau of Statistics and partners ({UN})", "2024", (11, 79, 512), "The Pibor and Ruweng administrative areas are listed under Jonglei and Unity, as the UN lists them."),
    "ET": (ethiopia, ("Region", "Zone", "Woreda", "Kebele"), f"Central Statistics Agency and regional bureaus ({UN})", "2026", (14, 104, 1129), "Three areas whose boundaries are in dispute are left out. Add them if you need them."),
    "SO": (somalia, ("Region", "District", "", ""), f"OCHA Somalia ({UN})", "2026", (18, 90), "These are the 18 regions the UN uses. The federal member states are not a level in it."),
    "CD": (dr_congo, ("Province", "Territory or city", "Sector or chiefdom", "Groupement"), f"GRID3 and the Ministry of Public Health ({UN})", "2026", (26, 165), "No official list of sectors and chiefdoms was found, so the list stops at territories and cities."),
    "DJ": (djibouti, ("Region", "Sub-prefecture", "", ""), f"Direction de la Statistique ({UN})", "2023", (6, 23), "In Djibouti City these are the arrondissements."),
    "ER": (eritrea, ("Region", "Sub-region", "", ""), f"OCHA ({UN})", "2025", (6, 58), "Eritrea’s own words are zoba and sub-zoba."),
}


def main():
    folder = pathlib.Path(sys.argv[1])
    OUT.mkdir(parents=True, exist_ok=True)
    for code, (read, levels, source, as_of, expected, note) in COUNTRIES.items():
        paths = {tuple(" ".join(name.split()) for name in path) for path in read(folder)}
        counts = tuple(len({p[:n] for p in paths}) for n in range(1, len(next(iter(paths))) + 1))
        if counts != expected:
            raise SystemExit(f"{code}: {counts} places, not {expected}")
        tree = {}
        for path in sorted(paths, key=lambda p: [name.casefold() for name in p]):
            at = tree
            for name in path[:-2]:
                at = at.setdefault(name, {})
            at.setdefault(path[-2], []).append(path[-1])
        text = json.dumps({"levels": levels, "source": source, "asOf": as_of, "note": note, "places": tree}, ensure_ascii=False, separators=(",", ":"))
        (OUT / f"{code}.json").write_text(text + "\n")
        print(code, counts)


if __name__ == "__main__":
    main()
