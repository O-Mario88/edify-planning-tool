"""
Seed management command — REFERENCE DATA ONLY by default.

The CORE RULE: the database is the only runtime source of truth. Production must
never contain demo schools, demo SSA, demo users, demo budgets, etc. So:

  • `manage.py seed`              → seeds REFERENCE DATA ONLY (the RBAC
                                     permission matrix: Permission +
                                     RolePermission). Idempotent, safe to run
                                     on every deploy.
  • `manage.py seed --demo`       → ALSO seeds demo accounts + sample geography
                                     + sample operational data (local testing
                                     only). REFUSES to run in production.
  • `manage.py seed --demo --reset` → first purges operational tables.

Demo accounts are created with the shared DEMO_LOGIN_PASSWORD (default "edify").
They are intended ONLY for local development and are blocked from production.
The super-admin (SUPER_ADMIN_EMAIL) is admin setup, created only when
SUPER_ADMIN_PASSWORD is set (env-only, never hardcoded) — it is the one account
that may legitimately ship to production.

Reference data (kept):
  - Permission keys + the role→permission matrix (apps.core.rbac.ROLE_PERMISSIONS)
  - (via --demo) Uganda admin-boundary geography: Region/District/SubCounty

Demo/operational data (local only, --demo):
  - demo role accounts, PLs, CCEOs, super-admin
  - sample schools, SSA, partners, cost settings, projects
"""

from __future__ import annotations

import random

from django.conf import settings
from django.core.management.base import BaseCommand, CommandError

from apps.accounts.models import Permission, RolePermission, StaffProfile, User
from apps.core.rbac import EdifyRole, ROLE_PERMISSIONS, all_permission_keys


SUPER_ADMIN_EMAIL = "edwin.omario@gmail.com"

# The super-admin runs the platform and is nothing else. It used to carry a
# CCEO hat as well, and so stood in every list of CCEOs; an Admin account is
# never a CCEO (owner, 2026-10-02; apps.core.rbac.admin_is_also_cceo). Field
# work is done from a CCEO account of its own.
SUPER_ADMIN_ROLES = [EdifyRole.ADMIN.value]

# Demo role accounts — shared DEMO_LOGIN_PASSWORD. LOCAL DEVELOPMENT ONLY.
DEMO_ACCOUNTS = [
    ("admin@edify.org", "Edify Admin", EdifyRole.ADMIN.value),
    ("cd@edify.org", "Sarah Okello", EdifyRole.COUNTRY_DIRECTOR.value),
    ("ia@edify.org", "Grace Alimo", EdifyRole.IMPACT_ASSESSMENT.value),
    ("rvp@edify.org", "Robert Vance", EdifyRole.REGIONAL_VICE_PRESIDENT.value),
    # Oversees the Programme Leads of one region and decides nothing. Their
    # region comes from the geography assignment an administrator makes; the
    # seeder gives them the first region so the role is usable in dev.
    (
        "regional-lead@edify.org",
        "Esther Nabwire",
        EdifyRole.REGIONAL_PROGRAM_LEAD.value,
    ),
    # The RVP's other new direct reports (owner, 2026-12-25). Their region and
    # countries come from an appointment an administrator makes in Go.
    (
        "associate-cd@edify.org",
        "Demo Associate Country Director",
        EdifyRole.ASSOCIATE_COUNTRY_DIRECTOR.value,
    ),
    (
        "edtech-lead@edify.org",
        "Demo Regional EdTech Lead",
        EdifyRole.REGIONAL_EDTECH_LEAD.value,
    ),
    (
        "online-training@edify.org",
        "Demo Teacher Online Learning Manager",
        EdifyRole.ONLINE_TRAINING_COORDINATOR.value,
    ),
    ("accountant@edify.org", "Moses Tindi", EdifyRole.PROGRAM_ACCOUNTANT.value),
    ("hr@edify.org", "Hellen Auma", EdifyRole.HUMAN_RESOURCES.value),
    ("coordinator@edify.org", "Allan Ssentongo", EdifyRole.PROJECT_COORDINATOR.value),
    (
        "partner@edify.org",
        "Literacy Uganda Officer",
        EdifyRole.PARTNER_FIELD_OFFICER.value,
    ),
    (
        "partner-admin@edify.org",
        "Demo Partner Administrator",
        EdifyRole.PARTNER_ADMIN.value,
    ),
    (
        "business-transformation@edify.org",
        "Demo Business Transformation Officer",
        EdifyRole.BUSINESS_TRANSFORMATION_OFFICER.value,
    ),
    (
        "mfi-admin@edify.org",
        "Demo MFI Partner Administrator",
        EdifyRole.MFI_PARTNER_ADMIN.value,
    ),
    (
        "mfi-officer@edify.org",
        "Demo MFI Loan Officer",
        EdifyRole.MFI_LOAN_OFFICER.value,
    ),
    # A school leader, not staff: the Cluster Leader role alone, no staff
    # profile (apps.clusters.leader_onboarding). The cluster they lead is
    # given in the Go-owned cluster_leadership schema, not here.
    (
        "cluster-leader@edify.org",
        "Demo Cluster Leader",
        EdifyRole.CLUSTER_LEADER.value,
    ),
]

# Demo CCEO accounts in the order they are created. The first, cceo@edify.org
# (Paul N.), holds the sample portfolio and is the CCEO the browser suite signs
# in as.
DEMO_CCEO_EMAILS = ("cceo@edify.org", *(f"cceo{i}@edify.org" for i in range(1, 20)))

