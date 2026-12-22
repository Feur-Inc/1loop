# Building 1loop

Each download has its build script, run from the repository root on Debian
or Ubuntu (x86-64). They write their files in `dist/` (`DIST=folder` to
change it). The CI (`.github/workflows/ci.yml`) runs the same scripts after
the checks below; `release.sh` uses them too. Go comes from `go.mod`.

The CI writes the version in `VERSION` before anything is built: a
release's, `0.4.0-alpha.3` on `dev` or `0.4.0-beta.1` on `main`, chosen by
semantic-release ([CONTRIBUTING.md](../CONTRIBUTING.md)); otherwise one that
says which run and commit it was built from, `0.3.2-alpha.199.a2e2d63`. It
shows in Settings → Updates, in the file names and in the package version.
Update checks only read the `0.4.0`.

| Script | Downloads in `dist/` |
|---|---|
| `packaging/linux/build.sh binaries tarball deb appimage` | `1loop-VERSION-linux-amd64.tar.gz`, `1loop-VERSION-amd64.deb`, `1loop-VERSION-x86_64.AppImage` |
| `packaging/server/build.sh` | `1loop-server-VERSION-linux-amd64`, `1loop-server-VERSION-windows-amd64.exe` |
| `packaging/windows/build.sh` | `1loop-VERSION-windows-amd64-setup.exe`, `1loop-VERSION-windows-amd64.exe` |
| `packaging/android/build.sh debug` | `1loop-VERSION-debug.apk`, `1loop-VERSION-android-native-sources.zip` |
| `packaging/android/build.sh release` | `1loop-VERSION.apk` (only with the release key), same native sources |

## Development

Requirements: Go 1.25+, a C compiler, and the OpenGL, EGL, X11 and Wayland
development libraries (`libgl-dev`, `libegl-dev`, `xorg-dev`,
`libwayland-dev`, `libxkbcommon-dev`) for the desktop.

```bash
make            # bin/1loop (X11) and bin/1loop-wayland (native Wayland)
make server     # bin/1loop-server, static, no CGO
make run        # build, then open 1loop on the current folder
make dev        # same, with the developer log (~/.cache/1loop/dev.log)
```

