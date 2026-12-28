"""One NetSuite code clears one activity (the owner's decision, 2026-12-28).

It used to clear one advance. An activity has one advance for each of its cost
lines and staff file one expense report for the whole, so an activity with
transport and lunch could never be accounted for. A code still never clears
two activities.

A unique index cannot say "the same code, another activity", and an exclusion
constraint would need the btree_gist extension, which this project does not
install (apps/accounts/models.py). A trigger keeps the rule and answers under
the name the index had. Two saves with one code wait for each other on a
transaction lock, so neither can miss the other.
"""

from django.db import migrations, models

NAME = "uniq_advance_accountability_netsuite_id"

ADD_RULE = f"""
CREATE FUNCTION advance_netsuite_code_per_activity() RETURNS trigger
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $fn$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('advance-netsuite:' || NEW.accountability_netsuite_id, 0));
  IF EXISTS (SELECT 1 FROM public.advance_request o
              WHERE o.accountability_netsuite_id = NEW.accountability_netsuite_id
                AND o.activity_id IS DISTINCT FROM NEW.activity_id AND o.id <> NEW.id) THEN
    RAISE EXCEPTION 'NetSuite code % already clears another activity', NEW.accountability_netsuite_id
      USING ERRCODE = 'unique_violation', CONSTRAINT = '{NAME}', TABLE = 'advance_request';
  END IF;
  RETURN NEW;
END
$fn$;
REVOKE ALL ON FUNCTION advance_netsuite_code_per_activity() FROM PUBLIC;
CREATE TRIGGER advance_netsuite_code_per_activity
  BEFORE INSERT OR UPDATE OF accountability_netsuite_id, activity_id ON advance_request
  FOR EACH ROW WHEN (NEW.accountability_netsuite_id <> '')
  EXECUTE FUNCTION advance_netsuite_code_per_activity();
"""

DROP_RULE = """
DROP TRIGGER advance_netsuite_code_per_activity ON advance_request;
DROP FUNCTION advance_netsuite_code_per_activity();
"""


class Migration(migrations.Migration):
    dependencies = [
        ("fund_requests", "0020_partner_invoice_program_lead"),
    ]

    operations = [
        migrations.RemoveConstraint(model_name="advancerequest", name=NAME),
        migrations.AddIndex(
            model_name="advancerequest",
            index=models.Index(
                fields=["accountability_netsuite_id"], name="advance_netsuite_code_idx"
            ),
        ),
        migrations.RunSQL(ADD_RULE, DROP_RULE),
    ]
