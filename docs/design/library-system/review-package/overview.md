# Library and source system: review overview

- **Status:** Draft for human review
- **Decision level:** Product behavior and conceptual model; not a schema/API
  proposal

## Purpose

Tsunagu currently represents a source-backed media entry as the main library
object. The proposed direction separates the identity of a work from its
editions and the listings provided by individual sources. It also makes
chapter identity, metadata provenance, and user-controlled reading state more
explicit.

The goal is to make a library resilient to source changes and useful when a
work has multiple translations, formats, scanlations, or source listings.
Tsunagu should be able to retain a work even when its source listing disappears
and should not silently overwrite a user's corrections with later source data.

## Target scope

- One shared work/library model for comics and manga, novels, and anime.
- Content-specific metadata and reader anchors where the types differ.
- A work can have editions and multiple source listings.
- Chapters can have multiple releases and source entries, including
  duplicates, revisions, and inconsistent numbering.
- Metadata and extracted values retain source/provenance information.
- Profiles, multiple reading contexts, and synchronization across local and
  self-hosted server instances are core capabilities in the target design.
- Cross-profile recommendation features are optional and have a separate
  future note.

Implementation may be phased by content type or capability. This package does
not decide that sequence.

## Conceptual vocabulary

| Term | Meaning in this design |
|---|---|
| **Work** | The library's identity for a story or media work, independent of a particular source listing. |
| **Edition** | A language, publication, or format realization of a work. |
| **Source listing** | A provider's listing for an edition, with source-specific identity and metadata. |
| **Story chapter** | A chapter-level unit in the library's reading sequence. Clearly matching chapters may share identity across editions; splits, additions, and uncertain changes use correspondence links. |
| **Release** | A version/scanlation of a story chapter, including the relevant scanlator or team. |
| **Source chapter entry** | One concrete item that a source lists and can open or download. It keeps its source ID, label, order, and content. |
| **Profile** | One person's account and private library/state on a server. |
| **Reading context** | A named progress track inside a profile, such as a solo read, family watch, or reread. It is not another person profile. |

These are product terms, not final database entity names.

## Core design principles

1. **Keep source identity separate from work identity.** Source IDs identify
   listings within a source; they do not define the work.
2. **Preserve claims and provenance.** Keep original source values and user
   mappings even when the library presents one chosen value.
3. **Make uncertain identity visible.** Ask before attaching a source listing
   to a work. Automatically group only high-confidence exact chapter
   duplicates; suggest uncertain matches.
4. **Do not silently erase user decisions.** Keep merges/splits reversible and
   ask before changing a manual mapping when new evidence conflicts.
5. **Keep reading state intentional.** Progress belongs to a reading context
   and edition; bookmarks are profile/release scoped. Cross-edition transfers
   require confirmation.
6. **Keep personal data private by default.** Profile links and sharing are
   explicit; access to a recommendation does not imply access to someone's
   library or history.

## Main user scenarios

### Add another source for a work

The user finds a source listing and chooses whether it belongs to an existing
work or represents a different work. The user confirms the attachment. The
listing remains attached to an edition, and its source-specific title and
metadata are retained.

### Correct duplicate or inconsistent chapters

The library proposes a chapter label and order using several sources'
numbering, titles, and ordering. The user can correct mappings and ordering.
High-confidence exact duplicates may be grouped; uncertain matches remain
reviewable. Original source entries and their labels are preserved.

### Continue reading when a source changes

The library keeps the work and last-known details when a source removes a
listing. A missing chapter and a source-wide outage are treated differently.
Fallback is per work; the user is asked before switching to a different
release. A cached exact source entry can be used without turning it into a
different source choice.

### Keep several ways of reading a work

A profile can have independent named reading contexts, each with its own
position and completion/history. A tracker syncs with one selected context.
Rereads or family viewing do not reset another context.

### Review extracted metadata

High-confidence extracted values can fill empty fields. Medium- and
low-confidence results need review. A chosen value is not silently replaced.
Original descriptions and extracted claims remain available with provenance.

### Use a shared self-hosted server

Several people can have private profiles on an instance. A local Moku/Tsunagu
instance can link to another server, work offline, and reconcile later. Sharing
is explicit and revocable; the server operator's app-level privileges are
configurable.

## Deliberately not specified here

- Database tables, GraphQL fields, APIs, and migration order.
- Exact source-matching or chapter-confidence algorithms.
- Network protocols, encryption, or deployment topology for peer sync and
  download serving.
- Detailed UI layouts.
- The recommendation algorithm and ranking rules.
- Implementation milestones or commit sequence.

These belong in the codebase-fit pass, implementation-facing specifications,
or the optional future recommendations document.
