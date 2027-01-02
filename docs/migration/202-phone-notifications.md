# 202. Notifications on phones and computers, in Go

2026-12-26. Asked for by Edwin: people are told on their phone even when Edify is closed, and turn it on from the notification centre on a phone, a Mac or a Windows computer. Built on the Go backend, the web app and the React Native app. Not in production. [push-notifications.md](../push-notifications.md) says how to create the keys; this page says what Go does.

## How a notice reaches a device

1. A save that matters writes one notice (`notificationcenter.Writer`), the bell's own record. Its phone copies are queued in the same transaction, one for each device, so nothing is sent for a save that failed.
2. The scheduler wakes as the notice commits and sends it (`pushdelivery`): Web Push for browsers, Firebase for the Android app, Apple for the iPhone app. A failure is tried again. An address the service says is gone is ended.
3. The device shows it with Edify closed. A tap opens `/notifications/<id>/open`, which marks the notice read and goes to its exact record. A lapsed sign-in is renewed or asked for first. **Nothing is approved by opening it.**
4. Reading a notice anywhere takes it off the other devices the next time Edify is open there, and moves the number on the icon.

Several notices of one kind raised together arrive as one, with their number.

## What a locked screen shows

Pay, HR, leave, performance, loans and any sum of money show only that there is something to open ("Open Edify to read it"), whatever the person chose. A message shows its words only if they turned previews on.

## What a person controls

Settings, Notifications (`/settings/notifications`, linked from the notification centre):

- this device on or off, a test, and the list of their devices with Remove;
- eleven kinds of notice by phone, desktop and email. The bell always has all of them;
- sound, vibration, message previews, the daily summary and quiet hours. Quiet hours hold a notice to their end.

Urgent notices are sent whatever is chosen. Low-priority and for-information ones stay in the bell. Pressing Turn on also undoes an old "send no push" preference: the device would otherwise say On and never be told anything.

On a phone, the first visit offers it once; "Remind Me Later" waits a week. An iPhone's browser cannot show notifications until Edify is on the Home Screen, so there the offer says how. Signing out ends the device; the same person signing in again brings it back.

## Notices that were missing

| Notice | Who is told |
|---|---|
| Leave approved | the person who asked (before, only their cover, supervisor and HR) |
| Work moved to another day by someone else | whoever does the work |
| Work whose day passed yesterday | whoever does the work, one notice for all of it, 07:00 |
| A confirmed SSA with a score under 4 | the school's account owner, 07:00 |
| A loan paid out | Business Transformation Officers and Country Directors |

## Putting it on a server

In this order, since the gateway reads the new tables for every notice:

1. `schemactl migrate --schema=notice_settings` (two tables: a person's settings, and their choices).
2. `platform/deploy/db/apply-roles.sh`, which now includes **`notice_settings_roles.sql` (new; Edwin approved it for production on 2026-12-26, as it stands at commit cc97c659; not applied yet)**. It lets the gateway read and write those two tables, turn a person's own device on or off, and hold a queued notice until quiet hours end. No existing role file changed.
3. The gateway **and** the scheduler with the same variables:

| Variable | For |
|---|---|
| `WEBPUSH_VAPID_PUBLIC_KEY`, `WEBPUSH_VAPID_PRIVATE_KEY`, `WEBPUSH_SUBJECT` | browsers. Keep Django's pair: a new one cuts off every device already on |
| `FCM_SERVICE_ACCOUNT_JSON` or `FCM_SERVICE_ACCOUNT_FILE` | the Android app |
| `APNS_KEY_ID`, `APNS_TEAM_ID`, `APNS_PRIVATE_KEY`, `APNS_ENVIRONMENT`, `APNS_TOPIC` | the iPhone app. The React Native app's topic is `app.edifyplanning.nativeapp` |

The Android app is built with `EDIFY_GOOGLE_SERVICES_FILE` naming Firebase's `google-services.json`. Without a key, that kind of device says notifications are not set up yet, and nothing claims to have been sent.

Django and Go must not both drain the outbox, as before.

## How it was checked

- Go unit and integration tests, on a database built from the existing application's migrations and demo data. They encrypt, send to and decrypt from stand-ins for the push services.
- Chromium, as an Android phone, a computer and an iPhone's Safari: the offer, turning on, saving settings, a push shown with no Edify page open, the tap, a lapsed sign-in, signing out and removing a device. The browser's own sign-up with Google was stood in for.
- The React Native app's type check and tests.

**Not checked:** a real phone, or Google's and Apple's real services. That needs the keys.

## Limits

- A computer is told while its browser is running, even with no Edify page open. With the browser fully quit, the notice comes when it next starts.
- In the React Native app, a record the app has no screen for opens on its "Still on the web app" page with a link.
- Someone acting for their leader keeps their own notifications and settings, and a tap opens what the appointment opens. As in Django, a phone copy about a page only the leader's role opens is not sent to them; the bell holds it.
- Cluster Leaders have no inbox, so they have no notifications.
