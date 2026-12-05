# Library and source system redesign

- **Status:** Draft for product review
- **Scope:** Target behavior for a shared library model across
  comics/manga, novels, and anime
- **Not yet:** Database schema, API contract, migration plan, or
  implementation sequence

This package turns the exploratory design discussion into reviewable documents.
Decisions are written as product direction; unresolved details are listed
separately instead of being silently filled in.

## Read this package

1. [Review overview](review-package/overview.md) - problem, goals, vocabulary,
   and major behavior.
2. [Domain and identity](review-package/domain-and-identity.md) - works,
   editions, source listings, chapters, releases, and relationships.
3. [Metadata, tags, warnings, and ratings](review-package/metadata.md) -
   provenance, extraction, chosen values, and rating calculation.
4. [Reading and tracking](review-package/reading-and-tracking.md) - reading
   contexts, bookmarks, downloads, fallback, and tracker sync.
5. [Profiles and server sync](review-package/profiles-and-sync.md) - private
   profiles, local/central instances, sharing, and account behavior.
6. [Current codebase notes](review-package/current-codebase-notes.md) -
   preliminary Tsunagu and Moku facts to validate before technical design.
7. [Open decisions](review-package/open-decisions.md) - the remaining review
   topics and details that can be deferred.
8. [Optional recommendations](future/recommendations.md) - a separate,
   non-core capability.

The [route](route.md) describes how to move from this review draft to
implementation-facing specifications and, later, an implementation plan.

## Decision labels

- **Agreed direction** - explicitly chosen in the design discussion. It is
  suitable for review, but may still be changed by the project owner.
- **Working model** - a useful conceptual structure that still needs review.
- **Open** - a product behavior or edge case that has not been decided.
- **Deferred** - deliberately outside the core target for now.

The review package is not a request to implement every idea immediately.
Profiles and core synchronization are part of the target design; recommendation
features are optional and separable.
