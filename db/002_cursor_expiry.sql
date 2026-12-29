-- Apply after 001_recovery.sql. Leave the original plan and pages intact.
BEGIN;
SET LOCAL ROLE alnico_migrator;
ALTER TABLE alnico.runs ADD COLUMN cursor_expired boolean NOT NULL DEFAULT false;
GRANT UPDATE (cursor_expired) ON alnico.runs TO alnico_app;
COMMIT;
