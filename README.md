# FrameMarket prototype

This Go prototype runs as a `systemd --user` service on Steam Frame. It connects
only to the local Steam UI debugger at `127.0.0.1:8080`, finds the library tabs
component by source anchors, and adds a FrameMarket tab. Offers come from the
signed catalog published by
[CryoRig/FrameMarket-Catalog](https://github.com/CryoRig/FrameMarket-Catalog)
on GitHub Pages. The service verifies it against the built-in Ed25519 public key
in [catalog_client.go](catalog_client.go), rejects catalogs older than the last
accepted one, and caches that one in `~/.local/state/framemarket/`. Downloads are
SHA-256 verified before use. The installer supports archives, user-scoped
AppImages and pinned scripts; scripts can be previewed in the tab before install.
It also installs, updates to pinned commits, detects and removes user-scoped
Flatpaks, and can launch an offer-provided setup wizard. Each offer's own
user-scoped install and uninstall steps are run.
Action buttons immediately show a busy state and disable repeat clicks; the
service picks up queued actions on its existing three-second polling cycle.
Installed states are rechecked approximately every 15 seconds, including changes
made by external installers or removal outside FrameMarket. Unchanged detection
does not clear action feedback or script previews, and running actions are skipped.

Run `go test ./...` and `go vet ./...` before building. The embedded UI regression
test also uses Node.js when available (otherwise that test is skipped).

Validate the provisional offer fixture and its compatibility data with:

```powershell
go run ./cmd/offercheck testdata/catalog/offers
```

Build a signed, sequence-numbered catalog by setting
`FRAMEMARKET_CATALOG_PRIVATE_KEY` to a base64-encoded Ed25519 private key and
running:

```powershell
go run ./cmd/catalogbuild --offers testdata/catalog/offers --sequence 1 `
  --out catalog.json --signature-out catalog.sig
```

Keep the private key in a secret store; never commit it. The generator prints
the corresponding public key; `--expect-public-key` makes it fail if the key does
not match. Verify a local or published catalog with:

```powershell
go run ./cmd/catalogverify `
  --catalog https://cryorig.github.io/FrameMarket-Catalog/catalog.json `
  --signature https://cryorig.github.io/FrameMarket-Catalog/catalog.sig `
  --public-key dYf+pcg4qMRrRNf3YER/DsA9yZ8NP6EmszQ41gxUE98=
```

The catalog repository runs these commands pinned to a commit of this repository
(`FRAMEMARKET_TOOLS_VERSION` in its workflows); bump that commit there after
changing them here.

## Build

Cross-compile from Windows with Go installed:

```powershell
$env:GOOS = "linux"
$env:GOARCH = "arm64"
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w" -o framemarket .
```

Upload `framemarket` and [the service unit](packaging/framemarket.service) to
the Frame as `~/.local/bin/framemarket` and
`~/.config/systemd/user/framemarket.service`, then run:

```sh
systemctl --user daemon-reload
systemctl --user enable --now framemarket.service
```

View logs with `journalctl --user -u framemarket.service -f`.

## Remove from the Frame

```sh
systemctl --user disable --now framemarket.service
rm ~/.local/bin/framemarket ~/.config/systemd/user/framemarket.service
rm -r ~/.local/state/framemarket
systemctl --user daemon-reload
```

The in-memory tab patch is removed when the Steam UI restarts. The service does
not modify Steam or system files.

## License

FrameMarket is licensed under the [GNU General Public License v3.0](LICENSE).
Offers listed in the catalog keep their own licenses.
