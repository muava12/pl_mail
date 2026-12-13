**Settings → Encryption now sets up a PGP keyring and sends to contacts' keys.** The screen used to
say "coming soon", and the Go server had no PGP write path at all: it verified signatures on mail
that arrived, but had no key of its own to sign with and no way to encrypt a send. It now has one:
`POST /api/crypto/keyring` generates a keypair for the account's address (an Ed25519 signing key and
an X25519 encryption subkey, the shape GnuPG and Thunderbird read), locks the private half, and
stores it sealed under an encryption passphrase the screen asks for. `POST /api/crypto/keyring/unlock`
opens the keyring with that passphrase, and the send queue signs and encrypts with the opened
keyring in the same process. `POST /api/crypto/keys/import` brings in a key the person already uses.
The recipients' half is the contact-keys card: `POST /api/crypto/contacts/keys` holds a
recipient's public key, and each one carries the per-recipient policy — encrypt and sign, each
auto, always or never — and the wrap, PGP/MIME by default, on the same frozen columns the
reference uses. No schema change.

The send path settles the policy at the moment of sending, against the recipients and keys the
send actually carries: a recipient on always gets the message encrypted to the key plMail holds,
and a send that must be encrypted but cannot be is refused, marked on the row with the reason
(`no_key`, `locked`, `scheme`), and never sent in the clear. A recipient plMail has no key for,
on the default auto, is the message going out as it was written — the default's answer, not a
failure. S/MIME, the decrypted-mail-on-the-server switch, and the Web Key Directory are the
reference's cards beyond this surface: the screen draws them as coming soon, and the send path
seals with OpenPGP only.
[#137](https://github.com/muava12/pl_mail/issues/137)
