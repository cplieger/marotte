#!/usr/bin/env python3
"""Server CPU per request: after a rep, with no browser attached, replay one URL of every GET
route the rep read, again and again, and write per route the server's CPU per read (utime and
stime of the marotte process across the reads, divided by their number), that number, the status
and the body bytes.
Usage: servercpu.py --instance DIR --rep REP.json --out FILE
"""

import argparse
import http.client
import json
import os
import pathlib
import urllib.parse
from functools import partial
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from collections.abc import Callable

LIVE_PORT = 9847
TICK_MS = 1000 / os.sysconf('SC_CLK_TCK')
# A run of Go's garbage collector costs about as much CPU as six reads of a long chat, so five reads
# hold one or none and their mean has two values. A route is read until its reads cost REPLAY_MS of
# CPU, over several collections, or MAX_READS of a cheap one are done.
MIN_READS = 5
MAX_READS = 60
REPLAY_MS = 500


def cpu_ms(pid: int) -> float:
    fields = pathlib.Path(f'/proc/{pid}/stat').read_text().rsplit(') ', 1)[1].split()
    return (int(fields[11]) + int(fields[12])) * TICK_MS


def get(port: int, url: str) -> tuple[int, int]:
    u = urllib.parse.urlsplit(url)
    conn = http.client.HTTPConnection('127.0.0.1', port, timeout=300)
    try:
        conn.request('GET', u.path + (f'?{u.query}' if u.query else ''))
        r = conn.getresponse()
        return r.status, len(r.read())
    finally:
        conn.close()


def replay(read: Callable[[], tuple[int, int]], cpu: Callable[[], float]) -> dict:
    """The answer and the CPU per read of as many reads as the limits above ask for."""
    c0 = cpu()
    n = 0
    while n < MIN_READS or (n < MAX_READS and cpu() - c0 < REPLAY_MS):
        status, size = read()
        n += 1
    return {'status': status, 'bytes': size, 'n': n, 'cpu_ms': round((cpu() - c0) / n, 2)}


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument('--instance', required=True)
    ap.add_argument('--rep', required=True)
    ap.add_argument('--out', required=True)
    a = ap.parse_args()
    inst = json.loads(pathlib.Path(a.instance, 'instance.json').read_text())
    if inst['port'] == LIVE_PORT:
        raise SystemExit(f'servercpu.py: {LIVE_PORT} is the live marotte')
    rep = json.loads(pathlib.Path(a.rep).read_text())
    origin = f'http://127.0.0.1:{inst["port"]}/'
    urls = {}
    for w in rep['windows'].values():
        for route, e in w.get('routes', {}).items():
            if not route.startswith('GET '):
                continue
            if not e['url'].startswith(origin):
                raise SystemExit(f'servercpu.py: {route} was read from {e["url"]}, not {origin}')
            urls.setdefault(route, e['url'])
    routes = {}
    for route, url in sorted(urls.items()):
        # Warm: the replay measures a read the page repeats, not the first one.
        get(inst['port'], url)
        answer = replay(partial(get, inst['port'], url), partial(cpu_ms, inst['pid']))
        routes[route] = {'url': url, **answer}
    pathlib.Path(a.out).write_text(json.dumps({'routes': routes}, indent=1))


if __name__ == '__main__':
    main()
