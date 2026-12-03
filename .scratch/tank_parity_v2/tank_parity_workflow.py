import json
import re
import subprocess
import xml.etree.ElementTree as ET
from pathlib import Path

ROOT = Path(WORKSPACES[0])
SERVER_GO = ROOT / "server-go"
MANIFEST_PATH = ROOT / ".scratch/parity_review/manifest.json"
PLAYABLE_GEN_PATH = SERVER_GO / "internal/domain/tanks/playable_gen.go"
TANK_BASE_XML = ROOT / "data/xmlpack/TankBaseTemplate_table.xml"
SKILL_XML = ROOT / "data/xmlpack/SkillTemplate_table.xml"
OUT_DIR = ROOT / ".scratch/tank_parity_v2"
TANKS_REPORT_DIR = OUT_DIR / "tanks"
RESULTS_PATH = OUT_DIR / "results.json"

BATCH_SIZE = 6

TANK_SCHEMA = {
    "type": "object",
    "properties": {
        "tank": {"type": "string"},
        "status": {"type": "string", "enum": ["clean", "fixed", "error"]},
        "findings_count": {"type": "integer"},
        "fixed_count": {"type": "integer"},
        "shared_issues": {"type": "array", "items": {"type": "string"}},
        "python_bugs": {"type": "array", "items": {"type": "string"}},
        "xml_discrepancies": {"type": "array", "items": {"type": "string"}},
        "test_names": {"type": "array", "items": {"type": "string"}},
        "summary": {"type": "string"},
    },
    "required": [
        "tank",
        "status",
        "findings_count",
        "fixed_count",
        "shared_issues",
        "python_bugs",
        "xml_discrepancies",
        "test_names",
        "summary",
    ],
}

FIXER_SCHEMA = {
    "type": "object",
    "properties": {
        "fixed": {"type": "boolean"},
        "notes": {"type": "string"},
    },
    "required": ["fixed", "notes"],
}


def clean_xml_text(s: str) -> str:
    if not s:
        return ""
    s = s.replace("#ENTER#", "\n")
    s = re.sub(r"#COLOR_[0-9a-fA-F]+_", "", s)
    s = s.replace("_END#", "")
    s = re.sub(r"#EN_([^#]+)#_ER#", r"\1", s)
    s = re.sub(r"#EN_([^#]+)_ER#", r"\1", s)
    s = re.sub(r"\n{3,}", "\n\n", s)
    return s.strip()


def load_xml_context():
    tb_root = ET.parse(TANK_BASE_XML).getroot()
    sk_root = ET.parse(SKILL_XML).getroot()

    tanks_xml = {}
    for entry in tb_root.findall(".//entry"):
        tid = entry.findtext("nTankId")
        if tid and tid.strip().isdigit():
            tanks_xml[int(tid.strip())] = {c.tag: (c.text or "").strip() for c in entry}

    skills_xml = {}
    for entry in sk_root.findall(".//entry"):
        sid = entry.findtext("nId")
        if sid and sid.strip().isdigit():
            skills_xml[int(sid.strip())] = {c.tag: (c.text or "").strip() for c in entry}

    return tanks_xml, skills_xml


