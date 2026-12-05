# Profiles, server sync, and sharing

- **Status:** Draft for human review
- **Purpose:** Capture the multi-user, self-hosted direction without prematurely
  choosing a schema or network protocol.

## Profiles and contexts

A **profile** represents one person and their private library/state. A
**reading context** is one of that person's independent progress tracks, such
as solo reading, a family watch, or a reread. Contexts live inside a profile;
they are not separate people.

A Tsunagu instance should support multiple profiles. Each person can sign in
from their own devices. The target model should support both:

- A portable profile linked across instances.
- Server-specific profiles that can sync/copy selected data without being
  treated as one global identity.

When a local profile encounters an existing server profile, ask whether to
link/merge them or keep them separate. Preserve both copies and resolve
conflicts without overwriting.

## Local and dedicated servers

A dedicated self-hosted instance, such as one on a NAS, may coordinate profile
sync for several people. Moku clients may keep their embedded/local Tsunagu
instances, local data, and downloads while linking to an external server.

The intended peer behavior is:

- Either linked server can accept changes while disconnected.
- Independent changes reconcile automatically.
- If the same item was changed differently, preserve both values and ask the
  user which to keep.
- For a central server, sync the full profile by default with configurable
  scope.
- Authorize each client device once; sync automatically until that device is
  revoked.
- When revoking a profile/device link, ask what to do with stored copies.

Exact per-data merge behavior, identity representation, and synchronization
transport belong in a technical specification.

## Privacy and sharing

- Profile data is private by default.
- Sharing is explicit, can target named people or groups, and can be changed
  or revoked.
- Potentially shareable data includes ratings/favorites, library or wishlist
  membership, reviews/notes/tags, curated lists, progress, bookmarks, and
  downloads. Each profile opts in to the data it shares.
- A profile connection requires invitation/acceptance and exposes basic
  profile details. It allows sending a recommendation but does not itself
  expose library or activity data.
- Server administrators choose the app-level policy for access to private
  profile content. This is not a guarantee against a self-hosted operator
  inspecting unencrypted database or backup files.
- Each server may choose its account-registration policy; invite-only is the
  expected default for a private home server.

## Recommendations and shared sessions

Recommendations are not a core implementation requirement; see
[the optional recommendations note](../future/recommendations.md).

One ongoing product distinction is important:

- A person-to-person recommendation is a card with an optional note. The
  recipient can save, add, or dismiss it.
- A session-based chooser uses opted-in participants' libraries and suggested
  tags to find candidates for a one-time choice or ongoing group queue.
- Participants vote/rank and a host may finalize. A chosen title enters the
  shared queue; each person adds it to their personal library separately.
- A shared group read/watch session keeps a separate position for each
  participant and does not synchronize playback.

## Review questions

- Is it clear what is profile-owned, context-owned, device-local, and
  server-owned?
- Which data categories must be synchronized by default versus configurable?
- Should group sessions remain a core profile/tracking capability, or be
  deferred with recommendation features?
