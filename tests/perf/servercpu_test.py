"""servercpu.py: a route's CPU per read covers enough reads to hold several garbage collections."""

import importlib.util
import pathlib
import unittest

PERF = pathlib.Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('servercpu', PERF / 'measure' / 'servercpu.py')
servercpu = importlib.util.module_from_spec(spec)
spec.loader.exec_module(servercpu)


class Server:
    """A server whose read costs read_ms, and every `every`th read a collection of gc_ms more."""

    def __init__(self, read_ms, gc_ms=0, every=1, before=0):
        self.read_ms, self.gc_ms, self.every, self.reads, self.spent = (
            read_ms,
            gc_ms,
            every,
            before,
            0,
        )

    def read(self):
        self.reads += 1
        self.spent += self.read_ms + (self.gc_ms if self.reads % self.every == 0 else 0)
        return 200, 7

    def cpu(self):
        return self.spent


def replay(server):
    return servercpu.replay(server.read, server.cpu)


class Replay(unittest.TestCase):
    def test_the_mean_hardly_depends_on_where_the_first_collection_falls(self):
        means = [replay(Server(10, gc_ms=60, every=8, before=b))['cpu_ms'] for b in range(8)]
        self.assertLess(max(means) / min(means), 1.2, means)

    def test_a_cheap_route_stops_at_the_most_reads(self):
        self.assertEqual(replay(Server(0))['n'], servercpu.MAX_READS)

    def test_a_dear_route_is_read_the_fewest_times(self):
        self.assertEqual(
            replay(Server(servercpu.REPLAY_MS)),
            {'status': 200, 'bytes': 7, 'n': servercpu.MIN_READS, 'cpu_ms': servercpu.REPLAY_MS},
        )


if __name__ == '__main__':
    unittest.main()
