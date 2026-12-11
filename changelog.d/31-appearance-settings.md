**You can choose the theme, the density and the font size, and they follow your account.**
Settings → Appearance offers the three palettes this port paints, comfortable or compact rows, and
four type sizes. Each choice saves the moment it is made; there is no save button. The three live on
the signed-in person's `user` row (`appearance_theme`, `appearance_density`,
`appearance_font_scale`), so a phone and a laptop signed in as the same person show the same
appearance, and a choice made in one browser is kept after a restart. The server paints all three
into `<html>` before the bundle runs, so a reload starts in the chosen theme instead of flashing the
default one; a stored theme this port has no tokens for yet (the reference's "paper", "nord" and the
rest) falls back to the default palette rather than painting an unstyled page. The two view routes
behind the mail list and the month grid, `/api/mail/search` and `/api/calendar/events`, now answer
401 without a session cookie instead of reading mail for an anonymous request. No schema change.
[#31](https://github.com/muava12/pl_mail/issues/31).
