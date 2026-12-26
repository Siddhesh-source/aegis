-- Policies, and who changed them. One table is both the state and the audit
-- log: the newest row of a namespace says what it runs, and no change is
-- possible without a row. Nobody who serves requests may change or remove one.

CREATE SCHEMA IF NOT EXISTS seki_control;

CREATE TABLE IF NOT EXISTS seki_control.change (
  namespace text COLLATE "C" NOT NULL,
  revision  bigint NOT NULL CHECK (revision > 0), -- 1, 2, 3 ... in each namespace
  action    text NOT NULL,
  version   bigint NOT NULL,   -- what the action is about
  actor     text NOT NULL CHECK (actor <> ''),
  reason    text NOT NULL CHECK (reason <> ''),
  at        timestamptz NOT NULL DEFAULT clock_timestamp(),

  -- What the namespace runs from here on.
  latest bigint NOT NULL,      -- the newest version that was saved
  active bigint NOT NULL,      -- 0 for none
  trial  bigint NOT NULL,      -- 0 for none
  shadow boolean NOT NULL,     -- the trial refuses nobody
  by     text NOT NULL,        -- the descriptor that a canary goes by
  share  int NOT NULL CHECK (share BETWEEN 0 AND 10000),

  document text,               -- only if the action saved a version, its number is latest
  sha256   bytea CHECK ((sha256 IS NULL) = (document IS NULL)),
  PRIMARY KEY (namespace, revision)
);
CREATE UNIQUE INDEX IF NOT EXISTS change_document ON seki_control.change (namespace, latest) WHERE document IS NOT NULL;

-- What each node runs, as it says itself.
CREATE TABLE IF NOT EXISTS seki_control.node (
  name     text PRIMARY KEY,
  runs     jsonb NOT NULL,     -- namespace to revision
  problem  text NOT NULL,      -- why it does not run the newest, or ''
  at       timestamptz NOT NULL DEFAULT clock_timestamp()
);

-- Not even the owner changes history by mistake.
CREATE OR REPLACE FUNCTION seki_control.keep_1() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'seki: the history of changes is never edited';
END $$;
CREATE OR REPLACE TRIGGER keep BEFORE UPDATE OR DELETE OR TRUNCATE ON seki_control.change
  FOR EACH STATEMENT EXECUTE FUNCTION seki_control.keep_1();

-- Roles without a login. Give seki_follow to the login of the nodes, and
-- seki_change only to the login of those that serve the control API.
DO $$
DECLARE name text;
BEGIN
  FOREACH name IN ARRAY ARRAY['seki_follow', 'seki_change'] LOOP
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = name) THEN
      EXECUTE format('CREATE ROLE %I NOLOGIN', name);
    END IF;
  END LOOP;
END $$;
GRANT USAGE ON SCHEMA seki_control TO seki_follow, seki_change;
GRANT SELECT ON seki_control.change TO seki_follow, seki_change;
GRANT INSERT ON seki_control.change TO seki_change;
GRANT SELECT, INSERT, UPDATE ON seki_control.node TO seki_follow, seki_change;
