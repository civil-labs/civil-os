# Intent: payments that don't depend on a processor

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-11 |
| **Status** | Draft, from the parking MVP brainstorm. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

Parking is the first civil-os domain where people pay: a parking session is valid only
once it's paid. Later domains will need payments too (permit fees, service fees).
civil-os has no record of a payment, and no way to learn that one succeeded.

Local governments use many payment processors, often chosen by contract and changed
every few years. civil-os can't be tied to one. It also shouldn't take card details:
that would put civil-os, and every deployment, inside PCI DSS scope.

What civil-os needs is to know, reliably, that a payment for a given amount succeeded
for a given thing. A parker's browser saying so isn't enough.

## Proposed outcome

1. **A payment record any domain can use.** A payment has:
   - a `public_id`;
   - what it pays for: a parking session first, later others;
   - the amount, in integer minor units, with an ISO 4217 currency;
   - the payer, a user ([`../users/intent.md`](../users/intent.md)), if there is one;
   - the processor's name and its reference for the charge;
   - a status: `pending`, `succeeded`, `failed` or `refunded`;
   - timestamps for each change.

   It never holds card or bank details.
2. **civil-os sets the amount.** The domain prices the thing being paid for (e.g. a
   session from its zone's rates) and creates a `pending` payment. A client never
   chooses what it owes.
3. **Only trusted callers confirm a payment.** The app's backend charges through its
   processor, then confirms the payment to civil-os with the processor's reference,
   calling as a machine client that only the policy allows. A user's own token can
   never mark a payment `succeeded`.
4. **A domain reacts to a payment.** When a payment succeeds, its domain record
   changes (a session becomes `active`) in the same transaction.
5. **Payments are auditable.** History shows every status change, with who made it and
   the processor's reference, so finance staff can reconcile against processor reports.

## Questions for the spec

- **Confirmation: server to server, or webhooks?** Proposed above: the app's backend
  confirms. The other option is processor adapters in civil-os that receive and verify
  each processor's webhooks. That's more complete, but civil-os would then hold
  processor secrets and need code per processor. Could adapters come later, behind
  the same confirm step?
- **How a payment refers to what it pays for.** A typed link per domain (a
  `parking_session_id` column, and more later), or a generic `(kind, public_id)` pair?
  The first gets foreign keys, and the second keeps payments independent of domains.
- **Retries.** A confirmation must be safe to repeat
  ([`../request-ids/intent.md`](../request-ids/intent.md)), and confirming the same
  processor reference twice must not succeed twice.
- **Payments that stay `pending`:** when do they expire, and does the domain record
  (an unpaid session) expire with them?
- **Refunds and partial refunds:** in scope now, or a status only, set by a trusted
  caller?
- **Amount checks.** The confirmation carries the amount charged. Is a mismatch
  rejected, or recorded and flagged?
- **Fees and splits:** convenience fees, or revenue split between funds. Is that the
  domain's job or the payment's?
- **Reporting:** what finance needs. Per-day totals by processor, by domain and by
  zone? An export, or an API?
- **Guest payments**, with no user: allowed, with the payer left empty?
- **Schema:** its own schema (`payments`), or shared with users? The owner generates
  the migration ([`atlas-migrations` skill](../../.claude/skills/atlas-migrations/SKILL.md)).

## Out of scope

- Taking card or bank details, or calling a processor's API from civil-os.
- Choosing a processor for any deployment.
- Accounting: ledgers, general-ledger exports, fund accounting.
- Parking itself: rates, sessions and zones belong to the parking spec.
