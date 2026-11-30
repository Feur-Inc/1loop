#!/usr/bin/env bash
# SPDX-License-Identifier: MPL-2.0
# Writes the release page into a checkout of the gh-pages branch: the page
# from docs/site/index.html with the stable version and its date filled in,
# its assets and the logos. Used by release.sh and by the CI on main
# (.github/workflows/site.yml); updates/ is left as it is.
#
# Usage: docs/site/render.sh PAGES_DIR VERSION DATE
set -euo pipefail
pages=$1 version=$2 date=$3
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
touch "$pages/.nojekyll"
sed -e "s|{{VERSION}}|$version|g" -e "s|{{DATE}}|$date|g" "$root/docs/site/index.html" > "$pages/index.html"
cp "$root/assets/1loop-logo.png" "$root/assets/1loop-ring-on-black.png" "$pages/"
rm -rf "$pages/assets"
cp -r "$root/docs/site/assets" "$pages/assets"
