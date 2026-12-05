# Domain model and identity rules

- **Status:** Draft for human review
- **Purpose:** Describe the boundaries between a work and its editions, sources,
  chapters, and releases.

## Working relationship

```text
Work
  └── Edition(s)
        └── Source listing(s)
              └── Source chapter entry/entries

Work story chapters <── correspondence when content is split, added,
                         or uncertain across editions
  └── Release(s)
        └── Source chapter entry/entries
```

This is a conceptual view. In particular, chapter correspondence across
editions does not imply shared reading progress.

## Concepts

### Work

The work is the library-level identity used for searching, collections,
relationships, and shared metadata. It remains meaningful if a source listing
is removed or all sources become unavailable.

Library membership is work-level by default. The user can focus on a
particular edition without creating duplicate library entries for every
source.

### Edition

An edition captures a meaningful language or publication realization of a
work. Translations and reprints normally remain under the same work, while
different publication formats may require a separate identity. Format/remake
cases are presented to the user rather than decided by a universal rule.

Publication status and dates can exist at both work and edition scope when
their lifecycles differ.

### Source listing

A source listing is a provider's record for an edition. It retains the
provider/extension identity, external ID, source title, URL, description, and
source-supplied metadata. The user must confirm before a listing is attached
to a work.

Source titles and provider-supplied alternate titles are searchable aliases.
Titles inferred from free-text descriptions are reviewed before becoming
aliases.

### Story chapter

A story chapter is the library's chapter-level reading unit and display row.
It has one editable library label, initially proposed using several sources'
numbers, titles, and order. The original source labels remain intact.

Across editions, share one story-chapter identity when the content clearly
matches. Use a separate correspondence link for a split, addition, or
uncertain/changed material. Correspondence can inform comparison or a
user-confirmed progress transfer; it does not transfer progress automatically.

### Release

A release is a version of a story chapter, often associated with a scanlator
or team. Multiple source entries may point to the same release. The scanlator
name alone is not proof of identity.

A corrected or replaced upload from the same source/release is a new revision
of that release. Keep revision history and let the user replace a downloaded
copy.

### Source chapter entry

A source chapter entry is one actual item the source lists and can open or
download. It has its own source ID, title/number, order, URL, and content.

Source chapter entries may map to multiple story chapters, and multiple source
entries may map to one story chapter. If one source entry covers several
chapters, allow user-defined internal boundaries when its content supports
them; otherwise it remains one bundled item.

## Identity and correction behavior

- Ask before attaching any source listing to a work.
- Group only high-confidence exact chapter duplicates automatically.
- Suggest uncertain chapter matches; do not treat a shared scanlator as
  sufficient evidence.
- Preserve original source records and user correction history.
- Make chapter/work merges and splits reversible.
- If new source evidence conflicts with a manual mapping, ask before changing
  it.
- Ask the user for every format/remake identity case. Translations/reprints
  remain one work by default; a different medium or materially changed
  sequence/content may be a separate related work.
- Reprints with added or reordered chapters can remain in the same
  work/edition family, with edition-specific chapter content. Ask if the story
  change makes identity unclear.

## Chapter ordering

Use a proposal based on multiple sources' numbering, titles, and source order,
not a permanent single-source authority. Apply the best-supported initial
order, flag uncertain placements, and let the user reorder. Decimal labels
such as `.1` or `.5` are source labels, not canonical chapter identity.

Specials and volume extras should have suggested placements based on available
evidence. The exact presentation of uncertain/unplaced items remains open.

## Related works and collections

- Use typed relationships between distinct works (for example, adaptation,
  sequel, or remake).
- Also support franchise/series collections that contain multiple works.
- A work may belong to multiple collections; a collection may have multiple
  named orders, including provider/relationship suggestions and custom order.
- Keep story/franchise collections distinct from personal folders or reading
  lists.

## Review questions

- Are the Work/Edition/Source listing boundaries understandable and useful?
- Does the shared-chapter-versus-correspondence rule handle translations,
  reprints, and reorganized chapters correctly?
- Should uncertain specials be shown near a suggested position or in a
  separate unplaced area?
