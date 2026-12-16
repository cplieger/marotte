window.BENCHMARK_DATA = {
  "lastUpdate": 1797388421101,
  "repoUrl": "https://github.com/cplieger/ci",
  "entries": {
    "Benchmark": [
      {
        "commit": {
          "author": {
            "name": "cplieger",
            "username": "cplieger",
            "email": "917744+cplieger@users.noreply.github.com"
          },
          "committer": {
            "name": "Christopher Plieger",
            "username": "cplieger",
            "email": "917744+cplieger@users.noreply.github.com"
          },
          "id": "c3e91b6911fde478a90e1d1cf52e684fa491618e",
          "message": "test: silence per-iteration logging in benchmarks\n\nThree benchmarks logged once per operation through slog.Default(), which\nat benchmark iteration counts produced 4,498,652 of the weekly-bench\njob's 4,511,067 log lines, a 707 MB job log and a 265 MB uploaded\nartifact.\n\nquietLogs(b) swaps the default logger to slog.DiscardHandler for the\nbenchmark's duration, sharing the swap-and-restore with each package's\nexisting capture helper. The whole suite now emits 31 lines and 126 KB.",
          "timestamp": "2026-09-16T12:00:11Z",
          "url": "https://github.com/cplieger/vibekit/commit/c3e91b6911fde478a90e1d1cf52e684fa491618e"
        },
        "date": 1789570116076,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 709,
            "range": "± 3.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 6,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 809.15,
            "range": "± 31.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 107.95,
            "range": "± 1.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 144946.5,
            "range": "± 105.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 2754,
            "range": "± 1.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 942642,
            "range": "± 13273.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 5595,
            "range": "± 145.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 19.29,
            "range": "± 0.13",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 8.4485,
            "range": "± 0.127",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 123.55,
            "range": "± 1.8",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 16.77,
            "range": "± 0.09",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 8.6085,
            "range": "± 2.4435",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 43.12,
            "range": "± 0.085",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 19.035,
            "range": "± 0.07",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 8.445,
            "range": "± 0.149",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 123.1,
            "range": "± 0.2",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 2108.5,
            "range": "± 17.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100",
            "value": 725.4,
            "range": "± 2.4",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20",
            "value": 151.2,
            "range": "± 0.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - B/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5",
            "value": 37.475,
            "range": "± 0.09",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6835.5,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 30,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 4612.5,
            "range": "± 164.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6932,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 30,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4525,
            "range": "± 29.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 200,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 726.6,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 13784836,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 25,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 1083302,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 515502,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 70309,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 1174063,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 20,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 70415,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 10255,
            "range": "± 1.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 52,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 13256,
            "range": "± 200.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 7165.5,
            "range": "± 6.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 37,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 6974.5,
            "range": "± 347.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 10466,
            "range": "± 6.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 58,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 14491,
            "range": "± 186.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 94895.5,
            "range": "± 9230.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 100.5,
            "range": "± 8.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 136941,
            "range": "± 16641.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_deep - B/op",
            "value": 32576,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_deep - allocs/op",
            "value": 131,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_deep",
            "value": 18443.5,
            "range": "± 116.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_medium - B/op",
            "value": 15888,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_medium - allocs/op",
            "value": 66,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_medium",
            "value": 12151.5,
            "range": "± 64.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_shallow - B/op",
            "value": 5360,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_shallow - allocs/op",
            "value": 25,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_shallow",
            "value": 6964,
            "range": "± 60.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_deep - B/op",
            "value": 66624,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_deep - allocs/op",
            "value": 264,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_deep",
            "value": 33204.5,
            "range": "± 443.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_medium - B/op",
            "value": 32016,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_medium - allocs/op",
            "value": 129,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_medium",
            "value": 20065.5,
            "range": "± 143.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_shallow - B/op",
            "value": 10224,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_shallow - allocs/op",
            "value": 44,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_shallow",
            "value": 9492.5,
            "range": "± 82.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_deep - B/op",
            "value": 12608,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_deep - allocs/op",
            "value": 53,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_deep",
            "value": 9692,
            "range": "± 81.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_medium - B/op",
            "value": 6416,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_medium - allocs/op",
            "value": 29,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_medium",
            "value": 7400,
            "range": "± 40.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_shallow - B/op",
            "value": 2544,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_shallow - allocs/op",
            "value": 14,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_shallow",
            "value": 5498,
            "range": "± 86.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 93.115,
            "range": "± 1.33",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 93.265,
            "range": "± 1.87",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 92.785,
            "range": "± 1.04",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 190.85,
            "range": "± 3.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 2076,
            "range": "± 50.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7904,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 10444.5,
            "range": "± 219.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - B/op",
            "value": 160,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1",
            "value": 112.4,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - B/op",
            "value": 3456,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20",
            "value": 2898,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - B/op",
            "value": 896,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5",
            "value": 423.3,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32190,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 99846.5,
            "range": "± 1085.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8022,
            "range": "± 1.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 25704.5,
            "range": "± 387.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63765.5,
            "range": "± 5.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 234205,
            "range": "± 3344.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 81143.5,
            "range": "± 1006.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66313.5,
            "range": "± 3.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 10817.5,
            "range": "± 476.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605561,
            "range": "± 171.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 7860969,
            "range": "± 65459.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567526.5,
            "range": "± 13.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 618876,
            "range": "± 8678.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84214.5,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 101268.5,
            "range": "± 929.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 108.5,
            "range": "± 4.25",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 10,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 8612,
            "range": "± 56.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 108.45,
            "range": "± 2.1",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 14752.5,
            "range": "± 60.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 15142,
            "range": "± 116.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 14868,
            "range": "± 148.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 2336,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 28,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 14826,
            "range": "± 138.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 2352,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 28,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 14852,
            "range": "± 108.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 279.35,
            "range": "± 1.75",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 3856,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 47,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 24177,
            "range": "± 83.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15712,
            "range": "± 33.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 268438.5,
            "range": "± 2053.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 507.3,
            "range": "± 7.45",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84489.5,
            "range": "± 44.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 113042,
            "range": "± 1217.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18824.5,
            "range": "± 16.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 24351.5,
            "range": "± 183.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs - B/op",
            "value": 30240,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs - allocs/op",
            "value": 210,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs",
            "value": 30348,
            "range": "± 570.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs - B/op",
            "value": 32664,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs - allocs/op",
            "value": 211,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs",
            "value": 35926.5,
            "range": "± 408.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs - B/op",
            "value": 7688,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs - allocs/op",
            "value": 71,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs",
            "value": 8993.5,
            "range": "± 164.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 233,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1904.5,
            "range": "± 30.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 529,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 4579,
            "range": "± 116.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6972.5,
            "range": "± 9.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 59387.5,
            "range": "± 3296.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 497,
            "range": "± 1.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 4303.5,
            "range": "± 21.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 280.6,
            "range": "± 4.55",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 544.1,
            "range": "± 3.25",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_AppendMessage - B/op",
            "value": 2908210,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_AppendMessage - allocs/op",
            "value": 1082,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_AppendMessage",
            "value": 3641906,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 1228021,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 28,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 78620,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 4747,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 35,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 9595,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 976,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 12,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 4631,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 180978.5,
            "range": "± 1114.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 1554,
            "range": "± 3.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 219521.5,
            "range": "± 4879.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 421635.5,
            "range": "± 22790.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 13,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 101630,
            "range": "± 7197.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 3161.5,
            "range": "± 153.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 17,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 3938.5,
            "range": "± 200.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 56,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 502.5,
            "range": "± 2.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - B/op",
            "value": 5000,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - allocs/op",
            "value": 114,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100",
            "value": 90327,
            "range": "± 1150.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - B/op",
            "value": 33992,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - allocs/op",
            "value": 1014,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000",
            "value": 887604.5,
            "range": "± 7586.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - B/op",
            "value": 2248,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - allocs/op",
            "value": 34,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20",
            "value": 19357.5,
            "range": "± 151.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - B/op",
            "value": 1768,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - allocs/op",
            "value": 19,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5",
            "value": 5935.5,
            "range": "± 137.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - B/op",
            "value": 17800,
            "range": "± 0.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - allocs/op",
            "value": 514,
            "range": "± 0.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500",
            "value": 448320.5,
            "range": "± 4127.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "Christopher Plieger",
            "username": "cplieger",
            "email": "917744+cplieger@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "e649f74b9994c77ff30ed24a704810d9cdba8693",
          "message": "chore(devdeps): update dependency @types/node to v25.9.8 (#1319)",
          "timestamp": "2026-09-22T01:25:37Z",
          "url": "https://github.com/cplieger/vibekit/commit/e649f74b9994c77ff30ed24a704810d9cdba8693"
        },
        "date": 1790125899637,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 720,
            "range": "± 15",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 1015.1,
            "range": "± 145.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 85.985,
            "range": "± 8.48",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 144915,
            "range": "± 101.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 2753,
            "range": "± 1",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 975407.5,
            "range": "± 7545",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 6293.5,
            "range": "± 348",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 22.105,
            "range": "± 0.92",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 8.6485,
            "range": "± 0.227",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 124.7,
            "range": "± 1.8",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 18.61,
            "range": "± 1.48",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 8.687,
            "range": "± 1.534",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 43.175,
            "range": "± 2.435",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 21.85,
            "range": "± 0.725",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 8.5165,
            "range": "± 0.223",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 123.65,
            "range": "± 0.55",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 2030,
            "range": "± 119.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100",
            "value": 727.3,
            "range": "± 5.9",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20",
            "value": 151.55,
            "range": "± 0.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5",
            "value": 37.61,
            "range": "± 1.045",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6836,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 4757,
            "range": "± 664.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6932,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4612.5,
            "range": "± 41",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 200,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 715,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 13784669,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 25,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 1504291,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 452810,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 69664,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 761429,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 20,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 60462,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 10255,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 52,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 13574.5,
            "range": "± 464",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 7165,
            "range": "± 5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 37,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 7028,
            "range": "± 304.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 10466,
            "range": "± 14.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 14710.5,
            "range": "± 924",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 87314,
            "range": "± 7603",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 94,
            "range": "± 5.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 124752.5,
            "range": "± 14004",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_deep - B/op",
            "value": 32576,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_deep - allocs/op",
            "value": 131,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_deep",
            "value": 18183,
            "range": "± 2284.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_medium - B/op",
            "value": 15888,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_medium - allocs/op",
            "value": 66,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_medium",
            "value": 11794.5,
            "range": "± 96.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_shallow - B/op",
            "value": 5360,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_shallow - allocs/op",
            "value": 25,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_shallow",
            "value": 6602.5,
            "range": "± 182.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_deep - B/op",
            "value": 66624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_deep - allocs/op",
            "value": 264,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_deep",
            "value": 33146,
            "range": "± 132.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_medium - B/op",
            "value": 32016,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_medium - allocs/op",
            "value": 129,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_medium",
            "value": 19562,
            "range": "± 77",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_shallow - B/op",
            "value": 10224,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_shallow - allocs/op",
            "value": 44,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_shallow",
            "value": 9036,
            "range": "± 43",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_deep - B/op",
            "value": 12608,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_deep - allocs/op",
            "value": 53,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_deep",
            "value": 9364.5,
            "range": "± 45",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_medium - B/op",
            "value": 6416,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_medium - allocs/op",
            "value": 29,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_medium",
            "value": 7101.5,
            "range": "± 612.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_shallow - B/op",
            "value": 2544,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_shallow - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_shallow",
            "value": 5155,
            "range": "± 76.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 92.91,
            "range": "± 12.915",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 92.26,
            "range": "± 2.66",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 92.595,
            "range": "± 1.4",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 191.3,
            "range": "± 13.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 2070.5,
            "range": "± 54.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7906,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 10617.5,
            "range": "± 155",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - B/op",
            "value": 160,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1",
            "value": 114,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - B/op",
            "value": 3456,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20",
            "value": 2972,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - B/op",
            "value": 896,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5",
            "value": 427.2,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32189,
            "range": "± 5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 97309.5,
            "range": "± 358.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8022.5,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 25043,
            "range": "± 139",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63762.5,
            "range": "± 7",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 227868,
            "range": "± 6793",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 80669.5,
            "range": "± 2724",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66315,
            "range": "± 3",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 11797,
            "range": "± 741",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605402,
            "range": "± 132",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 7654916.5,
            "range": "± 464054",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567529,
            "range": "± 23.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 626217,
            "range": "± 9344",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84214,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 100729,
            "range": "± 708",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 106.55,
            "range": "± 4.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 9,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 8406,
            "range": "± 59.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 106.4,
            "range": "± 8",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 15796,
            "range": "± 62",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 16071.5,
            "range": "± 62.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 15937.5,
            "range": "± 264.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 2336,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 28,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 13746.5,
            "range": "± 209",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 2352,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 28,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 13831,
            "range": "± 64",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 280.2,
            "range": "± 7.2",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 3856,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 47,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 22571.5,
            "range": "± 796.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15699,
            "range": "± 21.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 266904,
            "range": "± 7085",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 503.75,
            "range": "± 9.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84546.5,
            "range": "± 85.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 109490,
            "range": "± 573.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18849.5,
            "range": "± 9",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 23626,
            "range": "± 63",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs - B/op",
            "value": 30240,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs - allocs/op",
            "value": 210,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs",
            "value": 29554.5,
            "range": "± 251",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs - B/op",
            "value": 32664,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs - allocs/op",
            "value": 211,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs",
            "value": 35024,
            "range": "± 277",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs - B/op",
            "value": 7688,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs - allocs/op",
            "value": 71,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs",
            "value": 8680,
            "range": "± 79",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 233,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1894.5,
            "range": "± 39",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 530,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 4668,
            "range": "± 109",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6969,
            "range": "± 6.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 59177.5,
            "range": "± 2853",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 497.5,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 4328.5,
            "range": "± 133.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 278.6,
            "range": "± 16.65",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 534.6,
            "range": "± 15.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_AppendMessage - B/op",
            "value": 10053653,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_AppendMessage - allocs/op",
            "value": 3002,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_AppendMessage",
            "value": 8795582,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 1069780,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 28,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 76553,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 4752,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 35,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 9975,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 976,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 12,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 4701,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 180581.5,
            "range": "± 903.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 1554,
            "range": "± 3.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 216005.5,
            "range": "± 2823",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 480748.5,
            "range": "± 104298",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 13,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 96066,
            "range": "± 7190.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 3104.5,
            "range": "± 125.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 17,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 4492.5,
            "range": "± 839",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 56,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 486.2,
            "range": "± 2.8",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - B/op",
            "value": 5000,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - allocs/op",
            "value": 114,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100",
            "value": 90246,
            "range": "± 1253",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - B/op",
            "value": 33992,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - allocs/op",
            "value": 1014,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000",
            "value": 887691,
            "range": "± 4360",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - B/op",
            "value": 2248,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - allocs/op",
            "value": 34,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20",
            "value": 19282,
            "range": "± 96",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - B/op",
            "value": 1768,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - allocs/op",
            "value": 19,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5",
            "value": 5946,
            "range": "± 128.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - B/op",
            "value": 17800,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - allocs/op",
            "value": 514,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500",
            "value": 444654,
            "range": "± 2183.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "Christopher Plieger",
            "username": "cplieger",
            "email": "917744+cplieger@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "ec692c4f6ae5b4abd23348ae3edb81d02f87dd6d",
          "message": "chore(deps): update kiro-cli to v2.26.0 (#1332)",
          "timestamp": "2026-09-29T19:30:00Z",
          "url": "https://github.com/cplieger/vibekit/commit/ec692c4f6ae5b4abd23348ae3edb81d02f87dd6d"
        },
        "date": 1790734199740,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 703,
            "range": "± 22.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 872.4,
            "range": "± 114.95",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 85.565,
            "range": "± 2.955",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 144565,
            "range": "± 147.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 2750.5,
            "range": "± 2",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 832760.5,
            "range": "± 7369",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 3806.5,
            "range": "± 180",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 15.38,
            "range": "± 0.12",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 5.8015,
            "range": "± 0.027",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 78.24,
            "range": "± 0.37",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 15.06,
            "range": "± 0.64",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 5.8995,
            "range": "± 0.745",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 37.42,
            "range": "± 0.48",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 15.88,
            "range": "± 0.34",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 5.854,
            "range": "± 0.0665",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 76.06,
            "range": "± 2.11",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 1492.5,
            "range": "± 32.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100",
            "value": 522.55,
            "range": "± 14",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20",
            "value": 106.15,
            "range": "± 3.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5",
            "value": 28.17,
            "range": "± 0.61",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6836,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 3375,
            "range": "± 106",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6932.5,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 3377,
            "range": "± 59.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 200,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 480.4,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 13785089,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 25,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 1166288,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 536606,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 61916,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 1135277,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 20,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 68049,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 10255,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 52,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 10068,
            "range": "± 512",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 7164.5,
            "range": "± 5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 37,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 5128.5,
            "range": "± 138",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 10469,
            "range": "± 19.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 10673.5,
            "range": "± 526.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 161204.5,
            "range": "± 21008.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 141,
            "range": "± 13",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 165414.5,
            "range": "± 21426.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_deep - B/op",
            "value": 32576,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_deep - allocs/op",
            "value": 131,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_deep",
            "value": 14473.5,
            "range": "± 121.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_medium - B/op",
            "value": 15888,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_medium - allocs/op",
            "value": 66,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_medium",
            "value": 9702.5,
            "range": "± 166.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_shallow - B/op",
            "value": 5360,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_shallow - allocs/op",
            "value": 25,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_15_shallow",
            "value": 5623,
            "range": "± 53.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_deep - B/op",
            "value": 66624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_deep - allocs/op",
            "value": 264,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_deep",
            "value": 26015.5,
            "range": "± 453",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_medium - B/op",
            "value": 32016,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_medium - allocs/op",
            "value": 129,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_medium",
            "value": 15748.5,
            "range": "± 196.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_shallow - B/op",
            "value": 10224,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_shallow - allocs/op",
            "value": 44,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_30_shallow",
            "value": 7617,
            "range": "± 109.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_deep - B/op",
            "value": 12608,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_deep - allocs/op",
            "value": 53,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_deep",
            "value": 7738.5,
            "range": "± 46.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_medium - B/op",
            "value": 6416,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_medium - allocs/op",
            "value": 29,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_medium",
            "value": 6037,
            "range": "± 139",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_shallow - B/op",
            "value": 2544,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_shallow - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkIgnoreMatcherMatches/rules_5_shallow",
            "value": 4632,
            "range": "± 18.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 69.78,
            "range": "± 1.455",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 69.355,
            "range": "± 1.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 69.635,
            "range": "± 0.795",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 138,
            "range": "± 7.65",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 1509.5,
            "range": "± 70",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7903.5,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 7885,
            "range": "± 189",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - B/op",
            "value": 160,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1",
            "value": 94.21,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - B/op",
            "value": 3456,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20",
            "value": 2434,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - B/op",
            "value": 896,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5",
            "value": 371.2,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32190,
            "range": "± 3",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 70261.5,
            "range": "± 478.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8022,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 18140.5,
            "range": "± 332.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63758.5,
            "range": "± 7.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 165760,
            "range": "± 2897",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 68976,
            "range": "± 805",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66316,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 9264,
            "range": "± 689.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605456.5,
            "range": "± 240",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 7299966,
            "range": "± 103330.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567529,
            "range": "± 21",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 526682.5,
            "range": "± 9481",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84212.5,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 70120.5,
            "range": "± 484.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 82.165,
            "range": "± 2.785",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 10,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 6386.5,
            "range": "± 45.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 81.915,
            "range": "± 1.38",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 14519.5,
            "range": "± 281",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 14659.5,
            "range": "± 210.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 14623,
            "range": "± 136",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 2336,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 28,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 12304,
            "range": "± 38",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 2352,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 28,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 12312,
            "range": "± 34.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 224.8,
            "range": "± 1.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 3856,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 47,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 20048.5,
            "range": "± 236",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15693.5,
            "range": "± 27",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 207737,
            "range": "± 2994.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 362.4,
            "range": "± 3.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84538.5,
            "range": "± 30.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 85311,
            "range": "± 495.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18844,
            "range": "± 12.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 17953,
            "range": "± 147",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs - B/op",
            "value": 30240,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs - allocs/op",
            "value": 210,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs",
            "value": 22348,
            "range": "± 315.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs - B/op",
            "value": 32664,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs - allocs/op",
            "value": 211,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs",
            "value": 26547.5,
            "range": "± 269",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs - B/op",
            "value": 7688,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs - allocs/op",
            "value": 71,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs",
            "value": 6494.5,
            "range": "± 76.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 233,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1357.5,
            "range": "± 16",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 529,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 3257.5,
            "range": "± 178",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6976.5,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 43536,
            "range": "± 596.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 498,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 3144.5,
            "range": "± 90.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 218.95,
            "range": "± 5.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 394.6,
            "range": "± 1.9",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_AppendMessage - B/op",
            "value": 14489075,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_AppendMessage - allocs/op",
            "value": 4145,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_AppendMessage",
            "value": 8657991,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 1326339,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 28,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 86220,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 5000,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 35,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 7828,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 976,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 12,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 3608,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 180367,
            "range": "± 972",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 1553,
            "range": "± 2",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 167171,
            "range": "± 5172.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 592729,
            "range": "± 107372",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 13,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 87901,
            "range": "± 12301",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 3231.5,
            "range": "± 97",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 17,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 3158.5,
            "range": "± 215.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 56,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 307.35,
            "range": "± 5.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - B/op",
            "value": 5000,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - allocs/op",
            "value": 114,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100",
            "value": 67388.5,
            "range": "± 496.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - B/op",
            "value": 33992,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - allocs/op",
            "value": 1014,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000",
            "value": 653164.5,
            "range": "± 4680.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - B/op",
            "value": 2248,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - allocs/op",
            "value": 34,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20",
            "value": 14813,
            "range": "± 264.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - B/op",
            "value": 1768,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - allocs/op",
            "value": 19,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5",
            "value": 4773,
            "range": "± 87",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - B/op",
            "value": 17800,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - allocs/op",
            "value": 514,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500",
            "value": 330094,
            "range": "± 2374.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "Christopher Plieger",
            "username": "cplieger",
            "email": "917744+cplieger@users.noreply.github.com"
          },
          "committer": {
            "name": "Christopher Plieger",
            "username": "cplieger",
            "email": "917744+cplieger@users.noreply.github.com"
          },
          "id": "326d0b9396287ba28087fe2d13938ce04116e3ea",
          "message": "fix: apply a stray backspace character typed into a text field\n\nCancelling a dead key with Backspace can commit the accent plus a\nliteral U+0008 instead of deleting anything. Every text field and\ntextarea now applies each U+0008 as the backspace it stands for, in\none undo step, once any composition has ended. The shell panel's\ninput is left alone, since a terminal must receive U+0008.\n\nThe generated environment doc also says an apt hit from the tools\nsearch needs its apt: source in the install request.",
          "timestamp": "2026-10-07T00:37:49Z",
          "url": "https://github.com/cplieger/marotte/commit/326d0b9396287ba28087fe2d13938ce04116e3ea"
        },
        "date": 1791339264746,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 877,
            "range": "± 14",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 1120.5,
            "range": "± 227.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 100.8,
            "range": "± 3.47",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 144931,
            "range": "± 97",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 2753,
            "range": "± 1",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 908819,
            "range": "± 14042.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 6154,
            "range": "± 343",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 20.12,
            "range": "± 0.215",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 8.6265,
            "range": "± 0.0445",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 129.65,
            "range": "± 4.1",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 16.285,
            "range": "± 1.53",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 8.6035,
            "range": "± 3.822",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 43.2,
            "range": "± 1.315",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 20.11,
            "range": "± 0.03",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 8.66,
            "range": "± 0.23",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 123,
            "range": "± 0.45",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 2039.5,
            "range": "± 6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100",
            "value": 1915,
            "range": "± 2.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20",
            "value": 389.65,
            "range": "± 0.75",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5",
            "value": 98.79,
            "range": "± 1.575",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6836,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 4708.5,
            "range": "± 258.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6933,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4664.5,
            "range": "± 31",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 200,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 684.5,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 20502686,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 14,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 2226793,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 455795,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 9,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 73085,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 905833,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 9,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 62779,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 12746,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 78,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 35681.5,
            "range": "± 978",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 7180.5,
            "range": "± 5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 38,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 7288,
            "range": "± 332.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 13022.5,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 84,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 37881.5,
            "range": "± 2687.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 53425.5,
            "range": "± 1842.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 56,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 18174,
            "range": "± 1015",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 94.975,
            "range": "± 0.51",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 94.635,
            "range": "± 0.56",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 94.805,
            "range": "± 0.78",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 201.15,
            "range": "± 11.95",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 2083.5,
            "range": "± 51.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7904,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 10731.5,
            "range": "± 201.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - B/op",
            "value": 224,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1",
            "value": 135.6,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - B/op",
            "value": 4864,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20",
            "value": 4172,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - B/op",
            "value": 1152,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5",
            "value": 562.8,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32187.5,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 97695.5,
            "range": "± 2624.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8022,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 25085,
            "range": "± 1888.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63765,
            "range": "± 6",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 227911.5,
            "range": "± 946",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 80884.5,
            "range": "± 203",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66313.5,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 11790,
            "range": "± 1896",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605369.5,
            "range": "± 214",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 9907049,
            "range": "± 106251",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567518.5,
            "range": "± 16",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 729142,
            "range": "± 7726",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84214.5,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 105874.5,
            "range": "± 3408",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 103.35,
            "range": "± 3.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 9,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 8363.5,
            "range": "± 51.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 103.25,
            "range": "± 1.8",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 15355,
            "range": "± 599",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 15716,
            "range": "± 448.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 15386,
            "range": "± 247.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3312,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 56,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 15597,
            "range": "± 199",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3328,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 56,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 15641.5,
            "range": "± 555.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 292.35,
            "range": "± 15.1",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4832,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 75,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 23910.5,
            "range": "± 164",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15712.5,
            "range": "± 18",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 267994.5,
            "range": "± 4620",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 502.8,
            "range": "± 9.25",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84518.5,
            "range": "± 66.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 109553,
            "range": "± 520.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18849,
            "range": "± 11",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 23770.5,
            "range": "± 229",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs - B/op",
            "value": 30240,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs - allocs/op",
            "value": 210,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/20_docs",
            "value": 29910,
            "range": "± 790.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs - B/op",
            "value": 32664,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs - allocs/op",
            "value": 211,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/50_docs",
            "value": 35568.5,
            "range": "± 196.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs - B/op",
            "value": 7688,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs - allocs/op",
            "value": 71,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScanKiroDirFS/5_docs",
            "value": 8758,
            "range": "± 676.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 233,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1849.5,
            "range": "± 119.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 529,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 4554.5,
            "range": "± 88",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6969,
            "range": "± 7.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 59503,
            "range": "± 537",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 498,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 4301.5,
            "range": "± 68.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 288.65,
            "range": "± 6.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 509.55,
            "range": "± 3.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1873,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 14,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 8039,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 1125235,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 14,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 77711,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 3794,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 38,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 19078,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 1040,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 4847,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 180776,
            "range": "± 868",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 347,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 209057.5,
            "range": "± 7884.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 447773.5,
            "range": "± 70295",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 4,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 106081.5,
            "range": "± 4502.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 2097,
            "range": "± 30",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 12,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 4666.5,
            "range": "± 303.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 56,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 475.55,
            "range": "± 1.95",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - B/op",
            "value": 5208,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - allocs/op",
            "value": 114,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100",
            "value": 90196.5,
            "range": "± 148",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - B/op",
            "value": 34200,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - allocs/op",
            "value": 1014,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000",
            "value": 887293,
            "range": "± 2024",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - B/op",
            "value": 2456,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - allocs/op",
            "value": 34,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20",
            "value": 19291.5,
            "range": "± 311.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - B/op",
            "value": 1976,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - allocs/op",
            "value": 19,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5",
            "value": 6343,
            "range": "± 382.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - B/op",
            "value": 18008,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - allocs/op",
            "value": 514,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500",
            "value": 444526.5,
            "range": "± 895.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "tribble-trouble[bot]",
            "username": "tribble-trouble[bot]",
            "email": "338123824+tribble-trouble[bot]@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "cdcbf0a679bfb389c2cfb7b8ba038ff1384d4f45",
          "message": "chore(deps): update cplieger/ci digest to c0fd11f (#811)\n\nCo-authored-by: tribble-trouble[bot] <338123824+tribble-trouble[bot]@users.noreply.github.com>",
          "timestamp": "2026-10-13T23:09:48Z",
          "url": "https://github.com/cplieger/ci/commit/cdcbf0a679bfb389c2cfb7b8ba038ff1384d4f45"
        },
        "date": 1791933103179,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 1271,
            "range": "± 9.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 8,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 1035.5,
            "range": "± 291",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 66.64,
            "range": "± 3.94",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 144710,
            "range": "± 120.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 2752,
            "range": "± 1.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 567467.5,
            "range": "± 10796.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 3215.5,
            "range": "± 65",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 13.12,
            "range": "± 0.255",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 4.268,
            "range": "± 0.1165",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 56.085,
            "range": "± 1.095",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 11.61,
            "range": "± 0.305",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 4.4155,
            "range": "± 0.8475",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 27.96,
            "range": "± 0.875",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 13.17,
            "range": "± 0.33",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 4.27,
            "range": "± 0.154",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 56.64,
            "range": "± 1.61",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 1053.5,
            "range": "± 38.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_100",
            "value": 1129,
            "range": "± 44",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_20",
            "value": 232.25,
            "range": "± 10.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCheapestModel/catalog_5",
            "value": 58.14,
            "range": "± 2.275",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6837,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 2593.5,
            "range": "± 74",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6934,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 2608,
            "range": "± 150.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 200,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 352.6,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 20503217,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 15,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 1522281,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 770331,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 10,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 69913,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 2020983,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 9,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 92064,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 12744.5,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 20460,
            "range": "± 873.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 7165,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 38,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 3707.5,
            "range": "± 150.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 13022,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 83,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 20455.5,
            "range": "± 675",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 48384,
            "range": "± 2771",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 55,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 8790.5,
            "range": "± 776",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 61.39,
            "range": "± 2.27",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 59.85,
            "range": "± 2.335",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 61.665,
            "range": "± 1.595",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 104.95,
            "range": "± 3.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 1153,
            "range": "± 22",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7903,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 5915.5,
            "range": "± 293.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - B/op",
            "value": 224,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1",
            "value": 87.02,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - B/op",
            "value": 4864,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20",
            "value": 2353,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - B/op",
            "value": 1152,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5",
            "value": 360.3,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32188.5,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 48766.5,
            "range": "± 1206.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8022.5,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 13036,
            "range": "± 362.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63766,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 116520.5,
            "range": "± 7909.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 45673.5,
            "range": "± 2008",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66309,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 6281,
            "range": "± 247",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605237.5,
            "range": "± 103",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 4950446,
            "range": "± 159381",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567518,
            "range": "± 16.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 390028,
            "range": "± 14185.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84211,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 52059.5,
            "range": "± 883",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 71.59,
            "range": "± 1.95",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 10,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 4993,
            "range": "± 61.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 72.57,
            "range": "± 1.96",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 11484.5,
            "range": "± 286.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 11690.5,
            "range": "± 428",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 11595,
            "range": "± 204",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3312,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 56,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 11132.5,
            "range": "± 276",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3328,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 56,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 10967,
            "range": "± 221",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 154.25,
            "range": "± 5.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4832,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 75,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 17057.5,
            "range": "± 319.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15690,
            "range": "± 18.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 136123,
            "range": "± 3563",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 275.85,
            "range": "± 16.25",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84477.5,
            "range": "± 48.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 56711.5,
            "range": "± 1831.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18840.5,
            "range": "± 9",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 11462,
            "range": "± 426.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 233,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 976.65,
            "range": "± 15.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 529,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 2416,
            "range": "± 70.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6966,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 30989,
            "range": "± 931.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 497,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 2336.5,
            "range": "± 72",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 164,
            "range": "± 8.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 291.4,
            "range": "± 7.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1809,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 5109,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 2259111,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 15,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 105155,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 3742,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 37,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 10520,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 1056,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 2624,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 185408,
            "range": "± 2127.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 450,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 128932,
            "range": "± 5648.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 791851.5,
            "range": "± 58664",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 104851.5,
            "range": "± 7632",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 2105,
            "range": "± 39",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 12,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 102214.5,
            "range": "± 10304",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 56,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 210.45,
            "range": "± 7.1",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - B/op",
            "value": 5400,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100 - allocs/op",
            "value": 114,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=100",
            "value": 55783.5,
            "range": "± 2332.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - B/op",
            "value": 34392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000 - allocs/op",
            "value": 1014,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=1000",
            "value": 530250,
            "range": "± 24166.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - B/op",
            "value": 2648,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20 - allocs/op",
            "value": 34,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=20",
            "value": 11696,
            "range": "± 396",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - B/op",
            "value": 2168,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5 - allocs/op",
            "value": 19,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=5",
            "value": 3961,
            "range": "± 114.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - B/op",
            "value": 18200,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500 - allocs/op",
            "value": 514,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkUtilityBridge_DrainResponse/chunks=500",
            "value": 264289,
            "range": "± 9216",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "tribble-trouble[bot]",
            "username": "tribble-trouble[bot]",
            "email": "338123824+tribble-trouble[bot]@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "abfa287def13931d24f19adc7c8fbc3850f34fa1",
          "message": "chore(deps): lock file maintenance (#1760)\n\nchore(deps): lock file maintenance\n\nCo-authored-by: tribble-trouble[bot] <338123824+tribble-trouble[bot]@users.noreply.github.com>",
          "timestamp": "2026-10-20T22:16:40Z",
          "url": "https://github.com/cplieger/marotte/commit/abfa287def13931d24f19adc7c8fbc3850f34fa1"
        },
        "date": 1792537663629,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 314,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 720.65,
            "range": "± 27.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 96.38,
            "range": "± 1.47",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 189057.5,
            "range": "± 132.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 3277,
            "range": "± 1.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 1194887.5,
            "range": "± 54670.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 6012,
            "range": "± 180.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 19.865,
            "range": "± 0.025",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 8.1275,
            "range": "± 0.1205",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 127.7,
            "range": "± 2",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 16.63,
            "range": "± 0.57",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 8.251,
            "range": "± 4.465",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 43.11,
            "range": "± 0.06",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 19.305,
            "range": "± 0.035",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 8.067,
            "range": "± 0.166",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 122.5,
            "range": "± 0.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 2040,
            "range": "± 45.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6837,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 4690,
            "range": "± 333.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6933,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4633,
            "range": "± 52",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 200,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 700.1,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 20502734,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 15,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 2252628,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 463315,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 10,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 69884,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 1047269,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 9,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 66854,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 12904,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 35374,
            "range": "± 286.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 7630.5,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 45,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 8419.5,
            "range": "± 389.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 13179.5,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 83,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 37714,
            "range": "± 691.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 52309,
            "range": "± 1551",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 56,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 17874,
            "range": "± 1231",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 94.595,
            "range": "± 1.335",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 94.535,
            "range": "± 5.205",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 94.685,
            "range": "± 0.425",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 189.55,
            "range": "± 1.95",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 2066,
            "range": "± 26",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7906,
            "range": "± 3",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 10541.5,
            "range": "± 156.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - B/op",
            "value": 224,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1",
            "value": 134,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - B/op",
            "value": 4864,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20",
            "value": 4221,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - B/op",
            "value": 1152,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5",
            "value": 552.7,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32189,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 100000,
            "range": "± 338",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8023,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 25546,
            "range": "± 333.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63765.5,
            "range": "± 7",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 233421.5,
            "range": "± 1260",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 80470,
            "range": "± 1338",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66313.5,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 12067.5,
            "range": "± 818.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605433,
            "range": "± 146.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 7542704,
            "range": "± 46798.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567539,
            "range": "± 17",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 611588.5,
            "range": "± 7259.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84211.5,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 106252,
            "range": "± 281.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 103.15,
            "range": "± 2.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 9,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 8379,
            "range": "± 195.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 103.25,
            "range": "± 1.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 15198,
            "range": "± 47",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 15516.5,
            "range": "± 95.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 15374.5,
            "range": "± 59.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 15508,
            "range": "± 804.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3408,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 15587,
            "range": "± 97",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 290.8,
            "range": "± 4.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4912,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 23743,
            "range": "± 47",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15696,
            "range": "± 29.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 273285.5,
            "range": "± 1789",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 495.4,
            "range": "± 35.8",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84517,
            "range": "± 95.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 109938,
            "range": "± 941.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18855.5,
            "range": "± 12",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 23691,
            "range": "± 91.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 232,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1865.5,
            "range": "± 46.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 528,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 4518.5,
            "range": "± 101",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6967,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 58583.5,
            "range": "± 441",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 497,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 4269,
            "range": "± 73",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 282.5,
            "range": "± 7.35",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 552.35,
            "range": "± 23.1",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1809,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 7876,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 1111057,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 15,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 75686,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 3800,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 37,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 19693,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 1088,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 4806,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 189514,
            "range": "± 2898.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 450,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 224325.5,
            "range": "± 14730.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 444473,
            "range": "± 31834.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 109900,
            "range": "± 5153.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 2705,
            "range": "± 121",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 12,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 73555,
            "range": "± 5421.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 56,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 482,
            "range": "± 17",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "tribble-trouble[bot]",
            "username": "tribble-trouble[bot]",
            "email": "338123824+tribble-trouble[bot]@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "96e3f0d23406ca5bfd5f59d85501c72df8d6d511",
          "message": "fix(deps): update module golang.org/x/net to v0.62.0 (#1794)\n\nfix(deps): update module golang.org/x/net to v0.62.0\n\nCo-authored-by: tribble-trouble[bot] <338123824+tribble-trouble[bot]@users.noreply.github.com>",
          "timestamp": "2026-10-27T20:17:53Z",
          "url": "https://github.com/cplieger/marotte/commit/96e3f0d23406ca5bfd5f59d85501c72df8d6d511"
        },
        "date": 1793142204436,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 324,
            "range": "± 19.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 811,
            "range": "± 122.25",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 102.85,
            "range": "± 4.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 189024.5,
            "range": "± 136",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 3278,
            "range": "± 1",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 1204302.5,
            "range": "± 19347.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 6163,
            "range": "± 203",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 20.02,
            "range": "± 0.215",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 8.135,
            "range": "± 0.0765",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 126.55,
            "range": "± 0.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 16.71,
            "range": "± 1.44",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 8.49,
            "range": "± 3.657",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 43.225,
            "range": "± 0.535",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 20.415,
            "range": "± 0.115",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 8.217,
            "range": "± 0.123",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 123.4,
            "range": "± 0.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 2025.5,
            "range": "± 19.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6837,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 4760.5,
            "range": "± 278",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6933,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 30,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4778.5,
            "range": "± 682",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 200,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 707.1,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 20503071,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 16,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 2307713,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 429440,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 10,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 71970,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 871685,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 9,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 68350,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 12905,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 37122.5,
            "range": "± 746",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 7630.5,
            "range": "± 5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 45,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 8285,
            "range": "± 350",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 13181,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 83,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 39167.5,
            "range": "± 831.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 39917,
            "range": "± 2684.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 53,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 21164,
            "range": "± 2124.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 98.245,
            "range": "± 3.33",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 98.17,
            "range": "± 0.83",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 99.205,
            "range": "± 6.72",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 195.35,
            "range": "± 3.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 2116.5,
            "range": "± 26.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7904,
            "range": "± 3",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 10676.5,
            "range": "± 271.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - B/op",
            "value": 224,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1",
            "value": 137.2,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - B/op",
            "value": 4864,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20",
            "value": 4260,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - B/op",
            "value": 1152,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5",
            "value": 576.9,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32189,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 100578,
            "range": "± 431.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8022.5,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 25723,
            "range": "± 120.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63769,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 235827.5,
            "range": "± 1678",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 81077,
            "range": "± 2775",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66317,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 11527,
            "range": "± 868",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605408,
            "range": "± 159.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 8014917,
            "range": "± 503377.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567539.5,
            "range": "± 14",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 639502.5,
            "range": "± 7498",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84212,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 103473.5,
            "range": "± 1777.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 103.1,
            "range": "± 4.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 9,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 8356,
            "range": "± 49",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 104.2,
            "range": "± 7.45",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 12363.5,
            "range": "± 152",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 12787.5,
            "range": "± 612.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 12493,
            "range": "± 195",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 15220.5,
            "range": "± 348",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3408,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 15325,
            "range": "± 109",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 296.15,
            "range": "± 3.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4912,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 23411.5,
            "range": "± 255",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15709.5,
            "range": "± 20.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 274914.5,
            "range": "± 1637.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 495.15,
            "range": "± 3.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84535.5,
            "range": "± 82",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 110862.5,
            "range": "± 1126.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18851,
            "range": "± 11",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 24178.5,
            "range": "± 248.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 232,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1884,
            "range": "± 15.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 529,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 4610.5,
            "range": "± 273.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6969,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 59280.5,
            "range": "± 4428.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 497,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 4320,
            "range": "± 94",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 283.6,
            "range": "± 20.1",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 549.15,
            "range": "± 6.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1802,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 12,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 240240,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 1018980,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 15,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 78171,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 3754,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 37,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 262995,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 1088,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 5265,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 189241,
            "range": "± 2809",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 450,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 227690,
            "range": "± 25223.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 432419.5,
            "range": "± 23441",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 110296,
            "range": "± 3239.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 2600,
            "range": "± 114",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 12,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 84635,
            "range": "± 7525.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 56,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 482.3,
            "range": "± 2.35",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "Christopher Plieger",
            "username": "cplieger",
            "email": "917744+cplieger@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "84a4cda197b26a7f7e21413013131aaf9c0d2c3a",
          "message": "fix(chat): stop an edit at a reply's end from starting an empty reply (#1894)\n\n## Release note\n\nEditing or deleting a waiting message right as a reply ends no longer starts an empty reply. A message the agent is about to read now shows \"Delivering\" with no Edit or Delete until the agent reads it.",
          "timestamp": "2026-11-03T21:35:17Z",
          "url": "https://github.com/cplieger/marotte/commit/84a4cda197b26a7f7e21413013131aaf9c0d2c3a"
        },
        "date": 1793746865976,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 326,
            "range": "± 18.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 826.05,
            "range": "± 124.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 93.655,
            "range": "± 5.39",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 188980,
            "range": "± 90",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 3278,
            "range": "± 1.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 1221364.5,
            "range": "± 8568",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 6174,
            "range": "± 387",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 19.605,
            "range": "± 0.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 8.226,
            "range": "± 0.0265",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 123.85,
            "range": "± 2.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 16.29,
            "range": "± 0.195",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 8.361,
            "range": "± 2.559",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 43.195,
            "range": "± 0.135",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 19.84,
            "range": "± 0.345",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 8.273,
            "range": "± 0.049",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 123,
            "range": "± 0.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 2017,
            "range": "± 11",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6869,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 4813.5,
            "range": "± 320",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6965,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4776,
            "range": "± 13.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 200,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 713.6,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 20502712,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 15,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 2357322,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 427885,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 10,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 69327,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 920483,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 9,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 61867,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 12937,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 78,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 37740,
            "range": "± 593",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 7661,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 46,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 9815,
            "range": "± 221.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 13213,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 84,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 39792,
            "range": "± 1661",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 39978,
            "range": "± 1671",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 55,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 21709.5,
            "range": "± 1183.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 96.055,
            "range": "± 1.195",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 95.595,
            "range": "± 2.185",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 95.35,
            "range": "± 1.21",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 204.75,
            "range": "± 16.55",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 2140,
            "range": "± 122",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7907,
            "range": "± 3",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 11118,
            "range": "± 620.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - B/op",
            "value": 224,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1",
            "value": 140.5,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - B/op",
            "value": 4864,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20",
            "value": 4391,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - B/op",
            "value": 1152,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5",
            "value": 569.7,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32192,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 97698,
            "range": "± 715",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8023,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 25009.5,
            "range": "± 2363",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63769,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 228082.5,
            "range": "± 1368.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 80520.5,
            "range": "± 620",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66318,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 11708.5,
            "range": "± 783",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605417,
            "range": "± 122.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 7740623.5,
            "range": "± 256817",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567526,
            "range": "± 14",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 612639.5,
            "range": "± 3794",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84210.5,
            "range": "± 7",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 103568,
            "range": "± 1015.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 103.25,
            "range": "± 5.2",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 9,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 8301,
            "range": "± 66.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 103.8,
            "range": "± 2.65",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 12740,
            "range": "± 115.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 13052,
            "range": "± 61",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 12894.5,
            "range": "± 69",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 15446,
            "range": "± 388",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3408,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 15473,
            "range": "± 81",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 292.65,
            "range": "± 10.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4912,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 23686.5,
            "range": "± 67",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15692.5,
            "range": "± 17",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 274122.5,
            "range": "± 3559.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 494.15,
            "range": "± 49.45",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84532,
            "range": "± 72.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 110086.5,
            "range": "± 639.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18847,
            "range": "± 10.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 23647,
            "range": "± 165.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 232,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1837,
            "range": "± 82.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 528,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 4495.5,
            "range": "± 100",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6969,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 58893.5,
            "range": "± 576",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 497,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 4226,
            "range": "± 20",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 281.25,
            "range": "± 20.4",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 558.85,
            "range": "± 15.25",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1803,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 12,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 240393,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 1090522,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 15,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 75616,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 3771,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 37,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 274830,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 1088,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 5333,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 188746.5,
            "range": "± 2540",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 450,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 220427,
            "range": "± 4425",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 459433.5,
            "range": "± 19603",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 109523.5,
            "range": "± 3808",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 2703,
            "range": "± 80.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 12,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 77723.5,
            "range": "± 7622",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 56,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 466.45,
            "range": "± 37.25",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "tribble-trouble[bot]",
            "username": "tribble-trouble[bot]",
            "email": "338123824+tribble-trouble[bot]@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "860f0369dd608342b5131413902148797c9643df",
          "message": "fix(deps): update go dependencies (#2167)\n\nfix(deps): update go dependencies\n\nCo-authored-by: tribble-trouble[bot] <338123824+tribble-trouble[bot]@users.noreply.github.com>",
          "timestamp": "2026-11-10T22:05:43Z",
          "url": "https://github.com/cplieger/marotte/commit/860f0369dd608342b5131413902148797c9643df"
        },
        "date": 1794351517494,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 316,
            "range": "± 16",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 724.3,
            "range": "± 40.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 113.5,
            "range": "± 1.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 189081.5,
            "range": "± 227",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 3275,
            "range": "± 3.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 1079900.5,
            "range": "± 13779",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 880,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 4928.5,
            "range": "± 160",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 15.41,
            "range": "± 0.12",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 5.859,
            "range": "± 0.0625",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 79.755,
            "range": "± 1.41",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 13.88,
            "range": "± 0.06",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 5.919,
            "range": "± 1.745",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 37.435,
            "range": "± 0.29",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 15.705,
            "range": "± 0.285",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 5.93,
            "range": "± 0.09",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 77.05,
            "range": "± 0.415",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 1489,
            "range": "± 38.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6870,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 4990.5,
            "range": "± 462",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6966.5,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4897,
            "range": "± 144",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 200,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 455.7,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 4582,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 16444,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 485,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 5945,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 485,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 7069,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 13720,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 83,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 30275.5,
            "range": "± 230.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 9028.5,
            "range": "± 6",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 69,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 13113.5,
            "range": "± 538.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 13994,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 89,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 30803,
            "range": "± 1320",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 399007,
            "range": "± 200129",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 276.5,
            "range": "± 56.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 967423.5,
            "range": "± 426164.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 71.17,
            "range": "± 4.295",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 70.985,
            "range": "± 1.27",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 71.38,
            "range": "± 3.56",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 140.75,
            "range": "± 1.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 1506.5,
            "range": "± 38",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7902,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 8005,
            "range": "± 259",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - B/op",
            "value": 224,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=1",
            "value": 152.7,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - B/op",
            "value": 4864,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=20",
            "value": 3330,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - B/op",
            "value": 1152,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5 - allocs/op",
            "value": 1,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistrySnapshot/servers=5",
            "value": 487.3,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32194.5,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 72717.5,
            "range": "± 1372.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8023,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 18748,
            "range": "± 255.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63769,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 170193.5,
            "range": "± 2620",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 68831,
            "range": "± 516",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66321,
            "range": "± 6.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 12216.5,
            "range": "± 969.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605451,
            "range": "± 216",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 10621269.5,
            "range": "± 430521",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567563.5,
            "range": "± 24.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 855083.5,
            "range": "± 35615",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84230.5,
            "range": "± 6",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 96906.5,
            "range": "± 2537",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 81.6,
            "range": "± 2.415",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 10,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 6380,
            "range": "± 33",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 81.03,
            "range": "± 0.415",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 11610.5,
            "range": "± 32",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 11783.5,
            "range": "± 33.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 11713,
            "range": "± 65",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 15174.5,
            "range": "± 584",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3408,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 15171,
            "range": "± 995",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 275.9,
            "range": "± 9.95",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4912,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 21279.5,
            "range": "± 150",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15693,
            "range": "± 28.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 206680.5,
            "range": "± 1156",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 339.9,
            "range": "± 3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84523,
            "range": "± 15.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 78950,
            "range": "± 1279.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18848,
            "range": "± 13.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 15976,
            "range": "± 93.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 232,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1322,
            "range": "± 19",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 529,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 3236,
            "range": "± 78",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6975,
            "range": "± 6",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 43246,
            "range": "± 2009.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 497,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 3069,
            "range": "± 85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 224.2,
            "range": "± 16.35",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 400.85,
            "range": "± 8.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1802,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 12,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 339664,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 598804,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 15,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 96503,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 4146,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 44,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 287487,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 1169,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 4023,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 194831,
            "range": "± 1845",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 452,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 175505,
            "range": "± 5175",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 579078.5,
            "range": "± 87482",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 98600.5,
            "range": "± 15043",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 2752.5,
            "range": "± 120",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 13,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 70320.5,
            "range": "± 2720.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 81,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 303.9,
            "range": "± 9.9",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "tribble-trouble[bot]",
            "username": "tribble-trouble[bot]",
            "email": "338123824+tribble-trouble[bot]@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "1a1cd0abda34b43c32b00ff977c7f8297d4c72e3",
          "message": "chore(deps): update cplieger/ci digest to 3b145f1 (#1156)\n\nCo-authored-by: tribble-trouble[bot] <338123824+tribble-trouble[bot]@users.noreply.github.com>",
          "timestamp": "2026-11-17T23:23:06Z",
          "url": "https://github.com/cplieger/ci/commit/1a1cd0abda34b43c32b00ff977c7f8297d4c72e3"
        },
        "date": 1794960513606,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 352,
            "range": "± 20.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 740.15,
            "range": "± 57.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 106.1,
            "range": "± 0.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 189196.5,
            "range": "± 257",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 3275,
            "range": "± 4",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 1021403.5,
            "range": "± 43936",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 4583,
            "range": "± 163.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 15.48,
            "range": "± 0.095",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 6.053,
            "range": "± 0.1445",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 80.575,
            "range": "± 1.815",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 13.9,
            "range": "± 0.26",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 6.1115,
            "range": "± 2.3755",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 37.4,
            "range": "± 0.09",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 15.595,
            "range": "± 0.115",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 6.067,
            "range": "± 0.174",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 86.47,
            "range": "± 6.155",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 1495,
            "range": "± 9",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6870,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 5045,
            "range": "± 716",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 6966,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4991,
            "range": "± 69",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 312,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 535.8,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 4582,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 18232,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 485,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 5613,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 485,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 6141,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 13730,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 81,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 29875,
            "range": "± 237.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 8733.5,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 62,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 9976.5,
            "range": "± 322.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 14042,
            "range": "± 32.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 31402,
            "range": "± 2406.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 307583,
            "range": "± 96699",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 253.5,
            "range": "± 21.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 780712.5,
            "range": "± 843507.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 70.95,
            "range": "± 0.36",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 71.055,
            "range": "± 0.63",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 70.92,
            "range": "± 0.79",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 144.2,
            "range": "± 0.55",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 1492.5,
            "range": "± 8",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7902,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 7723.5,
            "range": "± 44.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - B/op",
            "value": 6609,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1",
            "value": 3483,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - B/op",
            "value": 12372,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20",
            "value": 12319,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - B/op",
            "value": 7761,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5",
            "value": 5004,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32194.5,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 72812.5,
            "range": "± 1155",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8023,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 18684,
            "range": "± 106",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63770.5,
            "range": "± 7.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 170459,
            "range": "± 619.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 68615,
            "range": "± 776",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66330.5,
            "range": "± 7",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 12290,
            "range": "± 1118.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605412.5,
            "range": "± 216.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 7942028,
            "range": "± 221860",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567582.5,
            "range": "± 29.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 661980.5,
            "range": "± 12836.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84234.5,
            "range": "± 7",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 91898,
            "range": "± 6387.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 80.645,
            "range": "± 3.485",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 10,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 6354.5,
            "range": "± 43",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 80.965,
            "range": "± 1.53",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 11585,
            "range": "± 29",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 11798.5,
            "range": "± 40.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 11708.5,
            "range": "± 129",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 15390.5,
            "range": "± 970.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3408,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 15351.5,
            "range": "± 196.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 272.5,
            "range": "± 9.75",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4912,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 22451,
            "range": "± 1268.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15702,
            "range": "± 20",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 207924.5,
            "range": "± 2390.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 336.05,
            "range": "± 5.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84526,
            "range": "± 66.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 78339.5,
            "range": "± 233.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18849,
            "range": "± 10.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 16087,
            "range": "± 230",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 232,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1345,
            "range": "± 20",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 529,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 3277.5,
            "range": "± 44.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6971,
            "range": "± 5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 43851,
            "range": "± 673",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 497,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 3134.5,
            "range": "± 55.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - B/op",
            "value": 81650049,
            "range": "± 16479.0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - allocs/op",
            "value": 1924505.5,
            "range": "± 4.0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap",
            "value": 411787957.5,
            "range": "± 7662072.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 222.6,
            "range": "± 13.75",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 404,
            "range": "± 1.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1778,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 10,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 226257,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 712609,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 16,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 113614,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 5195,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 47,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 291128,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 1169,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 4103,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 197451,
            "range": "± 1523.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 457,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 179320,
            "range": "± 3418.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 594041,
            "range": "± 69368",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 105920,
            "range": "± 8549.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 3451.5,
            "range": "± 69.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 16,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 59548,
            "range": "± 1864",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 179,
            "range": "± 10",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 368.1,
            "range": "± 33.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "tribble-trouble[bot]",
            "username": "tribble-trouble[bot]",
            "email": "338123824+tribble-trouble[bot]@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "f69cc3c9915a75916ac068186cbd9e32888318dc",
          "message": "chore(sync): synced file(s) with cplieger/ci (#2539)\n\nCo-authored-by: tribble-trouble[bot] <338123824+tribble-trouble[bot]@users.noreply.github.com>",
          "timestamp": "2026-11-24T20:22:18Z",
          "url": "https://github.com/cplieger/marotte/commit/f69cc3c9915a75916ac068186cbd9e32888318dc"
        },
        "date": 1795561901991,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 391.5,
            "range": "± 23",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 730.8,
            "range": "± 53.35",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 215.3,
            "range": "± 2.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 189091,
            "range": "± 247.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 3269,
            "range": "± 4",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 726406.5,
            "range": "± 3729",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 3173.5,
            "range": "± 84.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 18.77,
            "range": "± 0.01",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 5.1415,
            "range": "± 0.014",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 132.8,
            "range": "± 0.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 11.09,
            "range": "± 0.125",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 5.2615,
            "range": "± 0.819",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 28.45,
            "range": "± 0.29",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 18.77,
            "range": "± 0.03",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 5.157,
            "range": "± 0.0335",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 125.7,
            "range": "± 0.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 1262,
            "range": "± 14.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6936,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 4635.5,
            "range": "± 178.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 7032,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4562.5,
            "range": "± 72",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 312,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 478.3,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 4615,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 11542,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 517,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 5172,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 517,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 5185,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 13760,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 79,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 17888.5,
            "range": "± 83.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 9105.5,
            "range": "± 7",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 63,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 8681.5,
            "range": "± 355",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 14100,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 85,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 18698,
            "range": "± 75.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 53096.5,
            "range": "± 5319.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 285,
            "range": "± 30.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 321189,
            "range": "± 22954",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 77.64,
            "range": "± 3.74",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 75.06,
            "range": "± 1.595",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 77.13,
            "range": "± 1.4",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 130.6,
            "range": "± 1.45",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 1461,
            "range": "± 59",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7903.5,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 7139,
            "range": "± 258",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - B/op",
            "value": 6640,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1",
            "value": 3192,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - B/op",
            "value": 12883,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20",
            "value": 11474,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - B/op",
            "value": 7889,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5",
            "value": 4719,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32193.5,
            "range": "± 3",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 73214,
            "range": "± 531",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8023.5,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 18568.5,
            "range": "± 63.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63769,
            "range": "± 9.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 171422.5,
            "range": "± 430",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 61706.5,
            "range": "± 337.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66325.5,
            "range": "± 6",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 11258,
            "range": "± 980",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605441,
            "range": "± 150",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 7474652,
            "range": "± 183712.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567627.5,
            "range": "± 28.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 580498,
            "range": "± 11136",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84241,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 80703.5,
            "range": "± 1099",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 138.8,
            "range": "± 9.55",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 9,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 6617.5,
            "range": "± 33.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 128.4,
            "range": "± 10.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2592,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 4520.5,
            "range": "± 9.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 4742,
            "range": "± 15.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 4643.5,
            "range": "± 28.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 7454.5,
            "range": "± 354",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3408,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 7521.5,
            "range": "± 109.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 257.15,
            "range": "± 5.45",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4912,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 10592,
            "range": "± 187",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15689.5,
            "range": "± 16.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 134054,
            "range": "± 1186",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 373.5,
            "range": "± 4.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84562.5,
            "range": "± 50.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 71370.5,
            "range": "± 606.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18861,
            "range": "± 8.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 16244.5,
            "range": "± 50.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 233,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1175.5,
            "range": "± 11.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 530,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 3249,
            "range": "± 127.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6970,
            "range": "± 5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 38216,
            "range": "± 206",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 498,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 2861,
            "range": "± 133.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - B/op",
            "value": 81677544,
            "range": "± 13365",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - allocs/op",
            "value": 1926559,
            "range": "± 3.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap",
            "value": 262481684,
            "range": "± 5792804",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 186.4,
            "range": "± 7.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 391.7,
            "range": "± 0.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1780,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 10,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 92191,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 345523,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 16,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 102523,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 5217,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 47,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 104754,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 1233,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 3406,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 201505.5,
            "range": "± 2639.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 457,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 141001.5,
            "range": "± 5728.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 633121,
            "range": "± 27138",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 124625,
            "range": "± 6628",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 3589.5,
            "range": "± 32.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 16,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 213704.5,
            "range": "± 10123",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 294.9,
            "range": "± 1.2",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "Christopher Plieger",
            "username": "cplieger",
            "email": "917744+cplieger@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "0aa051732054e88e75aa1f3b5ffd23fc2258f3a5",
          "message": "fix: leave rate-limited prompts out of MarottePromptFailures (#2601)",
          "timestamp": "2026-12-01T21:49:18Z",
          "url": "https://github.com/cplieger/marotte/commit/0aa051732054e88e75aa1f3b5ffd23fc2258f3a5"
        },
        "date": 1796166865141,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 391,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 1085,
            "range": "± 94.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 152.2,
            "range": "± 4.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 188999.5,
            "range": "± 217.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 3286,
            "range": "± 4",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 1532625,
            "range": "± 24319",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 6671,
            "range": "± 326",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 20.03,
            "range": "± 0.43",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 7.912,
            "range": "± 0.0215",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 123.85,
            "range": "± 0.7",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 17.385,
            "range": "± 1.27",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 8.3735,
            "range": "± 3.976",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 43.245,
            "range": "± 0.315",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 20.19,
            "range": "± 0.455",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 7.926,
            "range": "± 0.0435",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 123.4,
            "range": "± 2.65",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 2168.5,
            "range": "± 9.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6938,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 7875.5,
            "range": "± 1533.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 7034,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 31,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 7977.5,
            "range": "± 161",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 312,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 777.8,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 4614,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 26435,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 517,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 8561,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 517,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 9304,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 13761,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 79,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 42381,
            "range": "± 1141.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 9104.5,
            "range": "± 9",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 63,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 17529.5,
            "range": "± 966",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 14103,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 85,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 44937,
            "range": "± 547",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 49008.5,
            "range": "± 2131",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 272,
            "range": "± 14",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 846897.5,
            "range": "± 68030.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 95.82,
            "range": "± 1.385",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 96.59,
            "range": "± 0.64",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 96.86,
            "range": "± 0.795",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 200,
            "range": "± 2.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 2233.5,
            "range": "± 229.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7905.5,
            "range": "± 3",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 11372.5,
            "range": "± 235.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - B/op",
            "value": 6640,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1",
            "value": 5396,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - B/op",
            "value": 12883,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20",
            "value": 17767,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - B/op",
            "value": 7889,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5",
            "value": 7495,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32194.5,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 105263,
            "range": "± 624",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8023,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 27117.5,
            "range": "± 466",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63772,
            "range": "± 8",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 246953.5,
            "range": "± 1161",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 81453.5,
            "range": "± 1355.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66336.5,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 16708,
            "range": "± 960",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605343,
            "range": "± 207",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 12729338,
            "range": "± 432832.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567593,
            "range": "± 51.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 1102813.5,
            "range": "± 83013",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84226.5,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 139187.5,
            "range": "± 4377",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 107.35,
            "range": "± 5.1",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 9,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 9019.5,
            "range": "± 290",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 108.7,
            "range": "± 2.9",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 13148.5,
            "range": "± 341",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 13472.5,
            "range": "± 31.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 13343.5,
            "range": "± 180",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 18294.5,
            "range": "± 369.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3408,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 18242.5,
            "range": "± 839",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 330.4,
            "range": "± 12.1",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4912,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 27511,
            "range": "± 2062",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRunsHealth_AllOf128Runs - B/op",
            "value": 651646,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkRunsHealth_AllOf128Runs - allocs/op",
            "value": 3526,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkRunsHealth_AllOf128Runs",
            "value": 821856,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15700,
            "range": "± 20.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 272018.5,
            "range": "± 689",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 484.55,
            "range": "± 38.95",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84515,
            "range": "± 76",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 107457.5,
            "range": "± 1489",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18856.5,
            "range": "± 6",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 22931,
            "range": "± 244.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 232,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 1818.5,
            "range": "± 50.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 529,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 4475.5,
            "range": "± 83.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 6971,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 59021.5,
            "range": "± 3369",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 497,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 14,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 4270.5,
            "range": "± 258.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - B/op",
            "value": 81718231,
            "range": "± 18522",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - allocs/op",
            "value": 1928805,
            "range": "± 4.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap",
            "value": 522688305,
            "range": "± 32412277.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 289.95,
            "range": "± 11.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 577.7,
            "range": "± 36.95",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1778,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 10,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 247247,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 411685,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 16,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 105943,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 5202,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 47,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 291093,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 1233,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 13,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 5789,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 198299.5,
            "range": "± 3167",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 457,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 250649.5,
            "range": "± 17380.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 408966,
            "range": "± 30680",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 107907,
            "range": "± 12463",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 3544.5,
            "range": "± 121",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 16,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 60682.5,
            "range": "± 6714.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 476.05,
            "range": "± 1.55",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "tribble-trouble[bot]",
            "username": "tribble-trouble[bot]",
            "email": "338123824+tribble-trouble[bot]@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "d334514ba87e1726649cea130af83c7885e84277",
          "message": "chore(deps): update cplieger/ci digest to 5bdacb5 (#1345)\n\nCo-authored-by: tribble-trouble[bot] <338123824+tribble-trouble[bot]@users.noreply.github.com>",
          "timestamp": "2026-12-09T02:14:11Z",
          "url": "https://github.com/cplieger/ci/commit/d334514ba87e1726649cea130af83c7885e84277"
        },
        "date": 1796782568729,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 388.5,
            "range": "± 18.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 747.3,
            "range": "± 59.15",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 117.65,
            "range": "± 4.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 188850.5,
            "range": "± 232.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 3270.5,
            "range": "± 3.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 958197,
            "range": "± 12157",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 4391,
            "range": "± 138",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 15.69,
            "range": "± 0.165",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 4.4275,
            "range": "± 0.0625",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 64.4,
            "range": "± 1.225",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 13.4,
            "range": "± 0.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 4.4585,
            "range": "± 2.403",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 32.085,
            "range": "± 1.04",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 15.525,
            "range": "± 0.205",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 4.3115,
            "range": "± 0.099",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 66.265,
            "range": "± 0.705",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 1224.5,
            "range": "± 27",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCredentials_JSONLinesInsideAnOpenSecret - B/op",
            "value": 442408,
            "range": "± 638.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCredentials_JSONLinesInsideAnOpenSecret - allocs/op",
            "value": 16041,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCredentials_JSONLinesInsideAnOpenSecret",
            "value": 1225318,
            "range": "± 24515.0",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 6958,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 4927.5,
            "range": "± 207",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 7055,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 4651.5,
            "range": "± 129",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 312,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 467.3,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 4647,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 13770,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 549,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 5468,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 549,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 5278,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 14097,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 79,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 26806,
            "range": "± 459.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 9222,
            "range": "± 6",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 66,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 10337,
            "range": "± 400.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 14436.5,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 85,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 27689.5,
            "range": "± 772",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 41111,
            "range": "± 3674.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 227.5,
            "range": "± 22.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 603495,
            "range": "± 105961",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 72.97,
            "range": "± 1.205",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 73.065,
            "range": "± 1.065",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 73.145,
            "range": "± 0.955",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 129.9,
            "range": "± 2.05",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 1487,
            "range": "± 17",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7904,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 7174.5,
            "range": "± 265",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - B/op",
            "value": 6640,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1",
            "value": 3056,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - B/op",
            "value": 12883,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20",
            "value": 11373,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - B/op",
            "value": 7889,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5",
            "value": 4700,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32195,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 63051,
            "range": "± 533.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8024,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 16021,
            "range": "± 164.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63768,
            "range": "± 6",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 144977,
            "range": "± 1681.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 53320.5,
            "range": "± 528.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66322.5,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 10895,
            "range": "± 790.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605364.5,
            "range": "± 145.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 7343857.5,
            "range": "± 317157",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567563.5,
            "range": "± 28.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 575085.5,
            "range": "± 7829.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84231,
            "range": "± 4",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 77616.5,
            "range": "± 3360",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 85.425,
            "range": "± 1.59",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 10,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 6029,
            "range": "± 150.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 83.94,
            "range": "± 1.88",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 11305.5,
            "range": "± 123.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 11587,
            "range": "± 125.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2656,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 11374,
            "range": "± 171.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 14644,
            "range": "± 793",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3408,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 15926.5,
            "range": "± 498",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 206,
            "range": "± 15.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4912,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 23970.5,
            "range": "± 707",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRunsHealth_AllOf128Runs - B/op",
            "value": 724394,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkRunsHealth_AllOf128Runs - allocs/op",
            "value": 3526,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkRunsHealth_AllOf128Runs",
            "value": 535513,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15695,
            "range": "± 24.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 165199,
            "range": "± 2963",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 320.75,
            "range": "± 5.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84458,
            "range": "± 55",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 68165.5,
            "range": "± 1009.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18832,
            "range": "± 18",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 14691.5,
            "range": "± 147",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 409,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 22,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 2879.5,
            "range": "± 67",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 961,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 17,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 9837,
            "range": "± 166.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 12890,
            "range": "± 14",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 47,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 129353.5,
            "range": "± 1708",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 881,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 24,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 7257.5,
            "range": "± 167.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - B/op",
            "value": 91395821,
            "range": "± 15160",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - allocs/op",
            "value": 1958803,
            "range": "± 4.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap",
            "value": 415005814.5,
            "range": "± 15969543.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 196.55,
            "range": "± 10.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 347.35,
            "range": "± 4.2",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1778,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 10,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 238561,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 680466,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 16,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 108208,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 2769,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 29,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 9664,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 2708,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 18,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 6779,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 204627.5,
            "range": "± 1367",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 464,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 163284.5,
            "range": "± 3204.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 676854,
            "range": "± 111430",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 102507,
            "range": "± 11517",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 1845.5,
            "range": "± 29.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 12,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 3887.5,
            "range": "± 131",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 263.55,
            "range": "± 1.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      },
      {
        "commit": {
          "author": {
            "name": "tribble-trouble[bot]",
            "username": "tribble-trouble[bot]",
            "email": "338123824+tribble-trouble[bot]@users.noreply.github.com"
          },
          "committer": {
            "name": "GitHub",
            "username": "web-flow",
            "email": "noreply@github.com"
          },
          "id": "aebef74d1b9efb2a3faa02a646f97b89ee5f2baa",
          "message": "chore(deps): update cplieger/ci digest to 4984b45 (#1488)\n\nCo-authored-by: tribble-trouble[bot] <338123824+tribble-trouble[bot]@users.noreply.github.com>",
          "timestamp": "2026-12-16T00:15:44Z",
          "url": "https://github.com/cplieger/ci/commit/aebef74d1b9efb2a3faa02a646f97b89ee5f2baa"
        },
        "date": 1797388420688,
        "tool": "customSmallerIsBetter",
        "benches": [
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - B/op",
            "value": 368,
            "range": "± 13",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/create",
            "value": 950.15,
            "range": "± 56.65",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - B/op",
            "value": 8,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeManagerGetOrInsert/exists",
            "value": 180.7,
            "range": "± 3.95",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - B/op",
            "value": 218857,
            "range": "± 331.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop - allocs/op",
            "value": 3275.5,
            "range": "± 6",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeReadLoop",
            "value": 1119418,
            "range": "± 36264.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - B/op",
            "value": 752,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond - allocs/op",
            "value": 9,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkBridgeRespond",
            "value": 4852.5,
            "range": "± 137.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=1024",
            "value": 22.225,
            "range": "± 0.655",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=64",
            "value": 6.1335,
            "range": "± 0.1665",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=262144/write=8192",
            "value": 162,
            "range": "± 3.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=1024",
            "value": 13.66,
            "range": "± 0.175",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=64",
            "value": 6.335,
            "range": "± 2.309",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=4096/write=8192",
            "value": 31.57,
            "range": "± 0.155",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=1024",
            "value": 23.46,
            "range": "± 0.46",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=64",
            "value": 6.1885,
            "range": "± 0.084",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - B/op",
            "value": 0,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkByteRing_Write/cap=65536/write=8192",
            "value": 151.95,
            "range": "± 1.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - B/op",
            "value": 552,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta - allocs/op",
            "value": 11,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCensusMeta",
            "value": 1590,
            "range": "± 28",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCredentials_JSONLinesInsideAnOpenSecret - B/op",
            "value": 442668.5,
            "range": "± 295",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCredentials_JSONLinesInsideAnOpenSecret - allocs/op",
            "value": 16041,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkCredentials_JSONLinesInsideAnOpenSecret",
            "value": 1512766,
            "range": "± 60587.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - B/op",
            "value": 8476.5,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch - allocs/op",
            "value": 47,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/dispatch",
            "value": 7660,
            "range": "± 569",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - B/op",
            "value": 8573,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command - allocs/op",
            "value": 47,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkDispatcherServeHTTP/unknown_command",
            "value": 7519,
            "range": "± 181.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkEmit - B/op",
            "value": 312,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkEmit - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkEmit",
            "value": 589,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - B/op",
            "value": 4711,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk - allocs/op",
            "value": 5,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/long_chunk",
            "value": 18245,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - B/op",
            "value": 613,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/short_chunk",
            "value": 6190,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - B/op",
            "value": 613,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning - allocs/op",
            "value": 4,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkHandleAssistantChunk/with_reasoning",
            "value": 6824,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - B/op",
            "value": 17398,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit - allocs/op",
            "value": 107,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cache_hit",
            "value": 27693.5,
            "range": "± 549",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - B/op",
            "value": 8252.5,
            "range": "± 1.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel - allocs/op",
            "value": 49,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/cancel",
            "value": 5749,
            "range": "± 456.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - B/op",
            "value": 8418,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat - allocs/op",
            "value": 51,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/create_chat",
            "value": 5347.5,
            "range": "± 202.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - B/op",
            "value": 8419,
            "range": "± 1",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt - allocs/op",
            "value": 51,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkHandleCommand/prompt",
            "value": 5426,
            "range": "± 131",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_1",
            "value": 87.52,
            "range": "± 2.425",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_200",
            "value": 86.275,
            "range": "± 1.76",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - B/op",
            "value": 78,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50 - allocs/op",
            "value": 0,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecord/existing_50",
            "value": 86.975,
            "range": "± 2.475",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - B/op",
            "value": 158,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1 - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_1",
            "value": 149.25,
            "range": "± 2",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - B/op",
            "value": 1580,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10 - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_10",
            "value": 1693,
            "range": "± 50",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - B/op",
            "value": 7903,
            "range": "± 2.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50 - allocs/op",
            "value": 100,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkLineTrackerRecordFromDiffs/diffs_50",
            "value": 8177.5,
            "range": "± 300.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - B/op",
            "value": 6737,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=1",
            "value": 3760,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - B/op",
            "value": 14068,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=20",
            "value": 15821,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - B/op",
            "value": 8433,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5 - allocs/op",
            "value": 23,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkMCPRegistryStatus/servers=5",
            "value": 5920,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - B/op",
            "value": 32191.5,
            "range": "± 5.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20 - allocs/op",
            "value": 329,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=20",
            "value": 91930.5,
            "range": "± 1408.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - B/op",
            "value": 8023.5,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5 - allocs/op",
            "value": 87,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=5",
            "value": 23305,
            "range": "± 547",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - B/op",
            "value": 63765.5,
            "range": "± 3.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50 - allocs/op",
            "value": 706,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkNormaliseRegistryResponse/servers=50",
            "value": 208991,
            "range": "± 5374.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - B/op",
            "value": 5736,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt - allocs/op",
            "value": 60,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkPushEncrypt",
            "value": 73843,
            "range": "± 1916.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - B/op",
            "value": 66333.5,
            "range": "± 4.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Notifications",
            "value": 15776.5,
            "range": "± 1825.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - B/op",
            "value": 7605381.5,
            "range": "± 172.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large - allocs/op",
            "value": 307,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/large",
            "value": 9511377,
            "range": "± 572942.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - B/op",
            "value": 567637.5,
            "range": "± 25.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/medium",
            "value": 815392,
            "range": "± 46679",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - B/op",
            "value": 84238,
            "range": "± 9",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small - allocs/op",
            "value": 304,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkReadLoop_Responses/small",
            "value": 110212,
            "range": "± 6472.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/hit_same_key",
            "value": 128.95,
            "range": "± 5.3",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - B/op",
            "value": 463,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys - allocs/op",
            "value": 10,
            "range": "± 0.5",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_different_keys",
            "value": 7783.5,
            "range": "± 203.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight - allocs/op",
            "value": 1,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRegistryCacheGetOrFetch/miss_same_key_singleflight",
            "value": 127.95,
            "range": "± 8.6",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - B/op",
            "value": 2592,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside - allocs/op",
            "value": 32,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/absolute_inside",
            "value": 5827.5,
            "range": "± 179",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - B/op",
            "value": 2704,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/missing_parent",
            "value": 6155.5,
            "range": "± 121.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - B/op",
            "value": 2624,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative - allocs/op",
            "value": 33,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolveInsideAbs/relative",
            "value": 5936.5,
            "range": "± 147.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - B/op",
            "value": 3392,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/allowed_path",
            "value": 11132,
            "range": "± 926",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - B/op",
            "value": 3408,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path - allocs/op",
            "value": 58,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/deep_nested_path",
            "value": 11217,
            "range": "± 583.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - B/op",
            "value": 40,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path - allocs/op",
            "value": 2,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/outside_roots_path",
            "value": 402.6,
            "range": "± 20.25",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - B/op",
            "value": 4912,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path - allocs/op",
            "value": 77,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkResolvePath/symlink_path",
            "value": 15296.5,
            "range": "± 457.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkRunsHealth_AllOf128Runs - B/op",
            "value": 724320,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkRunsHealth_AllOf128Runs - allocs/op",
            "value": 3526,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkRunsHealth_AllOf128Runs",
            "value": 611232,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - B/op",
            "value": 15708,
            "range": "± 22.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy - allocs/op",
            "value": 18,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/ansi_heavy",
            "value": 163700,
            "range": "± 1993",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - B/op",
            "value": 241,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/clean_short",
            "value": 466.1,
            "range": "± 13.75",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - B/op",
            "value": 84551,
            "range": "± 65",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large - allocs/op",
            "value": 20,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/mixed_large",
            "value": 87960.5,
            "range": "± 928.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - B/op",
            "value": 18843.5,
            "range": "± 11.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy - allocs/op",
            "value": 7,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSanitizeOutput/unicode_heavy",
            "value": 21062,
            "range": "± 214.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - B/op",
            "value": 410,
            "range": "± 0.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16 - allocs/op",
            "value": 22,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/chained_16",
            "value": 4306,
            "range": "± 86.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - B/op",
            "value": 962.5,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean - allocs/op",
            "value": 17,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/clean",
            "value": 12819,
            "range": "± 1537.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - B/op",
            "value": 12905.5,
            "range": "± 12",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB - allocs/op",
            "value": 47,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/long_output_1KB",
            "value": 165489.5,
            "range": "± 2570.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - B/op",
            "value": 883,
            "range": "± 2",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo - allocs/op",
            "value": 24,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkScrubAuth/single_userinfo",
            "value": 9531.5,
            "range": "± 189",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - B/op",
            "value": 91388666.5,
            "range": "± 6904",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap - allocs/op",
            "value": 1958800.5,
            "range": "± 2",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSearchWalk_QueuedDirectoryHeap",
            "value": 350042142,
            "range": "± 9132830.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - B/op",
            "value": 66,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/GET_headers_only",
            "value": 271.65,
            "range": "± 17.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - B/op",
            "value": 210,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin - allocs/op",
            "value": 6,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkSecurityMiddleware/POST_same_origin",
            "value": 551.95,
            "range": "± 13.25",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkStore_Append - B/op",
            "value": 1780,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkStore_Append - allocs/op",
            "value": 10,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkStore_Append",
            "value": 304451,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - B/op",
            "value": 631059,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk - allocs/op",
            "value": 16,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/agent_message_chunk",
            "value": 111844,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - B/op",
            "value": 3313,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call - allocs/op",
            "value": 29,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call",
            "value": 10907,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - B/op",
            "value": 3315,
            "unit": "B/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update - allocs/op",
            "value": 18,
            "unit": "allocs/op"
          },
          {
            "name": "BenchmarkTranslateACPEvent/tool_call_update",
            "value": 7280,
            "unit": "ns/op"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - B/op",
            "value": 211704,
            "range": "± 1347.5",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn - allocs/op",
            "value": 464,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_FullTurn",
            "value": 196388.5,
            "range": "± 7963.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - B/op",
            "value": 538735,
            "range": "± 48387",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk - allocs/op",
            "value": 5,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleAssistantChunk",
            "value": 106450,
            "range": "± 6511.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - B/op",
            "value": 1891.5,
            "range": "± 29",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall - allocs/op",
            "value": 12,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleToolCall",
            "value": 4977,
            "range": "± 241.5",
            "unit": "ns/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - B/op",
            "value": 48,
            "range": "± 0",
            "unit": "B/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate - allocs/op",
            "value": 3,
            "range": "± 0",
            "unit": "allocs/op",
            "extra": "10 samples, median"
          },
          {
            "name": "BenchmarkTranslator_HandleUsageUpdate",
            "value": 409.65,
            "range": "± 8.85",
            "unit": "ns/op",
            "extra": "10 samples, median"
          }
        ]
      }
    ]
  }
}