def build_xml_block(tank_id: int, py_path: Path, tanks_xml: dict, skills_xml: dict) -> str:
    row = tanks_xml.get(tank_id)
    if not row:
        return f"(No TankBaseTemplate_table.xml row found for nTankId={tank_id})"

    lines = [
        f"TankID: {tank_id} | szName: {row.get('szName', '')} | szDescription: {row.get('szDescription', '')}",
        f"szDesc: {clean_xml_text(row.get('szDesc', ''))}",
        f"szKillerTips: {clean_xml_text(row.get('szKillerTips', ''))}",
        f"Slot IDs: nBullet={row.get('nBullet', '')}, nSkill1(E)={row.get('nSkill1', '')}, nSkill2(Space)={row.get('nSkill2', '')}, nSkill3(Passive)={row.get('nSkill3', '')}, nSkill4(R)={row.get('nSkill4', '')}",
        "",
        "SkillTemplate_table.xml entries:",
    ]

    prefixes = set()
    seed_ids = []
    for k in ("nBullet", "nSkill1", "nSkill2", "nSkill3", "nSkill4"):
        val = row.get(k, "")
        if val.isdigit():
            sid = int(val)
            seed_ids.append(sid)
            if sid >= 100000:
                prefixes.add(str(sid)[:3])

    # Also include skill IDs explicitly mentioned in the tank's Python file.
    py_ids = set()
    if py_path.exists():
        txt = py_path.read_text(errors="ignore")
        for m in re.findall(r"\b(\d{6,7})\b", txt):
            val = int(m)
            if val in skills_xml:
                py_ids.add(val)

    matched_ids = set(seed_ids) | py_ids
    for sid in skills_xml:
        s_str = str(sid)
        if len(s_str) == 6 and s_str[:3] in prefixes:
            matched_ids.add(sid)

    for sid in sorted(matched_ids):
        srow = skills_xml.get(sid)
        if not srow:
            continue
        meta = []
        for field in (
            "iCoolTime",
            "iRange",
            "iFlyRange",
            "iLifeTime",
            "iWidth",
            "iSelectRange",
            "iStackCount",
            "iStackCoolTime",
            "iMpCost",
        ):
            v = srow.get(field, "")
            if v:
                meta.append(f"{field}={v}")
        desc = clean_xml_text(srow.get("szDesc", ""))
        desc2 = clean_xml_text(srow.get("szDesc2", ""))
        lines.append(f"- [{sid}] {srow.get('szName', '')} ({', '.join(meta)})")
        if desc:
            lines.append(f"  szDesc: {desc}")
        if desc2 and desc2 != desc:
            lines.append(f"  szDesc2: {desc2}")

    return "\n".join(lines)


def load_roster():
    manifest = json.loads(MANIFEST_PATH.read_text())
    pg_text = PLAYABLE_GEN_PATH.read_text()
    specs = re.findall(r'ID:\s*(\d+),\s*Module:\s*"([^"]+)",\s*ClassName:\s*"([^"]+)"', pg_text)
    mod_to_spec = {
        mod.replace("_actions", ""): {"tank_id": int(tid), "class_name": cls}
        for tid, mod, cls in specs
    }

    roster = []
    for key in sorted(manifest.keys()):
        item = manifest[key]
        if item.get("category") != "tanks":
            continue
        tname = item["tank_name"]
        spec = mod_to_spec.get(tname, {"tank_id": 0, "class_name": ""})
        roster.append(
            {
                "key": key,
                "tank_name": tname,
                "tank_id": spec["tank_id"],
                "class_name": spec["class_name"],
                "py": item["py"],
                "go": item["go"],
                "py_files": item.get("py_files", []),
                "go_files": item.get("go_files", []),
            }
        )
    return roster


def load_results():
    if RESULTS_PATH.exists():
        return json.loads(RESULTS_PATH.read_text())
    return {}


def save_results(results: dict):
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    RESULTS_PATH.write_text(json.dumps(results, indent=2, ensure_ascii=False))


