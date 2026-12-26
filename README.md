# invoice-checker-updates

The directory of checks for the invoice-checker, a program that checks
electronic invoices and knows no rules itself. Which checks there are, where
their rules lie and what hashes they have, it learns from one signed XML file,
which this repository publishes as a release.

This repository holds **no rules**: no schema, Schematron or stylesheet of
others, only links, hashes and metadata.

| Directory | Content |
|---|---|
| `checks/<id>/check.xml` | one kind of check with all its versions |
| `applications.xml` | the kinds of documents that are checked, so far invoices |
| `syntaxes.xml` | their syntaxes: root element, place of the identifier, versions and official schemas |
| `countries.xml` | what is checked in a country |
| `schema/` | the format as XML Schema 1.1 |
| `certs/` | signing and intermediate certificates, current and former, and revocation lists |
| `cmd/updates` | validates, plans, builds, signs and verifies releases |
| `cmd/pki` | makes certificates and revocation lists, on the computer of the maintainer |
| `docs/` | [format and rules for clients](docs/format.md), [versions](docs/versioning.md), [signing](docs/signing.md) |

## Checks

| Check | Rules | Published by | Licence of the rules |
|---|---|---|---|
| `en16931` | [Validation artefacts of EN 16931](https://github.com/ConnectingEurope/eInvoicing-EN16931) | CEN/TC 434 | EUPL-1.2 |
| `xrechnung` | [XRechnung Schematron](https://github.com/itplr-kosit/xrechnung-schematron) | KoSIT | Apache-2.0 |

## Syntaxes

| Syntax | Version | Schema of | Linked at |
|---|---|---|---|
| `ubl-invoice`, `ubl-creditnote` | 2.1 | OASIS | OASIS |
| `cii` | D16B | UN/CEFACT | CEN/TC 434, because unece.org refuses programs |

## Verify a release

    go run ./cmd/updates verify invoice-checker-updates.xml

compares the signature with the certificates in `certs/`. With
`--root root.crt` it follows the chain to a root certificate instead. The
signature is a standard XML signature, so other tools can check it as well.

## Add a version

1. `go run ./cmd/updates hash <url> --file <path in the archive>` prints the
   artifact with its hashes. Fill in type, syntax and order, and add it to
   `checks/<id>/check.xml` as part of a new `version`.
2. `go run ./cmd/updates validate` and `go run ./cmd/updates fetch-check`.
3. Open a pull request. Its job summary shows which releases would follow, and
   above all whether there would be a new major.
4. After the merge, run the workflow **make release**: first as it is, a dry
   run, then with `dry_run` switched off.

Take links, dates and identifiers from the publisher and say in a comment
where they come from. A published version never changes, see
[docs/versioning.md](docs/versioning.md).

## Development

Go is all that is needed:

    go vet ./... && go test ./...

The tests use no network and make their keys when they run.

## Licence

Apache-2.0, see [LICENSE](LICENSE). The rules that the checks link to have
their own licences, named in each version.
