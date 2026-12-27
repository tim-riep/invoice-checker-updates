# Format

`schema/check.xsd` describes `checks/<id>/check.xml`, `schema/applications.xsd`
`applications.xml`, `schema/syntaxes.xsd` `syntaxes.xml`, `schema/countries.xsd`
`countries.xml`, and `schema/release.xsd` the release file
`invoice-checker-updates.xml`. All use the namespace
`urn:riep-tech:invoice-checker:updates:1` and XML Schema 1.1. This page says
what the schemas cannot.

## Application

An application is a kind of document that is checked. `applications.xml` defines
them, each with `id`, `name` and `description`. So far there is one, `invoice`.

Every syntax and every check names its `application`, for good. A check uses only
syntaxes and requires only checks of its own application. The ids of syntaxes
and checks are unique across all applications.

What counts as the identifier of a document depends on the application:

| Application | Identifier of the document |
|---|---|
| `invoice` | BT-24 |

## Syntax

`syntaxes.xml` defines what the ids in the attribute `syntax` of an artifact
stand for. They follow the applications in the release file.

- `id` is the short code, such as `ubl-invoice`. It never changes.
- `namespace` and `root` are the root element of the documents. A client
  recognises the syntax of a document by them; no two syntaxes have the same.
- `documentIdentifier` says where a document has its identifier, the value that
  is compared with the identifiers of the checks. `path` names the elements from
  below the root to it, separated by `/`, and is a valid XPath from the root
  element. Each `namespace` binds a prefix of the path. The prefixes a document
  uses, and the namespace declarations of the release file, do not matter.
- The schemas do not make sure that a document has exactly one such element: it
  is optional in all syntaxes so far, and in `cii` it may also be repeated.
- Each `version` has the official `schema`: all its files with link and hash,
  one of them with `entry="true"`. The paths are relative to each other, so that
  the references between the files work once they are stored that way.
- `license` links to the licence text of the schema.

No check names a version of a syntax so far: an artifact applies to the syntax
as such. The namespaces do not tell the versions apart either.

## Country

`countries.xml` defines what is checked in a country. In the release file the
countries stand between the syntaxes and the checks.

- `code` is the country in ISO 3166-1 alpha-2, such as `DE`. A country is
  defined once for each `application`.
- A `usage` is a list of checks for one purpose, with an `id` and a `name`.
- The usage `ALWAYS` lists the checks that apply to every document of the
  country, whatever its identifier. It has no name, and a country can go
  without.
- `check` names a check of the same application in `ref`, without a version. The
  version follows from the day of receipt, as for any other check.

The platform names the country of a document, see
[Choose checks](#choose-checks).

## Check

- `id` is the name of the directory and never changes.
- `minEngine` is the lowest version of the invoice-checker that can run the
  check.
- An `identifier` is the exact value of the identifier of the document, for
  invoices BT-24, with its type: `CORE`, `CIUS` or `EXTENSION`. Identifiers of
  the check apply to all its versions, those of a version are added to them.
- Two checks may have the same identifier.

## Version

- `published` is the day the publisher released the version.
- `validFrom` and `validTo` are the first and last day of receipt of the
  documents it applies to. `validTo` is there only if the publisher names a
  last day.
- `status` is `active` or `withdrawn`, the latter with a `reason`. An active
  version cannot require a withdrawn one.
- `requires` names one version of another check that has to run as well. It
  always names a version, never "the latest".
- `license` has the SPDX identifier, if there is one, and a link to the text.

## Artifact

- `type` is `xsd`, `sch` or `xslt`. Only what a client runs is listed: where a
  publisher ships a Schematron and the stylesheet made from it, that is the
  stylesheet.
- `syntax` lists the syntaxes it applies to, separated by spaces, such as
  `ubl-invoice ubl-creditnote`. Each has a definition.
- `order` is the order in which the artifacts of a syntax run. It is unique
  within a version and syntax.
- Either `download`, a single file, or `archive` with every `file` needed from
  it. The `file` with `entry="true"` is the one to start with. Paths are
  relative and use `/`.
- Several `url` have the same content; clients try them in turn.
- Links are `https` and lead to release assets or files at a full commit, never
  to branches, tags or source archives made by GitHub or GitLab.

## Release

The release file holds the applications, the syntaxes, the countries and all
checks of its major in full, and in the root element, all of it signed:

| Attribute | Meaning |
|---|---|
| `schemaVersion` | version of this format |
| `major`, `number` | the version, see [versioning.md](versioning.md) |
| `issued` | when it was built, in UTC |
| `commit` | the commit it was built from |
| `supportedUntil` | last day of maintenance, only if the major has a successor |

`release.xsd` describes all values of `schemaVersion` so far:

| `schemaVersion` | |
|---|---|
| 1 | no definitions; the syntaxes are `ubl-invoice`, `ubl-creditnote` and `cii` |
| 2 | defines the syntaxes |
| 3 | defines the applications |
| 4 | says where a document has its identifier, and defines the countries |

Before 3, every syntax and check belongs to the application `invoice`.

A check with `internal="true"` is there only because another one requires it.

## What a client must do

The words "must" and "must not" are meant strictly.

### Accept a file

In this order, and refuse the file if any step fails:

1. Check the signature as described in [signing.md](signing.md#verification):
   exactly one, over the root element, with a chain to the built-in root
   certificate that was valid at `issued`, and no revoked certificate in it.
   Then use only the content the signature covers, never the document as it was
   read.
2. Refuse a `schemaVersion` it does not know. A client looks at it before it
   validates, to be able to say why.
3. Validate the signed content against `release.xsd`.
4. Within a major, accept only a higher `number` than the one in use. This
   keeps an attacker from bringing back an old file.
5. Never go back to a lower major.

A new major must be used only after the platform has confirmed it. The client
shows which checks are new and goes on with its present major until then. Being
confirmed is a matter of the check, not of the file: an `internal` check has
not been confirmed.

The releases of a major have the tags `v<major>.<number>`. The release marked
as latest is always of the highest major, so a client on an older one has to
look for its own.

### Choose checks

The platform passes in the country of the document and the day it was received.
Without a day of receipt, today counts. No date in the document matters, such as
the issue date of an invoice (BT-2).

1. These checks apply, as long as they are not `internal` and the version chosen
   in step 2 has an artifact for the syntax of the document. There can be
   several:
   - those with the identifier of the document, for invoices BT-24, as an
     identifier of that version;
   - those in the usage `ALWAYS` of the country, always and whatever the
     identifier, even if the document has none.
2. For each, the version applies that is `active`, has a `minEngine` the client
   meets, and the latest `validFrom` that is not after the day of receipt, as
   long as `validTo` is not before it. With the same `validFrom`, the later
   `published` decides.
3. All that the version `requires`, and what that requires in turn, runs before
   it, in exactly the versions named and whatever their dates.

`withdrawn` versions must not be chosen for new checks. `internal` checks must
not be offered on their own; they run only as a requirement.

If no version applies, the result has to say so. It must not look like a
passed check.

### Use artifacts

- Every artifact must be compared with its SHA-256 before each use: the
  download, and for an archive every file too. So must every file of a schema.
  Artifacts are cached by hash.
- Archives must be unpacked with limits, and paths that lead out of the target
  refused.
- Artifacts are the work of others. Stylesheets must run without access to the
  network and to files other than those listed.

### Warn

These do not stop a check, but must be clearly visible in its result:

- `supportedUntil` has passed: the client goes on with the last state it has.
- A revocation list is out of date or cannot be loaded: the client uses the
  last one it has.
