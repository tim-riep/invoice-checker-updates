# Certificates

Signing and intermediate certificates, current and former (`*.pem`, `*.crt`),
and in `crl/` the revocation lists (`*.crl`). Former certificates stay, so that
older releases can still be verified.

No private keys and no root certificate: `updates validate` refuses both. See
[docs/signing.md](../docs/signing.md).
