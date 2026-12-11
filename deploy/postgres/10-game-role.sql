\set ON_ERROR_STOP on
\getenv game_password GAME_DB_PASSWORD

BEGIN;
SET LOCAL search_path = pg_catalog;
-- Never reuse or modify an existing cluster role (including a legacy superuser).
CREATE ROLE undershell_game LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE SCHEMA undershell_game AUTHORIZATION undershell_game;
GRANT CONNECT ON DATABASE :"DBNAME" TO undershell_game;
ALTER ROLE undershell_game IN DATABASE :"DBNAME" SET search_path = undershell_game;

-- On an existing Compose volume, move only the engine's tables. PostgreSQL
-- moves their indexes, constraints and owned sequences along with them.
SELECT format('ALTER TABLE public.%I SET SCHEMA undershell_game', relname)
FROM pg_class
WHERE relnamespace = 'public'::regnamespace AND relkind = 'r'
  AND relname IN ('characters', 'character_locations', 'character_progress',
                  'inventories', 'inventory_items', 'character_equipment',
                  'character_quests', 'pickup_receipts', 'bun_migrations', 'bun_migration_locks')
\gexec
SELECT format('ALTER TABLE undershell_game.%I OWNER TO undershell_game', relname)
FROM pg_class
WHERE relnamespace = 'undershell_game'::regnamespace AND relkind = 'r'
\gexec

ALTER ROLE undershell_game PASSWORD :'game_password';
COMMIT;
