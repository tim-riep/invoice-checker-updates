# Signing

    Root CA                 10 years, offline, built into the invoice-checker
    └─ Intermediate CA       3 years, offline, in certs/
       └─ Signing            3 months, in the GitHub environment "release", in certs/

Root and intermediate each have a revocation list (CRL) in `certs/crl/`.
Private keys never enter this repository, not even for tests. The root
certificate is not here either: whoever verifies against it has to have it from
the invoice-checker.

## Signature

Enveloped XML signature over the root element (`URI=""`), Exclusive C14N,
SHA-256, ECDSA P-256. `KeyInfo` holds the signing certificate and the
intermediate, not the root.

`SignatureValue` holds the numbers r and s, 32 bytes each, as the XML signature
standard asks for. The library used here, goxmldsig, writes and reads ASN.1 DER
instead, so `updates` converts the value after signing and before verifying.
Clients that use goxmldsig have to do the same. The value itself is not part of
what is signed, so this is safe.

## Verification

1. The document has no DTD, comments or processing instructions, and exactly
   one signature, a child of the root element. It has one reference, `URI=""`,
   with the transforms and algorithms named above and no others.
2. The chain from the signing certificate to the root is valid **at the time in
   `issued`**, and the signing certificate is made for code signing. goxmldsig
   does not check chains: give it only the certificate confirmed here.
3. `issued` is not in the future.
4. The signature holds. From here on, only the element that goxmldsig returns
   counts, and its `issued` is the one from step 2.
5. No certificate of the chain is on the revocation list of its issuer.

**Why at `issued`?** Without a change there is no release, so the current file
can be older than the three months of its certificate. It stays valid.

**Why is a revoked certificate refused for all files?** Whoever has the key can
write any date into `issued`. The date of revocation therefore does not matter.

**If a revocation list cannot be loaded or is out of date**, a client uses the
last one it has, goes on and warns. What a list names is revoked even if the
list is out of date.

`updates verify` without `--root` requires the signing certificate to be in
`certs/` instead of following the chain.

## Make the certificates

On a computer you trust, best one that is offline, in a directory outside of
any Git repository:

    go build -o pki ./cmd/pki
    ./pki root         --dir /media/usb/pki
    ./pki intermediate --dir /media/usb/pki
    ./pki signer       --dir /media/usb/pki --name signer-2027-01

`pki` asks for a passphrase for each key and stores the keys encrypted. For each
CA it also makes an empty revocation list. Keep a second copy of the directory
in another place.

The address of the revocation lists, `certs/crl/` on `main` of this repository,
is written into the certificates. These files must not move.

Then:

1. Build `root.crt` into the invoice-checker.
2. Copy `intermediate.crt` and `signer-2027-01.crt` to `certs/`, `root.crl` and
   `intermediate.crl` to `certs/crl/`, and merge that.
3. Create the environment `release` with required reviewers, for `main` only,
   and store the secrets:

       KEY=$(./pki key --dir /media/usb/pki --name signer-2027-01) &&
         printf '%s\n' "$KEY" | gh secret set SIGNING_KEY --env release --repo tim-riep/invoice-checker-updates
       unset KEY
       gh secret set SIGNING_CERT_CHAIN --env release --repo tim-riep/invoice-checker-updates \
         < /media/usb/pki/signer-2027-01.chain.pem

   Do not pipe `pki key` straight into `gh`. Both would start at once, and `gh`
   asks the terminal for its background colour: the answer ends up in the
   passphrase, which is then wrong.

## Change the signing certificate

Every three months. `sign` warns from one month before the end, and so does the
nightly workflow `links`, with an issue.

1. `pki signer --name signer-<year>-<month>` and `pki crl`, which renews the
   list of the intermediate. It lasts four months.
2. Add the certificate to `certs/` and the list to `certs/crl/`. **Former
   certificates stay**: releases signed with them are still in use.
3. Replace both secrets.

A certificate that has merely ended is not revoked.

Once a year, renew the list of the root: `pki crl --issuer root`. For a new
intermediate: `pki intermediate --name intermediate-2`, then
`pki signer --issuer intermediate-2`.

## A key is compromised

**The signing key:**

1. Delete the secret `SIGNING_KEY` and find out how the key got out.
2. `pki revoke --name <signer>`. Merge the new `intermediate.crl` at once: from
   then on clients refuse the certificate as soon as they load the list.
3. Look through the releases on GitHub for any you did not make.
4. Make a new signing certificate, add it to `certs/`, replace the secrets.
5. Run **make release** with `resign`. It takes the published releases as its
   starting point, so compare them with their commits first.

Clients accept the new files because their numbers are higher. If you delete
releases that the attacker made, leave their tags: the next number then comes
after them.

**The key of the intermediate:** `pki revoke --name intermediate --issuer root
--reason caCompromise`, merge `root.crl`, make a new intermediate and signing
certificate, then as above from step 4.

**The key of the root:** no list helps. The invoice-checker needs an update with
a new root certificate, and everything is made anew.

## With OpenSSL

`pki` only saves typing. The same with OpenSSL 3, for the first certificates:

```sh
umask 077
base=https://raw.githubusercontent.com/tim-riep/invoice-checker-updates/main/certs/crl

cat > ca.cnf <<EOF
[root]
basicConstraints = critical, CA:TRUE, pathlen:1
keyUsage = critical, keyCertSign, cRLSign
subjectKeyIdentifier = hash
[intermediate]
basicConstraints = critical, CA:TRUE, pathlen:0
keyUsage = critical, keyCertSign, cRLSign
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid
crlDistributionPoints = URI:$base/root.crl
[signer]
basicConstraints = critical, CA:FALSE
keyUsage = critical, digitalSignature
extendedKeyUsage = codeSigning
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid
crlDistributionPoints = URI:$base/intermediate.crl
[ca_root]
database = root.index
crlnumber = root.crlnumber
default_md = sha256
[ca_intermediate]
database = intermediate.index
crlnumber = intermediate.crlnumber
default_md = sha256
EOF

for name in root intermediate signer; do
  openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -aes-256-cbc -out $name.key
done

openssl req -new -x509 -key root.key -days 3650 -subj "/CN=invoice-checker Root CA" \
  -config ca.cnf -extensions root -out root.crt

openssl req -new -key intermediate.key -subj "/CN=invoice-checker Intermediate CA" -out intermediate.csr
openssl x509 -req -in intermediate.csr -CA root.crt -CAkey root.key -days 1095 \
  -extfile ca.cnf -extensions intermediate -out intermediate.crt

openssl req -new -key signer.key -subj "/CN=invoice-checker Release Signing" -out signer.csr
openssl x509 -req -in signer.csr -CA intermediate.crt -CAkey intermediate.key -days 90 \
  -extfile ca.cnf -extensions signer -out signer.crt
cat signer.crt intermediate.crt > signer.chain.pem

for ca in root intermediate; do
  touch $ca.index
  [ -f $ca.crlnumber ] || echo 01 > $ca.crlnumber
done
openssl ca -config ca.cnf -name ca_root -gencrl -crldays 365 \
  -cert root.crt -keyfile root.key -out root.crl
openssl ca -config ca.cnf -name ca_intermediate -gencrl -crldays 120 \
  -cert intermediate.crt -keyfile intermediate.key -out intermediate.crl
```

To revoke, `openssl ca -config ca.cnf -name ca_intermediate -revoke signer.crt
-crl_reason keyCompromise -cert intermediate.crt -keyfile intermediate.key`,
then make the list again. For the secret `SIGNING_KEY`, take the encryption off
on the way, with `KEY=$(openssl pkey -in signer.key)` in place of `pki key` above.
