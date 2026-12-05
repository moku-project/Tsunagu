# Reading, tracking, bookmarks, and downloads

- **Status:** Draft for human review
- **Purpose:** Describe reader state across editions, releases, profiles, and
  external trackers.

## Reading contexts and progress

A profile can create named reading contexts, such as a solo read, a family
watch, or a reread. A context is not another user profile. Each context has its
own current place and completion/history; timed reading/watch activity may
also be recorded.

- Reading completion is shared across source/release alternatives for the same
  story chapter within an edition and context.
- Progress remains separate across editions by default.
- A user may explicitly transfer progress between matched editions. Ask at
  transfer time which progress-related pieces to move.
- Downloads remain tied to the source/release that produced them, even if a
  copy can later be offered to another profile/device.

## Bookmarks

- Keep the independent chapter-level bookmark toggle.
- Support multiple positional bookmarks per chapter, optionally with notes.
- A chapter counts as bookmarked when it has positional bookmarks.
- Bookmarks belong to the profile and release, are visible across that
  profile's reading contexts, and are not shared across alternate releases by
  default.
- Use the best stable anchor the reader supports: for example page/panel,
  text location, or timestamp. Do not promise portability across different
  releases.
- Tie a bookmark to its exact release revision. If that release is revised,
  retain the old bookmark and offer to move/recreate it on the new revision.
- Sync positional bookmarks and notes as profile data.

## Source selection and availability

Keep the preferred source, active fallback, chapter-specific missing-source
exceptions, and source health as distinct concepts.

- If one chapter is missing from the preferred source, use an alternate for
  that chapter, then try the preferred source again at the next chapter.
- If a source is down, remain on the alternate when possible.
- Ask before switching to a different release; do not interrupt reading.
- When the preferred source recovers, notify and ask the next time the work is
  opened.
- Track source health globally, but choose fallback independently per work.
- Use known source state and repeated source-wide failures to infer outages;
  surface ambiguous failures to the user.
- Retain the work, last-known details, and local content if source listings are
  removed.

The chapter list has one row per story chapter with selectable release/source
alternatives. A source's chapter label is not canonical identity.

## External tracker synchronization

The app's own tracking model is authoritative and supports multiple contexts.
Each external tracker is mapped to one selected app context.

- Default to a verified tracker ID plus user confirmation before linking.
- Offer manual linking and optional high-confidence auto-linking.
- Sync the selected context's progress/completion and personal rating when the
  tracker supports them.
- Keep bookmarks, notes, and timed activity logs app-only.
- If app and tracker values conflict, preserve both. Do not silently overwrite
  either value; put the conflict in a dedicated sync inbox for later review.

The exact tracker-specific field support and conflict-resolution interaction
remain for the implementation spec.

## Device-local downloads and sharing

Downloads are device-local by default. Other profiles using the same device
may use a local download when the matching work is in their library.

Cross-device serving is separate and opt-in:

- Enable serving per device/profile, with per-work exclusions.
- Only serve to explicitly authorized people or groups.
- A matching work is sufficient to offer local content; the recipient chooses
  which copy to use.
- Prefer direct device-to-device transfer when reachable. A central cache or
  server relay is optional and configurable.

Transport, authorization protocol, and cache invalidation are not specified
here.
