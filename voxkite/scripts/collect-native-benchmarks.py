#!/usr/bin/env python3
"""Run the native benchmark collectors serially and publish only complete runs."""
import argparse
import json
import math
import os
from pathlib import Path
import subprocess
import sys

COLLECTORS = [
    ('TestCollectSenseVoiceFirstResult', 'VOXKITE_BENCH_FIRST_RESULT_SAMPLES'),
    ('TestCollectSenseVoiceWarmDecode', 'VOXKITE_BENCH_DECODE_SAMPLES'),
    ('TestCollectEmbeddedWarmSessions', 'VOXKITE_BENCH_WARM_SESSIONS'),
    ('TestCollectEmbeddedActiveResources', 'VOXKITE_BENCH_ACTIVE_RESOURCES'),
    ('TestCollectEmbeddedIdleResources', 'VOXKITE_BENCH_IDLE_RESOURCES'),
]


def sample_count(value):
    if not value.isascii() or not value.isdecimal() or not 1 <= int(value) <= 200:
        raise argparse.ArgumentTypeError('samples must be a decimal integer from 1 to 200')
    return int(value)


def reject_constant(value):
    raise ValueError('invalid JSON constant: ' + value)


def finite_float(value):
    number = float(value)
    if not math.isfinite(number):
        raise ValueError('nonfinite JSON number: ' + value)
    return number


def parse_events(output, name):
    actions, output_fragments = [], []
    for line in output.splitlines():
        try:
            event = json.loads(line, parse_constant=reject_constant)
        except (ValueError, TypeError) as exc:
            raise ValueError('malformed Go JSON event') from exc
        if not isinstance(event, dict):
            raise ValueError('malformed Go JSON event')
        if event.get('Test') != name:
            continue
        action = event.get('Action')
        actions.append(action)
        message = event.get('Output', '')
        if not isinstance(message, str):
            raise ValueError('malformed output event')
        output_fragments.append(message)

    # Go emits long output lines across multiple events without adding newlines.
    messages = ''.join(output_fragments).split('\n')
    if 'skip' in actions:
        raise ValueError('test skipped: ' + '; '.join(line.strip() for line in messages if line.strip()))
    if 'fail' in actions:
        raise ValueError('test failed: ' + '; '.join(line.strip() for line in messages if line.strip()))
    if actions.count('pass') != 1:
        raise ValueError('target test did not pass exactly once')
    payloads = [line.split('benchmark_run=', 1)[1] for line in messages if 'benchmark_run=' in line]
    if len(payloads) != 1:
        raise ValueError('expected exactly one benchmark_run report')
    try:
        report = json.loads(payloads[0], parse_constant=reject_constant, parse_float=finite_float)
    except ValueError as exc:
        raise ValueError('malformed benchmark_run report') from exc
    if not isinstance(report, dict) or any(
        not isinstance(report.get(field), list) or not report[field]
        for field in ('samples', 'summaries')
    ):
        raise ValueError('benchmark_run requires nonempty samples and summaries arrays')
    return report


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--samples', type=sample_count, default=3)
    args = parser.parse_args(argv)
    results = []
    for index, (name, variable) in enumerate(COLLECTORS):
        env = os.environ.copy()
        for _, key in COLLECTORS:
            env.pop(key, None)
        env.update({
            variable: str(args.samples if index < 3 else 1),
            'VOXKITE_BENCH_WARM_REPORT': '1',
            'GOPROXY': 'off',
            'GOTOOLCHAIN': 'local',
        })
        command = [
            'go', 'test', '-json', '-count=1', '-timeout=30m', '-tags', 'native',
            './benchmarks', '-run', '^' + name + '$',
        ]
        try:
            completed = subprocess.run(
                command, cwd=Path(__file__).resolve().parent.parent,
                env=env, capture_output=True, text=True,
            )
            if completed.returncode:
                detail = completed.stderr.strip() or completed.stdout.strip() or 'no diagnostic output'
                raise ValueError(f'go test exited {completed.returncode}: {detail}')
            report = parse_events(completed.stdout, name)
        except (OSError, ValueError) as exc:
            print(name + ': ' + str(exc), file=sys.stderr)
            return 1
        results.append({'collector': name, 'report': report})
    print(json.dumps(results, ensure_ascii=False, allow_nan=False))
    return 0


if __name__ == '__main__':
    sys.exit(main())
