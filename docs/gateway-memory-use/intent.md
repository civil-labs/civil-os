# Intent: reduce the gateway's memory use

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-01 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

The gateway is a thin proxy: it authenticates and authorizes a request, validates it,
forwards it to the mesh and maps the response. It holds no data. Yet it needs far more
memory than that suggests:

- **It's about 155 MiB after the smoke tests.** In the compose stack without limits, the
  gateway starts at about 12 MiB. After `mise run test:e2e` it's at about 155 MiB, almost
  all of it heap (anonymous memory, not page cache), and it doesn't come back down.
- **The growth comes in steps.** Sampling the container's memory during the suite on
  `main` shows jumps of about 36–50 MiB (12 → 66 → 102 → 151 MiB) as the suite reaches
  RPCs it hasn't called yet. That looks like a large one-time cost per message type or
  per service, not a per-request cost or a leak.
- **It doesn't fit a 128Mi container.** With the gateway held to 128Mi and 0.1 CPU, the
  suite OOM-kills it partway through. With `GOMEMLIMIT=100MiB` as well, it passes but
  peaks at 113.5 MiB, and at 128 MiB with OPA authorization (#128). It also runs 16–20 s
  instead of under 1 s, because the garbage collector keeps running near the limit.

**A lead, not yet verified:** `newHandler` creates a separate `validate.NewInterceptor()`
for each of the gateway's 10 public services. Each interceptor has its own protovalidate
validator, which compiles and caches CEL programs for every message type it sees. The
first call to each RPC would then build a set of compiled rules that no other service
shares. (The reader and the writer don't use protovalidate interceptors. Their memory
hasn't been measured.)

Deployments can give the gateway more memory, and should set a `GOMEMLIMIT` whatever
happens here. But a stateless proxy needing over 128 MiB means more memory per replica,
and more garbage-collection CPU under tight limits, for every deployment.

## Proposed outcome

1. We know what the gateway's memory is spent on, from a heap profile, not from
   guesses.
2. The gateway's peak memory under the smoke tests drops substantially, as far as the
   measurement shows is reasonable, without dropping request validation or any other
   behaviour.
3. A test or check guards the improvement, so a later change doesn't quietly bring the
   memory back.
4. `docs/architecture.md` says how much memory the gateway needs, and recommends a
   `GOMEMLIMIT` for deployments.

## Success criteria

- The spec reports a heap profile of the gateway after the smoke tests, on `main`, with
  the biggest consumers named.
- After the change, the gateway's peak memory under the smoke tests is well below
  today's, measured the same way (compose, a fresh stack, the cgroup's peak). The spec
  sets the target from the profile.
- With the gateway held to 128Mi and `GOMEMLIMIT` set below that, the smoke tests pass,
  with no OOM kill, in about the time they take without limits.
- Every RPC still rejects invalid requests with `invalid_argument`
  (`TestPublicRPCValidation` and the e2e tests pass unchanged).

## Non-goals

- Deployment settings (memory limits, `GOMEMLIMIT`, CPU) for any particular deployment.
  Those belong to whoever deploys civil-os.
- Reducing OPA's memory. Its compiled policy is part of what's measured, but changing
  how authorization works is out of scope.
- The reader, the writer and the tile server.

## Constraints

- **No change to the public API or its validation rules.** A request that's invalid
  today is still rejected, with the same code.
- **No loss of authorization or request-log behaviour** (`docs/archive/opa-authorization/spec.md`).

## Open questions (for the spec)

- Is the per-service validator the main cost? A heap profile after the smoke tests
  should say. If it is, does one shared validator (or interceptor) fix it?
- Should validators be built and warmed at startup, so memory is known when the
  gateway starts rather than growing with the first calls?
- What else is large? For example the instance-metadata blob drivers, the OIDC
  provider, or HTTP/2 buffers per connection.
- How do we measure in CI: a benchmark or test that reports heap after calling every
  RPC once, a memory-limited e2e run, or both? What threshold fails it?
- Should the gateway set a default `GOMEMLIMIT` from its cgroup limit when none is
  given, or leave that to deployments?
