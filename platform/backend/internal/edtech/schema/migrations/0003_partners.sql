-- Who supplies technology, what they sell, on what terms, and how a school
-- gets from a need to working equipment. Vendors have no accounts.

CREATE TABLE edtech.vendor (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  partner_id varchar(30) NOT NULL DEFAULT '',
  name varchar(160) NOT NULL,
  about text NOT NULL DEFAULT '',
  contact varchar(160) NOT NULL DEFAULT '',
  phone varchar(60) NOT NULL DEFAULT '',
  email varchar(254) NOT NULL DEFAULT '',
  countries uuid[] NOT NULL DEFAULT '{}',
  active boolean NOT NULL DEFAULT true,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX vendor_name ON edtech.vendor (region_id, lower(name));

CREATE TABLE edtech.solution (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  vendor_id uuid NOT NULL REFERENCES edtech.vendor (id),
  name varchar(160) NOT NULL,
  kind varchar(30) NOT NULL,
  about text NOT NULL DEFAULT '',
  price bigint NOT NULL,
  currency varchar(3) NOT NULL,
  priced_on date NOT NULL,
  warranty_months integer NOT NULL DEFAULT 0,
  power varchar(255) NOT NULL DEFAULT '',
  internet varchar(255) NOT NULL DEFAULT '',
  training varchar(255) NOT NULL DEFAULT '',
  active boolean NOT NULL DEFAULT true,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT solution_price CHECK (price >= 0 AND warranty_months >= 0)
);
CREATE INDEX solution_vendor ON edtech.solution (vendor_id);

-- A solution is offered to a country's schools once its Country Director
-- approves it, having said whether they have an interest in the vendor.
CREATE TABLE edtech.solution_country (
  solution_id uuid NOT NULL REFERENCES edtech.solution (id),
  country_id uuid NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'proposed',
  conflict boolean,
  conflict_note text NOT NULL DEFAULT '',
  note text NOT NULL DEFAULT '',
  proposed_by varchar(30) NOT NULL,
  proposed_at timestamptz NOT NULL,
  decided_by varchar(30),
  decided_at timestamptz,
  PRIMARY KEY (solution_id, country_id),
  CONSTRAINT solution_country_status CHECK (status IN ('proposed', 'approved', 'declined'))
);

CREATE TABLE edtech.agreement (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  vendor_id uuid NOT NULL REFERENCES edtech.vendor (id),
  title varchar(200) NOT NULL,
  countries uuid[] NOT NULL DEFAULT '{}',
  starts_on date NOT NULL,
  ends_on date NOT NULL,
  delivery_days integer NOT NULL,
  repair_days integer NOT NULL,
  terms text NOT NULL,
  conflict boolean NOT NULL DEFAULT false,
  conflict_note text NOT NULL DEFAULT '',
  file_name varchar(255) NOT NULL DEFAULT '',
  stored_name varchar(120) NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'active',
  end_note text NOT NULL DEFAULT '',
  reminded integer NOT NULL DEFAULT 0,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT agreement_dates CHECK (ends_on >= starts_on),
  CONSTRAINT agreement_days CHECK (delivery_days >= 0 AND repair_days >= 0),
  CONSTRAINT agreement_status CHECK (status IN ('active', 'renewed', 'ended'))
);
CREATE INDEX agreement_vendor ON edtech.agreement (vendor_id);
CREATE INDEX agreement_end ON edtech.agreement (status, ends_on);

CREATE TABLE edtech.offer (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  way varchar(16) NOT NULL,
  provider varchar(160) NOT NULL,
  vendor_id uuid REFERENCES edtech.vendor (id),
  terms text NOT NULL,
  yearly_cost numeric(6, 2),
  months integer,
  least bigint,
  most bigint,
  currency varchar(3) NOT NULL,
  ends_on date,
  active boolean NOT NULL DEFAULT true,
  taken_on date,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT offer_way CHECK (way IN ('loan', 'instalments', 'lease', 'grant', 'vendor_loan'))
);
CREATE INDEX offer_country ON edtech.offer (country_id, active);

-- One school getting technology: from its need to a confirmed delivery.
CREATE TABLE edtech.purchase (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  school_id varchar(30) NOT NULL,
  country_id uuid NOT NULL,
  need text NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'need',
  solution_id uuid REFERENCES edtech.solution (id),
  units integer NOT NULL DEFAULT 0,
  price bigint NOT NULL DEFAULT 0,
  currency varchar(3) NOT NULL DEFAULT '',
  learners integer,
  installation bigint,
  training bigint,
  repairs bigint,
  internet bigint,
  licences bigint,
  power bigint,
  interest bigint,
  resale bigint,
  loan_id varchar(30) NOT NULL DEFAULT '',
  ordered_on date,
  expected_on date,
  delivered_on date,
  deployment_id varchar(30) NOT NULL DEFAULT '',
  closed_reason text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  -- A delivery is confirmed when the School Evidence record it made is.
  CONSTRAINT purchase_status CHECK (status IN ('need', 'chosen', 'funded', 'ordered', 'delivered', 'stopped')),
  CONSTRAINT purchase_amounts CHECK (units >= 0 AND price >= 0)
);
CREATE INDEX purchase_school ON edtech.purchase (school_id);
CREATE INDEX purchase_country ON edtech.purchase (country_id, status);
CREATE INDEX purchase_solution ON edtech.purchase (solution_id);

CREATE TABLE edtech.payment_part (
  purchase_id uuid NOT NULL REFERENCES edtech.purchase (id),
  way varchar(16) NOT NULL,
  amount bigint NOT NULL,
  provider varchar(160) NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL,
  PRIMARY KEY (purchase_id, way),
  CONSTRAINT payment_part_way CHECK (way IN ('loan', 'instalments', 'own', 'grant')),
  CONSTRAINT payment_part_amount CHECK (amount >= 0)
);

-- The marks a school's confirmed delivery earns its vendor, 1 to 5 each.
CREATE TABLE edtech.rating (
  purchase_id uuid PRIMARY KEY REFERENCES edtech.purchase (id),
  vendor_id uuid NOT NULL REFERENCES edtech.vendor (id),
  quality integer NOT NULL,
  repairs integer NOT NULL,
  delivery integer NOT NULL,
  price integer NOT NULL,
  satisfaction integer NOT NULL,
  agreement integer NOT NULL,
  note text NOT NULL DEFAULT '',
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  CONSTRAINT rating_marks CHECK (quality BETWEEN 1 AND 5 AND repairs BETWEEN 1 AND 5 AND delivery BETWEEN 1 AND 5 AND price BETWEEN 1 AND 5
    AND satisfaction BETWEEN 1 AND 5 AND agreement BETWEEN 1 AND 5)
);
CREATE INDEX rating_vendor ON edtech.rating (vendor_id);

GRANT SELECT, INSERT, UPDATE ON edtech.vendor, edtech.solution, edtech.solution_country, edtech.agreement, edtech.offer, edtech.purchase, edtech.payment_part TO edify_edtech_rw;
GRANT SELECT, INSERT ON edtech.rating TO edify_edtech_rw;
