-- What people were told in a summary, so that each copy of the server tells
-- it once: the day's round, a country's new schools, a month's participation.
CREATE TABLE teacher_learning.told (
  about varchar(24) NOT NULL,
  subject varchar(80) NOT NULL,
  at timestamptz NOT NULL,
  PRIMARY KEY (about, subject)
);
GRANT SELECT, INSERT, UPDATE ON teacher_learning.told TO edify_teacher_rw;
