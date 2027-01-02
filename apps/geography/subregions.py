"""Canonical district -> UBOS sub-region grouping.

The sub-region is a UBOS *statistical* grouping used in survey reporting
(UNHS/UDHS). It sits between region (adm1) and district (adm2) but is not an
administrative level, so it carries no boundary geometry and appears in no
common operational dataset -- it cannot be derived from the COD-AB files the
rest of the geography is built from. That is why it lives here as controlled
reference data rather than being imported.

Each sub-region nests wholly inside one region, so the lists below partition
the 136 operational UBOS districts exactly. check() enforces that; the migration and
the test suite both call it.

There are two groupings. SUBREGIONS is the ten UBOS uses for its household
surveys, and what Edify has used from the start. CENSUS_SUBREGIONS is the
seventeen of the 2024 census. A database uses one of them, sync() keeps to the
one it finds, and only the regroup_sub_regions command changes from one to the
other.
"""

from dataclasses import dataclass, field

# name -> (parent region, districts)
SUBREGIONS: dict[str, tuple[str, list[str]]] = {
    "West Nile": (
        "Northern",
        [
            "Adjumani",
            "Arua",
            "Koboko",
            "Madi Okollo",
            "Maracha",
            "Moyo",
            "Nebbi",
            "Obongi",
            "Pakwach",
            "Terego",
            "Yumbe",
            "Zombo",
        ],
    ),
    "Acholi": (
        "Northern",
        ["Agago", "Amuru", "Gulu", "Kitgum", "Lamwo", "Nwoya", "Omoro", "Pader"],
    ),
    "Lango": (
        "Northern",
        [
            "Alebtong",
            "Amolatar",
            "Apac",
            "Dokolo",
            "Kole",
            "Kwania",
            "Lira",
            "Otuke",
            "Oyam",
        ],
    ),
    "Karamoja": (
        "Northern",
        [
            "Abim",
            "Amudat",
            "Kaabong",
            "Karenga",
            "Kotido",
            "Moroto",
            "Nabilatuk",
            "Nakapiripirit",
            "Napak",
        ],
    ),
    "Teso": (
        "Eastern",
        [
            "Amuria",
            "Budaka",
            "Bukedea",
            "Butebo",
            "Kaberamaido",
            "Kalaki",
            "Kapelebyong",
            "Katakwi",
            "Kibuku",
            "Kumi",
            "Ngora",
            "Pallisa",
            "Serere",
            "Soroti",
        ],
    ),
    "Elgon": (
        "Eastern",
        [
            "Bududa",
            "Bukwo",
            "Bulambuli",
            "Kapchorwa",
            "Kween",
            "Manafwa",
            "Mbale",
            "Namisindwa",
            "Sironko",
        ],
    ),
    "East Central": (
        "Eastern",
        [
            "Bugiri",
            "Bugweri",
            "Busia",
            "Butaleja",
            "Buyende",
            "Iganga",
            "Jinja",
            "Kaliro",
            "Kamuli",
            "Luuka",
            "Mayuge",
            "Namayingo",
            "Namutumba",
            "Tororo",
        ],
    ),
    "Central": (
        "Central",
        [
            "Buikwe",
            "Bukomansimbi",
            "Butambala",
            "Buvuma",
            "Gomba",
            "Kalangala",
            "Kalungu",
            "Kampala",
            "Kassanda",
            "Kayunga",
            "Kiboga",
            "Kyankwanzi",
            "Kyotera",
            "Luwero",
            "Lwengo",
            "Lyantonde",
            "Masaka",
            "Mityana",
            "Mpigi",
            "Mubende",
            "Mukono",
            "Nakaseke",
            "Nakasongola",
            "Rakai",
            "Ssembabule",
            "Wakiso",
        ],
    ),
    "Western": (
        "Western",
        [
            "Buliisa",
            "Bundibugyo",
            "Bunyangabu",
            "Hoima",
            "Kabarole",
            "Kagadi",
            "Kakumiro",
            "Kamwenge",
            "Kasese",
            "Kibaale",
            "Kikuube",
            "Kiryandongo",
            "Kitagwenda",
            "Kyegegwa",
            "Kyenjojo",
            "Masindi",
            "Ntoroko",
        ],
    ),
    "South Western": (
        "Western",
        [
            "Buhweju",
            "Bushenyi",
            "Ibanda",
            "Isingiro",
            "Kabale",
            "Kanungu",
            "Kazo",
            "Kiruhura",
            "Kisoro",
            "Mbarara",
            "Mitooma",
            "Ntungamo",
            "Rubanda",
            "Rubirizi",
            "Rukiga",
            "Rukungiri",
            "Rwampara",
            "Sheema",
        ],
    ),
}


