"""An index on who monitors an activity (owner approved, 2026-12-25).

Every To-Do reads it; without it 1,000 people at once are too slow
(docs/migration/192-rvp-direct-reports.md). Built without locking the table.
"""

from django.contrib.postgres.operations import AddIndexConcurrently
from django.db import migrations, models


class Migration(migrations.Migration):
    atomic = False

    dependencies = [
        ("activities", "0069_ssa_collection_visits_become_in_school_training"),
    ]

    operations = [
        AddIndexConcurrently(
            model_name="activity",
            index=models.Index(
                fields=["monitored_by_staff_id"], name="idx_activity_monitored_by"
            ),
        ),
    ]
