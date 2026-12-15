# 4. Form labels: required fields carry no marker, optional fields say "optional"

Date: 2026-12-14
Status: Accepted
Supersedes, for labels only: the asterisk convention seen in the PHP screens.

## Context

The PHP app marks required fields with a red asterisk and leaves optional fields
unmarked. The Go port copied that per screen, and the result was inconsistent:
an inventory of 13 forms found 73 fields rendering their own label markup, 26
optional fields carrying no marker at all, 10 screens marking nothing, `*` only
on Accounts, and the literal `(optional)` only on the AI screen.

An asterisk marks absence of information badly. A person reading a form cannot
tell whether an unmarked field is optional or simply undocumented, and the
marker is invisible to a screen reader.

## Decision

1. Required fields carry no marker.
2. Optional fields are labelled `optional`, sentence case, in the same position
   next to the label, at the same size, everywhere.
3. One shared label component renders both cases. No form writes its own label
   markup or its own wording.
4. A test enforces the rule: it fails when a form marks a required field with an
   asterisk, when an optional field is marked with any other word, or when a
   form has optional fields and marks none.

This deliberately overrides the PHP convention. Parity with PHP is the goal for
behaviour, not for a marker the owner has decided against.

## Consequences

- Every form must be migrated to the shared component before the test can pass;
  the migration is mechanical and was done in one change.
- Touched forms now differ visually from their PHP counterparts by one small
  word. Screens that were pixel measured keep their layout, because the marker
  sits inside the existing label line.
- The check lives in the test suite, so a new form cannot reintroduce the
  asterisk without a failing build.
