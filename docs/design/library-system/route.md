# Route from idea to implementation specification

**Status:** Proposed route; this is not an implementation schedule.

## Current position

The design has moved beyond open-ended brainstorming. The central concepts and
many user-facing rules are recorded in the review package, including source
and chapter identity, metadata provenance, reading contexts, ratings, profiles,
and peer-server sync.

The next step should be human review, not code. Several product details remain
open, but they do not prevent a reviewer from evaluating the overall model.

## Recommended stages

### 1. Review the product-design package

Use the overview and focused documents in `review-package/` to verify that the
proposed behavior matches the intended product.

The reviewer should focus first on:

- Work, edition, source listing, chapter, and release boundaries.
- Which choices are fixed user preferences versus provisional model details.
- Whether profiles and peer-server synchronization belong in the core target.
- Whether the stated privacy and conflict rules are acceptable.
- Whether open questions are correctly marked as open rather than answered by
  implication.

Record each change as **accepted**, **changed**, or **still open**. Do not add
database tables, API fields, or implementation sequencing in this stage.

### 2. Close only product-level blockers

Discuss remaining product questions that affect identity, data ownership,
conflict behavior, or user expectations. Examples are listed in
[open-decisions.md](review-package/open-decisions.md).

Do not block review on exact UI layout, transport protocols, or unimportant
edge cases. Those belong in later specifications or can be explicitly
deferred.

### 3. Run a codebase-fit pass

After the product direction is reviewed, verify the current implementation in
both repositories. The preliminary
[codebase notes](review-package/current-codebase-notes.md) are starting points,
not an implementation design.

For each target capability, record:

- What Tsunagu currently stores or exposes.
- What Moku currently displays or keeps locally.
- What can be reused, what conflicts with the target model, and what is
  unknown.
- Compatibility requirements for existing libraries, backups, sync peers,
  downloads, and source extensions.

Re-check the live schema, queries, GraphQL operations, sync behavior, and Moku
client state before treating any old observation as current.

### 4. Write implementation-facing specifications

Turn the reviewed behavior into focused technical specifications. Each
specification should define:

- Domain invariants and entity ownership.
- User-visible flows, failure cases, and conflict resolution.
- Persistence and API contracts, including migration/backward-compatibility
  requirements.
- Sync semantics and which data is local, profile-owned, server-owned, or
  source-owned.
- Acceptance scenarios that can be tested.
- Explicit non-goals and dependencies on other specifications.

Keep the optional recommendation capability separate from the core
library/profile specifications.

### 5. Approve an implementation plan

Only after the technical specifications are reviewed should the project create
an implementation sequence with independently reviewable changes and commits.
That plan is intentionally not part of this package.

## Handoff gates

| Gate | Ready when |
|---|---|
| Human design review | The reviewer agrees with the core concepts, scope, and user-facing policies, or has recorded requested changes. |
| Product decisions | Identity, data ownership, privacy, and conflict behavior are either decided or clearly deferred. |
| Codebase fit | Current Tsunagu and Moku behavior, compatibility constraints, and affected interfaces have been revalidated. |
| AI implementation handoff | Technical specs include concrete data/API requirements, migration and sync behavior, non-goals, and testable acceptance criteria. |
| Implementation planning | The owner approves the spec set and asks for a staged implementation plan. |

## Suggested review order

1. Review [overview.md](review-package/overview.md) and
   [open-decisions.md](review-package/open-decisions.md).
2. Review [domain-and-identity.md](review-package/domain-and-identity.md) and
   [metadata.md](review-package/metadata.md).
3. Review [reading-and-tracking.md](review-package/reading-and-tracking.md)
   and [profiles-and-sync.md](review-package/profiles-and-sync.md).
4. Revisit the optional recommendations note only if the core model is
   accepted.
