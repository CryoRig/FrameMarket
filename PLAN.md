# FrameMarket – Plan

A curated catalog of free community apps, tools and utilities for the Steam Frame, integrated into the Steam library as its own section.

All offers are free, permanently. "Market" is just the name.

## 1. Role of FrameMarket

FrameMarket is a **catalog and installer frontend**. It does not decide how offers integrate with the system. Each offer's own installer, as its developer intended, decides that.

FrameMarket's job:

- Show offers inside the Steam library.
- Run the install, update or uninstall steps the offer defines, with progress and confirmations.
- Track what is installed and which version.
- Replace "find the GitHub page, copy and paste commands" with one guided action.

FrameMarket does not create its own Steam shortcuts, change where things are installed, or wrap apps. If an offer creates a Non-Steam entry, its own installer does that.

FrameMarket installs independently and does not require Decky, Framey or any other loader.

## 2. Library experience

**All Games · Great on Frame · Ready to Play · Non-Steam · Soundtracks · FrameMarket**

- Steam-style tiles, controller navigation, search, categories.
- **Discover** and **Installed** views.
- Detail page: description, screenshots, author, source link, badges, permissions, install method.
- Actions only appear if the offer defines them: **Install**, **Update**, **Launch**, **Configure**, **Uninstall**.
- If an offer has no uninstall action, show its manual removal instructions, or state that uninstalling is not supported.

## 3. Badges (two separate axes)

### Frame compatibility (community-run, not Valve's program)

| Badge | Meaning |
|---|---|
| Frame Tested | Confirmed working on a specific offer version and SteamOS build |
| Works with caveats | Works, with known limitations listed |
| Not working | Currently broken (shown as a warning, or hidden) |
| Untested | No confirmed reports yet |

Each badge records the offer version, SteamOS build and test date, so it goes stale when either changes. Avoid the word "Verified" so nobody mistakes it for Valve's program.

### Release stage (set by the developer, only displayed by FrameMarket)

**Alpha · Beta · RC · Stable**

