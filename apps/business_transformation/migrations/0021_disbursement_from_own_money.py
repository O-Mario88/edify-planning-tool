import django.db.models.deletion
from django.db import migrations, models

SOURCES = [
    ("original", "Original funder capital"),
    ("recovered", "Recovered principal"),
    ("lender_own", "Lender's own money"),
]


class Migration(migrations.Migration):
    """A lender may lend its own money: such a payout has no facility behind it."""

    dependencies = [
        (
            "business_transformation",
            "0020_remove_loanapplication_bt_loan_application_term_positive_and_more",
        ),
    ]

    operations = [
        migrations.AlterField(
            model_name="loandisbursement",
            name="allocation",
            field=models.ForeignKey(
                blank=True,
                null=True,
                on_delete=django.db.models.deletion.PROTECT,
                related_name="disbursements",
                to="business_transformation.fundingfacilityallocation",
            ),
        ),
        migrations.AlterField(
            model_name="loandisbursement",
            name="capital_source",
            field=models.CharField(
                choices=SOURCES, db_index=True, default="original", max_length=16
            ),
        ),
        migrations.AlterField(
            model_name="fundingfacilityallocation",
            name="capital_source",
            field=models.CharField(
                choices=SOURCES, db_index=True, default="original", max_length=16
            ),
        ),
        migrations.AlterField(
            model_name="fundingfacilitymovement",
            name="capital_source",
            field=models.CharField(
                choices=SOURCES, default="original", max_length=16
            ),
        ),
        migrations.AddConstraint(
            model_name="loandisbursement",
            constraint=models.CheckConstraint(
                condition=models.Q(allocation__isnull=False)
                | models.Q(capital_source="lender_own"),
                name="bt_loan_disbursement_has_source",
            ),
        ),
    ]
