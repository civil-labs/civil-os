# Intent: an instance tells client apps its version

| | |
|---|---|
| **Author / product owner** | Jackson |
| **Date** | 2026-12-29 |
| **Status** | Draft. Accepted when merged. |
| **Repo** | `github.com/civil-labs/civil-os` |

## Problem

A client app can't ask a civil-os instance which version it runs. Each app
is built against one version of the public API and needs some minimum
civil-os version, but it can only state that in its README.

When an instance is older or newer than the app expects, the app finds out
by going wrong, sometimes without an error:

- **A removed field reads as empty.** v0.11.0 replaced a neighborhood's list
  of definitions with a single one. Record Keeper 0.4.0, built for the list,
  tells its users that every neighborhood has no definitions.
- **A new field reads as empty** on an older instance, so the app can't tell
  "no value" from "this instance doesn't know about it".
- **A missing RPC fails** with `Unimplemented`, and the user sees an error
  that doesn't say an upgrade is needed.

It also makes support harder: someone looking at a problem in an app can't
see which civil-os release is behind it.

## Proposed outcome

1. **An app can read the instance's version** through the public API: the
   civil-os release, such as `0.11.1`.
2. **It can read it before anyone signs in,** as it reads the issuer URL
   today, so it can stop or warn at startup.
3. **The version is always right.** It comes from the build that's running,
   not from a setting that someone has to remember to change.
4. **A build that isn't a release says so,** such as one from `main` or a
   local stack, and an app can tell it from a release.
5. **The README says how an app should use it:** how to compare versions, and
   what to do when an instance is too old or doesn't report a version.

## Success criteria

- An app that isn't signed in can read the version from a running instance.
- An instance on a release image reports that release's version, with nothing
  set by the deployment.
- An image built from `main` between two releases doesn't pass for either.
- The compose stack reports a version too, and a test covers it.

## Affected users and systems

- **Client app developers** can check for a minimum version, and show the
  version on an About or error page.
- **Record Keeper** is the likely first user. What it does with the version is
  its own feature, in its own repo.
- **People running civil-os** can see what an instance runs.
- **The image build and release workflows** may have to change (see below).

## Constraints

- **Images are promoted, not rebuilt.** A release tag is added to the image
  already built from `main` for that commit
  ([`../archive/image-promotion/spec.md`](../archive/image-promotion/spec.md)).
  So when an image is built, its release tag doesn't exist yet, and nothing in
  the binary holds a version today.
- **Instances that already run don't report one.** An app must treat a missing
  version as "older than this feature".
- **It's public.** Anyone who can reach the gateway could read the version,
  signed in or not. That helps someone look for known problems in a release,
  though the code and release notes are already public.
- **It fits the platform intent.**
  [`../platform-architecture/intent.md`](../platform-architecture/intent.md)
  has `GetInstanceMetadata` list the enabled modules and their versions. This
  is a first step towards that, and shouldn't need undoing for it.

## Questions for the spec

- **Which version?** There are two: the civil-os release (`0.11.1`) and the
  public API (`0.9.1`). An app is built against the API version, but its
  README names the civil-os release. Report one, or both?
- **Where?** A field on `GetInstanceMetadataResponse` is the suggestion: apps
  already call it before sign-in. It should be a field of its own, not a key
  in `metadata`, which is the deployment's own file.
- **How does the binary learn its version?** The release commit carries the
  new version in `.release-please-manifest.json`, but so does every commit
  after it until the next release. Adding the commit to the version would tell
  them apart. Is that enough, or should the build do more?
- **What about the services behind the gateway?** The reader, writer and
  job-runner can briefly run different releases during an upgrade. Is the
  gateway's version enough?
- **Should an instance also say which apps it supports,** or is it only for
  the app to decide?

## Out of scope

- **Refusing old or new clients.** An instance reports its version and enforces
  nothing.
- **Module lists and versions,** which belong to the platform intent.
- **What each app does with the version.**
- **Compatibility promises** between versions. The API is still before 1.0.
