#!/usr/bin/env bash
# SPDX-License-Identifier: MPL-2.0
# Writes the release page into a checkout of the gh-pages branch: the page
# from docs/site/index.html with the stable version, its date and its files
# filled in, its assets and the logos. The files are those release.sh put in
# updates/VERSION/, in the order assets/site.js shows them, so the page
# without JavaScript links nothing that is missing. Used by release.sh and by
# the CI on main (.github/workflows/site.yml); updates/ is left as it is.
#
# Usage: docs/site/render.sh PAGES_DIR VERSION DATE
set -euo pipefail
pages=$1 version=$2 date=$3
root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
touch "$pages/.nojekyll"

# files MAIN NAME TITLE KIND...: the links to the files of updates/VERSION/
# that exist, the first one marked as the platform's main file when MAIN is 1.
files() {
  local main=$1 html="" class name title kind
  shift
  while [ $# -gt 0 ]; do
    name=$1 title=$2 kind=$3
    shift 3
    [ -f "$pages/updates/$version/$name" ] || continue
    class=file
    if [ "$main" = 1 ] && [ -z "$html" ]; then class="file main"; fi
    html+="<a class=\"$class\" href=\"updates/$version/$name\"><b>$title</b><span>$kind</span></a>"
  done
  echo "${html:-<span class=\"none\">Not in this release</span>}"
}
linux=$(files 1 "1loop-$version-linux-amd64.tar.gz" Archive .tar.gz "1loop-$version-amd64.deb" "Debian, Ubuntu" .deb \
  "1loop-$version-x86_64.AppImage" AppImage .AppImage "1loop-$version.flatpak" Flatpak .flatpak)
windows=$(files 1 "1loop-$version-windows-amd64-setup.exe" Installer "setup .exe" "1loop-$version-windows-amd64.exe" Portable .exe \
  "1loop-$version-windows-amd64.zip" Archive .zip)
android=$(files 1 "1loop-$version.apk" APK .apk)
server=$(files 0 "1loop-server-$version-linux-amd64" Linux binary "1loop-server-$version-windows-amd64.exe" Windows .exe)
sed -e "s|{{VERSION}}|$version|g" -e "s|{{DATE}}|$date|g" -e "s|{{FILES_LINUX}}|$linux|" -e "s|{{FILES_WINDOWS}}|$windows|" \
  -e "s|{{FILES_ANDROID}}|$android|" -e "s|{{FILES_SERVER}}|$server|" "$root/docs/site/index.html" > "$pages/index.html"
cp "$root/assets/1loop-logo.png" "$root/assets/1loop-ring-on-black.png" "$pages/"
rm -rf "$pages/assets"
cp -r "$root/docs/site/assets" "$pages/assets"
