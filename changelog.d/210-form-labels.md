**A required field no longer wears an asterisk, and every optional one says "optional".** The screens
that replace the PHP forms marked a required field with a red asterisk, which left every other field
unexplained: the reader had to work out the unmarked ones for themselves. Now a required field carries
nothing, and a field you may skip says "optional" in a small word beside its own label, in that
wording everywhere. One shared component draws that word, so a form cannot spell it differently, and a
test fails when a form marks a required field with an asterisk, marks an optional field with anything
but "optional", or has optional fields and marks none of them. Nothing about which fields are required
changed, apart from the ports and the encryption dropdowns, which were marked required and never were:
an empty port takes the provider's own default, and an empty encryption takes SSL/TLS, so both now say
"optional".
[#210](https://github.com/muava12/pl_mail/issues/210).
