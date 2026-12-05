# Optional future capability: profile recommendations

**Status:** Deferred; not a core implementation requirement.

The review discussion identified two distinct recommendation experiences.
Keep them separate from private profile state and from each other.

## Person-to-person recommendations

- Profiles connect through invitation/acceptance.
- A connection exposes basic profile details and permits recommendation
  sending; it does not grant access to the sender's library or activity.
- A sender can send a work with an optional note.
- The recipient gets an inbox item/notification and may save, add, or dismiss
  it.
- Recommendation attribution is configurable; aggregate attribution is the
  default direction.

## Session-based discovery

- Participants opt in to relevant profile signals.
- Suggested tags act as soft preferences by default; the group may mark some
  as required.
- Candidate search uses the union of participating profiles' opted-in
  libraries and shows which profile has each work.
- Offer both high-overlap and compromise/discovery suggestions, with coverage
  information about how many opted-in participants may enjoy each.
- Members can vote/rank; a session host may finalize.
- A selection may enter a one-time chooser or ongoing group queue. Each
  participant separately chooses whether to add the work to their personal
  library.
- Group sessions keep per-participant positions; playback is not synchronized.

Detailed ranking, explanations, attribution controls, and session UI need a
separate product/technical specification if this capability is approved.