# Realistic Uganda geography (reference admin boundaries) — local-test seed only.
GEOGRAPHY = [
    {
        "name": "Northern",
        "districts": [
            {"name": "Lira", "subCounties": ["Lira TC", "Aromo", "Ogur"]},
            {"name": "Gulu", "subCounties": ["Gulu TC", "Bungatira", "Unyama"]},
            {"name": "Kitgum", "subCounties": ["Kitgum TC", "Namokora", "Mucwini"]},
        ],
    },
    {
        "name": "Eastern",
        "districts": [
            {"name": "Soroti", "subCounties": ["Soroti TC", "Arapai", "Katine"]},
            {"name": "Mbale", "subCounties": ["Mbale TC", "Bukonde", "Bungokho"]},
            {"name": "Jinja", "subCounties": ["Jinja TC", "Butagaya", "Budondo"]},
        ],
    },
    {
        "name": "Western",
        "districts": [
            {
                "name": "Mbarara",
                "subCounties": ["Mbarara TC", "Bwizibwera", "Kashanyaraazi"],
            },
            {
                "name": "Fort Portal",
                "subCounties": ["Fort Portal TC", "Kikojo", "Buheesi"],
            },
            {"name": "Kasese", "subCounties": ["Kasese TC", "Rukoki", "Bwera"]},
        ],
    },
    {
        "name": "Central",
        "districts": [
            {"name": "Kampala", "subCounties": ["Kampala Central", "Rubaga", "Nakawa"]},
            {"name": "Mukono", "subCounties": ["Mukono TC", "Ntunga", "Kyampisi"]},
            {"name": "Wakiso", "subCounties": ["Wakiso TC", "Nangabo", "Ssisa"]},
        ],
    },
]


