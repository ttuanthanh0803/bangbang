# Domain Docs

How engineering skills should consume `BangBang_Offline`'s domain documentation when exploring or refactoring the codebase.

## Before exploring, read these

- **`GLOSSARY.md`** at the repo root (if present): defines canonical game/server terms so code, issues, and refactors stay consistent.
- **`docs/adr/`** (if present): architectural decision records for system-wide choices (e.g. Go migration & 100% launch gate, PostgreSQL & normalized schema, HTML5-only WebSocket transport, in-memory arenas, tiered Oracle parity, XML/static-bundle Gamedata, single-process topology, public-server security exceptions).

If any of these files don't exist yet, **proceed silently**. Don't flag their absence or create them upfront; `/domain-modeling` creates them lazily when terms or decisions are actually resolved.

## File structure

Single-context repo layout:

```
/
├── GLOSSARY.md
├── docs/
│   ├── adr/
│   │   ├── 0001-port-server-to-go.md
│   │   ├── 0002-postgres-and-player-data-reset.md
│   │   ├── 0003-html5-only-transport.md
│   │   ├── 0004-in-memory-battles-commit-at-match-end.md
│   │   ├── 0005-tiered-parity-with-python-oracle.md
│   │   ├── 0006-gamedata-from-xml.md
│   │   ├── 0007-single-process-topology.md
│   │   └── 0008-security-exceptions-to-faithful-port.md
│   └── agents/
├── .scratch/
│   └── go-migration/       ← Migration spec & M0–M7 milestone tickets
├── server/                 ← Python game server (Oracle for Differential Tests)
├── server-go/              ← Target Go game server (Hexagonal-lite + Actor Arenas)
├── data/                   ← SQLite DB (Python Oracle), xmlpack/*.xml, and exported static gamedata/
└── www/                    ← HTML5 client & admin buff web UI
```

## Use the glossary's vocabulary

When naming a domain concept (in an issue title, module/package name, refactor proposal, or test), use the canonical term in `GLOSSARY.md` (for example: *Tank*, *Action*, *Arena*, *Bot AI*, *World Boss Round*, *Profile*, *World*, *Room*, *Match*, *Ledger*, *Sixcube Protocol*, *Session Lease*, *Reconnect Grace*, *Admin Buff*, *Gamedata*, *Oracle*, *Golden Trace*, *Observable State*, *Parity*). Don't drift to synonyms the glossary avoids.

If a needed concept isn't in the glossary yet, either reconsider inventing new terminology or note the gap for `/domain-modeling`.

## Flag ADR conflicts

If your output contradicts an existing ADR, surface it explicitly rather than silently overriding:

> _Contradicts ADR-0002 (PostgreSQL & player data reset), but worth reopening because…_
