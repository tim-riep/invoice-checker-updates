# Versions

A release has a version `<major>.<number>` and the tag `v<major>.<number>`,
such as `v6.0`. **This is not SemVer.** A new major means: there are new checks,
and every platform that uses the invoice-checker has to confirm that itself.
Within a major, clients update on their own.

## Rules

1. New checks, one or several at once: one new major with number 0.
2. A removed check or an incompatible format: a new major as well.
3. Anything else, such as a new version of a check: the next number of the
   major.
4. A major is maintained until its successor is two calendar months old,
   counted from `issued` of the successor's `.0`. The newest major is always
   maintained.
5. Older majors under maintenance get new versions of the checks they have, but
   no new checks.
6. When a new major appears, its predecessor gets a release with
   `supportedUntil` in the same run, whether anything else has changed or not.
   Apart from that: no change, no release. `number`, `issued`, `commit` and the
   signature do not count as a change.
7. If a version in an older major requires a check that major does not have, the
   check is added with `internal="true"`, and what it requires as well.
8. A removed check stays in older majors in its last state.

Which checks belong to a major follows from its last release alone. The first
release is `1.0`.

## Details

- `supportedUntil` is a date in UTC and the **last day** of maintenance: the
  same day two months later, or the last day of that month if it is shorter.
  For a successor of 31 December that is the last day of February.
- Once a major has `supportedUntil`, the date stays.
- A check that a major has as `internal` only counts as new for the next major:
  no platform has confirmed it.
- Numbers are never used twice, not even if a release was deleted: the tags of
  the repository count too.

- A new format raises `schemaVersion`. Older majors keep theirs until their
  maintenance ends, and `minEngine` stays as it was there, because their clients
  may not know the new format.
- A new application, a new syntax or a new version of one is no new check: the
  next number. So is a new country or usage, and any change of one: it can only
  name checks of the major. The first check of an application makes a new
  major, as every new check does.

- In an older major, countries leave out the checks that major does not have,
  and usages in which none is left.

## Published versions never change

After its first release, only these may change in a version: URLs, `validTo`,
`status` and `reason`. If a hash is wrong, the version is withdrawn and a new
one added. If another version requires it, that one is withdrawn and replaced
as well. Versions are never deleted. The same holds for the versions of a
syntax: only their URLs may change, and its root element and the place of the
identifier never do. Syntaxes and checks never change their application.
`updates validate` compares with the published releases.

## Interrupted runs

The workflow makes drafts of all releases and publishes them only when all are
complete, the highest major first. After an interruption:

- "Re-run failed jobs" goes on with the same signed files. What is out already
  is kept, drafts are replaced.
- A new run plans from what is out. If only `v2.0` got out, it makes the missing
  release of major 1, with the date that follows from `v2.0`.

A run that has been overtaken by a later one is refused.

## Sign again

After a certificate was revoked, clients refuse everything it has signed. The
input `resign` of the workflow releases every maintained major again with its
next number, even without a change. See [signing.md](signing.md).
