# Tsunagu

Self-hosted backend for manga, light novels, and anime.

Docs: https://moku-project.github.io/docs/tsunagu/overview

```sh
nix develop
cd backend && go run ./cmd/server
```

GraphQL at `http://localhost:6007/api/graphql` (playground at `/api/graphql/playground`).

- `backend/` — Go API server, DB, download queue, media pipelines
- `sandbox/` — JVM extension loader/executor
- `proto/` — shared gRPC contract

## Packaging

- **Arch** — not on the AUR yet, so build it with `makepkg -si`. [`packaging/tsunagu-git`](packaging/tsunagu-git/PKGBUILD) builds the latest commit; [`packaging/tsunagu`](packaging/tsunagu/PKGBUILD) builds the latest tagged release. Either installs `/usr/bin/tsunagu` plus the sandbox jar it needs. [Moku](https://github.com/moku-project/Moku)'s `moku-git` and `moku` PKGBUILDs depend on it to bundle the backend.

  ```bash
  git clone https://github.com/moku-project/Tsunagu
  (cd Tsunagu/packaging/tsunagu-git && makepkg -si)
  ```
- **Nix** — `nix build .#tsunagu` (see `nix/packages.nix`).
- **As an app's child process** — set `TSUNAGU_EXIT_WITH_STDIN=1` and keep a pipe to the server's stdin open. When it closes, including when the app crashes, the server shuts down gracefully, as it does on SIGTERM. This is how Moku desktop avoids leaving an orphaned server on Windows and macOS. It is off by default, because under systemd or Docker stdin is often closed from the start.

## WebUI

Tsunagu can serve the [Moku](https://github.com/moku-project/Moku) WebUI at `/`, so any browser can use it without installing an app.

- **Turning it on** — set `webui_enabled = true` in `tsunagu.toml`, or flip **Settings → Server → Serve the WebUI** in a connected Moku app. It applies straight away, no restart.
- **Automatic** — Tsunagu downloads the `moku-webui-<version>.zip` attached to Moku's releases into `<data_dir>/webui`, checks its sha256 digest, and switches to it without a restart. It checks daily for a newer one (`webui_auto_update`, on by default; the app also has *Check for updates*), keeps the previous version, never downgrades, and never installs a release older than this Tsunagu supports. `webui_release_repo` points it at a fork's releases instead.
- **Your own build** — set `webui_dir` to a folder with a Moku WebUI build (`index.html` at the top) and Tsunagu serves it as-is, never downloading or updating anything. Packages that ship a WebUI set `TSUNAGU_WEBUI_DIR` instead; that also turns serving on until you set `webui_enabled` yourself, and a `webui_dir` in `tsunagu.toml` still wins. On Nix, `tsunagu.withWebUI <build>` wraps the server this way.
- **Access** — the page itself is public; the app signs in through the same password or token as any client. To use it from other devices, bind `http_addr` beyond loopback and set a password first.

## Auth

Two independent, optional gates in front of the API:

- **Static API token** — set `api_token` in `tsunagu.toml`; clients send `Authorization: Bearer <token>` or `?token=`.
- **Password + sessions** — set a password (`setPassword` mutation, or from a connected client's settings). Login via `POST /api/auth/login` returns a 30-day HMAC-signed session token; `GET /api/auth/status` reports whether a password is required. Either credential is accepted independently.

Neither is required for local/loopback use — auth only matters once the server is reachable from outside your machine.

Without either, Tsunagu only answers requests whose `Host` is an IP address, `localhost` (or `*.localhost`, such as Moku desktop's `tauri.localhost`), a single-label or `.local` name, the `public_url` host, or a host from `allowed_origins`. That stops a web page from reaching the server through a domain it points at your machine (DNS rebinding). To reach the server by another name, such as through a reverse proxy, set a password or token, or put the name in `public_url`.

Failed logins are slowed per client address, and setting, changing or turning off the password signs out every session.

## Backups

- **Mihon/Tachiyomi-format export** (`.tachibk`) — `exportMihonBackup`/`importMihonBackup` mutations. Manga/novel library only; anime is never included, since the format has no concept of it.
- **SQLite snapshots** — `createDatabaseBackup`/`deleteDatabaseBackup` mutations, plus automatic scheduled snapshots via `backup_interval_hours`/`backup_retention_count` in `tsunagu.toml`.
- **Restoring a snapshot** — on any Tsunagu, including one built into an app, so a PC's library can move to a phone. Upload it (`POST /api/backups/restore-file`, multipart field `file`) or pick one of the server's own (`restoreDatabaseBackup`), then restart the server. Before opening the database, Tsunagu checks the snapshot (a Tsunagu database, not from a newer version), keeps the database it replaces as `backups/pre-restore-<time>.db` (restore that to undo), and swaps it in. The library, progress, history and tracker links come over; the device keeps its own settings (paths, password, WebUI), extensions and name. Extensions it lacks are listed as not installed, downloads and cached files stay behind, and it gets a fresh sync identity, so pair it with other devices again.

## Moku Sync

Paired instances keep the library, reading progress, bookmarks, folders and reading history in step over the local network. No account, no cloud. Extensions and downloads stay per device; titles whose extension a device lacks are listed in `syncStatus.missingExtensions`.

- **Pairing** — each device needs a name first (`setSyncDeviceName`). One device shows a one-time code (`createSyncPairingCode`); the other previews what will merge (`previewSyncPeer`) and pairs (`connectSyncPeer`). Either side can start a sync after that.
- **Discovery** — instances announce `_moku._tcp` over mDNS and `syncNearby` lists them. Apps that can't open multicast sockets (iOS) browse and advertise natively via the embedded `SetSyncDiscovery`/`SyncAdvert`, and call `SyncWake` on returning to the foreground.
- **Port** — pairing and sync are served on `sync_addr` (default `:6008`), separate from the API. Allow TCP 6008 and UDP 5353 through firewalls, or set `sync_addr = ""` to turn it off. Traffic is plain HTTP, so use Tailscale or HTTPS to sync beyond your own network.
- **History** — `recordReadingSession` stores reading sessions; `readingSessions`, `readingStats` and `Media.resumePoint` read them back, synced like everything else.

## Acknowledgements

Tsunagu's sandbox reimplements the Tachiyomi/Mihon extension API so
third-party manga and anime extensions run unmodified in our own JVM
process, and its backup format is interchangeable with Mihon's. Its overall
shape — a headless JVM extension host exposed to a non-JVM backend — follows
the approach pioneered by Suwayomi.

- **[Mihon](https://github.com/mihonapp/mihon)** (Tachiyomi's successor) — manga extension API and backup format. Apache License 2.0.
- **[Aniyomi](https://github.com/aniyomiorg/aniyomi)** — anime extension API. Apache License 2.0.
- **[Suwayomi](https://github.com/Suwayomi/Suwayomi-Server)** — architectural reference for the sandbox/backend split; no code copied. Mozilla Public License 2.0.
- **[MangaBaka](https://mangabaka.org)** — genres, tags and series details, under [CC BY-NC-SA 4.0](https://mangabaka.org/about/data-license). MangaBaka gathers them from [AniList](https://anilist.co), [MangaUpdates](https://www.mangaupdates.com), [MyAnimeList](https://myanimelist.net) and [Kitsu](https://kitsu.app), each under its own terms.
- **[AniList](https://anilist.co)** — descriptions, genres, tags and alternative titles for matched titles.

See [`NOTICE.md`](NOTICE.md) for exactly which files are adapted from where,
and [`THIRD_PARTY_LICENSES/`](THIRD_PARTY_LICENSES/) for full license texts.

## License

Apache License 2.0 — see [`LICENSE`](LICENSE).