Taken from the upstream source where possible (for example GitHub's pre-release flag or the tag name). Otherwise declared in the offer.

### Info badges

*Needs admin rights*, *Setup wizard*, *Background service*.

## 4. Install methods (one per offer)

| Method | Flow |
|---|---|
| AppImage | Download, verify, place, run the offer's optional post-install step |
| Flatpak | Install a pinned Flathub (or other remote) app, preferably as a user install |
| Archive | Download, verify, extract, run the offer's install step |
| Script | Show what it does, confirm if needed, run with live output |
| Wizard | Prepare, launch the offer's own wizard, check the result afterwards |

Each offer defines:

- Where the source comes from.
- How to install.
- How to detect that it is installed and which version.
- Optionally: update, uninstall, launch and configure actions.
- Required permissions.
- Supported architecture: native `aarch64`, or `x86_64` via FEX (shown as a badge).

The exact format is in section 12.

Platform notes from the device (see section 11):

- AppImages: the Frame has no `libfuse2`, so FrameMarket must handle AppImages that cannot mount (fall back to extract-and-run).
- Admin rights: `sudo` needs a user password, which a stock Frame may not have. FrameMarket must detect this and explain how to set one, rather than fail mid-install.
- Offers should not write to system directories; SteamOS updates can replace them.

## 5. Source pinning

Every catalog entry points to a fixed reference. Any of these is allowed:

- **Release asset** plus checksum.
- **Tag**, saved together with the commit it points to when reviewed. FrameMarket warns or refuses if the tag later moves.
- **Commit SHA**, for projects that do not publish releases.

Never a moving branch and never "latest". An update means a catalog PR that changes the pin. A bot watches upstream repositories and opens those PRs automatically, so maintainers only review and merge.

## 6. Curation (secondary catalog repository)

**Issue (submission or report) → catalog PR → automated checks → maintainer review → merge → published catalog**

- Automated checks: schema valid, pin reachable, checksum matches, artwork present.
- Compatibility reports come in as issues using a template and update badges through PRs.
- Devices fetch a published catalog file; no GitHub account is needed.

Repositories:

- **FrameMarket:** client, installer engine, Steam integration.
- **FrameMarket catalog:** offer definitions, pins, badges, artwork references.

## 7. Trust and safety

- Admin rights are only requested for the specific step that needs them, with a plain explanation first.
- Checksums are verified before anything runs.
- An install record is kept: offer, version, pin, time, result.
- Failures are reported clearly. Cleanup is only promised if the offer defines it.
- The catalog states plainly that "curated" means reviewed, not guaranteed safe.

## 8. Scope of the first version

**In:** independent FrameMarket install, the library tab, browse, search, detail pages, badges, all five install methods, install detection, manual updates, offer-defined uninstall, GitHub catalog pipeline with the update bot.

**Later:** ratings, user accounts, extra catalog sources, automatic background updates.

## 9. Feasibility gate (before building the market)

1. Add the FrameMarket tab without breaking library navigation, and confirm it survives a Steam client update. *(Prototype user service deployed and verified on 2026-12-04. The user confirmed the tab looks good; it renders correctly and automatically reappears after a Steam UI reload. Anchors survived all 8 UI builds of the last 30 days. Client-update persistence still needs testing.)*
2. Install one real offer from that tab and detect it as installed. *(Passed on 2026-12-04 with Full Keyboard 0.20.0: the pinned archive checksum was verified, the upstream user-scoped installer completed, and detection reported `framekeyboard 0.20.0`. The app was not launched, so this is not a compatibility test.)*
3. Remove both the offer and the FrameMarket integration cleanly. *(The offer was removed through its upstream uninstaller from the tab; its launcher and install directory are gone. FrameMarket remains installed for continued development; removing the integration is still open.)*

## 10. Device testing

- Access via SSH from the development PC with password login. No SSH keys or other config changes on the Frame, to keep it as close to stock as possible.
- SSH, the test password and Developer Mode are temporary and will be disabled once SSH access is no longer needed.
- Investigation is read-only first. Before any change: back up affected files and describe the change.
- With the user's approval, the FrameMarket prototype was installed on 2026-12-04 as a user-level binary and systemd service. Removal steps are in [README.md](README.md).
- Visual checks (tab appearance, controller navigation) are confirmed by the user on the headset.

## 11. Findings from the device (2026-12-04)

Test device: SteamOS `0.5.11` (`BUILD_ID=20261201.6121205`), kernel 7.2, `aarch64`, Steam UI changelist `11299077`.

### Steam UI integration is feasible without modifying Steam

- Valve's stock launcher (`/usr/share/deckard/RUNSTEAM.sh`) always starts Steam with `-cef-enable-debugging`. The Steam UI's Chrome DevTools endpoint is on `127.0.0.1:8080` by default, without Developer Mode.
- The whole gamepad/VR UI runs in one page called `SharedJSContext`. The visible panels are SteamVR overlays.
- The library tabs are a plain array built by a single hook and returned as `rgTabs`. Each tab is `{ id, title, renderTabAddon, content, footer }`. Order on the Frame: Great on Frame, All Games (moved first), Installed (hidden on Frame), Favorites, Remote Play, Ready to Play, Collections, Non-Steam (`DesktopApps`), Soundtracks.
- Adding a `FrameMarket` entry after Soundtracks gets Steam's own tab bar, count badge, footer hints and controller navigation. The Decky plugin TabMaster changes library tabs the same way, so there is prior art.
- The Steam UI is bundled with Vite as native ES modules. There is no webpack module registry (as Decky uses on Steam Deck) and no global `React`/`SP_REACT`. Internal functions cannot be replaced through module exports.

### Live test result (2026-12-04, non-persistent)

Injected via the DevTools endpoint into `SharedJSContext`, no files changed:

- Found the library tabs component (a React `memo` component whose source contains `rgTabs` and `SetLastLibraryTab`) in the live React tree.
- Replaced its render function with a wrapper that calls the original, then appends the FrameMarket tab to the `tabs` prop of Steam's Tabs element. While FrameMarket is active, the wrapper also sets `activeTab` (otherwise the original code jumps back to the first tab) and hides the VR filter bar.
- Result: tabs rendered as **All Games · Great on Frame · Ready to Play · Non-Steam · Soundtracks · FrameMarket**. The route `/library/tab/FrameMarket` works. The label uses the same Steam CSS class as the native tabs. The content renders in the main `SteamVR` window.
- Confirmed on the headset: the tab looks native, switching to and from it works with controller and pointer, the content shows, nothing froze. Removed afterwards; the library returned to its original state.
- Known side effect: Steam remembers the first tab instead of FrameMarket as "last library tab". The real implementation should handle this.
- Steam's UI uses React 19. Elements FrameMarket creates must use React's own element marker (copied from an element Steam rendered), otherwise React rejects them (minified error #525).
- Solved (see "Stable anchors"): the component can be found through the UI chunk's module scope without the library being mounted, so the service can patch it right after the Steam UI loads. It must re-apply after every Steam UI reload.

### Stable anchors and update frequency

Valve documents no extension API for the Steam UI, and there is no `SteamClient.*` call for library tabs. What stays stable is what Steam itself depends on:

| Anchor | Why it stays stable | Present in all 8 builds |
|---|---|---|
| Property names `rgTabs`, `SetLastLibraryTab`, `GetLastLibraryTab`, `onShowTab`, `canBeHeaderBackground`, `belowHeaderTabsContent` | Object properties and method names are not minified. | yes |
| Localization keys `#LibraryTab_NonSteam`, `#LibraryTab_Soundtracks`, ... | Shared with translators; renaming them breaks all translations. | yes |
| Tab ids `AllGames`, `DesktopApps`, `Soundtracks`, ... | Stored as the user's last library tab; renaming breaks saved state. | yes |
| Route builder `GamepadUI.Library.Tab` (`/library/tab/:id`) | Used for navigation and deep links. The path is built from a template, so match the property path, not the literal URL. | yes (the literal `/library/tab/` never appears) |
| Chunk file name `chunk~5ad53110ba.js` | Since the Vite switch: first 10 hex characters of SHA-256 of the source path `src/js/ui/index.tsx` (verified). Changes if Valve moves the file. | **no**: the code was in `sp.js` until 2026-11-19 |

**Last 30 days (2026-11-04 to 2026-12-04).** Source: [SteamTracking](https://github.com/SteamDatabase/SteamTracking) (`ClientExtracted/steamui`). Its latest build (11299077) is exactly the build running on the Frame.

| UI changelist | Date | File | Tabs hook | Tabs component | Anchors present |
|---|---|---|---|---|---|
| 11211113 | 2026-11-06 | `sp.js` (webpack) | `Zm` | `_m` | all |
| 11216018 | 2026-11-07 | `sp.js` | `Zm` | `_m` | all |
| 11217542 | 2026-11-07 | `sp.js` | `Zm` | `_m` | all |
| 11221496 | 2026-11-10 | `sp.js` | `Ym` | `qm` | all |
| 11229305 | 2026-11-12 | `sp.js` | `Ym` | `qm` | all |
| 11255874 | 2026-11-19 | `chunk~5ad53110ba.js` (Vite) | `V8r` | `q8r` | all |
| 11272995 | 2026-11-25 | same chunk | `G8r` | `Z8r` | all |
| 11299077 | 2026-12-03 | same chunk | `r5r` | `l5r` | all |

- **8 Steam UI builds** in 30 days, about two per week, on the channel SteamTracking follows. A device on stable gets fewer. This development Frame switched between beta, publicbeta and stable, and installed new client versions on 2026-11-20 and 2026-12-03 (`logs/bootstrap_log.txt`).
- **Minified names changed 4 times** (in 4 of 7 updates). The Tabs element component also changed (`B6` to `z6`).
- **On 2026-11-19 Valve switched the Steam UI bundler from webpack to Vite.** The file layout changed completely. Webpack-registry approaches like Decky's stopped working on this build, while every content anchor survived.
- FrameMarket therefore never uses minified names or file names. It identifies code by content: a React `memo` component whose source contains `rgTabs` and `SetLastLibraryTab`. Both were present in all 8 builds.
- A CI job can rerun this check against every new SteamTracking build, so a break is noticed before users report it.

### Finding the component without the library being open

- `import()` of the already loaded UI chunk returns the live module (no second copy).
- Via the DevTools protocol, any exported function of that chunk exposes `[[Scopes]]`, which includes the chunk's whole module scope (21,242 variables in build 11299077).
- Searching the scope's objects for a React `memo` component whose source contains `rgTabs` and `SetLastLibraryTab` finds the tabs component (`l5r`) directly. Tested read-only on the device, with no dependency on the library being mounted.
- Not available on the Frame: React DevTools hook, global `React`, module exports leading to the library.
- Production must not look up the chunk by name (`chunk~5ad53110ba`). It scans the already loaded modules (`performance` resource entries) and selects the one whose scope contains the anchor component.

### Resulting integration architecture

- **Prototype implemented and running:** a Go service under `~/.local/bin/framemarket`, managed by `systemd --user`. It waits for the `SharedJSContext` target, connects only to `127.0.0.1:8080`, and polls for Steam UI reloads.
- The service scans loaded same-origin JavaScript resources for the `rgTabs` and `SetLastLibraryTab` anchors, imports the matching module, inspects its scope over CDP, then patches the library component. It does not depend on the chunk's minified name.
- The prototype appends a placeholder tab and re-applies after a Steam UI reload. The service, rendered tabs and automatic re-injection were verified on the Frame on 2026-12-04.
- The current test UI has one pinned offer, not a catalog browser. The general offer schema, catalog loading and other install methods are not implemented yet.
- The test offer is Full Keyboard for Steam Frame 0.20.0, release tag `0.20.0`, source commit `919bdfe8ca1091c84a9dc71f18e6672c12b40e61`, archive size 63,737,944 bytes, SHA-256 `6ee0436bbc4d7ecd3b3cf306a8ef7d9511d3f5b8ec42f0d43c2bfafc5c172fa3`. The archive contains no links; extraction rejects traversal paths and non-regular entries.
- From the tab, Install downloads that exact archive, verifies its checksum, extracts it, and runs its upstream `install.sh`. The upstream script installs under the user's home, adds its launcher and desktop entry, and does not enable autostart or modify Steam files. Detection runs the launcher's `--version`; Uninstall runs the upstream script with `--yes`, preserving user settings.
- The end-to-end install, detection and upstream uninstall were verified on 2026-12-04. The offer was not launched, so its compatibility badge remains Untested.
- Offer content uses Steam's React hooks to refresh on clicks and progress changes, not navigation back to the same tab. Install and Uninstall now show a disabled "Working..." state immediately (5 ms in on-device DOM measurements). The existing three-second service action polling interval is unchanged.
- **Next stage:** package the FrameMarket UI and replace the placeholder content. The UI bundle will wrap the library tabs component's render function and can reuse Steam's components where appropriate.
- Later, the same service can run offers' install/update actions and talk to the UI over a local-only channel.
- Steam's code is minified and names change with every client update. FrameMarket finds its hook points by content using the stable anchors above. If an anchor is missing it injects nothing and fails safely, without breaking the library.
- Nothing in Steam's or the system's files is modified. Uninstalling the service and restarting Steam fully removes the integration.

### Risks

- Valve could remove `-cef-enable-debugging` from the stock launcher. **Accepted for now**; an alternative will be worked out if it happens. One candidate is the `.cef-enable-remote-debugging` flag file Decky uses on Steam Deck, but that changes the Steam directory.
- Every Steam UI build (8 in the last 30 days, including a bundler switch) can change the UI. The content anchors survived all of them. A CI check against SteamTracking runs on each new build, and FrameMarket fails safely (injects nothing) if an anchor is missing.
- The debugger port gives full control over the Steam UI. FrameMarket must only connect locally and never expose it.

### Device state notes

- This test device has Developer Mode features enabled (`steamos-devkit-service`, `socat` proxies exposing the debugger on ports 8081 and 8088 to the network). These are only for development and will be disabled together with SSH and the test password when no longer needed. FrameMarket must not depend on them.
- The FrameMarket prototype currently runs as `framemarket.service` for user `steamos`. The service connects only to loopback port 8080. Remove it with the steps in [README.md](README.md).
- No Decky, Framey or other loader is installed.
- Available: Python 3.14, Flatpak 1.16 with Flathub, `bwrap`, `pkexec`, `fusermount3`, FEX-Emu in the Steam library (x86 binaries are not registered to run through it automatically). Not available: Node.js, `libfuse2`.
## 12. Offer format and catalog workflow (draft for review)

Implementation status (2026-12-05): the catalog repository
[CryoRig/FrameMarket-Catalog](https://github.com/CryoRig/FrameMarket-Catalog)
publishes `catalog.json` and `catalog.sig` to
`https://cryorig.github.io/FrameMarket-Catalog/` on every push to `main`. The
sequence is the commit timestamp. The publish workflow refuses a key that does
not match the pinned public key (`dYf+pcg4qMRrRNf3YER/DsA9yZ8NP6EmszQ41gxUE98=`)
and a sequence older than the live one. The catalog workflows run this
repository's `cmd/offercheck`, `cmd/catalogbuild` and `cmd/catalogverify` pinned
to a commit (`FRAMEMARKET_TOOLS_VERSION`).

On the device, the service:

- fetches the catalog at startup and then hourly (every 5 minutes after a failure);
- verifies it against the built-in public key and rejects a lower sequence;
- caches the last accepted catalog in `~/.local/state/framemarket/`;
- renders every offer with a compatibility badge for the device's SteamOS `VERSION_ID` and blocks install only for a known `broken` report or an installed conflicting offer;
- replaces an outdated injected tab script after a service update.
- rechecks install detection approximately every 15 seconds without requiring a catalog change, so external installs and removals update the listing; unchanged results preserve action feedback and script previews.

The client supports archive installs, AppImage placement under the user's home
directory, pinned script assets with an in-tab preview, and user-scoped Flatpak
install/update/detect/uninstall at a pinned commit. Wizard offers can stage a
pinned asset, run preparation steps and launch the offer's setup command. The
Full Keyboard 0.20.0 AppImage wizard was visibly tested on the Frame and exited
successfully; the app was already installed from the archive, so a clean install
was not tested. Direct launch worked, so the FUSE fallback was not exercised on
device (its retry behavior is covered by unit tests).

### Catalog repository layout

```
offers/<offer-id>/offer.yaml     offer definition (one per offer)
offers/<offer-id>/compat.yaml    compatibility reports, drives the badge
offers/<offer-id>/art/           icon, capsule, hero, screenshots (reviewed copies)
schema/offer.schema.json         validates offer.yaml
.github/ISSUE_TEMPLATE/          submit offer, compatibility report, problem report
.github/workflows/               validate (PRs), publish (main), update bot (scheduled)
```

- Offers are YAML so humans can review them easily. The published catalog is a single `catalog.json`, so the device needs no YAML parser.
- `offer-id` is permanent (for example `de.example.frametool`). Renaming or moving to a fork means a new offer linked by a replacement (see "Replacements").

### Offer definition

Example of a script-based offer pinned to a tag:

```yaml
schema: 1
id: io.github.someone.frametool
name: Frame Tool
summary: One sentence shown on the tile.
description: |
  Longer Markdown text for the detail page.
author: { name: Someone, github: someone }
license: MIT
homepage: https://github.com/someone/frametool
categories: [utility]
arch: aarch64                 # aarch64 | x86_64 (runs via FEX, shown as badge)
stage: auto                   # auto (from GitHub pre-release flag / tag) | alpha | beta | rc | stable

version: 1.4.2
source:
  type: tag                   # release | tag | commit | flatpak
  repo: someone/frametool
  tag: v1.4.2
  commit: 3f9c2e1d...         # required for tag and commit pins, checked by FrameMarket
  files:
    - name: frametool-1.4.2-aarch64.tar.gz
      url: https://github.com/someone/frametool/releases/download/v1.4.2/frametool-1.4.2-aarch64.tar.gz
      sha256: 9b1d...
      size: 1843200

install:
  method: archive             # appimage | flatpak | archive | script | wizard
  file: frametool-1.4.2-aarch64.tar.gz
  steps:
    - explain: Installs Frame Tool into your home folder and adds it to the Steam library.
      run: [bash, install.sh, --prefix, "${HOME}/.local"]
      cwd: "${WORKDIR}"

detect:
  type: file                  # file | flatpak | command
  path: "${HOME}/.local/bin/frametool"
  version:
    run: ["${HOME}/.local/bin/frametool", --version]
    match: 'frametool (\S+)'

actions:                      # every action is optional
  uninstall:
    steps:
      - run: [bash, "${HOME}/.local/share/frametool/uninstall.sh"]
  launch:
    run: ["${HOME}/.local/bin/frametool"]
  configure:
    run: ["${HOME}/.local/bin/frametool", --settings]
  # update: if omitted, an update is "install the new pin over the old one"

permissions:
  admin: false                # true requires an explanation and extra review
  background_service: false
  downloads_during_install: false   # true if the offer's own steps fetch more files
  notes: Writes to ~/.local and ~/.config/frametool.
```

Rules:

- Commands are argument lists, never shell strings built by FrameMarket. If an offer needs a shell, its own script provides one.
- Only a fixed set of variables is expanded: `${HOME}`, `${WORKDIR}` (temporary folder holding the downloaded and extracted files), `${VERSION}`, `${OFFER_DATA}` (FrameMarket's per-offer folder for records and logs).
- Each step can set `admin: true`. FrameMarket shows `explain` first and asks before that step only.
- Files are downloaded and their SHA-256 is checked before anything runs. Script files from a repository are fetched at the pinned commit, never from a branch.
- `uninstall` can be steps, `manual: "instructions"` (shown to the user) or `unsupported: true`. Flatpak offers get uninstall automatically.

### Lifecycle and replacements

An offer can point to its successor, for example when a project moves to a maintained fork or a new home (`io.github.someone.frametool` → `io.gitlab.someone.frametool`). The purpose is to move users to where the software lives now. It is not a recommendation to switch to different software.

```yaml
# offers/io.github.someone.frametool/offer.yaml (old)
status: replaced              # active (default) | replaced | withdrawn
replaced_by:
  id: io.gitlab.someone.frametool
  reason: Project moved to GitLab; the GitHub repository is archived.
  date: 2026-12-04

# offers/io.gitlab.someone.frametool/offer.yaml (new)
replaces:
  - id: io.github.someone.frametool
    takeover: in_place        # in_place | reinstall | manual
    notes: Same install path and settings; the update simply continues.
```

- Both sides must agree: CI requires that `replaced_by` and `replaces` point at each other and that both ids exist.
- `takeover` says how an existing installation moves over:
  - `in_place`: the new offer's `detect` recognizes the old installation. FrameMarket moves the install record to the new id and offers the new offer's update.
  - `reinstall`: uninstall the old offer, then install the new one.
  - `manual`: the notes explain what to do.
- On the device, users with the old offer installed see a notice: "Frame Tool moved to a new home", with the reason and a button. Nothing switches without the user confirming.
- Replaced and withdrawn offers stay in `catalog.json` so installed copies can still show the notice. They are hidden from Discover. A replaced offer that is not installed redirects to its successor.
- Chains are followed (A → B → C). CI rejects loops.

### Method-specific fields

| Method | Fields |
|---|---|
| appimage | `file`, `target` under `${HOME}` (for example `${HOME}/Applications/Tool.AppImage`), optional `steps` after placing it. Launch integration remains offer-defined. |
| flatpak | `source.remote` (optional HTTPS repository URL), `install.remote` (configured remote name; defaults to Flathub unless a URL is supplied), `app` (for example `org.example.App`), optional `branch`, `commit` (required pinned Flatpak commit), `scope: user`. Install, update, detect and uninstall are handled by FrameMarket through `flatpak`. |
| archive | `file`, optional `strip_components`, `steps` run inside `${WORKDIR}`. |
| script | `file` (downloaded asset whose size and checksum are verified), `steps`. The offer card can show the pinned script before installing. |
| wizard | optional pinned `file` and/or preparation `steps`, plus a `run` command for the offer's setup wizard; `detect` decides whether setup succeeded. The command runs as the service user and inherits its desktop-session environment. If the command directly runs the pinned `.AppImage` and FUSE is missing, FrameMarket retries with `--appimage-extract-and-run`. Full Keyboard's GUI was visibly tested on device on 2026-12-05; the FUSE retry was not needed. |

### Detection

- `file`: a path exists, optionally with a version command.
- `flatpak`: the requested app branch is detected with `flatpak list`; the installed commit comes from `flatpak info`.
- `command`: a command exits successfully, optionally with a version pattern.
- FrameMarket also keeps its own install record (offer, version, pin, date, result). Detection wins if they disagree, for example when the user removed an app by hand.

### Compatibility reports (`compat.yaml`)

```yaml
reports:
  - status: tested            # tested | caveats | broken
    version: 1.4.2            # offer version
    steamos: 0.5.11           # VERSION_ID from /etc/os-release (semver)
    build: "20261201.6121205" # optional: BUILD_ID, informational
    steam_client: "1796257707" # optional: Steam client version, informational
    date: 2026-12-04
    notes: Controller input works, keyboard needs the overlay.
    report: 42                # issue number

incompatible_with:            # optional
  - id: io.github.other.overlaytool
    reason: Both replace the system keyboard; the second one breaks input.
    report: 57
```

**Badge matching on the device.** FrameMarket reads the installed SteamOS version (`VERSION_ID`, for example `0.5.11`) and the offer version, then:

1. If a report matches both the offer version and the installed SteamOS version, show it as the badge: Tested, Caveats or Broken. If there are several, show the newest.
2. Otherwise show "Untested on SteamOS 0.5.11" with the closest known result as a hint, for example "Tested on 0.5.10".
3. Install is allowed unless a breaking issue is known. A `broken` report counts as known for its SteamOS version and newer ones, until a newer report for that offer version says otherwise. A broken offer shows the reason and the report link instead of the Install button.

Matching uses the SteamOS version, not the Steam client version. The client changed 8 times in 30 days, so client-keyed badges would almost always say "Untested". The client version is still recorded for diagnosis.

**Incompatible offers.**
- `incompatible_with` is optional. Entries apply in both directions: the catalog build adds the reverse entry to the other offer.
- Before installing, FrameMarket checks for installed incompatible offers (using `detect`). If it finds one, it shows the reason and asks for confirmation. This is a warning, not a block.
- CI checks that the referenced ids exist.

Reports arrive through an issue form. A maintainer (or a bot after approval) turns them into a PR.

### Workflow

1. **Submit:** a developer or user opens a "Submit offer" issue (repo URL, method, short description), or sends a PR with `offer.yaml` directly.
2. **PR checks (automated):**
   - schema valid, `id` unique and unchanged;
   - pin resolves; a tag still points to the recorded commit;
   - every file downloads and matches `sha256` and `size`;
   - referenced repository scripts exist at the pinned commit;
   - Flatpak ref exists for `aarch64` (or `x86_64` if declared);
   - artwork present with the required sizes;
   - no `latest` or branch URLs.
3. **Review:** a maintainer reads the scripts and steps. Offers with `admin: true` or `background_service: true` get a label and need a second maintainer.
4. **Merge → publish:** a workflow builds `catalog.json` (all offers, compatibility data and artwork URLs at the published commit), signs it and publishes it to GitHub Pages.
5. **Update bot:** a scheduled workflow checks each offer's upstream for a newer release, tag or commit (depending on `source.type`), computes the checksums, sets the stage and opens a PR. Maintainers only review and merge. To keep outdated PRs from piling up:
   - There is at most one bot PR per offer, on branch `bot/update/<offer-id>`.
   - A PR counts as **untouched** while every comment, review, label, commit and edit comes from a bot or AI account. Bots are accounts with type `Bot`; AI accounts are a configurable list, for example Copilot.
   - **Untouched PR:** if upstream has an even newer version, the bot updates the branch, title and body in place. If the update is no longer valid (the tag was deleted or moved, the release was withdrawn, or the offer was merged or changed another way), the bot closes the PR with a short comment.
   - **Touched PR:** once a human has interacted, the bot never changes or closes the PR. It adds at most one comment ("v1.5.0 is now available") and opens no further PR for that offer while this one is open.
6. **Withdraw:** `status: withdrawn` with a reason. Devices that have it installed show a warning; it disappears from Discover.
7. **Replace:** `status: replaced` plus `replaced_by` (see "Lifecycle and replacements").

### Catalog trust on the device

- `catalog.json` is signed (Ed25519). The public key is built into FrameMarket, so a hijacked download location cannot inject offers.
- The catalog has an increasing sequence number. FrameMarket refuses an older catalog than the one it already has.
- The signature chain covers everything: signed catalog → pinned commit and checksums → files.

## 13. Decisions

- **Service language: Go** (decided 2026-12-04). A single static `linux/arm64` binary, cross-compiled from Windows, independent of the system Python.
- **Wizards: experiment.** Offer developers choose their wizard style. When picking the first test offers, include several wizard styles (GTK/Qt window, terminal, browser-based) and work out how each is shown in the headset.
- **Wizard test candidate:** Full Keyboard 0.20.0's AppImage installer. The downloaded asset matched GitHub's release API SHA-256; its GUI appeared on the Frame and the user completed the wizard successfully on 2026-12-05. The app was already installed at version 0.20.0, so this did not test a clean install. The direct launch succeeded without exercising the FUSE retry.
- **Catalog hosting: GitHub Pages only** (decided 2026-12-04). The catalog repo serves `catalog.json`, its signature and the reviewed artwork. No release-asset fallback and no custom domain for now. If hosting ever has to move: release a FrameMarket update that supports both locations, then switch over.
