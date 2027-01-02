from django.core.management.base import BaseCommand, CommandError

from apps.geography.subregions import GROUPINGS, CannotRegroup, regroup


class Command(BaseCommand):
    help = (
        "Change Uganda's sub-regions between the ten of the UBOS surveys and the "
        "seventeen of the 2024 census. Shows what would change and changes "
        "nothing, unless --apply is given. Needs the owner's approval on the "
        "live database (docs/migration/206-census-sub-regions.md)."
    )

    def add_arguments(self, parser):
        parser.add_argument("--to", choices=sorted(GROUPINGS), required=True)
        parser.add_argument("--apply", action="store_true", help="Make the change.")

    def handle(self, *args, **options):
        try:
            move = regroup(options["to"], apply=options["apply"])
        except CannotRegroup as why:
            raise CommandError(f"Nothing was changed. {why}") from why
        for district, schools, before, after in move.districts:
            self.stdout.write(f"  {district}: {before} -> {after} ({schools} schools)")
        self.stdout.write(f"  districts moved: {len(move.districts)}")
        self.stdout.write(
            f"  schools with their own copy corrected: {move.schools_corrected}"
        )
        self.stdout.write(f"  sub-regions added: {', '.join(move.added) or 'none'}")
        self.stdout.write(f"  sub-regions removed: {', '.join(move.removed) or 'none'}")
        if move.not_ours:
            self.stdout.write(
                f"  in neither list, left as they are: {', '.join(move.not_ours)}"
            )
        if options["apply"]:
            self.stdout.write(
                self.style.SUCCESS(
                    f"  Done. To go back: regroup_sub_regions --to {move.before} --apply"
                )
            )
        else:
            self.stdout.write(
                self.style.WARNING(
                    "  Nothing was changed. Add --apply to make the change."
                )
            )
