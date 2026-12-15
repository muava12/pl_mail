**A signature that was checked before the fix names its signer again.** A signed message used to
name the signer with the signing key's own bytes rather than the key's fingerprint in hex, so the
row read as garbage beside the fingerprint the app shows for that key and a signature that had
verified looked unmatched. `plmail backfill-signer` spells those rows as hex and prints how many it
rewrote; a second run rewrites nothing. A fingerprint the old write had to drop a byte from stays
unmatched, and its row holds hex of what survived. No schema change.
[#214](https://github.com/muava12/pl_mail/issues/214).

**Migration:** run `plmail backfill-signer` once per database after upgrading. It rewrites only
`message.signer`, prints the number of rows it changed, and is safe to run again.
