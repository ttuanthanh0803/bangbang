"""Automated verification suite for M0 (Tickets 01, 02, 03, 04)."""

from __future__ import annotations

import copy
import json
from pathlib import Path

import pytest
from tools.golden_capture.combat_runner import M2_SCENARIOS, run_scenario
from tools.golden_capture.protocol_capture import capture_all
from tools.golden_capture.validator import compare_traces, validate_scenario, validate_trace

ROOT = Path(__file__).resolve().parents[2]
SCENARIOS_DIR = ROOT / 'tools' / 'golden_capture' / 'scenarios'
COMBAT_GOLDEN_DIR = ROOT / 'server-go' / 'testdata' / 'golden' / 'combat'
PROTOCOL_GOLDEN_DIR = ROOT / 'server-go' / 'testdata' / 'golden' / 'protocol'
BASELINE_MD = ROOT / 'tools' / 'golden_capture' / 'baseline.md'


def test_ticket01_sample_scenarios_valid():
    samples = ('sample_1v1_basic.json', 'sample_1v1_skill.json', 'sample_1v1_buff.json')
    for name in samples:
        data = json.loads((SCENARIOS_DIR / name).read_text(encoding='utf-8'))
        validate_scenario(data)


def test_ticket01_comparator_rules():
    base = json.loads(
        (COMBAT_GOLDEN_DIR / 'sample_1v1_basic.trace.json').read_text(encoding='utf-8')
    )
    validate_trace(base)
    assert compare_traces(base, copy.deepcopy(base)) == []

    # +1px position tolerance passes
    within_tol = copy.deepcopy(base)
    within_tol['frames'][0]['actors'][0]['position'][0] += 1
    assert compare_traces(base, within_tol) == []

    # +2px position fails
    outside_tol = copy.deepcopy(base)
    outside_tol['frames'][0]['actors'][0]['position'][0] += 2
    assert compare_traces(base, outside_tol)

    # Bit-exact HP decimal mismatch fails
    hp_diff = copy.deepcopy(base)
    hp_diff['frames'][0]['actors'][0]['hp'] = hp_diff['frames'][0]['actors'][0]['hp'] + '.001'
    assert compare_traces(base, hp_diff)


@pytest.mark.parametrize('filename', M2_SCENARIOS)
def test_ticket02_m2_tanks_deterministic_and_match_golden(filename: str):
    scenario = json.loads((SCENARIOS_DIR / filename).read_text(encoding='utf-8'))
    validate_scenario(scenario)
    golden_path = COMBAT_GOLDEN_DIR / f'{scenario["name"]}.trace.json'
    assert golden_path.is_file(), f'Missing golden trace: {golden_path}'
    golden = json.loads(golden_path.read_text(encoding='utf-8'))
    validate_trace(golden)

    run1 = run_scenario(scenario)
    run2 = run_scenario(scenario)
    assert json.dumps(run1, indent=2) == json.dumps(run2, indent=2)
    assert compare_traces(golden, run1) == []


def test_ticket03_protocol_golden_reproducible():
    expected_files = (
        'http_auth_health.json',
        'ws_validation.json',
        'sixcube_auth_gate_chat.json',
        'lobby_shop_guild_mail.json',
    )
    fresh = capture_all()
    for name in expected_files:
        path = PROTOCOL_GOLDEN_DIR / name
        assert path.is_file(), f'Missing protocol golden fixture: {path}'
        golden = json.loads(path.read_text(encoding='utf-8'))
        assert fresh[name] == golden


def test_ticket04_baseline_report_generated():
    assert BASELINE_MD.is_file()
    text = BASELINE_MD.read_text(encoding='utf-8')
    assert '| Số phòng 4v4 |' in text
    assert 'p99 Total (ms)' in text
    assert '20ms' in text