class Command(BaseCommand):
    help = (
        "Seed reference data (RBAC permissions). Use --demo for local-only demo "
        "accounts + sample data (refuses to run in production)."
    )

    def add_arguments(self, parser):
        parser.add_argument(
            "--demo",
            action="store_true",
            help="Also seed local-only demo accounts + sample data. Refuses in production.",
        )
        parser.add_argument(
            "--reset",
            action="store_true",
            help="With --demo: purge operational tables before seeding sample data.",
        )

    def handle(self, *args, **options):
        demo = options["demo"]
        if demo and settings.IS_PRODUCTION:
            raise CommandError(
                "Refusing to seed demo data in production. Demo accounts and sample "
                "data are for local development only — production receives real data "
                "through backend upload/admin workflows."
            )
        # The env-only check above cannot catch the most dangerous accident:
        # a LOCAL shell whose DATABASE_URL points at the LIVE database. The
        # database's own stamp can — refuse demo seeding into any database
        # stamped production, regardless of what this process believes it is.
        if demo:
            from apps.system_health.models import EnvironmentStamp

            stamp = EnvironmentStamp.objects.filter(
                id=EnvironmentStamp.SINGLETON_ID
            ).first()
            if stamp and stamp.environment == "production":
                raise CommandError(
                    "Refusing to seed demo data: this DATABASE is stamped "
                    "'production' (your DATABASE_URL points at the live "
                    "database). Fix .env before seeding."
                )

        self.stdout.write(self.style.MIGRATE_HEADING("Seeding Edify API..."))
        # Reset must happen before any reference data is rebuilt.  The purge
        # deliberately clears geography as well as operational rows so a demo
        # seed can replace an incomplete legacy hierarchy.  Running it after
        # _seed_geography left District empty and made _seed_sample_data fail
        # while choosing a district for the first school.
        if demo and options["reset"]:
            self._purge_operational()
        self._seed_permissions()
        # Uganda's administrative boundaries are REFERENCE data, not demo data.
        # They were seeded only under --demo, so production came up with no
        # Region, District or SubCounty rows at all -- which is not a cosmetic
        # gap: the school upload resolves a district by name, so every school
        # imported without one, and district-scoped analytics reported
        # "Coverage: 0 of 0 districts". The post_migrate hook could not save it
        # either, being a documented no-op until districts already exist.
        self._seed_geography()
        self._seed_super_admin()
        if demo:
            if settings.IS_PRODUCTION:  # defensive double-check
                raise CommandError("Demo seed blocked in production.")
            self._seed_demo_accounts()
            self._seed_sample_data()
            # Mark THIS database as demo-seeded — if this database ever
            # reaches production (dump restore), System Health raises a
            # critical "demo data on production" blocker.
            from django.utils import timezone as _tz

            from apps.system_health.models import EnvironmentStamp

            EnvironmentStamp.objects.update_or_create(
                id=EnvironmentStamp.SINGLETON_ID,
                defaults={"seeded_demo_at": _tz.now()},
            )
            self.stdout.write(
                self.style.WARNING(
                    "  ⚠ Demo data seeded — LOCAL DEVELOPMENT ONLY. Do NOT deploy this database."
                )
            )
        else:
            self.stdout.write("  Reference-only seed complete (no demo data).")
        self.stdout.write(self.style.SUCCESS("Seed complete."))

    # ── Reference data (always) ─────────────────────────────────────────────
    def _seed_permissions(self):
        for key in all_permission_keys():
            Permission.objects.update_or_create(key=key, defaults={"description": key})
        key_to_perm = {p.key: p for p in Permission.objects.all()}
        for role, perms in ROLE_PERMISSIONS.items():
            for perm in perms:
                RolePermission.objects.update_or_create(
                    role=role.value,
                    permission=key_to_perm[perm.value],
                )
        self.stdout.write(
            f"  permissions: {Permission.objects.count()} keys, "
            f"{RolePermission.objects.count()} role grants."
        )

    def _seed_super_admin(self):
        """Super-admin — env-only password; the ONE account that legitimately
        ships to production (prod.py refuses to boot without
        SUPER_ADMIN_PASSWORD set). Runs on every seed, demo or not — before
        this was hoisted out of _seed_demo_accounts(), a plain production
        `seed` created zero login-able users and day-1 ops had no way in."""
        from django.utils import timezone

        super_pw = settings.SUPER_ADMIN_PASSWORD
        if not super_pw:
            self.stdout.write("  super-admin: skipped (SUPER_ADMIN_PASSWORD not set).")
            return
        email = getattr(settings, "SUPER_ADMIN_EMAIL", SUPER_ADMIN_EMAIL)
        u, created = User.objects.update_or_create(
            email=email,
            defaults={
                "name": "Omario Edwin",
                "roles": SUPER_ADMIN_ROLES,
                "active_role": EdifyRole.ADMIN.value,
                "status": "active",
                "is_active": True,
                # Django-admin access: /admin/ is the day-1 bootstrap surface
                # for reference data the app UI can't create yet (geography
                # Regions), so the super-admin must be a Django superuser too.
                "is_staff": True,
                "is_superuser": True,
            },
        )
        # `active_role` has to be in `defaults`, not set afterwards: the
        # model's own default is CCEO, and an Admin account acting as a CCEO
        # is refused by user_admin_is_never_cceo before it could be corrected.
        u.set_password(super_pw)
        u.password_set_at = timezone.now()

        # Clear any lockout. This account is the platform's way back in, and a
        # way back in that can itself be locked out is not one.
        #
        # The lockout ladder escalates after repeated cycles to a state only an
        # Admin can clear, through /admin-panel/users/<id>. For the sole
        # Admin that is circular: the one account that can lift the lock is the
        # locked account. Re-seeding already resets this user's password, so it
        # was offering half a recovery — new credentials against a door that
        # was still bolted.
        #
        # Deliberately only the super-admin, and only when SUPER_ADMIN_PASSWORD
        # is set: whoever can set that environment variable and deploy can
        # already reset this password, so nothing is granted that was not
        # already held. Every other account keeps its lockout, which is the
        # brute-force protection doing its job.
        u.locked_until = None
        u.lockout_escalated = False
        u.lockout_cycle_count = 0
        u.failed_login_count = 0
        u.failed_login_streak_started_at = None
        # A forced change here would send the bootstrap login straight into the
        # password-change funnel using the password just set from the
        # environment, which helps nobody.
        u.must_change_password = False
        u.save()
        # Kept from when this account also worked the field: the profile may
        # carry that work, and staff surfaces key off it rather than the User
        # row.
        StaffProfile.objects.get_or_create(
            user=u, defaults={"onboarding_state": "active"}
        )
        self.stdout.write(
            f"  super-admin: {email} {'created' if created else 'updated'} "
            f"(Admin super-role, active: {u.active_role})."
        )

    # ── Demo accounts (local only) ──────────────────────────────────────────
    def _seed_demo_accounts(self):
        demo_pw = settings.DEMO_LOGIN_PASSWORD

        for email, name, role in DEMO_ACCOUNTS:
            u, _ = User.objects.update_or_create(
                email=email,
                defaults={
                    "name": name,
                    "roles": [role],
                    "active_role": role,
                    "status": "active",
                    "is_active": True,
                },
            )
            u.set_password(demo_pw)
            u.save()
            if role not in {
                EdifyRole.PARTNER_ADMIN.value,
                EdifyRole.PARTNER_FIELD_OFFICER.value,
                EdifyRole.MFI_PARTNER_ADMIN.value,
                EdifyRole.MFI_LOAN_OFFICER.value,
                EdifyRole.CLUSTER_LEADER.value,
            }:
                profile, _ = StaffProfile.objects.update_or_create(
                    user=u, defaults={"onboarding_state": "active"}
                )
                # The Regional Programme Lead reads one region, so an
                # unassigned one reads nothing: give the demo account the
                # first region that exists (geography is seeded before this).
                if role == EdifyRole.REGIONAL_PROGRAM_LEAD.value:
                    from apps.accounts.models import StaffGeographyAssignment
                    from apps.geography.models import Region

                    region = Region.objects.order_by("name").first()
                    if region is not None:
                        StaffGeographyAssignment.objects.get_or_create(
                            staff=profile, region_id=region.id
                        )

        # Program Leads (4) + CCEOs (20) with staff profiles + supervisor links.
        pls = []
        for i in range(1, 5):
            u, _ = User.objects.update_or_create(
                email=f"pl{i}@edify.org",
                defaults={
                    "name": f"Program Lead {i}",
                    "roles": [EdifyRole.COUNTRY_PROGRAM_LEAD.value],
                    "active_role": EdifyRole.COUNTRY_PROGRAM_LEAD.value,
                    "status": "active",
                    "is_active": True,
                },
            )
            u.set_password(demo_pw)
            u.save()
            sp, _ = StaffProfile.objects.update_or_create(
                user=u, defaults={"onboarding_state": "active"}
            )
            pls.append(sp)
        CCEO_NAMES = [
            "Paul N.",
            "Moses K.",
            "Joel T.",
            "Alfred O.",
            "Deo M.",
            "Grace A.",
            "Esther N.",
            "Brian S.",
            "Ruth N.",
            "Daniel O.",
            "Grace K.",
            "James O.",
            "Simon P.",
            "Florence A.",
            "Alex M.",
            "Robert O.",
            "Mary A.",
            "David K.",
            "John B.",
            "Sarah N.",
        ]
        cceos = []
        for i, email in enumerate(DEMO_CCEO_EMAILS):
            name = CCEO_NAMES[i] if i < len(CCEO_NAMES) else f"CCEO {i + 1}"
            u, _ = User.objects.update_or_create(
                email=email,
                defaults={
                    "name": name,
                    "roles": [EdifyRole.CCEO.value],
                    "active_role": EdifyRole.CCEO.value,
                    "status": "active",
                    "is_active": True,
                },
            )
            u.set_password(demo_pw)
            u.save()
            sp, _ = StaffProfile.objects.update_or_create(
                user=u, defaults={"onboarding_state": "active"}
            )
            cceos.append(sp)
        from apps.accounts.models import StaffSupervisorAssignment

        # Distribute CCEOs across all PLs (round-robin) so every Program Lead
        # has a supervised team — the PL Fund Approval / team views need this.
        for i, cceo in enumerate(cceos):
            StaffSupervisorAssignment.objects.get_or_create(
                supervisee=cceo, supervisor=pls[i % len(pls)] if pls else pls[0]
            )
        self.stdout.write(f"  demo users: {User.objects.count()} (local only).")

    # ── Geography (reference admin boundaries — local-test seed) ────────────
    def _seed_geography(self):
        import csv
        from pathlib import Path
        from django.conf import settings
        from apps.geography.models import Region, District, SubCounty, Parish

        csv_path = (
            Path(settings.BASE_DIR) / "uganda_complete_administrative_mapping.csv"
        )
        if not csv_path.exists():
            self.stdout.write(f"  Geography CSV not found at {csv_path}")
            return

        regions_cache = {}
        districts_cache = {}

        with open(csv_path, encoding="utf-8") as f:
            reader = csv.DictReader(f)
            for row in reader:
                region_name = row["Region"].strip()
                district_name = row["District"].strip()
                sub_county_name = row["Sub_County"].strip()

                if region_name not in regions_cache:
                    region, _ = Region.objects.get_or_create(name=region_name)
                    regions_cache[region_name] = region
                region = regions_cache[region_name]

                key = (region_name, district_name)
                if key not in districts_cache:
                    district, _ = District.objects.get_or_create(
                        name=district_name, region=region
                    )
                    districts_cache[key] = district
                district = districts_cache[key]

                sub_county, _ = SubCounty.objects.get_or_create(
                    name=sub_county_name, district=district
                )
                Parish.objects.get_or_create(
                    name=f"{sub_county_name} Central", sub_county=sub_county
                )

        # The CSV is the legacy/demo hierarchy. Reconcile it additively with
        # the current coded UBOS registry so School Profile can select every
        # mapped boundary without rewriting any existing school assignment.
        from apps.geography.ubos_registry import ensure_geography_reference

        reference_stats = ensure_geography_reference()
        ubos_stats = reference_stats["subcounties"]
        alias_count = self._seed_district_aliases()
        self.stdout.write(
            f"  geography: {Region.objects.count()} regions, "
            f"{District.objects.count()} districts, {SubCounty.objects.count()} sub-counties, "
            f"{Parish.objects.count()} parishes "
            f"({ubos_stats['created']} current UBOS identities added, "
            f"{alias_count} upload aliases)."
        )

    # Names the operational school register uses that are not UBOS districts.
    # Two kinds, and neither is a typo the uploader should be guessing at:
    #
    #   • Wakiso and Mukono are split into directional working zones by the
    #     field teams. They are real to the people filling in the register and
    #     absent from every official list, so ~2,700 schools resolved to no
    #     district at all rather than to the district they are plainly in.
    #   • Three spellings that predate the current UBOS register.
    #
    # Recorded as GeographyAlias rows rather than fuzzy matching, so the
    # mapping is inspectable, revertible, and cannot quietly absorb a genuinely
    # new district that happens to look similar.
    DISTRICT_UPLOAD_ALIASES = {
        "Wakiso East": "Wakiso",
        "Wakiso West": "Wakiso",
        "Wakiso North": "Wakiso",
        "Wakiso South": "Wakiso",
        "Mukono North": "Mukono",
        "Mukono South": "Mukono",
        "Sembabule": "Ssembabule",
        "Bukwa": "Bukwo",
        "Bunyangabo": "Bunyangabu",
    }

    def _seed_district_aliases(self) -> int:
        from apps.geography.models import District, GeographyAlias

        by_name = {
            district.name.strip().casefold(): district
            for district in District.objects.all()
        }
        created = 0
        for alias, official in self.DISTRICT_UPLOAD_ALIASES.items():
            district = by_name.get(official.strip().casefold())
            if district is None:
                # The official district is genuinely absent from the register:
                # skip rather than invent one, and say so.
                self.stdout.write(
                    f"    alias skipped — no district named {official!r} for {alias!r}."
                )
                continue
            _, was_created = GeographyAlias.objects.get_or_create(
                admin_level="district",
                normalized_alias=alias.strip().casefold(),
                defaults={
                    "admin_id": district.id,
                    "alias": alias,
                    "source": "operational school register",
                    "confidence": "curated",
                },
            )
            created += int(was_created)
        return created

    def _purge_operational(self):
        """Purge operational tables (keeps users, geography, reference)."""
        from apps.activities.models import Activity
        from apps.schools.models import School
        from apps.ssa.models import SsaRecord
        from apps.clusters.models import Cluster
        from apps.partners.models import Partner
        from apps.geography.models import Region, District, SubCounty, Parish
        from apps.accounts.models import StaffSchoolAssignment

        Activity.objects.all().delete()
        SsaRecord.objects.all().delete()
        School.objects.all().delete()
        Cluster.objects.all().delete()
        Partner.objects.all().delete()
        StaffSchoolAssignment.objects.all().delete()

        # Clean up geography to replace with complete scraped dataset
        Parish.objects.all().delete()
        SubCounty.objects.all().delete()
        District.objects.all().delete()
        Region.objects.all().delete()
        self.stdout.write("  purged operational and geography data.")

    def _seed_sample_data(self):
        from apps.geography.models import District, SubCounty
        from apps.schools.models import School
        from apps.partners.models import Partner
        from apps.budget.models import CostSetting
        from apps.projects.models import Project

        districts = list(District.objects.all())
        subs = list(SubCounty.objects.all())
        rnd = random.Random(42)
        name_frags = [
            "Primary School",
            "UMEA Primary School",
            "Church of Uganda Primary",
            "Hill Primary",
        ]
        from apps.core.rbac import EdifyRole
        from apps.accounts.models import StaffProfile, StaffSchoolAssignment
        from apps.core.enums import AccountOwnerStatus

        # Demo accounts first, in the order they were made, then any other CCEO
        # — sorted in Python, never by the database. This was
        # order_by("user__email"), and Postgres collations disagree about
        # "cceo@…" against "cceo1@…": macOS's en_US puts cceo@edify.org first,
        # glibc's en_US and C put it after cceo19@edify.org. On Linux — every
        # CI runner — the whole sample portfolio went to cceo10@edify.org, and
        # the account the demo and the browser suite sign in as had no schools.
        demo_order = {email: i for i, email in enumerate(DEMO_CCEO_EMAILS)}
        cceos = sorted(
            StaffProfile.objects.filter(
                user__active_role=EdifyRole.CCEO.value
            ).select_related("user"),
            key=lambda profile: (
                demo_order.get(profile.user.email, len(demo_order)),
                profile.user.email,
            ),
        )

        mukono_district = District.objects.filter(name__iexact="Mukono").first()
        if mukono_district:
            districts = [mukono_district]
            subs = list(SubCounty.objects.filter(district=mukono_district))
        else:
            districts = list(District.objects.all())
            subs = list(SubCounty.objects.all())

        sample_school_ids = [str(1000 + i) for i in range(700)]
        for i in range(700):
            d = rnd.choice(districts)
            sc = subs[i % len(subs)] if subs else rnd.choice(subs)
            s, _ = School.objects.update_or_create(
                school_id=str(1000 + i),
                defaults={
                    "name": f"{sc.name} {name_frags[i % len(name_frags)]}",
                    "region": d.region,
                    "district": d,
                    "sub_county": sc,
                    "enrollment": rnd.randint(80, 900),
                    "school_type": rnd.choices(
                        ["client", "core", "champion"], weights=[80, 15, 5]
                    )[0],
                    "current_fy_ssa_status": (
                        "done" if rnd.random() < 0.15 else "not_done"
                    ),
                    "source": "local_test_upload",
                },
            )
            if cceos:
                # Primary owner: Paul Chinyama (cceos[0]) gets all schools assigned
                cceo = cceos[0]
                s.account_owner_id = cceo.id
                s.account_owner_name_raw = cceo.user.name
                s.account_owner_status = AccountOwnerStatus.MATCHED.value
                s.save()
                StaffSchoolAssignment.objects.get_or_create(staff=cceo, school_id=s.id)
            from apps.ssa.services import _recompute_readiness

            _recompute_readiness(s)
        seeded_schools = School.objects.filter(school_id__in=sample_school_ids)
        self.stdout.write(
            f"  sample schools: {seeded_schools.count()} fixture rows (local only)"
        )

        # Sample SSA.
        from apps.ssa.models import SsaRecord, SsaScore
        from apps.core.enums import SsaIntervention
        from apps.core.fy import get_operational_fy
        from django.utils import timezone

        interventions = [i.value for i in SsaIntervention]
        fy = get_operational_fy()
        prev_fy = str(int(fy) - 1)
        for s in seeded_schools:
            for fyyy, score_base in [(prev_fy, 3.0), (fy, 4.0)]:
                if fyyy == fy and s.school_type == "client" and rnd.random() > 0.3:
                    continue
                avg = round(score_base + rnd.random() * 4, 1)
                record_defaults = {
                    "date_of_ssa": timezone.now(),
                    "average_score": avg,
                    "collector_type": "staff",
                    "verification_status": "confirmed",
                    "verification_source": "staff_self_verified",
                    # A confirmed record carries who confirmed it and when —
                    # the real confirmation paths (apps/ssa/services.py and
                    # upload_service.py) always stamp both. Seeding "confirmed"
                    # with neither manufactured a state the application cannot
                    # produce, so anything reading verification metadata off
                    # seeded data was reasoning about an impossible row
                    # (2026-08 audit, AUD-008).
                    "verified_at": timezone.now(),
                    "verified_by_user_id": "seed",
                }
                # Some seeded assessments are protected by planned activities,
                # so delete-and-recreate is both unsafe and impossible. Reuse
                # the fixture's canonical row and update it in place instead.
                rec = SsaRecord.objects.filter(
                    school=s,
                    fy=fyyy,
                    quarter="Q1",
                    uploaded_by="seed",
                    source="local_test_upload",
                ).first()
                if rec:
                    for field, value in record_defaults.items():
                        setattr(rec, field, value)
                    rec.save(update_fields=[*record_defaults, "updated_at"])
                else:
                    rec = SsaRecord.objects.create(
                        school=s,
                        fy=fyyy,
                        quarter="Q1",
                        uploaded_by="seed",
                        source="local_test_upload",
                        **record_defaults,
                    )
                for interv in interventions:
                    SsaScore.objects.update_or_create(
                        ssa_record=rec,
                        intervention=interv,
                        defaults={
                            "score": round(
                                max(0, min(10, avg + rnd.uniform(-1.5, 1.5))), 1
                            )
                        },
                    )
        fixture_ssa_count = SsaRecord.objects.filter(
            school__school_id__in=sample_school_ids,
            source="local_test_upload",
            uploaded_by="seed",
        ).count()
        self.stdout.write(
            f"  sample SSA records: {fixture_ssa_count} fixture rows (local only)"
        )

        partner_user = User.objects.filter(email="partner@edify.org").first()
        for i, name in enumerate(
            [
                "Literacy Uganda",
                "Build Africa",
                "World Reader",
                "Pangea Educational",
                "Room to Read",
            ]
        ):
            # `all_objects`, because `Partner.objects` hides tombstones.
            #
            # A demo partner that someone soft-deleted while trying the
            # directory out is invisible to the default manager, so
            # get_or_create would build a SECOND row with the same name — and
            # `Partner.user` is a OneToOne, so re-linking the demo login to the
            # twin raises a unique violation and takes the whole seed down.
            # Reviving the existing row keeps the partner's assignment history
            # attached to it, which a fresh twin would have left orphaned.
            partner = (
                Partner.all_objects.filter(name=name).order_by("created_at").first()
            )
            if partner is None:
                partner = Partner.objects.create(
                    name=name,
                    coverage_districts=[d.name for d in districts[:3]],
                    is_certified=i % 2 == 0,
                    active_status=True,
                    contract_status="active",
                    source="local_test_upload",
                )
            elif partner.deleted_at is not None or not partner.active_status:
                partner.deleted_at = None
                partner.active_status = True
                partner.contract_status = "active"
                partner.save(
                    update_fields=[
                        "deleted_at",
                        "active_status",
                        "contract_status",
                        "updated_at",
                    ]
                )
            # The partner login link is applied on update, not only on create.
            #
            # `Partner.user` is the canonical FK a partner field officer
            # authenticates through — `resolve_partner_ids` reads it first, and
            # returns NOTHING when it is unset (the role-bridge fallback is off
            # by default and forbidden in production). A partner user with no
            # partner sees no assigned schools, cannot schedule, and has an
            # empty My Plan, so the whole partner side of the handoff looks
            # broken.
            #
            # This link lived in `defaults`, which Django applies only when the
            # row is created. Every re-seed of an existing partner row — and
            # any first seed where the partner row predates the demo accounts —
            # therefore left `user_id` NULL, which is exactly the state
            # `resolve_partner_ids` documents as "the seed never sets
            # Partner.userId".
            if i == 0 and partner_user and partner.user_id != partner_user.user_id:
                partner.user = partner_user
                partner.save(update_fields=["user", "updated_at"])

        partner_admin = User.objects.filter(email="partner-admin@edify.org").first()
        if partner_admin:
            # Same tombstone rule as above: update_or_create matches through
            # the default manager, so a soft-deleted admin org would be
            # duplicated rather than revived, and the OneToOne login link would
            # then collide.
            admin_partner = (
                Partner.all_objects.filter(name="Demo Partner Administration")
                .order_by("created_at")
                .first()
            )
            if admin_partner is None:
                Partner.objects.create(
                    name="Demo Partner Administration",
                    active_status=True,
                    contract_status="active",
                    user=partner_admin,
                    source="local_test_upload",
                )
            else:
                admin_partner.deleted_at = None
                admin_partner.active_status = True
                admin_partner.contract_status = "active"
                admin_partner.user = partner_admin
                admin_partner.save(
                    update_fields=[
                        "deleted_at",
                        "active_status",
                        "contract_status",
                        "user",
                        "updated_at",
                    ]
                )
        self.stdout.write(f"  sample partners: {Partner.objects.count()} (local only)")

        from apps.business_transformation.models import (
            MfiMembership,
            MfiMembershipRole,
            MfiOrganization,
        )

        demo_mfi, _ = MfiOrganization.objects.update_or_create(
            code="DEMO-MFI",
            defaults={
                "name": "Demo Lending Partner",
                "country_code": "UG",
                "active": True,
                "data_sharing_agreement_active": True,
            },
        )
        for email, membership_role in (
            ("mfi-admin@edify.org", MfiMembershipRole.ADMIN),
            ("mfi-officer@edify.org", MfiMembershipRole.LOAN_OFFICER),
        ):
            member = User.objects.filter(email=email).first()
            if member:
                MfiMembership.objects.update_or_create(
                    mfi=demo_mfi,
                    user=member,
                    defaults={"role": membership_role, "active": True},
                )
        self.stdout.write("  sample MFI tenancy: Demo Lending Partner (local only)")

        # The 2026-09-06 Country Cost Catalogue: the registry is the one
        # source of keys, labels, units and defaults.
        from apps.budget.reference import CANONICAL_RATES, RATE_UNITS

        rate_card = {key: cost for key, _label, cost in CANONICAL_RATES}
        friendly_labels = {key: label for key, label, _cost in CANONICAL_RATES}
        # get_or_create, never update_or_create: the CD's Cost Catalogue is
        # the authoritative rate card, and a reseed must not silently reset a
        # rate the CD changed (no version bump, no CostSettingHistory row —
        # exactly the overwrite budget/reference.py promises never happens).
        # New keys are seeded through the same canonical writer so version
        # and history stay consistent.
        from apps.budget.reference import ensure_active_catalogue

        seed_catalogue = ensure_active_catalogue()
        for key, cost in rate_card.items():
            # A key exists once per catalogue version, so a plain
            # get_or_create(key=...) raised MultipleObjectsReturned as soon
            # as the CD had versioned a rate. Ask per catalogue instead.
            if CostSetting.objects.filter(key=key).exists():
                continue
            CostSetting.objects.create(
                key=key,
                label=friendly_labels.get(key, key.replace("_", " ").title()),
                unit=RATE_UNITS.get(key, "unit"),
                unit_cost=cost,
                catalogue=seed_catalogue,
            )
        self.stdout.write(
            f"  sample cost settings: {CostSetting.objects.count()} (local only)"
        )

        # Link the demo Project Coordinator (Allan Ssentongo) to the sample
        # projects — with a focus intervention and a school cohort each — so the
        # Project Coordinator role has a populated Special Projects experience
        # out of the box (dashboard / planning / my-plan / analytics all scope to
        # the projects a coordinator manages via Project.manager_staff_id).
        from apps.accounts.models import StaffProfile
        from apps.projects.models import ProjectSchoolAssignment
        from apps.schools.models import School

        coord = User.objects.filter(email="coordinator@edify.org").first()
        coord_sp = StaffProfile.objects.filter(user=coord).first() if coord else None
        project_defs = [
            ("SP-EDTECH", "EdTech Pilot", "learning_environment"),
            ("SP-CCSEL", "CCSEL", "christlike_behaviour"),
            ("SP-DIP", "DIP", "leadership"),
            ("SP-ECC", "ECC", "teaching_environment"),
            ("SP-UCU", "UCU", "government_requirement"),
        ]
        all_schools = list(seeded_schools.filter(deleted_at__isnull=True)[:25])
        for idx, (code, name, focus) in enumerate(project_defs):
            proj, _ = Project.objects.get_or_create(
                code=code, defaults={"name": name, "category": "pilot"}
            )
            changed = []
            if coord_sp and not proj.manager_staff_id:
                proj.manager_staff_id = coord_sp.id
                changed.append("manager_staff_id")
            if focus and not proj.intervention:
                proj.intervention = focus
                changed.append("intervention")
            if changed:
                proj.save(update_fields=[*changed, "updated_at"])
            # Give each project a distinct 5-school cohort.
            for s in all_schools[idx * 5 : idx * 5 + 5]:
                ProjectSchoolAssignment.objects.get_or_create(project=proj, school=s)
        self.stdout.write(
            f"  sample projects: {Project.objects.count()} "
            f"(coordinator={'linked' if coord_sp else 'MISSING'}, "
            f"assignments={ProjectSchoolAssignment.objects.count()})"
        )

        # Seed activities for April 2026 (for Consolidated Fund Allocation dashboard)
        from apps.activities.models import Activity
        from apps.budget.costing_service import apply_to_activity
        from apps.clusters.models import Cluster
        from apps.clusters.models import ClusterSubCounty
        from apps.clusters.eligibility import portfolio_owner_profile_id
        from apps.clusters.services import set_school_cluster_membership
        from apps.core.enums import ClusterRecordStatus
        from datetime import datetime, timezone

        # Enough members for a cluster meeting to look and cost like one,
        # small enough that fifteen clusters share the seeded schools out.
        CLUSTER_SEED_MEMBERS = 6

        schools = list(seeded_schools)

        # Clusters are built FROM the seeded schools, not beside them.
        #
        # A cluster only exists to be planned into, and every planning surface
        # is gated on membership: the Planning page lists clustered schools
        # ("Planning works on clustered schools"), and the cluster scheduler
        # refuses an empty cluster outright ("no active schools, so there is
        # nobody to invite"). The seed used to pick each cluster's district at
        # random and never set School.cluster_id, so it produced a country with
        # 700 unclustered schools and 15 clusters holding nothing — a demo in
        # which no visit, meeting, training or partner assignment could be
        # planned at all, and which read as "scheduling does not save".
        #
        # `services.assign` is the authority on membership and enforces two
        # rules a random district cannot satisfy: a school joins a cluster
        # covering its OWN sub-county, and owned by its own portfolio owner.
        # So the geography is derived from real portfolios here — the biggest
        # (owner, sub-county) groups among the seeded schools — and each
        # cluster is homed on one of them before any school is assigned.
        owner_subcounty_groups: dict[tuple[str, str], list] = {}
        for school in schools:
            if school.deleted_at is not None or not school.sub_county_id:
                continue
            owner_id = portfolio_owner_profile_id(school)
            if not owner_id:
                continue
            owner_subcounty_groups.setdefault(
                (owner_id, school.sub_county_id), []
            ).append(school)
        # Deterministic: biggest groups first, then by key, so a re-seed puts
        # the same schools in the same clusters.
        ranked_groups = sorted(
            owner_subcounty_groups.items(), key=lambda kv: (-len(kv[1]), kv[0])
        )

        clusters = []
        for i in range(15):
            cl_name = f"Cluster {chr(65 + i)}"
            group_key, group_schools = (
                ranked_groups[i] if i < len(ranked_groups) else ((None, None), [])
            )
            group_owner_id, _group_sub_county_id = group_key
            dist = group_schools[0].district if group_schools else rnd.choice(districts)
            cluster, _ = Cluster.objects.get_or_create(
                name=cl_name,
                defaults={
                    "district": dist,
                    "region": dist.region,
                    # "clustered" is a ClusterStatus — a *school's* clustering
                    # state — and was never a valid ClusterRecordStatus. Django
                    # does not enforce choices at the database level, so all 15
                    # seeded clusters saved happily and then matched no filter:
                    # every cluster surface selects active/needs_review, so the
                    # seed produced a country with 16 clusters of which one was
                    # visible.
                    "status": ClusterRecordStatus.ACTIVE,
                },
            )
            # A cluster with no declared sub-county can never claim a school.
            # `active_cluster_for_geography` matches on district AND
            # sub-county, so a seeded cluster carrying only a district made
            # the Add-to-Cluster drawer, the School Profile and School.save()
            # all resolve to nothing — silently, because "no cluster covers
            # this sub-county" and "no cluster declares any sub-county" look
            # identical from the outside.
            # Home the cluster on its group's own geography and owner, so the
            # assignment below satisfies the sub-county and portfolio rules
            # rather than tripping over them. Written unconditionally for a
            # group-backed cluster: a cluster left on last run's random
            # district would keep refusing the very schools seeded for it.
            if group_schools:
                target = group_schools[0]
                fields = []
                if cluster.district_id != target.district_id:
                    cluster.district_id = target.district_id
                    cluster.region_id = target.region_id
                    fields += ["district", "region"]
                if cluster.sub_county_id != target.sub_county_id:
                    cluster.sub_county_id = target.sub_county_id
                    fields.append("sub_county")
                if group_owner_id and cluster.responsible_staff_id != group_owner_id:
                    cluster.responsible_staff_id = group_owner_id
                    fields.append("responsible_staff_id")
                if fields:
                    cluster.save(update_fields=[*fields, "updated_at"])
                ClusterSubCounty.objects.get_or_create(
                    cluster=cluster, sub_county_id=target.sub_county_id
                )
            elif not cluster.sub_county_id:
                # A cluster with no declared sub-county can never claim a
                # school. `active_cluster_for_geography` matches on district
                # AND sub-county, so a seeded cluster carrying only a district
                # made the Add-to-Cluster drawer, the School Profile and
                # School.save() all resolve to nothing — silently, because "no
                # cluster covers this sub-county" and "no cluster declares any
                # sub-county" look identical from the outside.
                covered = SubCounty.objects.filter(district=cluster.district).first()
                if covered:
                    cluster.sub_county = covered
                    cluster.save(update_fields=["sub_county", "updated_at"])
                    ClusterSubCounty.objects.get_or_create(
                        cluster=cluster, sub_county=covered
                    )

            # Give the cluster a membership to plan for. Capped, so the demo
            # shows several populated clusters instead of one huge one, and
            # priced honestly: the per-school participant figure in the
            # scheduler multiplies by this count.
            for member in group_schools[:CLUSTER_SEED_MEMBERS]:
                if member.cluster_id == cluster.id:
                    continue
                try:
                    set_school_cluster_membership(
                        member, cluster, cceos[0].user.user_id
                    )
                except Exception as exc:  # noqa: BLE001 - seed keeps going
                    self.stdout.write(
                        f"  cluster {cl_name}: could not add {member.school_id}: {exc}"
                    )
            clusters.append(cluster)

        from apps.partners.models import Partner, PartnerAssignment

        # Assignments reference activities, so they go first. Scope cleanup to
        # the deterministic April-2026 demo fixture; the previous all().delete
        # calls destroyed unrelated work whenever a developer refreshed seed
        # data without --reset.
        from datetime import date

        demo_actor_ids = [cceo.user.user_id for cceo in cceos]
        seeded_activities = Activity.objects.filter(
            responsible_staff_id__in=demo_actor_ids,
            scheduled_date__date__gte=date(2026, 4, 1),
            scheduled_date__date__lte=date(2026, 4, 30),
        )
        PartnerAssignment.objects.filter(
            scheduled_activity__in=seeded_activities
        ).delete()
        seeded_activities.delete()

        seed_partners = list(
            Partner.objects.filter(active_status=True).order_by("name")
        )

        # Seed 13 activities per CCEO
        seeded_activity_ids = []
        for cceo_idx, cceo in enumerate(cceos):
            for act_idx in range(13):
                date_day = rnd.randint(1, 28)
                scheduled_date = datetime(2026, 4, date_day, 10, 0, tzinfo=timezone.utc)

                if act_idx < 4:
                    # Staff visit
                    act_type = "school_visit"
                    del_type = "staff"
                    school = schools[(cceo_idx * 10 + act_idx) % len(schools)]
                    cluster = None
                elif act_idx < 7:
                    # Partner visit
                    act_type = "school_visit"
                    del_type = "partner"
                    school = schools[(cceo_idx * 10 + act_idx) % len(schools)]
                    cluster = None
                elif act_idx < 9:
                    # SSA Activity
                    act_type = "ssa_activity"
                    del_type = "staff"
                    school = schools[(cceo_idx * 10 + act_idx) % len(schools)]
                    cluster = None
                elif act_idx < 11:
                    # Cluster training
                    act_type = (
                        "cluster_meeting"  # maps to 10k cluster meeting cost setting
                    )
                    del_type = "staff"
                    school = None
                    cluster = clusters[cceo_idx % len(clusters)]
                else:
                    # Partner In-school training
                    act_type = "partner_activity"
                    del_type = "partner"
                    school = schools[(cceo_idx * 10 + act_idx) % len(schools)]
                    cluster = None

                # A partner-delivered activity names the partner that
                # delivered it. Without this the seed produced 230 activities
                # whose delivery channel was "partner" and whose partner was
                # nobody — a state no write path in the application can
                # produce, priced at partner rates, and invisible on Partner
                # Oversight because nothing there has a partner to group it
                # under. The demo then showed partner work that no partner
                # could be held to.
                partner = (
                    seed_partners[(cceo_idx + act_idx) % len(seed_partners)]
                    if del_type == "partner" and seed_partners
                    else None
                )

                act = Activity.objects.create(
                    activity_type=act_type,
                    delivery_type=del_type
                    if partner or del_type != "partner"
                    else "staff",
                    school=school,
                    cluster=cluster,
                    scheduled_date=scheduled_date,
                    responsible_staff_id=cceo.user.user_id,
                    # `assigned_partner_id` is a plain CharField, not an FK —
                    # there is no `assigned_partner` to assign.
                    assigned_partner_id=partner.id if partner else None,
                    # The planning workflow and the monitor every write path
                    # records; without them the history failed the platform's
                    # planning-source and partner-monitoring health checks.
                    planning_source=(
                        "partner_assignment"
                        if partner
                        else "cluster_planning"
                        if cluster
                        else "school_planning"
                    ),
                    activity_context_type="cluster" if cluster else "school",
                    monitored_by_staff_id=cceo.user.user_id if partner else None,
                    status="completed",
                )

                # The handover the work actually passed through. Seeded data
                # has to be a state the application could have reached, or
                # every board that reads it reports a defect that only the
                # seeder can cause.
                if partner is not None:
                    from apps.activity_catalogue.services import (
                        resolve_assignment_item,
                    )

                    seeded_item = resolve_assignment_item(
                        purpose_of_visit="ssa_support",
                        expected_activity_type=act_type,
                    )
                    PartnerAssignment.objects.create(
                        school=school,
                        cluster=cluster,
                        partner=partner,
                        assigning_staff_id=cceo.user.user_id,
                        monitoring_staff_id=cceo.user.user_id,
                        assignment_mode="specific_activity",
                        catalogue_item=seeded_item,
                        catalogue_snapshot=seeded_item.snapshot()
                        if seeded_item
                        else {},
                        purpose=f"Seeded {act_type.replace('_', ' ')}",
                        purpose_of_visit="ssa_support",
                        expected_activity_type=act_type,
                        scheduled_date=scheduled_date.date(),
                        status="completed",
                        scheduled_activity=act,
                    )

                apply_to_activity(
                    act,
                    {
                        "activityType": act_type,
                        "deliveryType": del_type,
                        "districtType": "primary",
                        "teachersAttended": 1,
                        "leadersAttended": 0,
                        "otherParticipants": 0,
                        "nights": 0,
                        "fy": "2026",
                    },
                    responsible_user_id=cceo.user.user_id,
                )
                seeded_activity_ids.append(act.id)

        # Scheduling builds each owner's weekly fund request from the lines it
        # has just priced (weekly_service.sync_weekly_requests_for_activity).
        # The seed prices its work directly and skipped that step, so the
        # finance queues stayed empty until a Program Lead happened to open Fund
        # Approvals, whose self-heal built them: what the Accountant's workspace
        # showed on a fresh database depended on which pages had been opened
        # first.
        from apps.activities.models import ActivityScheduleCostLine
        from apps.fund_requests.models import WeeklyFundRequest
        from apps.fund_requests.weekly_service import generate_weekly_fund_request

        for owner, week_start in (
            ActivityScheduleCostLine.objects.filter(activity_id__in=seeded_activity_ids)
            .order_by()
            .values_list("responsible_user", "week_start_date")
            .distinct()
        ):
            if owner and week_start:
                generate_weekly_fund_request(owner, week_start.isoformat())

        self.stdout.write(
            f"  sample activities: {Activity.objects.count()} (local only)"
        )
        self.stdout.write(
            f"  sample weekly fund requests: {WeeklyFundRequest.objects.count()} (local only)"
        )
