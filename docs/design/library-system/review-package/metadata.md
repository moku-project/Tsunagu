# Metadata, tags, warnings, and ratings

- **Status:** Draft for human review
- **Purpose:** Define how source claims, user choices, extracted values, and
  displayed metadata relate.

## Metadata claims and chosen values

For a field with competing values, retain the claims and their origins while
presenting one chosen value in the normal library view. Users may override a
chosen value. Store a fact at its narrowest relevant scope: work, edition,
source listing, release, or chapter.

The implementation must distinguish:

- The raw value reported by a provider/source.
- A normalized/canonical value, when one exists.
- The value selected for display.
- User edits and the provenance/history behind each choice.

Do not treat one source's missing field as an explicit negative assertion.

## Initial field ownership

| Scope | Initial direction |
|---|---|
| Work | Display title; chosen work summary; story creators; work-level publication status/dates when meaningful. |
| Edition | Language/format and edition-specific publication status/dates; translators; edition-specific publisher/venue claims where appropriate. |
| Source listing | Source title, source description, source URLs, provider IDs, source-specific metadata and claims. |
| Release/chapter | Scanlator/release identity, source chapter labels, chapter-specific claims, and reader content. |
| Any appropriate scope | Publisher/imprint, original venue/platform, volume/chapter counts, and other provider-reported publication claims, retaining provenance. |

The contributor-role catalog should have common built-in roles and support
user-defined roles. Official age/audience ratings are separate sourced
metadata, not genres or content warnings.

## Titles, descriptions, links, and extraction

- Keep the work's display title separate from each source listing's title.
- Make source titles and provider-supplied alternate titles searchable
  automatically, retaining language, type, and provenance.
- Review alternate titles inferred from free text before making them searchable.
- Keep each original source description. A work has one chosen summary, which
  may be selected from a source or written by the user.
- If the upstream description changes, update the chosen summary
  automatically only if it has not been user-edited; otherwise ask.
- Extracted values may fill empty fields only at high confidence. Review
  medium/low-confidence results; never silently overwrite a chosen value.
- When source text changes, retain the old extracted claim as stale/history and
  review the new claim before changing a chosen work value.
- Treat URLs found in descriptions as unclassified suggestions. After
  acceptance, keep a link on its source listing by default; allow promotion to
  work-level.

The exact confidence thresholds, stale-claim presentation, and extraction
history UI remain open.

## Tags

The tag system is a maintained internal vocabulary with source-tag mappings.
Keep these concepts distinct:

- Canonical tag identity and its preferred display label.
- Translations and synonyms, which are searchable aliases.
- Broader, narrower, and merely related concepts.
- A source tag's mapping confidence.
- Whether a tag applies to a particular work and how relevant it is.
- A source's per-work tag rank/weight.
- The global display priority of the canonical tag.

High-confidence exact/synonym mappings may be applied automatically; uncertain
mappings should be reviewable. Reusable source-tag mapping corrections are
separate from work-specific include/exclude corrections. Preserve source tag
assertions and classifications.

Tag descriptions may be user-defined or fetched. Retain the origin and
alternatives when selecting a preferred definition. Global tag display
priority controls prominence/order and is not the same as source rank or
per-work relevance.

## Warnings

Warnings use a catalog separate from ordinary tags. A warning may be signaled
by an ordinary source tag, a typed warning field, or other provider metadata.
Map the source signal to a canonical warning only after user approval; an
approved source-signal-to-warning mapping may be reused until revised or
revoked.

Preserve each source claim and distinguish:

- A warning was reported.
- The source explicitly reported no warnings.
- The source did not report warning information.

Show a warning when a credible source reports it; one source's explicit "none"
does not erase another source's warning. The shared severity labels are
**Low**, **Moderate**, **High**, **Extreme**, and **Not specified**. Preserve
source scope when available; default to work-level if unspecified, with
edition/chapter scope where known.

The criteria for a "credible" source signal and the warning-mapping review
experience remain open.

## Rating views and combined community score

Keep distinct rating views for:

- Each tracker's community score.
- The user's personal score on each tracker.
- A unified view of the user's tracker scores.
- A local/personal score.
- Source-extracted ratings, kept with their scale and provenance.
- Official age/audience ratings, which are not review scores.

The optional combined community rating is configured per content type. Preserve
the original values and scales. Users can override the native-scale mapping
per tracker; the default is linear from that tracker's minimum/maximum to
0-100.

For tracker `i`, let:

- `x_i` be its normalized score.
- `w_i` be its user-configured weight.
- `n_i` be its vote count, if available.
- `K` be the confidence reference count, default 100 and configurable per
  content type.

Then:

```text
confidence_i = n_i / (n_i + K)     if vote count is available
confidence_i = 1                   if vote count is missing
effective_weight_i = w_i * confidence_i

combined_score =
  sum(effective_weight_i * x_i) / sum(effective_weight_i)
```

Calculate the combined score over trackers that have a score. Ignore missing
scores and renormalize using the remaining effective weights. Show coverage as
the share of enabled tracker weight represented by available scores, plus an
aggregate confidence indicator. The exact presentation/calculation of that
aggregate indicator remains open.

If no positive enabled weight contributes, the combined score and coverage
are unavailable; the exact empty-state presentation remains open.

## Review questions

- Is the initial scope table complete enough for the product review?
- What should count as a credible warning signal?
- How should stale claims, confidence, and user corrections appear in the UI?
- Which common contributor roles should be built in initially?
