import importlib.util
import io
import json
import pathlib
import subprocess
import unittest
from contextlib import redirect_stdout, redirect_stderr
from unittest.mock import patch

PATH = pathlib.Path(__file__).with_name('collect-native-benchmarks.py')

def load():
    spec = importlib.util.spec_from_file_location('collector', PATH)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module

class CollectorTests(unittest.TestCase):
    def test_success_and_environment(self):
        m = load()
        calls = []
        def run(cmd, **kwargs):
            name, var = m.COLLECTORS[len(calls)]
            calls.append((cmd, kwargs))
            events = [{'Test': name, 'Action': 'output', 'Output': ' benchmark_run=' + json.dumps({'samples':[1], 'summaries':[1], 'extra':'kept'}) + '\n'}, {'Test': name, 'Action': 'pass'}]
            return subprocess.CompletedProcess(cmd, 0, '\n'.join(map(json.dumps, events)), '')
        out = io.StringIO()
        with patch.object(m.subprocess, 'run', side_effect=run), patch.dict(m.os.environ, {'VOXKITE_BENCH_IDLE_RESOURCES':'1'}), redirect_stdout(out):
            self.assertEqual(m.main(['--samples', '7']), 0)
        result = json.loads(out.getvalue())
        self.assertEqual([x['collector'] for x in result], [x[0] for x in m.COLLECTORS])
        self.assertEqual(result[0]['report']['extra'], 'kept')
        self.assertEqual(len(calls), 5)
        for i, (cmd, kw) in enumerate(calls):
            name, var = m.COLLECTORS[i]
            self.assertEqual(cmd, ['go','test','-json','-count=1','-timeout=30m','-tags','native','./benchmarks','-run', '^'+name+'$'])
            self.assertEqual(kw['cwd'], PATH.parent.parent)
            env = kw['env']
            self.assertEqual(env[var], '7' if i < 3 else '1')
            self.assertEqual(env['VOXKITE_BENCH_WARM_REPORT'], '1')
            self.assertEqual(env['GOPROXY'], 'off')
            self.assertEqual(env['GOTOOLCHAIN'], 'local')
            self.assertEqual([v for _, v in m.COLLECTORS if v in env], [var])

    def test_failure_never_outputs_partial_report(self):
        m = load()
        name = m.COLLECTORS[1][0]
        good = lambda n: '\n'.join(json.dumps(e) for e in [{'Test':n,'Action':'output','Output':'benchmark_run={"samples":[1],"summaries":[1]}\n'}, {'Test':n,'Action':'pass'}])
        cases = [('', 1), (json.dumps({'Test':name,'Action':'skip'}), 0), ('', 0), (good(name)+'\n'+good(name), 0), (good(name).replace('[1]', '[]'), 0), ('not json', 0), (json.dumps({'Test':name,'Action':'output','Output':'benchmark_run={bad}\n'})+'\n'+json.dumps({'Test':name,'Action':'pass'}), 0)]
        for output, code in cases:
            with self.subTest(output=output, code=code):
                responses = [subprocess.CompletedProcess([], 0, good(m.COLLECTORS[0][0]), ''), subprocess.CompletedProcess([], code, output, 'problem')]
                out, err = io.StringIO(), io.StringIO()
                with patch.object(m.subprocess, 'run', side_effect=responses), redirect_stdout(out), redirect_stderr(err):
                    self.assertNotEqual(m.main([]), 0)
                self.assertEqual(out.getvalue(), '')
                self.assertIn(name, err.getvalue())

    def test_invalid_arguments_do_not_run_go(self):
        m = load()
        for value in ('0','201','-1','abc','1.5'):
            with self.subTest(value=value), patch.object(m.subprocess, 'run') as run, redirect_stderr(io.StringIO()):
                with self.assertRaises(SystemExit):
                    m.main(['--samples', value])
                run.assert_not_called()

    def test_report_rejects_overflowed_exponent(self):
        m = load()
        name = m.COLLECTORS[0][0]
        events = [
            {'Test': name, 'Action': 'output',
             'Output': 'benchmark_run={"samples":[{"value":1e999}],"summaries":[1]}'},
            {'Test': name, 'Action': 'pass'},
        ]
        with self.assertRaisesRegex(ValueError, 'malformed benchmark_run report'):
            m.parse_events('\n'.join(map(json.dumps, events)), name)

    def test_report_reassembles_output_events_before_parsing(self):
        m = load()
        name = m.COLLECTORS[0][0]
        expected = {'samples': [{'metric': 'decode_ms', 'value': 1}] * 40,
                    'summaries': [{'count': 40}]}
        line = '  benchmark_run=' + json.dumps(expected) + '\n'
        events = [
            {'Test': name, 'Action': 'output', 'Output': line[:10]},
            {'Test': name, 'Action': 'output', 'Output': line[10:1034]},
            {'Test': 'Unrelated', 'Action': 'output', 'Output': 'ignored\n'},
            {'Test': name, 'Action': 'output', 'Output': line[1034:]},
            {'Test': name, 'Action': 'pass'},
        ]
        self.assertEqual(m.parse_events('\n'.join(map(json.dumps, events)), name), expected)

if __name__ == '__main__':
    unittest.main()
