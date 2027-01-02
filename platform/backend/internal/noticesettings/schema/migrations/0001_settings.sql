-- What a person chose about their notifications
-- (docs/migration/202-phone-notifications.md). A person with no row has the
-- defaults, which are internal/noticesettings'.

CREATE TABLE notice_settings.person (
  user_id varchar(30) PRIMARY KEY,
  sound boolean NOT NULL DEFAULT true,
  vibration boolean NOT NULL DEFAULT true,
  -- The words of a message on the lock screen, not only who sent it.
  previews boolean NOT NULL DEFAULT false,
  daily_summary boolean NOT NULL DEFAULT true,
  quiet_on boolean NOT NULL DEFAULT false,
  -- Minutes after midnight in zone; an end before the start is the next day.
  quiet_from smallint NOT NULL DEFAULT 1260,
  quiet_to smallint NOT NULL DEFAULT 360,
  zone varchar(64) NOT NULL DEFAULT 'Africa/Kampala',
  updated_at timestamptz NOT NULL,
  CONSTRAINT person_quiet_from CHECK (quiet_from BETWEEN 0 AND 1439),
  CONSTRAINT person_quiet_to CHECK (quiet_to BETWEEN 0 AND 1439)
);

-- One kind of notification on one channel, where the person chose.
CREATE TABLE notice_settings.choice (
  user_id varchar(30) NOT NULL,
  kind varchar(24) NOT NULL,
  channel varchar(8) NOT NULL,
  is_on boolean NOT NULL,
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (user_id, kind, channel),
  CONSTRAINT choice_channel CHECK (channel IN ('phone', 'desktop', 'email'))
);

GRANT SELECT, INSERT, UPDATE ON notice_settings.person, notice_settings.choice TO edify_notice_settings_rw;
