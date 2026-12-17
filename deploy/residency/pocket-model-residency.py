"""Remember the last idle native model set and restore it once after unlock."""
import fcntl
import json
import functools
import re
import os
from pathlib import Path
import sys
import time
from urllib.parse import quote
from urllib.request import Request, HTTPRedirectHandler, ProxyHandler, build_opener

STANDALONE = sys.argv[1:] == ['--standalone']
CONTROL = (Path(__file__).parent / 'model-control' if STANDALONE
           else Path('/data/backend/pocket-model-control'))
STATE = CONTROL / 'residency.json'
BOOT = Path('/proc/sys/kernel/random/boot_id').read_text().strip()


def save(state):
    tmp = STATE.with_suffix('.tmp')
    with tmp.open('w') as out:
        json.dump(state, out)
        out.flush()
        os.fsync(out.fileno())
    tmp.replace(STATE)
    fd = os.open(CONTROL, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


OPENER = build_opener(ProxyHandler({}), NoRedirect())


@functools.lru_cache(maxsize=1)
def management_base():
    # Resolve before sending a key. A restore never retries a POST.
    for port in (60000, 80):
        base = f'http://127.0.0.1:{port}'
        try:
            with OPENER.open(base + '/api/v1/sys/device_info', timeout=2) as response:
                info = json.loads(response.read(65537))
            if isinstance(info, dict) and info.get('device_model_name') and (
                    re.fullmatch(r'[0-9]+(?:\.[0-9]+){1,3}', str(info.get('tiiny_os')))
                    or ('tiiny_os' not in info and info['device_model_name'].startswith('Tiiny ')
                        and all(info.get(k) for k in ('device_model_version', 'sku_number', 'dnpu', 'storage')))):
                return base
        except (OSError, ValueError):
            continue
    raise RuntimeError('Tiiny management service unavailable')


def api(path, method='GET'):
    key = ((CONTROL.parent / 'device-key').read_text().strip() if STANDALONE
           else json.loads((CONTROL / 'device-credential.json').read_text())['key'])
    req = Request(management_base() + '/api/v1/models/' + path, method=method,
                  headers={'Host': 'p8800.api.tiiny', 'Authorization': 'Bearer ' + key})
    with OPENER.open(req, timeout=90) as response:
        return json.load(response)


def observe():
    result = api('running')
    running = result['running']
    if not isinstance(running, list) or not all(isinstance(m, str) and m for m in running):
        raise ValueError('Unexpected model inventory')
    instances = result['instances']
    if not isinstance(result['pending'], list) or not isinstance(instances['running'], list):
        raise ValueError('Unknown device activity')
    busy = result['pending'] or any(
        group != 'running' and rows for group, rows in instances.items()) or any(
        item.get('active_request_count') != 0 or item.get('status') != 'running'
        for item in instances['running'])
    if {item['model_id'] for item in instances['running']} != set(running):
        raise ValueError('Incomplete model inventory')
    return running, busy


def tick():
    if not os.path.ismount('/data'):
        return
    with (CONTROL / 'device.lock').open('r+') as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return
        if STANDALONE and not (CONTROL / 'enabled').is_file():
            return
        if any((CONTROL / name).exists() for name in
               ('control.json', 'maintenance.json', 'interrupt.json')):
            return
        running, busy = observe()
        if busy:
            return
        if not STATE.exists():
            state = {'boot': BOOT, 'models': running}
            if not STANDALONE and sys.argv[1:]:
                state = {'boot': 'initial', 'models': list(dict.fromkeys(running + sys.argv[1:]))}
            save(state)
        state = json.loads(STATE.read_text())
        if not isinstance(state['models'], list) or not all(
                isinstance(m, str) and m and m not in ('.', '..') for m in state['models']):
            raise ValueError('Invalid saved model inventory')
        if state.get('attempt') and state['attempt'][1] not in running:
            print('Previous restore needs inspection', flush=True)
            return
        if state['boot'] != BOOT:
            for model in state['models']:
                if model in running:
                    continue
                if state.get('attempt') == [BOOT, model]:
                    print('Restore needs inspection:', model, flush=True)
                    return
                state['attempt'] = [BOOT, model]
                save(state)
                print('Restoring', model, flush=True)
                api(quote(model, safe='') + '/start', 'POST')
                deadline = time.monotonic() + 360
                while time.monotonic() < deadline:
                    time.sleep(2)
                    running, busy = observe()
                    if model in running and not busy:
                        break
                else:
                    raise TimeoutError(model)
                return
        updated = {'boot': BOOT, 'models': running}
        if state != updated:
            save(updated)


if __name__ == '__main__':
    os.umask(0o077)
    tick()
