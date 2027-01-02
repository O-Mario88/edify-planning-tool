# 15. Protecting Uganda's data

## Production was not touched

- No connection, read, change, copy, deployment, setting or credential of production was used.
- The app refuses to start as production: the server, the web app and the phone app each check. A second guard refuses any database host that looks like production.
- No real notice, message or payment was sent. All people and schools are made up.

## How the design protects existing records

- Go reads and writes the tables that exist. IDs, schools, planned work and money records keep their places. Nothing is moved into a new structure at the switch.
- New tables sit in their own schemas. Adding them changes no old table.
- Nothing is deleted. A record is cancelled or marked.
- Each new permission file names the columns the server may read or change.

## Not shown: AMBER

**No approved copy of Uganda's data was available**, so "100% reconciled on a representative copy" has not been met. No figure here should be read as a statement about Uganda's real records.

## The rehearsal that would show it

1. The owner approves an isolated copy, with email, phone, payment and Salesforce connections off.
2. Run `platform/tools/audit/integrity.py` on it. It only reads.
3. Count schools, people, planned work, requests, payments, loans and scores, and add up the money, by year and state.
4. Add the new schemas and permission files. Repeat step 3. Every number must be the same.
5. Run `reconcile.py` and compare the main pages of both apps for the same people.
6. Preview the change to the 17 census sub-regions, which the owner chose to make at launch. It lists what will move before anything does.
7. Delete the copy, and keep only the counts.
