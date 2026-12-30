# When a release is bad

<!-- description: What the maintainers of nopacs do when a published version is broken: point the image, npm and GitHub names back, yank it on PyPI, and publish the patch. -->

[Documentation index](../README.md) · [Gates and outside checks](gates.md) · [Upgrading](../operate/upgrading.md) · [Support policy](../reference/support-policy.md)

This page is for the maintainers of nopacs, on the day a published version turns out to be broken.
It first stops new installations from getting it, then warns those who have it, then replaces it.

**Nothing published is deleted.** A tag, an image digest or a package version may already be
written in somebody's installation or paper, and PyPI and npm never take the same version twice. The
names that move go back to the version before, and the fix is a new version.

In the commands, `BAD` is the broken version and `GOOD` the one before it:

```sh
BAD=1.1.1
GOOD=1.1.0
NAMES="latest 1 1.1"
```

`NAMES` holds the short names of the image that `BAD` took and that go back to `GOOD`. They depend on
what `BAD` was:

| `BAD` | `NAMES` | npm's name |
|---|---|---|
| A patch of the newest line: 1.1.1 after 1.1.0 | `latest 1 1.1` | `latest` |
| The first of a new line: 1.2.0 after 1.1.4 | `latest 1` | `latest` |
| The first of a new major version: 2.0.0 after 1.4.2 | `latest` | `latest` |
| **A patch of an older line**: 1.0.4 after 1.0.3, when 1.1 is out | `1.0` | `release-1.0` |

A patch of an older line never held `latest`. Moving `latest` to its `GOOD` would send everybody back
a line.

**Are the packages out yet?** The Python and npm packages wait for an approval after the image is
published. If it has not been given, reject it first, on the page of the "Client packages" run. The
steps for npm and PyPI below then fall away.

## 1. Is it bad enough?

| What is wrong | Do |
|---|---|
| Data is lost or changed, an identifier gets out, access is given that should not be, or the server does not start | Every step below, now |
| A feature is broken and there is a way around it | Steps 4 and 5: say so, and publish the patch |

## 2. Point the names back

New installations take the names in `NAMES`. While they point at the broken version, more people get
it each hour.

**The image**, in both registries (log in first with `docker login ghcr.io` and
`docker login docker.io`):

```sh
for image in ghcr.io/amrshadid/nopacs docker.io/shadidamr/nopacs; do
  for name in $(echo $NAMES); do
    docker buildx imagetools create --tag "$image:$name" "$image:$GOOD"
  done
done
```

When `BAD` opened a new line, its own short names (`1.2`, or `2` and `2.0`) have no good version to
go back to: they stay, and step 4 warns about them.

**GitHub's latest release**, unless `BAD` is a patch of an older line, which was never the latest:

```sh
gh release edit "v$GOOD" --repo amrshadid/nopacs --latest
```

**npm**, as an owner of the package, with npm's name from the table in place of `latest`. The version stays, and whoever installs it reads the warning:

```sh
npm dist-tag add "nopacs@$GOOD" latest
npm deprecate "nopacs@$BAD" "broken: use $GOOD, or the next patch"
```

**PyPI**, as an owner of the project, on its page: Manage, Releases, the version, Options, *Yank*. A
yanked version is taken only by those who ask for exactly it.

Do not start the release workflow of the broken version again: it would point the names of the
image at it once more.

## 3. Look at what people get now

```sh
docker buildx imagetools inspect ghcr.io/amrshadid/nopacs:latest | sed -n 's/^Digest: *//p'
docker buildx imagetools inspect "ghcr.io/amrshadid/nopacs:$GOOD" | sed -n 's/^Digest: *//p'
gh release view --repo amrshadid/nopacs --json tagName --jq .tagName
npm view nopacs dist-tags.latest
python3 -m pip index versions nopacs
```

The first two lines are the same digest, and the others answer `GOOD`. For a patch of an older line,
ask for its own names instead (`nopacs:1.0`, `npm view nopacs dist-tags`): the last three answer the
newest version, which is not `GOOD`.

## 4. Warn those who have it

- Put the warning first in the notes of the broken release: what is wrong, who meets it, what to do.
  `gh release edit "v$BAD" --repo amrshadid/nopacs --notes-file notes.txt` replaces the whole text, so
  start `notes.txt` from `gh release view "v$BAD" --repo amrshadid/nopacs --json body --jq .body`.
- Open an issue that says the same, and pin it.
- A fault of security goes by [the security policy](../../SECURITY.md) instead: an advisory, not an
  open issue, until the patch is out.

**Say whether to go back.** An older program refuses a database a newer one has migrated, so an
installation goes back only with the copy or the backup made before its upgrade, and what
arrived since needs care ([going back](../operate/upgrading.md#go-back-to-the-old-version)). When the
broken version holds no new migration, the old programs can be put back on the same data.
`git diff --stat "v$GOOD" "v$BAD" -- '*.sql'` shows whether it holds one.

## 5. Publish the patch

The fix comes in as any change does and is published as the next patch, 1.1.2 here
([how a change gets in](../../CONTRIBUTING.md#how-a-change-gets-in)), with a test that fails without it.
Its release moves the same names forward by itself.
`develop` and `main` are never moved back.

Afterwards, write down which check should have caught the fault, and add it.