# The 2024 census: https://statistics.ubos.org/nphc/map, as held in
# data/geography/uganda_subcounty_registry_ubos_nphc2024_live.json, and the same
# in the profile report UBOS published for each. Kampala stands alone. A city is
# counted in the district it was cut from, as everywhere else in Edify.
CENSUS_SUBREGIONS: dict[str, tuple[str, list[str]]] = {
    "Buganda": (
        "Central",
        [
            "Buikwe",
            "Bukomansimbi",
            "Butambala",
            "Buvuma",
            "Gomba",
            "Kalangala",
            "Kalungu",
            "Kassanda",
            "Kayunga",
            "Kiboga",
            "Kyankwanzi",
            "Kyotera",
            "Luwero",
            "Lwengo",
            "Lyantonde",
            "Masaka",
            "Mityana",
            "Mpigi",
            "Mubende",
            "Mukono",
            "Nakaseke",
            "Nakasongola",
            "Rakai",
            "Ssembabule",
            "Wakiso",
        ],
    ),
    "Kampala": ("Central", ["Kampala"]),
    "Busoga": (
        "Eastern",
        [
            "Bugiri",
            "Bugweri",
            "Buyende",
            "Iganga",
            "Jinja",
            "Kaliro",
            "Kamuli",
            "Luuka",
            "Mayuge",
            "Namayingo",
            "Namutumba",
        ],
    ),
    "Bugisu": (
        "Eastern",
        ["Bududa", "Bulambuli", "Manafwa", "Mbale", "Namisindwa", "Sironko"],
    ),
    "Bukedi": (
        "Eastern",
        ["Budaka", "Busia", "Butaleja", "Butebo", "Kibuku", "Pallisa", "Tororo"],
    ),
    "Teso": (
        "Eastern",
        [
            "Amuria",
            "Bukedea",
            "Kaberamaido",
            "Kalaki",
            "Kapelebyong",
            "Katakwi",
            "Kumi",
            "Ngora",
            "Serere",
            "Soroti",
        ],
    ),
    "Sebei": ("Eastern", ["Bukwo", "Kapchorwa", "Kween"]),
    "Acholi": (
        "Northern",
        ["Agago", "Amuru", "Gulu", "Kitgum", "Lamwo", "Nwoya", "Omoro", "Pader"],
    ),
    "Lango": (
        "Northern",
        [
            "Alebtong",
            "Amolatar",
            "Apac",
            "Dokolo",
            "Kole",
            "Kwania",
            "Lira",
            "Otuke",
            "Oyam",
        ],
    ),
    "Madi": ("Northern", ["Adjumani", "Moyo", "Obongi"]),
    "West Nile": (
        "Northern",
        [
            "Arua",
            "Koboko",
            "Madi Okollo",
            "Maracha",
            "Nebbi",
            "Pakwach",
            "Terego",
            "Yumbe",
            "Zombo",
        ],
    ),
    "Karamoja": (
        "Northern",
        [
            "Abim",
            "Amudat",
            "Kaabong",
            "Karenga",
            "Kotido",
            "Moroto",
            "Nabilatuk",
            "Nakapiripirit",
            "Napak",
        ],
    ),
    "Ankole": (
        "Western",
        [
            "Buhweju",
            "Bushenyi",
            "Ibanda",
            "Isingiro",
            "Kazo",
            "Kiruhura",
            "Mbarara",
            "Mitooma",
            "Ntungamo",
            "Rubirizi",
            "Rwampara",
            "Sheema",
        ],
    ),
    "Kigezi": (
        "Western",
        ["Kabale", "Kanungu", "Kisoro", "Rubanda", "Rukiga", "Rukungiri"],
    ),
    "Bunyoro": (
        "Western",
        [
            "Buliisa",
            "Hoima",
            "Kagadi",
            "Kakumiro",
            "Kibaale",
            "Kikuube",
            "Kiryandongo",
            "Masindi",
        ],
    ),
    "Tooro": (
        "Western",
        ["Bunyangabu", "Kabarole", "Kamwenge", "Kitagwenda", "Kyegegwa", "Kyenjojo"],
    ),
    "Rwenzori": ("Western", ["Bundibugyo", "Kasese", "Ntoroko"]),
}

