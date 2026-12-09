# Intent: harden the history trigger functions

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-08 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |
| **Found in** | [`../archive/improvement-attribute-history/spec.md`](../archive/improvement-attribute-history/spec.md) (#180), Out of scope |

## Problem

**The 33 history trigger functions run as their owner and use the
caller's `search_path`.** Every `record_<table>_history()` in `core` and
`geo` is `SECURITY DEFINER`, so that callers can write history rows
without holding `INSERT` on the history tables. None sets its own
`search_path`. They are the only `SECURITY DEFINER` functions in the
schema.

Their table names are schema-qualified, but the rest isn't: they call
`now()` and `tstzrange()` and compare with `=`, all unqualified. Postgres
resolves those through the caller's `search_path`. `pg_catalog` is
searched first only when the path doesn't name it. A caller who names it
after a schema of their own gets their own `now()`, run with the function
owner's privileges.

**Confirmed on 2026-12-08**, on a throwaway compose database with the
migrations applied. A role with `UPDATE` on one history-tracked table and
a schema of its own updated a row. The function it put ahead of
`pg_catalog` ran inside the trigger as the function owner (in compose, the
`postgres` superuser). Setting the function's `search_path` stopped it,
and the trigger still recorded history.

**Who can do this.** It takes a database role that can update or delete
a row of a history-tracked table and can create a function in some
schema. The API never lets a caller run SQL, so it takes database
credentials: in practice a loader, an operator or the writer's role.
Whether any of them can create functions depends on each deployment's
grants. Since Postgres 15, `public` doesn't give `CREATE` to every role.

**What it reaches.** Anything the function owner can do. That's the role
that ran the migrations, which is often the database owner and sometimes
a superuser.

**It has happened before.** The initial migration's
`record_system_settings_history` inserted into an unqualified
`system_settings_history`, which a later commit fixed. Nothing stops the
next function, or the next edit, from doing the same.

## Ideas

1. **Pin each function's `search_path`**, with
   `SET search_path = pg_catalog, pg_temp` on all 33. This is the
   [Postgres documentation's advice](https://www.postgresql.org/docs/current/sql-createfunction.html#SQL-CREATEFUNCTION-SECURITY)
   for `SECURITY DEFINER` functions. It covers functions, operators and
   types at once, and the confirmation above shows it works. `pg_temp`
   goes last so a temporary table can't stand in for a history table.
   The open question is whether Atlas's HCL can express it.
2. **Or qualify everything in the bodies:** `pg_catalog.now()`,
   `pg_catalog.tstzrange()`, `OPERATOR(pg_catalog.=)`. That's the
   convention `core.search_normalize` follows, and Atlas needs no new
   feature for it. But it's noisy, easy to get wrong in one place, and
   doesn't protect the next function anyone writes. A fallback if idea 1
   can't be expressed.
3. **Give the functions an owner with only the privileges they need.** A
   `NOLOGIN` role that holds `INSERT` on the history tables and nothing
   else would own all 33 (`ALTER FUNCTION … OWNER TO`). A mistake in a
   function would then reach only the history tables, not the migration
   role's privileges. Roles are cluster-wide and deployments create their
   own, so it's open whether the migrations create this role or each
   deployment does.
4. **A guard test.** A migration integration test, like
   `TestSystemUpdatedAtTriggers`, that fails when:
   - a `SECURITY DEFINER` function has no `search_path` in its
     `proconfig`;
   - a `SECURITY DEFINER` function appears that isn't a history trigger
     function, so a new one is a deliberate choice;
   - optionally, a test role with its own schema can redirect a function,
     as the confirmation did. This is the behavioural version, which
     would also catch idea 2 being done incompletely.
5. **A known mistake in `CLAUDE.md`**: a new `SECURITY DEFINER` function
   must pin its `search_path`.
6. **Advice for deployments, in the release notes.** A query operators
   can run to list roles that can both write history-tracked tables and
   create objects in some schema. Changing deployments' grants is out of
   this repo's reach.

**Not proposed: dropping `SECURITY DEFINER`.** Granting callers `INSERT`
on the history tables would let them write history rows that never
happened, which the definer design exists to prevent.

## Constraints

- **The owner generates the migrations.** The agent changes
  `schema.pg.hcl` only, and never runs Atlas.
- **Behaviour doesn't change.** Every history trigger must still record
  the same rows. The history trigger test from #180, if merged first,
  checks that.
- **Synthetic data only.** The guard test uses its own test role and
  schema.
- **Mid-flight work.** #180 changes one of these functions' history
  tables. Whichever lands second rebases.

## Success criteria

- No history trigger function can be redirected by the caller's
  `search_path`. A test proves it with a role that tries.
- A new `SECURITY DEFINER` function without a pinned `search_path` fails
  the tests.
- Every history trigger records the same rows as before.
- The release notes say what changed and what operators should check.

## Open questions (carry into spec)

- **Can Atlas's HCL set a function's `search_path`?** If not, is idea 2
  acceptable, or does the owner add the setting by hand to a generated
  migration?
- **Idea 3: who creates the owner role**, the migrations or each
  deployment? And does the migration role have the privilege to hand the
  functions over?
- **Release type.** `fix:` seems right: nothing the API does changes.
- **Disclosure.** This repo is public. How much of the confirmation
  belongs in the docs, and does the fix need to ship before the details
  are written down?
