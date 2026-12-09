# Spec: harden the history trigger functions

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-08 |
| **Status** | Draft. Accepted when merged. The intent, this spec, the plan and the fix merge together in one PR (owner, 2026-12-08). |
| **Intent** | [`intent.md`](intent.md) |

This spec closes the hole in the intent. Each history trigger function's
body schema-qualifies every function, type and operator it uses, which on
its own stops a caller from redirecting it. Each function also pins its
own `search_path`, as a second layer, if Atlas's HCL can state it. The order of the work
goes in `plan.md`.

## Background

- **The functions.** 33 functions, `core.record_<table>_history()`, all in
  the `core` schema, including the two that write to `geo` tables. They
  are the only `SECURITY DEFINER` functions in the schema. None has a
  `search_path` of its own (`pg_proc.proconfig` is empty).
- **They share one template**, checked on 2026-12-08. Each body:
  - declares `current_transaction_time timestamptz := now();`
  - compares `TG_OP` with `=` four times
    (`TG_OP = 'UPDATE' OR TG_OP = 'DELETE'`, then `TG_OP = 'UPDATE'` and
    `TG_OP = 'DELETE'`);
  - inserts into a schema-qualified history table, with
    `tstzrange(OLD.system_updated_at, current_transaction_time, '[)')`;
  - sets `NEW.system_updated_at = current_transaction_time` on update.
    That `=` is a PL/pgSQL assignment, not an operator.

  Everything else is `OLD.` and `NEW.` column references, literals and
  PL/pgSQL keywords. So the names that resolve through `search_path` are
  `now`, `tstzrange`, the type `timestamptz` and the operator `=`.
- **The hole, confirmed on 2026-12-08.** Without a `search_path` of its
  own, a `SECURITY DEFINER` function uses the caller's. A caller whose
  path puts their own schema ahead of `pg_catalog` gets their own `now()`
  (or `tstzrange()`, or `=`) run as the function's owner. See the
  intent's Problem.
- **The fix is confirmed too.** `ALTER FUNCTION … SET search_path =
  pg_catalog, pg_temp` on the probed function stopped the redirect, and
  the trigger still recorded history.
- **`CREATE OR REPLACE FUNCTION` drops the pin.** Postgres sets every
  property the command doesn't state, so a replacement without a `SET`
  clause resets `proconfig` to empty. Confirmed on `postgis/postgis:18-3.6`
  on 2026-12-08. Atlas changes a function body with `CREATE OR REPLACE`
  (for example, migration `20261124181222`).