def special_note_for(tank_name: str) -> str:
    if tank_name == "athena":
        return (
            "\nSPECIAL INVESTIGATION REQUIRED (pre-existing baseline failure):\n"
            "`TestAthenaRAutoLockChargesCDRMarkDeathRespawnAndShiftAll` is currently FAILING at `athena_parity_test.go:718`: "
            "`expected 96px R mark explosion to hit and reveal stealthed enemy; HP=2439.591/2816 stealth=true`. "
            "Diagnose the root cause (check `athena.go`, `athena_actions.py`, and `athena_parity_test.go`; if the root cause is in a shared file like `arena/actor.go`, report it in `shared_issues`, otherwise fix it in `athena.go` / `athena_parity_test.go`).\n"
        )
    if tank_name == "darkknight":
        return (
            "\nSPECIAL INVESTIGATION REQUIRED (pre-existing baseline failure):\n"
            "`TestGoldenDiffAll81M6Tanks/10000030_DarkKnightActions` is currently FAILING at `all_91_tanks_test.go:240`: "
            "`darkknight_10000030 @ 1000800ms actor[0]: buffs len got=[{TemplateID:305201 EndMS:1005200 Stacks:1} {TemplateID:305202 ...} ... {TemplateID:305205 ...}] want=[]`. "
            "Note: commit `5746057b` removed `OnDamage` and `RemoveBuffByTemplate(305202)` in `darkknight.go` while Python `darkknight_actions.py` still removes `305202` (which triggers `remove_buff` removing `305201..305205`). Restore 100% Python parity in `darkknight.go` and `darkknight_parity_test.go` (and note the stealth behavior vs XML if any).\n"
        )
    if tank_name in ("zoro", "kirito"):
        return (
            "\nSPECIAL NOTE FROM PHASE 1:\n"
            "`kit_helpers.go` now provides `inStripEnemyTargets(a, self, start, dest, length, width, nowMS)` wrapping `geometry.InStrip` (exact `melee_common.in_strip` parity, unlike `stripEnemyTargets` which adds +36px contact padding). "
            f"Python `{tank_name}_actions.py` uses `in_strip`; verify arguments (note `kirito.go` currently passes full width `300` as `halfWidth` to `stripEnemyTargets`) and switch to `inStripEnemyTargets` with exact Python `length, width`.\n"
        )
    return ""


def collect_batch_test_regex(batch: list) -> str:
    test_names = []
    golden_subtests = []
    for t in batch:
        tname = t["tank_name"]
        parity_file = SERVER_GO / f"internal/domain/tanks/{tname}_parity_test.go"
        if parity_file.exists():
            txt = parity_file.read_text(errors="ignore")
            for fn in re.findall(r"^func\s+(Test\w+)\s*\(", txt, flags=re.M):
                test_names.append(fn)
        if t["tank_id"] and t["class_name"]:
            golden_subtests.append(f"{t['tank_id']}_{t['class_name']}")
    parts = list(dict.fromkeys(test_names))
    if golden_subtests:
        parts.append("TestGoldenDiffAll81M6Tanks/(" + "|".join(golden_subtests) + ")")
    if not parts:
        return "TestAll91PlayableTanksRegisteredAndDeadlineSafe"
    return "^(" + "|".join(parts) + ")$"


def run_batch_verify(batch: list):
    go_files = []
    for t in batch:
        tname = t["tank_name"]
        for suffix in ("", "_parity_test"):
            p = SERVER_GO / f"internal/domain/tanks/{tname}{suffix}.go"
            if p.exists():
                go_files.append(str(p))

    if go_files:
        subprocess.run(["gofmt", "-w"] + go_files, cwd=SERVER_GO, check=False)

    build = subprocess.run(
        ["go", "build", "./internal/domain/tanks/..."],
        cwd=SERVER_GO,
        capture_output=True,
        text=True,
    )
    if build.returncode != 0:
        return False, f"go build failed:\n{build.stdout}\n{build.stderr}"

    regex = collect_batch_test_regex(batch)
    test_cmd = ["go", "test", "-race", "./internal/domain/tanks", "-run", regex]
    test_res = subprocess.run(test_cmd, cwd=SERVER_GO, capture_output=True, text=True)
    if test_res.returncode != 0:
        return False, f"go test -run '{regex}' failed:\n{test_res.stdout}\n{test_res.stderr}"

    # Also verify TestAll91PlayableTanksRegisteredAndDeadlineSafe quickly (full -race runs in Phase 3).
    all91 = subprocess.run(
        ["go", "test", "./internal/domain/tanks", "-run", "^TestAll91PlayableTanksRegisteredAndDeadlineSafe$"],
        cwd=SERVER_GO,
        capture_output=True,
        text=True,
    )
    if all91.returncode != 0:
        return False, f"TestAll91 failed:\n{all91.stdout}\n{all91.stderr}"

    return True, test_res.stdout.strip()