GROUPINGS = {"survey": SUBREGIONS, "census": CENSUS_SUBREGIONS}
SOURCE = "UBOS_STATISTICAL"
NOTES = {
    "survey": "UBOS survey sub-region; partitions the parent region.",
    "census": "UBOS 2024 census sub-region; partitions the parent region.",
}


def district_to_subregion(grouping: str = "survey") -> dict[str, str]:
    """Flat lookup: district name -> sub-region name."""
    return {d: s for s, (_r, ds) in GROUPINGS[grouping].items() for d in ds}


def grouping_in_use(SubRegion) -> str:
    """The grouping a database holds. The surveys' until it is changed.

    Both kinds of name together mean somebody added one by hand, not that the
    grouping was changed: only regroup() removes the names it leaves behind.
    """
    held = set(SubRegion.objects.values_list("name", flat=True))
    survey_only = set(SUBREGIONS) - set(CENSUS_SUBREGIONS)
    census_only = set(CENSUS_SUBREGIONS) - set(SUBREGIONS)
    return "census" if held & census_only and not held & survey_only else "survey"


def check(grouping: str = "survey") -> None:
    """Raise if the grouping stops being a clean partition.

    Guards the property the whole thing rests on: no district in two
    sub-regions, and no sub-region straddling two regions.
    """
    seen: dict[str, str] = {}
    for name, (_region, districts) in GROUPINGS[grouping].items():
        for d in districts:
            if d in seen:
                raise ValueError(f"district {d!r} is in both {seen[d]!r} and {name!r}")
            seen[d] = name
    if len(seen) != 136:
        raise ValueError(f"expected 136 districts, mapping has {len(seen)}")


def sync(apps=None, grouping: str | None = None) -> dict[str, int]:
    """Create the sub-regions and attach every district to one. Idempotent.

    It keeps to the grouping the database holds unless told another.

    Callable from a migration (pass the historical ``apps`` registry) or from
    the management command after a geography import. It is a no-op on a
    database whose geography has not been loaded yet -- migrations run before
    any bootstrap, so it must survive finding zero districts.

    Districts absent from the mapping are left with ``sub_region = NULL``
    rather than being guessed at: a name this does not recognise is either a
    new district that needs adding here deliberately, or test residue.
    """
    if apps is None:  # pragma: no cover - runtime path
        from django.apps import apps as django_apps

        apps = django_apps
    Region = apps.get_model("geography", "Region")
    SubRegion = apps.get_model("geography", "SubRegion")
    District = apps.get_model("geography", "District")

    grouping = grouping or grouping_in_use(SubRegion)
    check(grouping)

    from apps.core.geography import normalize_uganda_admin_name as norm

    regions = {norm(r.name): r for r in Region.objects.all()}
    stats = {"subregions": 0, "districts": 0, "unmatched": 0, "no_region": 0}
    if not regions:
        return stats

    sub_by_name: dict[str, object] = {}
    for name, (region_name, _districts) in GROUPINGS[grouping].items():
        region = regions.get(norm(region_name))
        if region is None:
            # The parent region is missing, so this sub-region has nothing to
            # hang off. Skip rather than inventing a Region row.
            stats["no_region"] += 1
            continue
        sub, _created = SubRegion.objects.update_or_create(
            name=name,
            defaults={
                "region": region,
                "normalized_name": norm(name),
                "source": SOURCE,
                "confidence": "VERIFIED",
                "notes": NOTES[grouping],
            },
        )
        sub_by_name[name] = sub
        stats["subregions"] += 1

    lookup = {}
    for district_name, sub_name in district_to_subregion(grouping).items():
        if sub_name in sub_by_name:
            lookup[norm(district_name)] = sub_by_name[sub_name]

    for district in District.objects.all().only("id", "name", "sub_region"):
        sub = lookup.get(norm(district.name))
        if sub is None:
            stats["unmatched"] += 1
            continue
        if district.sub_region_id != sub.id:
            district.sub_region = sub
            district.save(update_fields=["sub_region"])
        stats["districts"] += 1
    return stats


