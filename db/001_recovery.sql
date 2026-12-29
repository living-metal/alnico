-- One-time bootstrap on a fresh database. Supply app_password through psql.
BEGIN;
CREATE ROLE alnico_migrator NOLOGIN NOSUPERUSER NOBYPASSRLS;
CREATE ROLE alnico_app LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD :'app_password';
CREATE SCHEMA alnico AUTHORIZATION alnico_migrator;
SET LOCAL ROLE alnico_migrator;
SET LOCAL search_path = alnico, pg_catalog;

CREATE FUNCTION active_scope() RETURNS jsonb LANGUAGE sql STABLE AS $$
  SELECT nullif(current_setting('alnico.scope', true), '')::jsonb
$$;

CREATE TABLE runs (
  scope jsonb NOT NULL DEFAULT active_scope(),
  id text NOT NULL,
  digest text NOT NULL,
  plan jsonb NOT NULL,
  PRIMARY KEY (scope, id),
  UNIQUE (scope, digest)
);

CREATE TABLE checkpoints (
  scope jsonb NOT NULL DEFAULT active_scope(),
  query_key text NOT NULL,
  revision bigint NOT NULL CHECK (revision >= 0),
  PRIMARY KEY (scope, query_key)
);

CREATE TABLE pages (
  scope jsonb NOT NULL DEFAULT active_scope(),
  run_id text NOT NULL,
  ordinal integer NOT NULL CHECK (ordinal > 0),
  cursor text NOT NULL,
  result jsonb NOT NULL,
  PRIMARY KEY (scope, run_id, ordinal),
  FOREIGN KEY (scope, run_id) REFERENCES runs(scope, id)
);

CREATE TABLE observations (
  scope jsonb NOT NULL DEFAULT active_scope(),
  id text NOT NULL,
  record_id text NOT NULL,
  revision text NOT NULL,
  action text NOT NULL CHECK (action IN ('import', 'conflict')),
  payload jsonb NOT NULL,
  PRIMARY KEY (scope, id),
  UNIQUE (scope, record_id, revision)
);

DO $$
DECLARE tbl text;
BEGIN
  FOREACH tbl IN ARRAY ARRAY['runs','pages','observations','checkpoints'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', tbl);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', tbl);
    EXECUTE format('CREATE POLICY isolate ON %I USING (scope = alnico.active_scope()) WITH CHECK (scope = alnico.active_scope())', tbl);
  END LOOP;
END $$;

GRANT USAGE ON SCHEMA alnico TO alnico_app;
GRANT SELECT, INSERT ON runs, pages, observations, checkpoints TO alnico_app;
GRANT UPDATE (revision) ON checkpoints TO alnico_app;
COMMIT;