phase("Setup")
TANKS_REPORT_DIR.mkdir(parents=True, exist_ok=True)
tanks_xml, skills_xml = load_xml_context()
roster = load_roster()
results = load_results()
log(f"Loaded {len(roster)} tanks from manifest/playable_gen, {len(results)} existing results.")

pending = [t for t in roster if not results.get(t["key"], {}).get("verified")]
limit = int(args.get("limit", 0)) if isinstance(args, dict) and args.get("limit") else 0
if limit > 0:
    pending = pending[:limit]
log(f"Pending tanks to review: {len(pending)} (limit={limit})")

total_batches = (len(pending) + BATCH_SIZE - 1) // BATCH_SIZE


async def review_one_tank(t: dict) -> dict:
    tname = t["tank_name"]
    py_path = ROOT / t["py"]
    go_path = ROOT / t["go"]
    test_path = SERVER_GO / f"internal/domain/tanks/{tname}_parity_test.go"
    report_path = TANKS_REPORT_DIR / f"{tname}.md"
    extra_py = ", ".join(t["py_files"]) if t["py_files"] else "(none)"
    xml_block = build_xml_block(t["tank_id"], py_path, tanks_xml, skills_xml)
    special = special_note_for(tname)

    prompt = f"""Tank: {tname} (key={t['key']}, tank_id={t['tank_id']}, class={t['class_name']})
Perform a deep 3-way logic parity review and Go bugfix pass for tank `{tname}`.

FILES TO READ:
- Python oracle: `{t['py']}` and extra py_files: {extra_py}
- Go implementation: `{t['go']}`
- Go tests (if exists): `server-go/internal/domain/tanks/{tname}_parity_test.go`
- Guidelines: `.agents/skills/logic-parity-review/SKILL.md` and `docs/agents/parity-bug-hunting.md`
- Also grep `server/` for `{t['tank_id']}` if the kit interacts with `tank_actions.py`, `battle_runtime.py`, or other shared helpers.

XML SKILL DESCRIPTIONS & PARAMETERS (3-way verification reference):
{xml_block}
{special}
RULES (MANDATORY):
1. **Python (`server/`) is the absolute oracle** — NEVER edit any file under `server/`. If Python itself has a bug, port it faithfully to Go and list it under `python_bugs` ("known Python bug", ADR-0005).
2. **XML Skill Descriptions**: Compare Python & Go against the XML descriptions/parameters above. If XML disagrees with Python, do NOT change Go away from Python; document it in `xml_discrepancies` and in the report's "Skill Description vs Python Discrepancies" section.
3. **STRICT FILE-EDIT BOUNDARY (parallel batch safety)**:
   - You may ONLY create/edit:
     1) `{t['go']}`
     2) `server-go/internal/domain/tanks/{tname}_parity_test.go`
     3) `.scratch/tank_parity_v2/tanks/{tname}.md`
   - NEVER edit `server/`, `kit_helpers.go`, `factory.go`, `borrowed_e_rules.go`, `arena/*.go`, or any OTHER tank's `.go` / `_test.go` files!
   - If you find a bug in a shared file (`arena/`, `kit_helpers.go`, `factory.go`, etc.), DO NOT edit it — record it clearly in `shared_issues` and in the report.
4. **All 8 Criteria + Bug-Hunting Checklist**:
   - Check math/division/rounding (`pycompat.Round`, `FloorDiv`, `Mod`, APD Decimal), iteration order (`ActorsInOrder`, `sort.SliceStable`, no `range map` in observable output), timers/deadlines (`arena.Deadline`, `RegisterDeadline`/`ShiftDeadlines`, generation checks, same-tick heap order), packet formats (`EncodeSkillEvent`, `EncodeCooldown`, `CooldownPacket` override, `Ready` flag, `Moves`, `AddObject`), target filtering (`IsUntargetable` vs `IsAreaTargetable`, truthiness, NPC/summon/map_object exclusions, `in_strip` vs `strip_hit_circle`), interrupt/death/respawn/CD/channel cleanup, buff/shield lifecycle & re-entrancy inside AoE loops.
5. **Write Report BEFORE Editing Go**:
   - Write `.scratch/tank_parity_v2/tanks/{tname}.md` with sections:
     - Function Parity Table (`match` / `diff` / `missing-in-go` / `extra-in-go`)
     - Go-vs-Python Findings (by severity: critical/high/medium/low)
     - Fixes Applied
     - Shared-File Issues (deferred to Phase 3)
     - Known Python Bugs (ADR-0005)
     - Skill Description vs Python Discrepancies
6. **Fix Go & Update Tests**:
   - Fix every Go discrepancy in `{t['go']}` and add/update regression tests in `server-go/internal/domain/tanks/{tname}_parity_test.go` (using `arena.HandleInput` / full lifecycle + `ShiftAll`).
   - Run `gofmt -w` on `{t['go']}` and `server-go/internal/domain/tanks/{tname}_parity_test.go`.
   - Note: Do NOT fail if `go test` transiently fails due to a sibling tank in the parallel batch editing its own file — central batch build/test runs right after this batch. (If you run `go test`, scope `-run` to your tank's test name only).
7. Return the JSON result via `finish` matching the required schema.
"""
    try:
        res = await agent(
            prompt,
            schema=TANK_SCHEMA,
            role=f"Tank: {tname}",
            type_name="tank_parity_reviewer",
            workspace="inherit",
        )
        return res
    except Exception as exc:
        return {
            "tank": tname,
            "status": "error",
            "findings_count": 0,
            "fixed_count": 0,
            "shared_issues": [],
            "python_bugs": [],
            "xml_discrepancies": [],
            "test_names": [],
            "summary": f"Agent execution error: {exc}",
        }


