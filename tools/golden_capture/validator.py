"""Pure-stdlib JSON Schema validator and tiered Observable State comparator."""

from __future__ import annotations

import json
import re
from pathlib import Path
from typing import Any

_HERE = Path(__file__).resolve().parent
SCENARIO_SCHEMA_PATH = _HERE / 'scenario.schema.json'
TRACE_SCHEMA_PATH = _HERE / 'observable_state.schema.json'


def load_schema(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding='utf-8'))


def _check_type(value: Any, expected: str) -> bool:
    if expected == 'object':
        return isinstance(value, dict)
    if expected == 'array':
        return isinstance(value, list)
    if expected == 'string':
        return isinstance(value, str)
    if expected == 'boolean':
        return isinstance(value, bool)
    if expected == 'integer':
        return isinstance(value, int) and not isinstance(value, bool)
    if expected == 'number':
        return isinstance(value, (int, float)) and not isinstance(value, bool)
    return True


def validate_against_schema(value: Any, schema: dict[str, Any], path: str = '$') -> list[str]:
    errors: list[str] = []
    if 'const' in schema and value != schema['const']:
        errors.append(f'{path}: expected const {schema["const"]!r}, got {value!r}')
        return errors
    if 'enum' in schema and value not in schema['enum']:
        errors.append(f'{path}: value {value!r} not in enum {schema["enum"]!r}')
        return errors
    if 'type' in schema and not _check_type(value, schema['type']):
        errors.append(f'{path}: expected {schema["type"]}, got {type(value).__name__}')
        return errors

    if isinstance(value, (int, float)) and not isinstance(value, bool):
        if 'minimum' in schema and value < schema['minimum']:
            errors.append(f'{path}: {value} < minimum {schema["minimum"]}')
        if 'maximum' in schema and value > schema['maximum']:
            errors.append(f'{path}: {value} > maximum {schema["maximum"]}')
        if 'exclusiveMaximum' in schema and value >= schema['exclusiveMaximum']:
            errors.append(f'{path}: {value} >= exclusiveMaximum {schema["exclusiveMaximum"]}')

    if isinstance(value, str):
        if 'minLength' in schema and len(value) < schema['minLength']:
            errors.append(f'{path}: string shorter than {schema["minLength"]}')
        if 'pattern' in schema and not re.match(schema['pattern'], value):
            errors.append(f'{path}: string {value!r} does not match pattern {schema["pattern"]}')

    if isinstance(value, list):
        if 'minItems' in schema and len(value) < schema['minItems']:
            errors.append(f'{path}: len {len(value)} < minItems {schema["minItems"]}')
        if 'maxItems' in schema and len(value) > schema['maxItems']:
            errors.append(f'{path}: len {len(value)} > maxItems {schema["maxItems"]}')
        if 'items' in schema:
            for idx, item in enumerate(value):
                errors.extend(validate_against_schema(item, schema['items'], f'{path}[{idx}]'))

    if isinstance(value, dict):
        props = schema.get('properties', {})
        for req in schema.get('required', []):
            if req not in value:
                errors.append(f'{path}: missing required key {req!r}')
        add_prop = schema.get('additionalProperties', True)
        for key, val in value.items():
            if key in props:
                errors.extend(validate_against_schema(val, props[key], f'{path}.{key}'))
            elif add_prop is False:
                errors.append(f'{path}: unexpected additional property {key!r}')
            elif isinstance(add_prop, dict):
                errors.extend(validate_against_schema(val, add_prop, f'{path}.{key}'))
    return errors


def validate_scenario(data: dict[str, Any]) -> None:
    errors = validate_against_schema(data, load_schema(SCENARIO_SCHEMA_PATH))
    if not errors:
        actor_ids = {a['object_id'] for a in data['actors']}
        for idx, inp in enumerate(data['inputs']):
            if inp['actor_id'] not in actor_ids:
                errors.append(f'$.inputs[{idx}].actor_id {inp["actor_id"]} not in actors')
            if inp['at_ms'] < data['start_ms'] or inp['at_ms'] > data['start_ms'] + data['end_ms']:
                errors.append(
                    f'$.inputs[{idx}].at_ms {inp["at_ms"]} outside [start_ms, start_ms+end_ms]'
                )
    if errors:
        raise ValueError('Invalid scenario:\n  ' + '\n  '.join(errors))


def validate_trace(data: dict[str, Any]) -> None:
    errors = validate_against_schema(data, load_schema(TRACE_SCHEMA_PATH))
    if errors:
        raise ValueError('Invalid observable trace:\n  ' + '\n  '.join(errors))


def compare_traces(expected: dict[str, Any], actual: dict[str, Any]) -> list[str]:
    """Compare Observable State traces using tiered parity rules (ADR-0005)."""
    diffs: list[str] = []
    if expected.get('scenario') != actual.get('scenario'):
        diffs.append(f'scenario mismatch: {expected.get("scenario")} != {actual.get("scenario")}')
    exp_frames = expected.get('frames', [])
    act_frames = actual.get('frames', [])
    if len(exp_frames) != len(act_frames):
        diffs.append(f'frame count mismatch: {len(exp_frames)} != {len(act_frames)}')
        return diffs

    for idx, (ef, af) in enumerate(zip(exp_frames, act_frames)):
        if ef['at_ms'] != af['at_ms'] or ef['trigger'] != af['trigger']:
            diffs.append(
                f'frame[{idx}] timing/trigger mismatch: ({ef["at_ms"]}, {ef["trigger"]}) != ({af["at_ms"]}, {af["trigger"]})'
            )
            continue
        exp_events = [e['msg_id'] for e in ef['events']]
        act_events = [e['msg_id'] for e in af['events']]
        if exp_events != act_events:
            diffs.append(
                f'frame[{idx}]@{ef["at_ms"]} msg_ids mismatch: {exp_events} != {act_events}'
            )
        exp_actors = {a['object_id']: a for a in ef['actors']}
        act_actors = {a['object_id']: a for a in af['actors']}
        if set(exp_actors) != set(act_actors):
            diffs.append(
                f'frame[{idx}]@{ef["at_ms"]} actor IDs mismatch: {set(exp_actors)} != {set(act_actors)}'
            )
            continue
        for oid in sorted(exp_actors):
            ea, aa = exp_actors[oid], act_actors[oid]
            for exact_field in (
                'tank_id',
                'camp',
                'alive',
                'hp',
                'max_hp',
                'shields',
                'buffs',
                'cooldowns',
            ):
                if ea[exact_field] != aa[exact_field]:
                    diffs.append(
                        f'frame[{idx}]@{ef["at_ms"]} actor={oid} {exact_field} mismatch: {ea[exact_field]!r} != {aa[exact_field]!r}'
                    )
            ex, ey = ea['position']
            ax, ay = aa['position']
            if abs(ex - ax) > 1 or abs(ey - ay) > 1:
                diffs.append(
                    f'frame[{idx}]@{ef["at_ms"]} actor={oid} position outside ±1px: ({ex},{ey}) vs ({ax},{ay})'
                )
    return diffs
