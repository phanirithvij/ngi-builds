# ngi-builds

Daily Nixpkgs Hydra build status matrix for packages maintained by the `ngi` team (`lib.teams.ngi`), published as a static dark-mode dashboard on GitHub Pages.

## Coverage

- **Channels**: `master`, `nixos-unstable`, `nixos-26.11`, `nixos-26.05` (automatically skipped via `CheckEOL` once retired on Hydra)
- **Architectures**: `x86_64-linux`, `aarch64-linux`, `aarch64-darwin` (`x86_64-darwin` ignored)
- **Lookup strategy**:
  1. Stream `channels.nixos.org/<channel>/store-paths.xz` via `github.com/mholt/archives`
  2. Concurrent `HEAD` requests to `cache.nixos.org/<hash>.narinfo` for remaining store paths
  3. Rate-limited (`1s` interval + backoff) Hydra job lookups only for uncached paths

## Local Usage

Build with Nix (offloading to `makemake` if configured):

```bash
nix build .#hydra-build-status --builders @/home/rithvij/.config/nix/machines/makemake --max-jobs 0
```

Generate a live HTML dashboard + JSON dump:

```bash
nix run .#hydra-build-status -- report --team ngi --verbose --json-out dist/status.json -out dist/index.html
```

Or render HTML from an existing JSON run without re-evaluating:

```bash
nix run .#hydra-build-status -- report -in status.json -out dist/index.html
```

## GitHub Pages Deployment

The workflow [`.github/workflows/pages.yml`](.github/workflows/pages.yml) runs daily at `04:15 UTC` and on manual `workflow_dispatch`.

In repository **Settings → Pages**, set **Source** to **GitHub Actions**. You can optionally override the HTTP `User-Agent` by setting a repository variable named `HYDRA_USER_AGENT`.

### Credits & License

- **Fully LLM coded**; initial Idea from [`imincik/nix-utils`](https://github.com/imincik/nix-utils) (`hydra-build-status.py` and `team-packages.nix`) by Ivan Mincik (`@imincik`), MIT licensed.
- Released into the public domain under [The Unlicense](LICENSE).