for idx in range(total_batches):
    batch = pending[idx * BATCH_SIZE : (idx + 1) * BATCH_SIZE]
    names = [t["tank_name"] for t in batch]
    phase(f"Batch {idx + 1}/{total_batches}: {', '.join(names)}")
    log(f"Launching {len(batch)} tank agents: {names}")

    batch_results = await parallel(batch, review_one_tank)
    for t, r in zip(batch, batch_results):
        results[t["key"]] = {
            **r,
            "tank_key": t["key"],
            "tank_name": t["tank_name"],
            "tank_id": t["tank_id"],
            "class_name": t["class_name"],
            "verified": False,
        }
    save_results(results)

    if batch_results and all(r.get("status") == "error" for r in batch_results):
        raise RuntimeError(f"All {len(batch_results)} agents in batch {idx + 1} failed: {batch_results[0].get('summary')}")

    ok, verify_out = run_batch_verify(batch)
    retries = 0
    while not ok and retries < 2:
        retries += 1
        log(f"Batch {idx + 1} verify failed (attempt {retries}), launching fixer agent...")
        fix_prompt = (
            f"Post-batch build/test verification failed for tanks {names}.\n"
            f"Error output:\n{verify_out}\n\n"
            f"Inspect ONLY the files for {names} (e.g. `<tank>.go` and `<tank>_parity_test.go` under `server-go/internal/domain/tanks/`), "
            f"fix the compile or test failure while preserving Python parity (check `server/domain/actions/<tank>_actions.py`), run `gofmt -w`, and verify `go build ./internal/domain/tanks/...`."
        )
        try:
            fix_res = await agent(
                fix_prompt,
                schema=FIXER_SCHEMA,
                role=f"Batch {idx + 1} fixer",
                type_name="tank_parity_reviewer",
                workspace="inherit",
            )
            log(f"Fixer result: {fix_res}")
        except Exception as exc:
            log(f"Fixer agent error: {exc}")
        ok, verify_out = run_batch_verify(batch)

    for t in batch:
        results[t["key"]]["verified"] = bool(ok and results[t["key"]]["status"] != "error")
        if not ok:
            results[t["key"]]["verify_error"] = verify_out[:2000]
    save_results(results)
    log(f"Batch {idx + 1}/{total_batches} verified={ok}")

verified_count = sum(1 for v in results.values() if v.get("verified"))
log(f"Workflow complete. Verified: {verified_count}/{len(roster)}")
