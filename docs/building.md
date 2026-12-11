# Building from source

Building TabletDeck yourself gives you the same programs as a [release](install.md), from code you can read first. On a Mac it has one more advantage: signed with your own certificate, macOS keeps its permissions (Screen Recording, Accessibility, Calendars) across updates.

Get the code first:

```bash
git clone https://github.com/Eguerraa/TabletDeck.git
cd TabletDeck
```

Every build needs [Go](https://go.dev/dl/), at the version in `go.mod` or later.

## Mac

You also need the Xcode command line tools (`xcode-select --install`) for the Swift helpers and the app.

**Optional, but worth it: a free signing certificate.** Without one, the build is signed ad hoc and macOS asks for its permissions again after every rebuild. With one, it remembers them.

1. Install Xcode from the App Store and open it.
2. Xcode → Settings → Accounts, add any Apple ID (a free one works).
3. Select it, click **Manage Certificates**, then **+** → **Apple Development**.

`scripts/sign.sh` finds the certificate by itself. If you have more than one, set `TABLETDECK_SIGN_ID` to the one you want (`security find-identity -v -p codesigning` lists them).

Then pick one of these:

- **The app, like a release.** `scripts/build-mac-app.sh --release` builds `dist/TabletDeck.app` with the hub and helpers inside it, for Apple silicon and Intel. `scripts/build-mac-dmg.sh` then packs it into `dist/TabletDeck-<version>-macos.dmg`, the disk image a release has. Drag the app to Applications and open it; on first launch it asks whether this Mac is the hub or an agent, as described in [Installing a release](install.md#mac).
- **From the source folder, for development.** `scripts/autostart.sh install` builds the hub and helpers into `bin/`, signs them and starts the hub at login. It reads `hub.json` in the project folder. Run it again after pulling changes. `scripts/build-mac-app.sh` adds the admin window and menu bar icon on top. [Getting started](getting-started.md) covers this setup.

Use one or the other on a machine, not both: they install the same login item.

## Windows

You need Go and the free [Visual Studio Build Tools](https://visualstudio.microsoft.com/visual-cpp-build-tools/) with **Desktop development with C++**. In PowerShell, from the project folder:

```powershell
go build -trimpath -ldflags "-s -w" -o out\tabletdeck.exe .\cmd\tabletdeck
.\helpers\mirror-windows\build.cmd
.\helpers\system-windows\build.cmd
Copy-Item helpers\mirror-windows\tabletdeck-mirror.exe, helpers\system-windows\tabletdeck-system.exe, scripts\windows\install.ps1, scripts\windows\uninstall.ps1 out\
```

The `out` folder then holds the same files as the Windows release zip. Install from it with `install.ps1` as in [Installing a release](install.md#windows-an-agent), or by hand as in [Installing the agent on Windows](windows.md).

**The Windows app** (hub, admin window and tray icon) needs [Inno Setup](https://jrsoftware.org/isinfo.php) 6 as well, for the installer:

```powershell
go build -trimpath -ldflags "-s -w" -o out\app\tabletdeck-hub.exe .\cmd\tabletdeck
.\packaging\windows\resources.cmd            # icon, manifest and version for TabletDeck.exe (optional)
$env:CGO_ENABLED = "0"; go build -trimpath -ldflags "-s -w -H windowsgui" -o out\app\TabletDeck.exe .\cmd\tabletdeck-admin
Copy-Item helpers\mirror-windows\tabletdeck-mirror.exe, helpers\system-windows\tabletdeck-system.exe, LICENSE out\app\
& "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe" packaging\windows\TabletDeck.iss
```

The installer lands in `out`. The admin app on Windows is pure Go (it uses [go-webview2](https://github.com/jchv/go-webview2)), so `TabletDeck.exe` also cross-compiles from a Mac or Linux machine with `GOOS=windows CGO_ENABLED=0`; only the icon resource and the installer need Windows.

`tabletdeck.exe` can also be built on a Mac or Linux machine: `GOOS=windows GOARCH=amd64 go build -o tabletdeck.exe ./cmd/tabletdeck`. The two C++ helpers can't; they need the Microsoft compiler. `tabletdeck-system.exe` also uses C++/WinRT, which comes with the Windows SDK in the Build Tools.

## Linux

```bash
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o tabletdeck ./cmd/tabletdeck
```

Then follow [Installing a release](install.md#linux-hub-or-agent) from the `cp tabletdeck ~/.local/bin/` step; the service files are in `scripts/linux`.

## Version number

Builds from source call themselves `dev` unless you set one: add `-X main.version=2026.12.1` inside `-ldflags`, or set `VERSION=2026.12.1` before `scripts/build-mac-app.sh`. `tabletdeck version` prints it.

## How a release is made

Pushing a tag such as `v2026.12.1` runs [.github/workflows/release.yml](../.github/workflows/release.yml) on GitHub Actions. It first runs the same checks as a pull request ([ci.yml](../.github/workflows/ci.yml): `gofmt`, `go vet` and the tests on Linux, Windows and macOS) and publishes nothing if they fail. It builds the Mac app on a macOS runner, the Windows agent and capture helper on a Windows runner and the Linux binaries on Ubuntu, runs the hub and agent once (`tabletdeck version` on Linux, Windows and the Mac) and checks the rest are built for the right processors (`lipo -archs` on every program in the Mac app, `file` on the Linux arm64 binary), then publishes them with `SHA256SUMS.txt` and a build attestation for each file as a GitHub Release, using the CHANGELOG section of that version as the notes. Runner images, Inno Setup and the actions are pinned to fixed versions in the workflow; Dependabot proposes action updates once a month. The same workflow can be started by hand from the Actions tab to build without publishing.

```bash
git tag v2026.12.1
git push origin v2026.12.1
```
