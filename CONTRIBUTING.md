# Contributing: pull request titles and versions

1loop's versions are released by the CI. On every push on `dev` or `main`,
[`ci.yml`](.github/workflows/ci.yml) runs
[semantic-release](https://semantic-release.org): it reads what was merged
since the last tag, picks the next version, tags it (`v0.4.0-alpha.3`),
publishes the GitHub release with the signed downloads and writes its notes.
Its configuration is [`.releaserc.yaml`](.releaserc.yaml).

| Branch    | Publishes                       | Example         |
|-----------|---------------------------------|-----------------|
| `dev`     | alphas                          | `0.4.0-alpha.3` |
| `main`    | betas (later: stable releases)  | `0.4.0-beta.1`  |
| `release` | nothing for now (see below)     | `0.3.2`         |

## The pull request title

A pull request's title is what semantic-release reads for it, so it follows
[Conventional Commits](https://www.conventionalcommits.org/):

    type(scope): subject

The **Pull request title** check verifies it on every pull request
([`pr-title.yml`](.github/workflows/pr-title.yml)). The scope is optional and
free: `loopy`, `ui`, `android`, `agent`, `server`, `web`… or several,
`loopy,agent`.

| Title as merged                                                           | Conventional Commits title |
|---------------------------------------------------------------------------|----------------------------|
| #734 Loopy: pictures pasted, dropped or picked reach the model; sent ones show | `feat(loopy): pasted, dropped or picked pictures reach the model` |
| #718 Phone: Usage as the desktop's: in the drawer, a tab per account       | `feat(android): usage as on the desktop, a tab per account` |
| #761 Prompt editor: no jump at each new line when expanded                  | `fix(ui): no jump at each new line in the expanded prompt editor` |
| #744 Loopy: quiet runs say nothing, "needs you" cards close…                | `fix(loopy): quiet runs say nothing` |
| #736 Browser: Chrome has 60 s to start, not chromedp's 20 (flaky CI test)   | `fix(browser): give Chrome 60 s to start, not 20` |
| #757 TODO check: going on is the rule…                                      | `fix(agent): the TODO check goes on by default` |
| this pull request                                                           | `ci: automatic releases with semantic-release` |

## Which version?

| The title starts with                         | Version | After `0.4.2` |
|-----------------------------------------------|---------|---------------|
| `feat:`                                       | minor   | `0.5.0`       |
| `fix:`, `perf:`                               | patch   | `0.4.3`       |
| `refactor:`, `docs:`, `test:`, `build:`, `ci:`, `chore:`, `revert:` | none | no release |
| a `!` before the `:` (`feat(server)!: …`), or `BREAKING CHANGE:` in the description | major | `1.0.0` |

Mind the `!`: even from `0.x`, it goes to `1.0.0`.

On `dev` and `main`, the numbers are those of the next stable version, and
the last one counts the alphas or betas: `0.4.0-alpha.1`, `0.4.0-alpha.2`… A
push that brings only `chore`, `docs`, `ci`… publishes nothing; the CI still
checks and builds it.

## Merging

- **Pull requests into `dev`: "Squash and merge"**, the only method allowed
  there. The squashed commit takes the pull request's title (the repository's
  default commit message is "Pull request title"), so
  the commits of the branch can be written freely and each pull request is
  one line in the notes.
- **`dev` into `main`: "Create a merge commit"**, the only method allowed
  there, never a squash, so
  that `main` keeps each pull request: the beta gets the right version and
  complete notes. Title: `chore(release): beta 0.4.0`; `chore` does not count
  for the version. semantic-release reads the title in the merge commit's
  message too (`Merge pull request #N from …`, then the title).

## An alpha, a beta

- **Alpha**: squash a `feat` or `fix` pull request into `dev`. Once the five
  builds succeeded, the CI publishes the prerelease `v0.4.0-alpha.N` with the
  downloads, and the image `ghcr.io/feur-inc/1loop-server:alpha` (and
  `:0.4.0-alpha.N`, `-slim`). Only the three newest alpha releases stay on
  GitHub; their tags stay.
- **Beta**: open the pull request from `dev` into `main` and merge it with a
  merge commit. The CI publishes `v0.4.0-beta.N`, image `:beta`, with the
  release app (`1loop-0.4.0-beta.N.apk`, signed with the release key) and the
  signed in-app update manifest of the betas, `updates/beta.json` on GitHub
  Pages. Installed betas, desktop and phone, update to the next beta, then
  to the stable release: `release.sh` writes its manifest there too.
- The builds get the version through the `VERSION` file, which the CI fills
  in before building (Go binaries through `-ldflags`, Android `versionName`
  and `versionCode`, package names). The repository's `VERSION` is not updated:
  it is the version of local builds and of pull request builds
  (`0.3.2-alpha.199.a2e2d63`).

## The `release` branch, and making `main` the stable branch

semantic-release needs at least one stable branch, and ignores those that do
not exist on GitHub. While `main` publishes betas, that branch is `release`:
it starts at `v0.3.2` and nobody pushes to it.

To make `main` publish the stable releases, in this order:

1. A pull request into `dev`, `chore(release): main publishes the stable
   releases`, that replaces `main`'s line in `.releaserc.yaml` by `- main`.
2. Delete the `release` branch on GitHub: first delete the ruleset that keeps
   it, "Keep the release branch" (Settings → Rules → Rulesets).
3. Merge `dev` into `main` (merge commit): the CI publishes `v0.4.0`.
4. Merge `main` into `dev`, so that the next alphas start from `0.4.0`
   (`0.5.0-alpha.1`), no longer from `0.3.2`.
5. Publish the in-app update with `release.sh`
   ([docs/BUILD.md](docs/BUILD.md#publishing-a-release)): from the `v0.4.0`
   tag, it builds and signs the release APK and the update manifest, publishes
   them on GitHub Pages, and adds the APK to the release. It no longer creates
   the tag nor the release.