class CannotRegroup(Exception):
    """Why the grouping was left as it is, in words for the person running it."""


@dataclass
class Move:
    """What changing the grouping does, or did."""

    before: str
    after: str
    # (district, its schools, from, to), only for districts that move.
    districts: list[tuple[str, int, str, str]] = field(default_factory=list)
    # Schools whose own copy of the sub-region is brought into line.
    schools_corrected: int = 0
    removed: list[str] = field(default_factory=list)
    added: list[str] = field(default_factory=list)
    # Names in neither grouping, which are left for somebody to look at.
    not_ours: list[str] = field(default_factory=list)


def regroup(to: str, *, apply: bool) -> Move:
    """Change every district to another grouping, all of it or none.

    Without apply it does the whole change, reports it, and takes it back.
    Regions, districts, schools and everything recorded about them keep their
    ids. Only which sub-region a district is in changes, so going back is the
    same change the other way.
    """
    from django.db import transaction
    from django.db.models import Count, F, OuterRef, Q, Subquery

    from apps.geography.models import District, SubRegion
    from apps.schools.models import School

    wanted = GROUPINGS[to]
    with transaction.atomic():
        # Nobody adds or changes a sub-region or a district's until this ends.
        list(SubRegion.objects.select_for_update().order_by("id"))
        list(District.objects.select_for_update().order_by("id").only("id"))
        _refuse_when_registered()

        move = Move(before=grouping_in_use(SubRegion), after=to)
        names = set(SubRegion.objects.values_list("name", flat=True))
        was = dict(District.objects.values_list("id", "sub_region__name"))
        schools = dict(
            District.objects.annotate(n=Count("schools")).values_list("id", "n")
        )

        stats = sync(grouping=to)
        if stats["no_region"]:
            raise CannotRegroup("A region the sub-regions belong to is missing.")

        known = {name for grouping in GROUPINGS.values() for name in grouping}
        old = SubRegion.objects.filter(name__in=known - set(wanted))
        stuck = sorted(
            District.objects.filter(sub_region__in=old).values_list("name", flat=True)
        )
        if stuck:
            raise CannotRegroup(
                f"These districts are not in the list of 136: {', '.join(stuck)}."
            )
        old_ids = list(old.values_list("id", flat=True))
        lost = School.all_objects.filter(
            Q(district__isnull=True) | Q(district__sub_region__isnull=True),
            sub_region_id__in=old_ids,
        ).count()
        if lost:
            raise CannotRegroup(
                f"{lost} schools have a sub-region but no district to place them by. Give them a district first."
            )

        for district in District.objects.select_related("sub_region").order_by("name"):
            now = district.sub_region.name if district.sub_region else None
            if was[district.id] != now:
                move.districts.append(
                    (
                        district.name,
                        schools[district.id],
                        was[district.id] or "none",
                        now or "none",
                    )
                )
        # A school may hold its own copy. One without a copy keeps to its district.
        move.schools_corrected = (
            School.all_objects.filter(
                sub_region_id__isnull=False, district__sub_region__isnull=False
            )
            .exclude(sub_region_id=F("district__sub_region_id"))
            .update(
                sub_region_id=Subquery(
                    District.objects.filter(id=OuterRef("district_id")).values(
                        "sub_region_id"
                    )[:1]
                )
            )
        )
        move.removed = sorted(old.values_list("name", flat=True))
        move.added = sorted(set(wanted) - names)
        move.not_ours = sorted(names - known)
        old.delete()
        if not apply:
            transaction.set_rollback(True)
    return move


def _refuse_when_registered() -> None:
    """The Go registry holds its own copy of these units, which this leaves stale."""
    from django.db import connection

    with connection.cursor() as cursor:
        cursor.execute("SELECT to_regclass('country_registry.admin_unit') IS NOT NULL")
        if not cursor.fetchone()[0]:
            return
        cursor.execute(
            "SELECT EXISTS (SELECT 1 FROM country_registry.admin_unit WHERE existing_table = 'sub_region')"
        )
        if cursor.fetchone()[0]:
            raise CannotRegroup(
                "The country registry already holds these sub-regions. Change them before it is filled, or extend this command first."
            )
