# Intent: authenticate AI agents calling civil-os, on their own or for a person

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-02 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

AI agents are starting to work with parcel data: answering questions about a property,
checking a batch of records, preparing changes for a person to review. Some act for a
person who asked them to. Some run on their own, on a schedule or as part of a pipeline.
civil-os has no way to tell these callers apart.

The access-token spec
([`docs/archive/access-token-authentication/spec.md`](../archive/access-token-authentication/spec.md))
moves the gateway to OAuth 2.0 access tokens with civil-os's audience. That gives a
foundation, but it leaves agents with two poor options:

- **Use a person's token.** The agent gets everything that person can do, and the
  request log and the authorization policy see only the person. No one can tell what
  the agent did from what the person did, limit what the agent may do, or revoke the
  agent's access without signing the person out.
- **Act as a person of its own.** A shared "bot user" in the directory, with a password
  that lives in the agent's config. The person the agent works for is invisible, and the
  credential is long-lived and hard to scope.

OAuth already has the pieces for this:

- **Delegation:** token exchange (RFC 8693) issues a token whose `sub` is the person and
  whose `act` claim names the agent acting for them. `act` can nest, for an agent that
  calls another agent. `may_act` says who is allowed to act for a subject.
- **Agents on their own:** the client-credentials grant (RFC 6749 §4.4) gives an agent its
  own identity, with no person behind it.
- **Limits:** scopes, audiences, short lifetimes, and proof of possession (DPoP,
  RFC 9449), so a stolen token can't be replayed.

civil-os uses none of these. Until this work, the access-token spec refuses any token
with an `act` claim, so delegated tokens can't be used at all.

## Proposed outcome

1. **Agents acting for a person** can call civil-os with a delegated token. The gateway
   understands `act`, including nested actors. The policy and the request log see both
   the person and each actor in the chain.
2. **Agents acting on their own** can call civil-os with a token for their own identity,
   and the policy can tell such a caller from a person.
3. **Policies can limit agents** separately from the people they act for: for example,
   "agents may read but never write", "this agent may only use the parcels API", or "a
   write by an agent needs a scope the person granted it".
4. **The request log answers "who did this?"** for every request: the person, the agent,
   and the chain between them, so every change made through an agent can be traced.
5. **It works with standard providers.** Deployments get agents' tokens from any issuer
   that supports token exchange or client credentials with civil-os's audience. civil-os
   doesn't issue tokens itself.
6. **Agents can find out how to authenticate.** For example, protected-resource metadata
   (RFC 9728) tells an agent which issuer to use and which scopes exist, and a 401 says
   where to look.

## Success criteria

- A token with `sub` set to a person and `act.sub` set to an agent is accepted. The policy
  sees the person as the subject and the agent as the actor, and the default policy
  treats it the same as the person's own token unless a deployment's rules say otherwise.
- A nested `act` chain reaches the policy and the log in order. A chain longer than a
  configured limit is refused.
- A client-credentials token is accepted. The policy can tell it's an agent with no
  person behind it.
- An example policy in the docs limits agents to reads, with tests, and the e2e suite
  shows a delegated write being denied by it.
- Each request log line records the actor chain next to `user.id`.
- The local stack can issue a delegated token and an agent's own token, and
  `mise run token` (or a sibling task) prints each.
- `docs/architecture.md` describes the policy input for agents, and the README shows how
  an agent gets a token.

## Affected users and systems

- **People** who use AI agents with civil-os: their agents get only what they and the
  deployment allow, and their actions stay separate from the agents'.
- **Deployments' policy authors:** new input fields for actors and agent identities.
- **Auditors and data stewards:** the request log separates people from agents.
- **The gateway:** token verification, the policy input and the request log.
- **The local stack's issuer:** Dex's docs describe token exchange only for tokens from
  upstream identity providers, and say nothing about issuing `act` claims. That needs
  checking against Dex itself. The local stack may need a different issuer, or a small
  test issuer, to exercise these flows.

## Constraints

- **Builds on the access-token spec:** the audience check, `input.caller.claims`, and the
  refusal of `act` until this work defines it.
- **Fails closed.** A token whose delegation the gateway can't interpret (an unknown
  shape of `act`, a chain over the limit) is refused, not treated as the person.
- **No breaking change to existing policies:** a policy written for the access-token
  spec keeps working, and a person's own token looks the same to it.
- **No token issuance in civil-os.** Getting tokens is the issuer's job.
- **Public repo:** examples use synthetic people, agents and clients only.

## Questions for the spec

- **Policy input shape.** `input.caller.actors` as a list from outermost to innermost,
  or a nested `input.caller.act` that mirrors the claim? How is an agent's own token shown:
  `input.caller.kind` (`person` or `agent`), or something the policy derives from claims?
- **Which `act` fields count.** `act.sub` and `act.iss` at least. Does the gateway check
  `act.iss` against trusted issuers? What about `client_id` inside `act`?
- **`may_act`.** Does the gateway check it itself, or leave that to the issuer that did
  the exchange?
- **Telling agents from people.** A client-credentials token often has `sub` equal to the
  client ID and no email. Is there a dependable signal across providers, or does each
  deployment configure one (a claim, a client list, an issuer)?
- **Chain depth limit.** What default, and is it configurable?
- **Scopes for agents.** Should civil-os define standard scopes (for example
  `civil-os:read` and `civil-os:write`) so deployments and agents share a vocabulary, or
  leave scopes entirely to policies?
- **Proof of possession.** Is DPoP in scope now, or a follow-up? Agents are more likely
  than browsers to keep tokens somewhere they can leak.
- **Discovery.** Protected-resource metadata (RFC 9728) and a `WWW-Authenticate` header
  on 401s. What exactly does the gateway publish, and where?
- **Local issuer.** Replace Dex in the compose stack, add a second issuer only for agent
  tests, or mint test tokens in the e2e suite? This affects how much of the flow e2e
  covers.
- **Rate limits.** Agents can call far faster than people. Is per-agent rate limiting
  part of this, or of authorization v2's abuse controls?
- **Model Context Protocol.** Many agents reach APIs through MCP servers, whose
  authorization spec builds on OAuth. Should civil-os's docs show how an MCP server for
  civil-os gets and passes delegated tokens?

## Out of scope

- An MCP server, or any agent, in this repo.
- Issuing tokens, or running a token-exchange service, in civil-os.
- Record-level rules and field hiding (authorization v2).
- Authentication between the gateway and its backends.
- Choosing or configuring a deployment's identity provider.
