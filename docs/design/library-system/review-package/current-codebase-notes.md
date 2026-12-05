# Preliminary codebase notes

**Status:** Background for review; revalidate before technical specification.

These are observations from prior exploration, not a proposed implementation.
The codebase-fit stage in [the route](../route.md) must verify them against
the current Tsunagu and Moku branches.

## Tsunagu

- The current `media` concept combines source-backed identity with library
  membership and series details. Source identity uses an extension and
  external ID.
- Chapters belong to one media row and are unique by `(media_id, external_id)`.
  Content/download state is attached to chapter IDs.
- A `scanlator` field exists, but sync has derived numbered labels for repeated
  chapter groups; this is not the same as a curated scanlator identity.
- Removing an extension preserves media rows; local/sourceless media also
  exists.
- Tags and genres have existing persistence, while some candidate metadata is
  not persisted as library data.
- Moku Sync currently pairs instances for local-network synchronization
  without user accounts. Extensions and downloads remain per device. The
  redesign's profile and remote-server goals therefore require a deliberate
  compatibility review.

Relevant starting points:

- `backend/internal/db/migrations/0001_init.sql`
- `backend/internal/db/queries/media.sql`
- `backend/internal/db/queries/chapters.sql`
- `backend/internal/sync/sync.go`
- `backend/internal/metadata/metadata.go`
- `backend/internal/api/graph/schema.graphqls`
- `backend/internal/db/migrations/0023_moku_sync.sql`
- `docs/development/cross-repo.md`

## Moku

- Series links are currently client-side links between manga IDs, not a
  source-independent work identity or typed relationship graph.
- The chapter list has preferred-scanlator/filter behavior but groups by
  chapter number rather than user-curated chapter identity across sources.
- Moku currently stores a reader position bookmark; Tsunagu separately has a
  chapter-level bookmark flag.
- Tsunagu's current README describes LAN peer sync, instance pairing, and
  per-device downloads. The target profile/server behavior is broader and must
  be checked against backups, existing pairing, and current clients.

These notes do not establish which existing structures should be reused,
migrated, deprecated, or retained for compatibility.
