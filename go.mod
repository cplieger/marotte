module github.com/cplieger/marotte

go 1.27.5

require (
	github.com/BurntSushi/toml v1.6.0 // indirect
	github.com/VictoriaMetrics/metrics v1.45.1 // indirect
	github.com/VictoriaMetrics/metricsql v0.87.6 // indirect
	github.com/cplieger/go/httpcache/v2 v2.0.0-dev.3 // indirect
	github.com/cplieger/go/proxyrule v1.0.0-dev.6 // indirect
	github.com/cplieger/go/scheduler/v3 v3.0.0-dev.41 // indirect
	github.com/cplieger/go/textfold v1.0.0-dev.2 // indirect
	github.com/cplieger/go/unpack v1.0.0-dev.5 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/expr-lang/expr v1.18.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/go-version v1.9.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.3.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/valyala/fastrand v1.1.0 // indirect
	github.com/valyala/histogram v1.2.0 // indirect
	golang.org/x/mod v0.44.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.13.2 // indirect
	modernc.org/sqlite v1.64.0 // indirect
)

require (
	github.com/coder/websocket v1.8.17
	github.com/cplieger/forgeapi/forgewire v1.0.0-dev.19
	github.com/cplieger/forgeapi/v3 v3.0.0-dev.140
	github.com/cplieger/go/apptest v1.0.0-dev.38
	github.com/cplieger/go/core v1.0.0-dev.28
	github.com/cplieger/go/health/v2 v2.1.0-dev.32
	github.com/cplieger/go/httpclient/v2 v2.0.0-dev.59
	github.com/cplieger/go/httpserver/v3 v3.0.0-dev.106
	github.com/cplieger/go/httpwire v1.0.0-dev.149
	github.com/cplieger/go/keyenc v1.4.0-dev.4
	github.com/cplieger/go/kirocli v1.0.0-dev.11
	github.com/cplieger/go/measure/v3 v3.0.0-dev.10
	github.com/cplieger/go/ownersock v1.1.0-dev.25
	github.com/cplieger/go/sqlitestore v1.0.0-dev.77
	github.com/cplieger/go/sse/v3 v3.0.0-dev.58
	github.com/cplieger/go/ssrf/v2 v2.0.0-dev.33
	github.com/cplieger/go/storewire v1.0.0-dev.43
	github.com/cplieger/go/wiregen/v3 v3.0.0-dev.116
	github.com/cplieger/go/yamlenv v1.2.0-dev.3
	github.com/cplieger/toolbelt/v3 v3.16.0-dev.256
	github.com/cplieger/web-terminal-engine/v6 v6.6.0-dev.155
	github.com/creack/pty v1.1.25
	github.com/evanw/esbuild v0.28.2
	github.com/fsnotify/fsnotify v1.10.1
	github.com/klauspost/compress v1.21.0
	github.com/tailscale/hujson v0.0.0-20261214173757-8cf2fc3ee7af
	go.yaml.in/yaml/v4 v4.0.0
	golang.org/x/image v0.49.0
	golang.org/x/net v0.65.0
	golang.org/x/sync v0.25.0
	golang.org/x/sys v0.51.0
	golang.org/x/text v0.45.0
	golang.org/x/tools v0.54.0
	pgregory.net/rapid v1.3.0
)

tool github.com/cplieger/toolbelt/v3/cmd/toolcatalog

ignore ./static-src/node_modules