- **Atlas's HCL may not be able to express the pin.** Atlas's documented
  function attributes (`schema`, `lang`, `arg`, `return`, `as`,
  `volatility`, `leakproof`, `strict`, `security`, and `parallel`, which
  this schema uses) include none for configuration parameters. The docs
  don't settle it, and Atlas Pro's source isn't public. The fix finds out
  (see [The pin in the HCL](#the-pin-in-the-hcl)).
- **Existing conventions.** `core.search_normalize`, `trim_space` and
  `normalize_name` qualify every function they call with `pg_catalog.`
  rather than setting `search_path`. `TestSystemUpdatedAtTriggers` is a
  catalog-driven guard test of the same kind as the one below.

## Decisions

| Question | Decision |
|---|---|
| The fix | **Qualify each body, and pin `search_path` if the HCL can state it** (owner, 2026-12-08). If it can't, qualification is the whole fix: no `ALTER FUNCTION` statements are added to migrations by hand. |
| The pinned path | **`pg_catalog, pg_temp`**, with `pg_temp` last as the Postgres docs advise, so a temporary table can't stand in for anything. The functions need nothing else: every table they name is already qualified. |
| What gets qualified | **Every function, type and operator** the bodies resolve by name: `pg_catalog.now()`, `pg_catalog.tstzrange(…)`, `pg_catalog.timestamptz`, and `TG_OP OPERATOR(pg_catalog.=) 'UPDATE'`. Qualifying the operator is ugly, but qualification may be the only layer, and an unqualified `=` would leave it open. |
| Control flow | **Unchanged.** The four `TG_OP` comparisons stay, qualified. Simplifying them is a behaviour review this fix doesn't need. |
| Function owner | **Unchanged.** A least-privilege owner role (intent, idea 3) is left for a later intent: roles are cluster-wide and belong to deployments. |
| Other `SECURITY DEFINER` functions | **None allowed.** The guard test fails on any `SECURITY DEFINER` function in the database's own schemas that isn't one of the history functions, and, if the pin is in place, on any that lacks it. A new one has to be added to the test on purpose. |
| Release | **`fix:`**, a patch release. The API doesn't change. |
| Disclosure | **The docs merge with the fix**, so the PR is the first public mention. The release notes describe the fix and what operators should check, and don't include the reproduction. Deployments should upgrade promptly after the release. |

## Schema change

All 33 functions in `database/schema/schema.pg.hcl` change the same way.
Here is `record_system_settings_history`, before:

```sql
DECLARE
  current_transaction_time timestamptz := now();
BEGIN
  IF (TG_OP = 'UPDATE' OR TG_OP = 'DELETE') THEN
    INSERT INTO core.system_settings_history (…) VALUES (
      …,
      tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
      OLD.trace_id
    );
  END IF;
  IF (TG_OP = 'UPDATE') THEN
    NEW.system_updated_at = current_transaction_time;
    RETURN NEW;
  ELSIF (TG_OP = 'DELETE') THEN
    RETURN OLD;
  END IF;
  RETURN NULL;
END;
```

and after:

```sql
DECLARE
  current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
BEGIN
  IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
    INSERT INTO core.system_settings_history (…) VALUES (
      …,
      pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
      OLD.trace_id
    );
  END IF;
  IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
    NEW.system_updated_at = current_transaction_time;
    RETURN NEW;
  ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
    RETURN OLD;
  END IF;
  RETURN NULL;
END;
```

The column lists, comments and everything else stay as they are. Each
function's header comment gains one line pointing at this spec.

### The pin in the HCL

The fix tries it (owner, 2026-12-08). The agent adds a configuration
attribute to one function in the HCL, guessing its name from Atlas's
conventions (for example `config` or `search_path`), and the owner runs
`mise run db:diff`.

- **If Atlas accepts it and the migration has a `SET search_path`
  clause,** all 33 functions state it. Each function is replaced with the
  clause, and a later body edit keeps the pin, because the HCL still
  states it.
- **If not,** the attribute is removed, and the fix is the qualified
  bodies alone. Nothing is added to the migration by hand: a pin that
  lives only in a migration would be dropped silently by the next
  `CREATE OR REPLACE`.

Either way, the migration's `CREATE OR REPLACE FUNCTION` statements keep
each function's owner and grants, and change no table.

## The guard test

`TestDefinerFunctions`, in `database/migrations_integration_test.go`, on
the fixture database. It has two parts:

1. **Catalog.** From `pg_proc`, every `SECURITY DEFINER` function outside
   `pg_catalog`, `information_schema` and extension-owned objects:
   - is named `record_<table>_history`, in `core`, and is the function of
     a trigger on `<table>` (in `core` or `geo`);
   - if the HCL states the pin, has `search_path=pg_catalog, pg_temp` in
     its `proconfig`.

   It fails, naming each function that doesn't comply, and fails if it
   finds no functions at all (a broken query). It reports the count: 33.
2. **Redirect probe.** Inside one transaction that is rolled back:
   - Create a role `probe` without superuser and a schema `probe` it
     owns. In that schema, as `probe`, create `now()`, `tstzrange(…)` with
     the three-argument signature, and `=(text, text)`, each of which
     records `current_user` in `probe.log` and then returns what the
     `pg_catalog` original would, calling it by its qualified name
     (`pg_catalog.texteq` for `=`) so the shadow doesn't call itself.
     Grant `probe` `UPDATE` and `SELECT` on every table with a history
     trigger.
   - As `probe`, with `search_path = probe, pg_catalog`, `UPDATE … SET
     trace_id = trace_id` one row of each table with a history trigger,
     inside a savepoint per table.
   - Run it as migrated. If the HCL states the pin, run it again after
     resetting every history function's `search_path` (`ALTER FUNCTION …
     RESET search_path`, as the test's superuser), so the qualified bodies
     are tested on their own too.
   - In every run, `probe.log` must hold no row recorded as any role but
     `probe`, and every update must add a history row. The shadow `=`
     also catches `probe`'s own text comparisons in the session, which is
     harmless: they run as `probe`. Only a row recorded as another role
     means a history function was redirected.

   Tables with no fixture rows get one from the test, as in the history
   trigger spec (#180): `core.system_settings` and
   `geo.improvement_geometry`. `core.improvement_attributes` can't be
   updated until #180's fix lands. The test lists it as a known exception
   with that reason, and whichever of the two PRs merges second removes
   the exception. Any other table it can't exercise fails the test.

On `main` before the fix, part 2 records the role that ran the migrations
in `probe.log`. If the pin is in place, part 1 also fails there on all 33
functions.

## `CLAUDE.md`

A new known mistake: a `SECURITY DEFINER` function must schema-qualify
every function, type and operator it uses, including `=`, as the history
functions do (and pin its `search_path`, if the HCL can state it). The
guard test enforces it.

## Release

`fix: stop callers redirecting the history trigger functions`. A patch
release. The release notes:

- say that the history trigger functions now schema-qualify every name
  they use (and pin their `search_path`, if it shipped), which stops a database role from substituting its
  own functions for theirs;
- ask operators to upgrade, and to check which roles can create objects in
  any schema, with this query:

  ```sql
  SELECT r.rolname, n.nspname
  FROM pg_roles r CROSS JOIN pg_namespace n
  WHERE n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
    AND NOT r.rolsuper
    AND has_schema_privilege(r.oid, n.oid, 'CREATE')
  ORDER BY 1, 2;
  ```

## Acceptance criteria

1. `TestDefinerFunctions` part 1 passes: 33 functions, all history
   functions, and all pinned if the HCL states the pin.
2. `TestDefinerFunctions` part 2 passes in every run on every table with a
   history trigger except the known exception. On `main` without the fix,
   it records the migration role.
3. Every history trigger records the same rows as before:
   `mise run test:integration` and the e2e smoke tests pass, including
   #180's history trigger test if it has merged.
4. The 2026-12-08 reproduction, rerun on a compose database with the fix,
   records nothing as the function owner.
5. The generated migration changes only the 33 functions, and
   `scripts/check-migrations-size.sh` passes.

## Out of scope

- A least-privilege owner role for the functions (intent, idea 3).
- Changing deployments' grants. The release notes give operators the
  query.
- Simplifying the functions' control flow.
- Functions that aren't `SECURITY DEFINER`. An invoker function can only
  do what its caller already can.
