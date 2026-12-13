**A PGP-signed message now says who signed it, in the thread view.** Ingest reads the signature off
the bytes it already fetched — a `multipart/signed` part (RFC 3156) or a clearsigned body — and checks
it against the public keys plMail holds for the sender: their own address key, or the current contact
key for that address. The verdict lands on the row's existing `crypto`, `signature_state` and `signer`
columns, and the thread view draws a small badge under the sender: `Signed by` the address the key is
filed under, or the reason it does not add up. A message changed after it was signed reads
"Signature does not match", a signature by a key plMail does not have reads "Unknown signing key", and
an unsigned message draws no badge at all — the same three states and the same English wording as the
reference's `message.crypto.signed.*` translations.

The check is a library call, not the reference's throwaway GnuPG home:
`github.com/ProtonMail/go-crypto/openpgp`, because `golang.org/x/crypto/openpgp` is frozen at the
SHA-1 era and the fork is what has the modern curves and v6 keys. Only public keys are read; a private
key is never touched, and `Email/get` publishes the verdict as the plMail properties `cryptoType`,
`signatureState` and `signer`.

Not ported, and honestly absent: S/MIME, encrypted mail (the browser checks that signature after
decrypting), the Autocrypt header, WKD and key-server lookups, and the `untrusted` / `key_changed`
states, which need the keyring screens to mean anything. A key plMail holds for the sender counts as
verified here; the reference also asks whether the person pinned it.

`server/scripts/signature-proof.sh` proves the badge in a browser, and
`TestImportRecordsTheSignatureVerdict` proves the columns through the real import path with a
throwaway key generated per run.
