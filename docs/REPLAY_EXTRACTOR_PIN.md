# Reproducible replay extractor pin

The Linux amd64 static extractor used by the site's offline async acceptance run
is built from coach source commit
`aa67b52d70d43a8dd2057fadb59061c4532f69ea`, based on merged main
`2ef250f73b6459ea0cdc0c593a9e85de2e1d6aee`.

Measured local binary SHA-256:

```text
e7de32e0c115618d0f17dc7074c55f1a66037eabec9ddef6f9db623d5ce4c18c  dota-extract
```

This is a locally built artifact checksum, **not** a pushed image or registry
digest. Two local builds (before and after committing the same source) produced
the same bytes. No image was built/pushed and no official replay CDN was probed.
The site acceptance run injected the already-held 908 compressed bytes.

Reproduce from a clean checkout of the pinned source:

```bash
scripts/build-replay-extractor.sh /tmp/replay-extractor
cd /tmp/replay-extractor
sha256sum -c dota-extract.sha256
file dota-extract
```

The script fixes Go `1.27.3`, `CGO_ENABLED=0`, `GOOS=linux`, `GOARCH=amd64`,
`-mod=readonly`, `-trimpath`, `-buildvcs=false`, and empty build ID, and strips
symbols/debug tables. Go module versions/checksums remain pinned in `go.mod`
and `go.sum`. Use the same Go toolchain; dependency/toolchain caches or an
approved module mirror are needed on an offline build host. No CDN replay
access is part of the build.

The output includes `dota-extract.sha256` and `build-source.txt`. Verify both
against the reviewed pin before supplying the binary as the site's
`Dockerfile.replay-worker` `EXTRACTOR_PATH` build argument. Store the source
commit and binary SHA separately from the eventual container image digest.
The build script refuses a dirty extractor source tree so `source_commit` cannot
label a modified working copy as a clean HEAD. Changing Go, dependencies, flags or source requires a fresh measured SHA and
contract tests; never silently replace a pinned binary.

Uncompressed input is reported as `format: raw`, aligned with the site enum.
Older binaries emitting `dem` are normalized by the site adapter. zstd/bzip2
content sniffing remains independent of filenames. Existing tests plus the raw
format assertion exercise this contract. Trace v4 retains extractor match ID,
slot/hero metadata and horn-relative pause-adjusted clock semantics.

Validation: `go test ./...` in `packages/coach/go`; script build and checksum
comparison; the site offline submit/worker QA against existing 908 bytes.

## Trace v5 changelog (unpinned source changes)

The measured SHA-256 above (`e7de32e0...`) remains the pinned **v4** binary
checksum from `aa67b52d70d43a8dd2057fadb59061c4532f69ea`; update that pin only
after running `scripts/build-replay-extractor.sh` on the merged v5 commit with
Go `1.27.3` and recording the fresh measured SHA-256.

Extractor v5 (`tacticalVersion = 5`, backward-compatible with v4 fields) adds:

- **Live lane creep wave fronts (`trace/waves.jsonl`)**: 1 Hz sampling of alive
  `CDOTA_BaseNPC_Creep_Lane` / `CDOTA_BaseNPC_Creep_Siege` entities classified
  into `top` / `mid` / `bot` corridors with leading cluster `{ x, y, count }`
  (or `{ count: 0 }` when `t >= 0` and 0 creeps are alive on that side; omitted
  pre-horn when absent).
- **Hero economy, buyback & facet fields (`trace/states.jsonl`)**: `xp`
  (`m_iCurrentXP`, fallback `CDOTA_Data*` `m_iTotalEarnedXP`), `reliable_gold`,
  `unreliable_gold`, `buyback_cd` (pause-adjusted remaining seconds from
  `m_flBuybackCooldownTime`), and `facet` (`m_iSelectedHeroVariant` /
  `m_nSelectedHeroFacet` / `m_iHeroFacetKey`), staying `null` when unknown.
- **v4 gap fixes (`trace/states.jsonl`)**: keeps learned `special_bonus*`
  talents when `m_iLevel > 0` (filtering unlearned talents) and expands
  `m_hItems` from 17 to 18 slots to capture slot 17 (neutral enchantment), and
  `m_vecAbilities` to 32 slots.
- **Macro & objective events**: keeps non-hero `DOTA_COMBATLOG_DEATH` for
  `npc_dota_roshan`, `npc_dota_miniboss`, and `npc_dota_courier`; emits
  `DOTA_RADAR_ALERT` (from `CDOTAUserMsg_RadarAlert`, with `x`/`y` kept `null`),
  `DOTA_SCAN` (from `DOTA_UNIT_ORDER_RADAR` unit orders with coordinates), and
  `DOTA_GLYPH` (on `CDOTAGamerules` glyph cooldown transitions); adds ward
  deletion `hp` and `max_hp` to `trace/wards-native.jsonl`; adds building `x`,
  `y`, and `max_hp` to `trace/objectives.jsonl`.
- **CLI `--trace-only` flag** (default `false`): omits legacy `heroes.jsonl`
  and `wards.jsonl` to reduce tmpfs output size on worker containers while
  preserving `metadata.jsonl` hero identity mapping and all v5 trace files.
- **Vision honesty**: `summary.visibility_verified` remains `false` (and
  `tactical.visibility_verified` remains `false`).

## Dark Carnival / Midway of Madness extraction (additive `trace/midway.jsonl`)

Measured Linux amd64 static binary SHA-256 (`Go 1.27.3`, reproducible via `scripts/build-replay-extractor.sh`):

```text
9d10ec7ee75b105539a435f7132ea6c8eff254b101029b9215746308ef8f0dbe  dota-extract
```

- **PvP isolation**: Standard 10-player PvP replays do NOT create `trace/midway.jsonl` and omit `"midway"` from stdout summary (verified side-by-side against prod v5 on Patch 7.42 replay `9142257769`).
- **Variable-length Source 2 vector length tracking (`internal/manta`)**: Tracks decoded `fieldModelVariableTable` / `fieldModelVariableArray` lengths on `fieldState` (`Entity.GetVectorLength`) and clears obsolete entries on shrink with baseline copy-on-write safety.
- **Dark Carnival extraction (`midway.go`)**: Reads `CDemoFileInfo` (`match_id`, `game_mode`, `game_winner`, `playback_time`), `m_nCustomGameDifficulty`, Cogliacci ability `m_iLevel`, `DOTA_COMBATLOG_GAME_STATE == 5` clock zero, non-hero boss/box/clown deaths, `damage_type` on combat log rows, `CDOTA_DarkCarnival_AffixManager.m_vecItemState` + nested `m_vecSocketState` with strict length/handle/owner fail-closed validation and ZigZag `m_nEldritchAffixID` decoding, boss first-contact snapshots, boss windows, attributable relics, and `end_kit`.
