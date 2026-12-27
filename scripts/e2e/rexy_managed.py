"""Opt-in live installed test. Uses a fresh project and the selected local account."""

import argparse
import base64
from contextlib import contextmanager
import json
import os
from pathlib import Path
import shlex
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request


def open_api(base, token, path, body=None, headers=None, timeout=5):
    request_headers = {'Authorization': f'Bearer {token}', **(headers or {})}
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        nonce = base64.urlsafe_b64encode(os.urandom(16)).decode().rstrip('=')
        request_headers['Content-Type'] = 'application/json'
        request_headers['Idempotency-Key'] = f'kd1.{int(time.time())}.300.smoke.{nonce}'
    request = urllib.request.Request(base + path, data=data, headers=request_headers)
    try:
        return urllib.request.urlopen(request, timeout=timeout)
    except urllib.error.HTTPError as error:
        raise RuntimeError(f'{path} returned HTTP {error.code}') from error


def check_reply(base, token, session_id, prompt, expected):
    body = {
        'agent_name': 'planner-reply',
        'planning_session_id': session_id,
        'reply': {'content_markdown': prompt, 'answer_payload': {'text': prompt}},
    }
    with open_api(base, token, '/acp/runs', body) as response:
        assert response.status == 201
        run = json.load(response)
    run_path = '/acp/runs/' + run['run_id']
    deadline = time.monotonic() + 120
    while run['status'] in {'created', 'in-progress'} and time.monotonic() < deadline:
        time.sleep(0.1)
        with open_api(base, token, run_path) as response:
            run = json.load(response)
    assert run['status'] == 'completed', (run['status'],run.get('error'))

    events_path = run_path + '/events'
    with open_api(base, token, events_path) as response:
        events = response.read().decode()
    first_line = events.splitlines()[0]
    assert first_line.startswith('id: '), events
    with open_api(base, token, events_path, headers={'Last-Event-ID': first_line[4:]}) as response:
        replay = response.read().decode()
    for stream in (events, replay):
        replies = event_payloads(stream, 'message.completed')
        terminal = event_payloads(stream, 'run.completed')
        assert len(replies) == 1 and expected in replies[0]['content_markdown'], replies
        assert len(terminal) == 1 and terminal[0]['result_ref'] == replies[0]['planning_message_id'], stream
    assert first_line not in replay.splitlines(), replay


def event_payloads(stream, kind):
    payloads = []
    for event in stream.split('\n\n'):
        lines = event.splitlines()
        if f'event: {kind}' not in lines:
            continue
        data = '\n'.join(line[6:] for line in lines if line.startswith('data: '))
        payloads.append(json.loads(data))
    return payloads


def create_workflow(base, token, backend, model):
    work_order = {
        'work_order_title': 'Rexy installed workflow fixture',
        'work_order_text': 'In fixture.txt replace exactly Fixture workspace contents. with Fixture workspace edited. Keep the trailing newline. Change nothing else. The builder should use edit. Reviewers verify the change. Validators should run cat fixture.txt via shell and check the output. Do not access any other files.',
    }
    with open_api(base, token, '/work-orders', work_order) as response:
        assert response.status == 201
        work_order_id = json.load(response)['work_order_id']
    body = {
        'work_order_id': work_order_id,
        'publish_mode': 'direct',
        'autonomous_approvals': True,
        'model_selection': {'global': {'model': f'{backend}/{model}'}},
    }
    with open_api(base, token, '/runs', body) as response:
        assert response.status == 201
        return json.load(response)['run_id']


def wait_for_workflow(base, token, run_id, expected_status):
    path = '/runs/' + run_id
    deadline = time.monotonic() + 660
    while time.monotonic() < deadline:
        with open_api(base, token, path) as response:
            run = json.load(response)
        if run['status'] == expected_status:
            return
        assert run['status'] in {'pending', 'running'}, (run_id,run['status'])
        time.sleep(0.25)
    raise RuntimeError(f'{run_id} did not reach {expected_status}: {run}')


def load_resume_frontier(base, token, run_id):
    path = f'/runs/{run_id}/resume'
    with open_api(base, token, path) as response:
        plan = json.load(response)
    assert plan['available'] and len(plan['steps']) == 1, plan
    step = plan['steps'][0]
    assert step['node_id'] == 'implementation' and step['checkpoint_captured_at'], step
    return {'node_id': step['node_id'], 'source_attempt_id': step['source_attempt_id']}


def check_resume(base, token, run_id, frontier):
    assert load_resume_frontier(base, token, run_id) == frontier
    body = {'reason': 'Continue after summon restart.', 'steps': [frontier]}
    with open_api(base, token, f'/runs/{run_id}/resume', body) as response:
        assert response.status == 202
        assert json.load(response) == {
            'run_id': run_id, 'resume_enqueued': True, 'resumed_node_ids': ['implementation'],
        }
    wait_for_workflow(base, token, run_id, 'succeeded')
    print('Exact implementation checkpoint resumed over HTTP after restarting summon.', flush=True)


