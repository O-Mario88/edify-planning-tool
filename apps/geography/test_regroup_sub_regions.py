"""Changing Uganda's sub-regions from the surveys' ten to the census's seventeen."""

import json
from io import StringIO
from pathlib import Path

from django.conf import settings
from django.core.management import CommandError, call_command
from django.db import connection
from django.test import TestCase

from apps.geography.models import District, Region, SubRegion
from apps.geography.subregions import (
    CENSUS_SUBREGIONS,
    SUBREGIONS,
    check,
    district_to_subregion,
    grouping_in_use,
    regroup,
    sync,
)
from apps.schools.models import School


def spelled(name):
    return name.lower().replace("-", " ").replace("luweero", "luwero")


class CensusGroupingTest(TestCase):
    def test_it_places_the_same_136_districts_once_each(self):
        check("census")
        self.assertEqual(len(CENSUS_SUBREGIONS), 17)
        self.assertEqual(
            set(district_to_subregion("census")), set(district_to_subregion("survey"))
        )

    def test_no_district_changes_region(self):
        def regions(grouping):
            return {d: r for r, ds in grouping.values() for d in ds}

        self.assertEqual(regions(CENSUS_SUBREGIONS), regions(SUBREGIONS))

    def test_it_is_what_the_bureau_of_statistics_published(self):
        path = "data/geography/uganda_subcounty_registry_ubos_nphc2024_live.json"
        records = json.loads((Path(settings.BASE_DIR) / path).read_text())["records"]
        published = {
            spelled(r["district_name"]): r["subregion_name"]
            for r in records
            if r.get("subregion_name")
        }
        ours = {spelled(d): s for d, s in district_to_subregion("census").items()}
        self.assertEqual({d: published[d] for d in ours}, ours)


class RegroupTest(TestCase):
    def setUp(self):
        SubRegion.objects.all().delete()
        for _name, (region, districts) in SUBREGIONS.items():
            parent, _ = Region.objects.get_or_create(name=f"{region} Region")
            for district in districts:
                District.objects.get_or_create(
                    name=district, defaults={"region": parent}
                )
        sync()
        self.mbale = self.school("Mbale", copied=True)
        self.kampala = self.school("Kampala", copied=True)
        self.gulu = self.school("Gulu", copied=True)
        self.plain = self.school("Moyo", copied=False)

    def school(self, district, copied):
        d = District.objects.select_related("sub_region").get(name=district)
        return School.objects.create(
            name=f"{district} Primary",
            school_id=f"RG-{district}",
            region=d.region,
            district=d,
            sub_region_id=d.sub_region_id if copied else None,
        )

    def picture(self):
        return (
            sorted(SubRegion.objects.values_list("id", "name")),
            sorted(District.objects.values_list("id", "sub_region_id", "region_id")),
            sorted(School.objects.values_list("id", "sub_region_id", "district_id")),
        )

    def run_command(self, *args):
        out = StringIO()
        call_command("regroup_sub_regions", *args, stdout=out)
        return out.getvalue()

    def test_without_apply_it_reports_and_changes_nothing(self):
        before = self.picture()
        out = self.run_command("--to", "census")
        self.assertIn("Mbale: Elgon -> Bugisu (1 schools)", out)
        self.assertIn("Nothing was changed", out)
        self.assertEqual(self.picture(), before)

    def test_apply_moves_every_district_and_school_and_leaves_no_empty_group(self):
        kept = dict(SubRegion.objects.values_list("name", "id"))
        move = regroup("census", apply=True)
        self.assertEqual(
            dict(District.objects.values_list("name", "sub_region__name")),
            district_to_subregion("census"),
        )
        self.assertEqual(
            set(SubRegion.objects.values_list("name", flat=True)),
            set(CENSUS_SUBREGIONS),
        )
        for name in set(SUBREGIONS) & set(CENSUS_SUBREGIONS):
            self.assertEqual(SubRegion.objects.get(name=name).id, kept[name])
        for school in School.objects.exclude(id=self.plain.id):
            self.assertEqual(school.sub_region_id, school.district.sub_region_id)
        self.plain.refresh_from_db()
        self.assertIsNone(self.plain.sub_region_id)
        self.assertEqual(move.schools_corrected, 2)
        self.assertEqual(grouping_in_use(SubRegion), "census")

    def test_a_deleted_school_is_moved_too(self):
        from django.utils import timezone

        School.objects.filter(id=self.mbale.id).update(deleted_at=timezone.now())
        regroup("census", apply=True)
        copied = School.all_objects.values_list("sub_region_id", flat=True).get(
            id=self.mbale.id
        )
        self.assertEqual(SubRegion.objects.get(id=copied).name, "Bugisu")

    def test_the_geography_import_keeps_the_grouping_it_finds(self):
        regroup("census", apply=True)
        before = self.picture()
        sync()
        self.assertEqual(self.picture(), before)

    def test_a_name_somebody_added_by_hand_does_not_half_change_it(self):
        eastern = Region.objects.get(name="Eastern Region")
        SubRegion.objects.create(name="Busoga", region=eastern)
        SubRegion.objects.create(name="Lakeside", region=eastern)
        self.assertEqual(grouping_in_use(SubRegion), "survey")
        sync()
        self.assertEqual(
            District.objects.get(name="Jinja").sub_region.name, "East Central"
        )
        out = self.run_command("--to", "census", "--apply")
        self.assertIn("in neither list, left as they are: Lakeside", out)
        self.assertEqual(grouping_in_use(SubRegion), "census")

    def test_doing_it_twice_changes_nothing_more(self):
        regroup("census", apply=True)
        before = self.picture()
        move = regroup("census", apply=True)
        self.assertEqual((move.districts, move.schools_corrected), ([], 0))
        self.assertEqual(self.picture(), before)

    def test_it_goes_back(self):
        regroup("census", apply=True)
        self.run_command("--to", "survey", "--apply")
        self.assertEqual(
            dict(District.objects.values_list("name", "sub_region__name")),
            district_to_subregion("survey"),
        )
        self.assertEqual(
            set(SubRegion.objects.values_list("name", flat=True)), set(SUBREGIONS)
        )
        self.mbale.refresh_from_db()
        self.assertEqual(
            SubRegion.objects.get(id=self.mbale.sub_region_id).name, "Elgon"
        )

    def test_it_stops_at_a_district_it_does_not_know(self):
        District.objects.create(
            name="Newtown",
            region=Region.objects.get(name="Eastern Region"),
            sub_region=SubRegion.objects.get(name="Elgon"),
        )
        before = self.picture()
        with self.assertRaisesMessage(CommandError, "Newtown"):
            self.run_command("--to", "census", "--apply")
        self.assertEqual(self.picture(), before)

    def test_it_stops_at_a_school_with_no_district(self):
        School.objects.filter(id=self.mbale.id).update(district=None)
        before = self.picture()
        with self.assertRaisesMessage(CommandError, "1 schools"):
            self.run_command("--to", "census", "--apply")
        self.assertEqual(self.picture(), before)

    def test_it_stops_once_the_country_registry_holds_the_sub_regions(self):
        with connection.cursor() as cursor:
            cursor.execute("CREATE SCHEMA country_registry")
            cursor.execute(
                "CREATE TABLE country_registry.admin_unit (existing_table text)"
            )
            cursor.execute(
                "INSERT INTO country_registry.admin_unit VALUES ('sub_region')"
            )
        before = self.picture()
        with self.assertRaisesMessage(CommandError, "registry"):
            self.run_command("--to", "census", "--apply")
        self.assertEqual(self.picture(), before)
