# UI

The React surface of the port: what a reader sees, and what we are allowed to change without losing the
comparison against the PHP server.

## Language

**Parity scope**:
The set of routes whose screenshots are compared against the PHP server, currently the inbox and the
thread view. Outside it, the UI may be redesigned freely.
_Avoid_: "the UI" (too broad), pixel parity (that is the measurement, not the scope)

**Surface**:
One screen or overlay a reader interacts with: inbox, thread, compose, menu, dialog, toast.
_Avoid_: page, view, screen (those are routes, not surfaces)

**Primitive**:
A behaviour-only component that handles focus, keyboard and ARIA, and carries no styling of its own.
_Avoid_: component (a styled thing), widget

**Material**:
The translucent, blurred layer a floating surface is made of, tinted from the theme background.
_Avoid_: glass (that is the WebGL effect we rejected), blur (a property, not a layer)

**Measured route**:
A route the parity harness screenshots. A change there needs a re-measurement, not just a review.
_Avoid_: golden route, baseline page