def check_workflow_evidence(db_path, run_id):
    with sqlite3.connect(db_path.as_uri() + '?mode=rw', uri=True) as db:
        db.execute('PRAGMA query_only = ON')
        owner = db.execute('SELECT backend_engine FROM workflow_runs WHERE run_id = ?', (run_id,)).fetchone()
        requests = db.execute('''
            SELECT n.node_id, r.instance_id, i.invocation_state
            FROM provider_invocations i
            JOIN provider_requests r ON r.run_invocation_id = i.provider_invocation_id
            JOIN node_runs n ON n.node_run_id = i.node_run_id
            WHERE i.run_id = ?
        ''', (run_id,)).fetchall()
        commands = db.execute('''
            SELECT n.node_id, c.completed_at IS NOT NULL, g.lifecycle, g.exit_code
            FROM provider_command_calls c
            JOIN provider_requests r ON r.binding_id = c.binding_id
            JOIN provider_invocations i ON i.provider_invocation_id = r.run_invocation_id
            JOIN node_runs n ON n.node_run_id = i.node_run_id
            LEFT JOIN provider_process_guards g ON g.guard_id = c.guard_id
            WHERE i.run_id = ? ORDER BY n.node_id
        ''', (run_id,)).fetchall()
        assert db.execute("SELECT run_status FROM workflow_runs WHERE run_id=?", (run_id,)).fetchone() == ("succeeded",)
        local = db.execute("SELECT 1 FROM attempt_event_log WHERE run_id=? AND reason_code='no_open_items_raised'",(run_id,)).fetchone()
        assert db.execute("SELECT count(DISTINCT node_id) FROM node_runs WHERE run_id=? AND node_status='succeeded'",(run_id,)).fetchone() == (15,)
    expected_nodes = {
        'architecture_consultation', 'risk_consultation', 'systems_consultation',
        'usability_consultation', 'advisory_synthesis', 'plan_drafting', 'implementation',
        'execution_review', 'quality_validation', 'security_validation', 'open_items',
    }
    if local:
        expected_nodes.remove('open_items')
    assert owner == ('rexy',), owner
    assert requests and all(instance == 'rexy-workflow' for _, instance, _ in requests), requests
    succeeded = {node for node, _, state in requests if state == 'settled_success'}
    assert succeeded == expected_nodes, (expected_nodes - succeeded, requests)
    assert commands and all(c[1] and c[2:] == ('quiescent', 0) for c in commands), commands
    print('Command evidence', commands, flush=True)
    print('All bundled model-driven nodes settled through Rexy without OpenCode.', flush=True)


def check_resume_evidence(db_path, run_id, frontier):
    with sqlite3.connect(db_path.as_uri() + '?mode=rw', uri=True) as db:
        db.execute('PRAGMA query_only = ON')
        resumed = db.execute('''
            SELECT recovery.checkpoint_source_attempt_id, target.invocation_state,
                   dst.logical_session_id = src.logical_session_id,
                   dst.provider_session_id = src.provider_session_id,
                   dst.binding_id <> src.binding_id,
                   dst.binding_id
            FROM node_attempt_recoveries recovery
            JOIN attempt_resume_checkpoints checkpoint
              ON checkpoint.source_attempt_id = recovery.checkpoint_source_attempt_id
            JOIN provider_requests src ON src.binding_id = checkpoint.binding_id
            JOIN provider_invocations target ON target.node_run_id = recovery.target_node_run_id
            JOIN provider_requests dst ON dst.run_invocation_id = target.provider_invocation_id
            WHERE recovery.run_id = ? AND recovery.node_id = ? AND recovery.trigger = 'operator_resume'
        ''', (run_id, frontier['node_id'])).fetchall()
        assert len(resumed) == 1, resumed
        source, state, same_logical, same_provider, new_binding, binding_id = resumed[0]
        assert (source, state) == (frontier['source_attempt_id'], 'settled_success'), resumed
        assert same_logical and same_provider and new_binding, resumed
        grants = db.execute('''
            SELECT tool, outcome FROM provider_tool_grants WHERE binding_id = ?
        ''', (binding_id,)).fetchall()
        assert all(tool != 'edit' for tool, _ in grants), grants
        edits = db.execute("""
            SELECT count(*) FROM provider_tool_grants g
            JOIN attempt_resume_checkpoints c ON c.binding_id = g.binding_id
            WHERE c.source_attempt_id = ? AND g.tool = 'edit' AND g.outcome = 'completed'
        """, (source,)).fetchone()
        assert edits == (1,), edits
    print('Persisted recovery retained the conversation, used a new binding, and did not replay the edit.', flush=True)


