#!/usr/bin/env bash
# SPDX-License-Identifier: MPL-2.0
# Publishes the in-app update of the stable version tagged at HEAD. The CI's
# semantic-release creates the tag and the GitHub release (CONTRIBUTING.md);
# this script then:
#   1. builds the downloads in dist/VERSION/ with packaging/*/build.sh
#      (docs/BUILD.md), VERSION being the tag's version meanwhile;
#   2. signs the APK with the private release key (android/signing/);
#   3. signs the update manifest with release-key.pem (never committed);
#   4. publishes the files and the manifest on the release page, GitHub Pages
#      served from the gh-pages branch: https://feur-inc.github.io/1loop/;
#   5. adds the release APK to the GitHub release.
# Installed apps find the new version through that manifest.
#
# Usage: bash release.sh
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"

# The stable tag at HEAD (v0.4.0, not v0.4.0-beta.1).
tag=$(git tag --points-at HEAD | grep -xE 'v[0-9]+\.[0-9]+\.[0-9]+' | head -1 || true)
[ -n "$tag" ] || { echo "HEAD has no stable tag: check out the one the CI released (git fetch --tags)"; exit 1; }
version=${tag#v}
key=${RELEASE_KEY:-release-key.pem}
repo=Feur-Inc/1loop
site=https://feur-inc.github.io/1loop
notes=docs/releases/$version.md
out=dist/$version
pages=dist/gh-pages

token=${GH_TOKEN:-$(cat TOKEN 2>/dev/null || true)}
[ -n "$token" ] || { echo "Set GH_TOKEN or put a GitHub token in TOKEN"; exit 1; }
export GH_TOKEN=$token
auth="Authorization: Basic $(printf 'x-access-token:%s' "$token" | base64 -w0)"

[ -f "$key" ] || { echo "No release key at $key: the updates must be signed"; exit 1; }
[ -f "$notes" ] || { echo "Write the release notes in $notes first"; exit 1; }
[ -z "$(git status --porcelain --untracked-files=no)" ] || { echo "Commit your changes first: the release is built from HEAD"; exit 1; }
[ ! -e "$out" ] || { echo "$out already exists"; exit 1; }
gh release view "$tag" --repo "$repo" >/dev/null 2>&1 || { echo "No GitHub release $tag yet: the CI publishes it first"; exit 1; }

# The build scripts read VERSION; the repository's stays as it was.
echo "$version" > VERSION
trap 'git checkout -q -- VERSION' EXIT

echo "Building $version in $out"
mkdir -p "$out"
DIST=$out packaging/linux/build.sh binaries tarball deb appimage
DIST=$out packaging/server/build.sh
DIST=$out packaging/windows/build.sh
DIST=$out packaging/android/build.sh release

echo "Signing the update manifest"
go run ./cmd/1loop-release manifest -key "$key" -version "$version" \
  -base "$site/updates/$version" -page "$site/" -notes "$notes" \
  "desktop-linux-amd64=$out/1loop-$version-linux-amd64.tar.gz" \
  "server-linux-amd64=$out/1loop-server-$version-linux-amd64" \
  "desktop-windows-amd64=$out/1loop-$version-windows-amd64.exe" \
  "server-windows-amd64=$out/1loop-server-$version-windows-amd64.exe" \
  "android=$out/1loop-$version.apk" > "$out/latest.json"

echo "Publishing on the release page ($site)"
if [ ! -d "$pages" ]; then
  if git -c http.extraHeader="$auth" ls-remote --exit-code --heads origin gh-pages >/dev/null 2>&1; then
    git -c http.extraHeader="$auth" fetch -q origin gh-pages
    git worktree add -q -B gh-pages "$pages" origin/gh-pages
  else
    git worktree add -q --orphan -b gh-pages "$pages"
  fi
fi
mkdir -p "$pages/updates/$version"
cp "$out"/1loop-* "$pages/updates/$version/"
cp "$out/latest.json" "$pages/updates/latest.json"
# Installed betas read beta.json (internal/update.BetaManifestURL): they
# update to the stable release too.
cp "$out/latest.json" "$pages/updates/beta.json"
touch "$pages/.nojekyll"
sed -e "s|{{VERSION}}|$version|g" -e "s|{{DATE}}|$(date -u +%Y-%m-%d)|g" docs/site/index.html > "$pages/index.html"
cp assets/1loop-logo.png assets/1loop-ring-on-black.png "$pages/"
rm -rf "$pages/assets" && cp -r docs/site/assets "$pages/assets" # the page's style, script, fonts and pictures
git -C "$pages" add -A
git -C "$pages" -c user.name="$(git config user.name)" -c user.email="$(git config user.email)" commit -q -m "Release $version"
git -C "$pages" -c http.extraHeader="$auth" push -q origin gh-pages

echo "Adding the release APK to the GitHub release $tag"
gh release upload "$tag" --repo "$repo" --clobber "$out/1loop-$version.apk"

printf '\nReleased %s:\n  %s/\n  https://github.com/%s/releases/tag/v%s\n' "$version" "$site" "$repo" "$version"