Always start `bin/1loop`: in a Wayland session it hands over to
`bin/1loop-wayland`. `ONELOOP_BACKEND=x11` or `wayland` forces a backend (see
[X11, Wayland and XWayland](INSTALL.md#x11-wayland-and-xwayland)).
`make tarball deb`, `make appimage`, `make flatpak` and `make nix` build the
Linux downloads. Natively on Windows: MinGW-w64 GCC on `PATH`, then
`go build -trimpath -ldflags="-s -w -H=windowsgui -extldflags=-static" -o bin/1loop.exe ./cmd/1loop`.

### Environment variables

For work on 1loop itself; those of an installation are in
[INSTALL.md](INSTALL.md).

| Variable | Effect |
|---|---|
| `ONELOOP_DEV=1` | The developer log, as with `-dev` |
| `ONELOOP_BENCH=<kind>` | With `-dev`, drives the window and measures it: see `internal/ui/bench.go` for the kinds, `ONELOOP_BENCH_SECONDS` and `ONELOOP_BENCH_PROFILE` |
| `ONELOOP_VSYNC=1` | Wayland: leaves frame pacing to the OpenGL driver |
| `ONELOOP_UPDATE_URL=<url>` | The update manifest to read instead of the release page's |
| `ONELOOP_COMPUTER_BACKEND=<path>` | The `codex-computer-use-linux` to run, instead of the one found on `PATH` |

## Checks

The CI runs them before building:

```bash
sudo apt-get install libgl-dev libegl-dev xorg-dev libwayland-dev libxkbcommon-dev xvfb
test -z "$(git ls-files -z -- '*.go' | xargs -0 -r gofmt -l)"
go vet ./...
xvfb-run -a go test ./...     # the tests need a display
./android/gradlew -p android :app:testDebugUnitTest :app:lintDebug --warning-mode fail
```

These tests never open the real window. [`scripts/selftest`](../scripts/selftest/README.md)
does: it uses 1loop with the mouse and the keyboard against a fake model, on
Linux in a container and on a Windows PC through SSH. The CI does not run it.

## Linux desktop

Needs the libraries above. The binaries use the libraries of the machine that
builds them: the `.deb` requires the glibc version they actually need. The
AppImage step downloads a pinned `appimagetool`. `make tarball deb appimage`
runs the same script.

### Flatpak

Install `flatpak`, `flatpak-builder`, `appstream-compose` and `desktop-file-utils`, then follow
the runtime setup in [INSTALL.md](INSTALL.md#flatpak). The manifest copies only
the build inputs, as the Nix package does; root tokens, Android signing files
and generated caches are excluded. Keep credentials outside source directories.

```bash
make flatpak
desktop-file-validate bin/flatpak-build/files/share/applications/io.github.Feur_Inc.OneLoop.desktop
flatpak build bin/flatpak-build /app/bin/1loop-flatpak --help
```

CI builds the same manifest, validates the desktop entry and executable,
and includes the bundle in the signed alpha downloads. The manifest needs
network access to fetch Go modules; it is not suitable for Flathub submission
as it stands.

### Nix

With Nix's `nix-command` and `flakes` features enabled:

```bash
nix flake check --no-write-lock-file
nix build .#default --no-write-lock-file
./result/bin/1loop --help
./result/libexec/1loop/1loop-wayland --help
./result/libexec/1loop/computer-python -c 'import gi, dbus, PIL; gi.require_version("Gst", "1.0"); from gi.repository import Gst; Gst.init(None); assert Gst.ElementFactory.find("pipewiresrc")'
```

`vendorHash` in `packaging/nix/package.nix` is the hash of the Go modules
Nix downloads. It changes only with `go.sum`, not with `third_party`,
since the package uses Go's module cache (`proxyVendor`). On a pull
request, the "Nix vendor hash" workflow commits the right one to the branch
itself, so nobody has to compute it by hand. To compute it locally, set it
to `sha256-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=` and run
`nix build .#default.goModules`: the error names the real one.

CI evaluates and builds the locked flake and checks this Python helper.
It does not publish a Nix binary archive. These checks do not replace a
desktop session test: native Wayland/XWayland, GNOME/KDE launcher identity,
and Computer Use portal permissions need a graphical session on the target
system, including NixOS. They are not covered by the headless CI checks.

## Servers

Static, without cgo: nothing to install besides Go.

## Windows (cross-compiled from Linux)

```bash
sudo apt-get install gcc-mingw-w64-x86-64 p7zip-full xz-utils
packaging/windows/build.sh
```

The downloads are the desktop exe, which the updater fetches, and a setup
which installs it (`cmd/1loop-setup`, which draws its own window; the exe is
at the end of its file; `ONELOOP_SETUP_PREVIEW=DIR go test ./cmd/1loop-setup`
writes its screens as images); the server is
`packaging/server/build.sh`'s. Both exes carry the 1loop icon and their
version (Properties → Details): `go run ./cmd/1loop-release winres` writes
them as a `.syso` beside the command's sources, which `go build` links, and
the scripts remove it afterwards.

`1loop.exe` carries Mesa, which draws on the CPU, for PCs without a working
OpenGL driver (`internal/softgl`). Every Windows build of the desktop needs
it: run `go generate ./internal/softgl` once before building on Windows or by
hand (without `GOOS` set). It downloads the pinned Mesa archive into the
user's cache, checks its sum, and writes the two DLLs xz-compressed, which
git ignores; it needs 7-Zip (`7z`) and, for the smallest exe, `xz`. A Windows
build without them stops, saying `opengl32.dll.xz` matches no file. `go vet`
runs for Windows; the tests need Windows itself: run `go test ./...` there.

## Android

The CI builds only `debug`. Both need JDK 21 and the Android SDK
(`ANDROID_HOME`) with `platforms;android-37.0`, `build-tools;37.0.0` and the
NDK `30.0.16248370` (`ANDROID_NDK_HOME` pointing to it), plus `cmake`, `make`,
`patch` and `patchelf` for the native helpers.

### Signing

Two keys, never mixed:

- **Debug: one shared key, public on purpose.** `android/debug.keystore`
  (password `android`, alias `androiddebugkey`) is committed, so every debug
  build, on any machine and in the CI, has the same signature and updates any
  other. The debug app is "1loop debug" (`io.oneloop.remote.debug`): it
  installs beside the release app. It is debuggable: anyone with ADB access
  to the phone can read its data. This key never signs a published release.
- **Release: one private key.** It stays out of Git, in
  `android/signing/` on the machine that publishes (`.pem`, `.key`, `.p12`,
  `.jks`, `.keystore` and `android/signing/` are ignored), described by
  `android/signing/release.properties`:

  ```properties
  storeFile=1loop-release.p12
  storePassword=…
  keyAlias=1loop-release
  keyPassword=…
  ```

  `storeFile` is relative to that file; `ONELOOP_ANDROID_SIGNING_PROPERTIES`
  can point to it from elsewhere. Without it, the release APK is unsigned and
  `packaging/android/build.sh release` stops. Installed release apps only
  accept updates signed with this key: keep encrypted backups of it.

## CI secrets

- `ANDROID_SIGNING_BUNDLE`: the release keystore. The CI uses it only for a
  beta, whose release APK installed release apps update to; pull requests
  never receive it. It is base64 of a gzip tar holding exactly
  `1loop-release.p12` and `release.properties`. GitHub never gives a secret
  back: it is not a backup.

  ```bash
  tar -C android/signing -czf - 1loop-release.p12 release.properties | base64 -w0 |
    gh secret set ANDROID_SIGNING_BUNDLE --repo Feur-Inc/1loop
  ```

- `RELEASE_KEY`: `release-key.pem`, the key whose public half is
  `.github/release-key.pub` (and the update key of `internal/update`). The
  CI's release job uses it to sign the alpha's or beta's `SHA256SUMS`, and a
  beta's in-app update manifest, `updates/beta.json`; pull requests never
  receive it:

  ```bash
  gh secret set RELEASE_KEY --repo Feur-Inc/1loop < release-key.pem
  ```

Keep backups of `android/signing/` and `release-key.pem`: installed apps
only accept updates signed with them.

## Publishing a release

This is the maintainer's procedure. Publishing the signed manifest and files
on GitHub Pages makes a new version available to installed apps; it does not
silently install it on users' devices.

1. **Check Pages once.** In the repository's **Settings → Pages**, select
   **Deploy from a branch**, branch **gh-pages**, folder **/ (root)**.
   The site is <https://feur-inc.github.io/1loop/>. This uses GitHub's Pages
   deployment; no custom GitHub Actions CI workflow is required.
2. **Prepare the release.** Run `bash release-prepare.sh` (see
   [the end of a sprint](#the-end-of-a-sprint)): it raises `VERSION` and
   drafts `docs/releases/VERSION.md` from the merged pull requests. Reword
   the notes for users.
   Commit, review and merge the changes, then publish from the intended clean
   source commit. Use the build requirements above and a GitHub account with
   repository, release and Pages publishing access.
3. **Keep the existing signing keys.** Use the same private manifest key that
   matches the public key embedded in installed apps, and the same Android
   APK signing keystore. Android rejects an update signed by another APK key.
   Never commit either private key or an access token.
4. **Run the publisher from the repository root:**

   ```bash
   gh auth login                 # once, if not already authenticated
   GH_TOKEN="$(gh auth token)" \
     RELEASE_KEY=/path/to/existing/release-key.pem \
     bash release.sh
   ```

   Run it on the stable tag the CI created (`git fetch --tags`, then
   `git checkout v0.4.0`): the CI's semantic-release creates the tag and the
   GitHub release ([CONTRIBUTING.md](../CONTRIBUTING.md)), `release.sh`
   never does. It builds all the downloads (the scripts above) with the
   tag's version, signs the manifest, pushes the files to `gh-pages`, and
   adds the release APK to the GitHub release. The results are also kept
   locally in `dist/VERSION/`.
5. **Wait for Pages to deploy, then verify.** Open the release page and
   [`updates/latest.json`](https://feur-inc.github.io/1loop/updates/latest.json). The manifest is a signed envelope, rather
   than plain release notes; let an installed app verify it with
   **Settings → Updates → Check now**. Confirm the offered version and try
   the update. On Android, complete the system install confirmation yourself.

### The end of a sprint

A release closes each sprint. Its version and notes come from the pull
requests merged into `dev` since the last stable tag, so they depend on what
the PRs already carry: a clear title and a type label (`enhancement`, `bug`,
`documentation`).

1. On `dev`, run `bash release-prepare.sh` (or `bash release-prepare.sh
   0.5.0` to choose the version). It picks a **minor** version when a PR
   labelled `enhancement` was merged, a **patch** otherwise, writes it in
   `VERSION`, and drafts `docs/releases/VERSION.md`: a section per label, a
   line per PR, then the previous release's Install section.
2. Reword the draft for users: what changes for them, not how. Merge the
   lines that are one change, drop internal ones (CI, refactors), and place
   the PRs listed under *Also in*, which have no type label.
3. Commit `VERSION` and the notes in a pull request into `dev`, then open
   the pull request from `dev` into `main` and merge it.
4. From `main`, publish with `release.sh` as above. CI keeps building the
   alphas on `dev` meanwhile.

The published files live at `updates/VERSION/`; `updates/latest.json` selects
the release offered to apps. Creating only a GitHub release, or uploading an
APK without updating that signed manifest, does not publish an in-app update.
Do not edit the manifest by hand: its signature must match its contents.
