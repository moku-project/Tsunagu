# Review decisions and open questions

**Status:** For reviewer discussion

The package is ready for product review with the following items clearly
marked. These are not all blockers to reviewing the overall model.

## Core product details to settle or explicitly defer

### Metadata and attribution

- Final field inventory for each supported content type and the exact scope
  (work, edition, source listing, release, chapter).
- Contributor identity merging/correction and the initial built-in role list.
- How stale extracted claims and changed source descriptions appear to users.
- How official age/audience ratings from different systems are presented
  together, if at all.
- How to present the aggregate-confidence indicator and the no-positive-weight
  rating/coverage case.

### Tags and warnings

- The confidence thresholds and review flow for reusable source-tag mappings.
- How tag applicability/relevance for a work is represented separately from
  source-provided rank and global display priority.
- What counts as a credible warning signal.
- How warning mappings are reviewed and corrected in the UI.

### Chapters and editions

- How the system displays uncertain chapter matches and special-chapter
  placements.
- How source evidence contributes to confidence and when user review is
  required.
- How cross-edition chapter correspondence is shown when a chapter is split,
  added, or changed.

### Reading and tracking

- Which exact parts are available in a confirmed cross-edition progress
  transfer.
- Which tracker fields are supported by each tracker and how identity matching
  is resolved when a verified ID is unavailable.
- How a user compares and resolves the two preserved values in the tracker
  conflict inbox.

### Profiles, sync, and downloads

- Which profile data categories are included or excluded for each linked
  server/device.
- Exact per-entity merge behavior for peer-server changes.
- How download serving is authorized and how optional cache/relay behavior
  interacts with source fallback.
- Whether shared group sessions are part of the core profile/tracking
  capability or deferred with recommendation features.

## Technical decisions deliberately deferred

These belong after human review and codebase validation:

- Database schema, migration and rollback strategy.
- GraphQL/REST API shape and client-generated types.
- Sync protocol, authentication tokens, encryption, retries, and conflict
  persistence.
- Matching algorithms and their measurable confidence thresholds.
- Detailed UI layouts, localization, and notifications.
- Compatibility behavior for existing backups and older clients.
- Test strategy and implementation sequencing.

## Decisions already established

- Use a shared target work/library model for comics/manga, novels, and anime;
  implementation may be phased.
- Keep recommendations optional and separate from the core design.
- Preserve source claims and provenance; do not silently overwrite user
  choices.
- Use the agreed rating formula in [metadata.md](metadata.md).
- Preserve conflicting tracker values and queue them for user resolution.
- Use a separate warning catalog with explicit-none/unknown states and
  user-approved reusable mappings.
- Ask the user for source-listing attachment and every format/remake identity
  case.
- Keep progress context- and edition-aware; make cross-edition transfer
  explicit.