@contextmanager
def summon(kd_binary, project, env, port, base, token, backend, model):
    with subprocess.Popen([kd_binary, 'summon', '--listen', f'127.0.0.1:{port}'],
                          cwd=project, env=env) as server:
        try:
            deadline = time.monotonic() + 20
            while time.monotonic() < deadline:
                assert server.poll() is None, 'summon exited before serving the catalog'
                try:
                    with open_api(base, token, '/provider/models', timeout=1) as response:
                        catalog = json.load(response)
                    break
                except (urllib.error.URLError, TimeoutError):
                    time.sleep(0.1)
            else:
                raise RuntimeError('model catalog did not respond')
            assert [item['id'] for item in catalog['items']] == [f'{backend}/{model}'], catalog
            print(f'HTTP model catalog: {backend}/{model}', flush=True)
            yield
        finally:
            if server.poll() is None:
                with subprocess.Popen([kd_binary, 'summon', 'stop'], cwd=project, env=env) as stop:
                    try:
                        server.wait(timeout=10)
                    except subprocess.TimeoutExpired:
                        server.kill()
                        server.wait()
                        raise
                    assert stop.wait(timeout=15) == 0, 'summon stop failed'
    assert server.returncode == 0, server.returncode
    assert not (project / '.kingdom/run/summon.pid').exists()
    print('Summon stopped cleanly; PID record removed.', flush=True)


def drop_after_edit(server, marker, args):
    """Stop only this test pipe after the host has published its checkpoint."""
    edited = set()
    with subprocess.Popen([server, *args], stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        try:
            for line in sys.stdin.buffer:
                request = json.loads(line)
                session = request['params'].get('session')
                if request['method'] == 'managed.continue' and session in edited and not marker.exists():
                    marker.touch()
                    break
                child.stdin.write(line)
                child.stdin.flush()
                for row in child.stdout:
                    reply = json.loads(row)
                    sys.stdout.buffer.write(row)
                    sys.stdout.buffer.flush()
                    if 'id' in reply:
                        calls = reply.get('result', {}).get('event', {}).get('calls', [])
                        if any(call['name'] == 'edit' for call in calls):
                            edited.add(session)
                        break
                else:
                    break
        finally:
            child.stdin.close()
            try:
                child.wait(timeout=10)
            except subprocess.TimeoutExpired:
                child.kill()
                raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--kd', required=True, type=Path)
    parser.add_argument('--server', required=True, type=Path)
    parser.add_argument('--provider', choices=['chatgpt', 'openai'], required=True)
    parser.add_argument('--model', default='gpt-6-luna')
    parser.add_argument('--interrupt-after-edit', action='store_true')
    args = parser.parse_args()
    if not __debug__:
        parser.error('This test requires Python assertions.')
    kd = args.kd.resolve(strict=True)
    server = args.server.resolve(strict=True)
    env = {k: os.environ[k] for k in ('HOME', 'USER', 'TMPDIR', 'PATH', 'LANG') if k in os.environ}
    if args.provider == 'openai':
        env['OPENAI_API_KEY'] = os.environ['OPENAI_API_KEY']
    sandbox = Path('kd-sandbox').resolve()
    sandbox.mkdir(exist_ok=True)
    fixture = Path(tempfile.mkdtemp(dir=sandbox, prefix='managed-' + args.provider + '-'))
    project = fixture / 'project'
    project.mkdir()
    if args.interrupt_after_edit:
        proxy = fixture / 'drop-after-edit'
        cmd = shlex.join([sys.executable, str(Path(__file__).resolve()), '--test-proxy',
                          str(server), str(fixture / 'dropped')])
        proxy.write_text(f'#!/bin/sh\nexec {cmd} "$@"\n')
        proxy.chmod(0o700)
        server = proxy
    subprocess.run([kd, 'init', '--provider-engine', 'rexy', '--rexy-provider', args.provider,
                    '--rexy-effort', 'medium', '--rexy-binary-path', server, '--rexy-model', args.model],
                   cwd=project, env=env, check=True, timeout=30)
    (project / 'fixture.txt').write_bytes(b'Fixture workspace contents.\n')
    token = (project / '.kingdom/secrets/operator-token').read_text().strip()
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        port = sock.getsockname()[1]
    assert port != 8080
    base = f'http://127.0.0.1:{port}/api/v1'
    print('Project', project, 'port', port, flush=True)
    launch = (kd, project, env, port, base, token, args.provider, args.model)
    with summon(*launch):
        body = {'model_selection': {'model': args.model}}
        with open_api(base, token, '/planning-sessions', body) as response:
            session = json.load(response)['session']
        check_reply(base, token, session['planning_session_id'],
                    'Read fixture.txt and quote the exact line as it currently stands. No edits.',
                    'Fixture workspace contents.')
        run_id = create_workflow(base, token, args.provider, args.model)
        print('Work order', run_id, flush=True)
        wait_for_workflow(base, token, run_id, 'failed' if args.interrupt_after_edit else 'succeeded')
        if args.interrupt_after_edit:
            assert (fixture / 'dropped').exists()
            frontier = load_resume_frontier(base, token, run_id)
    db = project / '.kingdom/kingdom.db'
    if args.interrupt_after_edit:
        with summon(*launch):
            check_resume(base, token, run_id, frontier)
        check_resume_evidence(db, run_id, frontier)
    assert (project / 'fixture.txt').read_bytes() == b'Fixture workspace edited.\n'
    check_workflow_evidence(db, run_id)


if __name__ == '__main__':
    if sys.argv[1:2] == ['--test-proxy']:
        drop_after_edit(sys.argv[2], Path(sys.argv[3]), sys.argv[4:])
    else:
        main()
