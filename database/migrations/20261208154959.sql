-- Create "trim_space" function
CREATE FUNCTION "core"."trim_space" ("input" text) RETURNS text LANGUAGE sql STRICT IMMUTABLE PARALLEL SAFE AS $$ SELECT pg_catalog.regexp_replace(input COLLATE pg_catalog.pg_unicode_fast, '^[[:space:]]+|[[:space:]]+$', '', 'g') $$;
-- Create "normalize_name" function
CREATE FUNCTION "core"."normalize_name" ("input" text) RETURNS text LANGUAGE sql STRICT IMMUTABLE PARALLEL SAFE AS $$ SELECT pg_catalog.normalize(pg_catalog.casefold(pg_catalog.normalize(core.trim_space(input), 'NFD') COLLATE pg_catalog.pg_unicode_fast), 'NFC') $$;
