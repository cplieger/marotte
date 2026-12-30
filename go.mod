module github.com/cplieger/marotte

go 1.27.5

require (
	github.com/BurntSushi/toml v1.6.0 // indirect
	github.com/cplieger/go/core v1.0.0-dev.3.0.20261229100134-dbf51ecb4665 // indirect
	github.com/cplieger/go/httpcache v1.2.0-dev.24 // indirect
	github.com/cplieger/go/httpclient v1.2.1 // indirect
	github.com/cplieger/go/httpserver/v2 v2.0.4 // indirect
	github.com/cplieger/go/jsonx/v2 v2.0.0-dev.2 // indirect
	github.com/cplieger/go/proxyrule v1.0.0-dev.3 // indirect
	github.com/cplieger/go/ratelimit v1.0.0-dev.2 // indirect
	github.com/cplieger/go/scheduler/v3 v3.0.0-dev.34 // indirect
	github.com/cplieger/go/ssrf v1.1.2 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/expr-lang/expr v1.18.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/hashicorp/go-version v1.9.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.3.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/tools v0.54.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.13.2 // indirect
	modernc.org/sqlite v1.64.0 // indirect
)

require (
	github.com/coder/websocket v1.8.17
	github.com/cplieger/forgeapi/v3 v3.0.0-dev.16
	github.com/cplieger/go/envx/v3 v3.0.0-dev.26
	github.com/cplieger/go/errcode v1.0.0-dev.9
	github.com/cplieger/go/filesafe v1.3.0-dev.24
	github.com/cplieger/go/health/v2 v2.1.0-dev.18
	github.com/cplieger/go/httpclient/v2 v2.0.0-dev.44
	github.com/cplieger/go/httpserver/v3 v3.0.0-dev.66
	github.com/cplieger/go/jsonx v1.2.0-dev.10
	github.com/cplieger/go/keyenc v1.4.0-dev.4
	github.com/cplieger/go/keylock v1.2.0-dev.3
	github.com/cplieger/go/kirocli v1.0.0-dev.1
	github.com/cplieger/go/masked v1.1.0-dev.5
	github.com/cplieger/go/measure/v2 v2.1.0
	github.com/cplieger/go/pathinside v1.2.0-dev.4
	github.com/cplieger/go/slogx v1.2.0-dev.8
	github.com/cplieger/go/sqlitestore v1.0.0-dev.13.0.20261230003230-43af322b7e77
	github.com/cplieger/go/sse/v2 v2.3.0-dev.18
	github.com/cplieger/go/ssrf/v2 v2.0.0-dev.18
	github.com/cplieger/go/systembin v1.0.0-dev.2
	github.com/cplieger/go/textsafe v1.2.0-dev.3
	github.com/cplieger/go/urlform v1.3.0-dev.6
	github.com/cplieger/go/wiregen/v2 v2.4.0-dev.6
	github.com/cplieger/go/yamlenv v1.1.0
	github.com/cplieger/toolbelt/v3 v3.16.0-dev.173.0.20261227170754-7bcf09710e6b
	github.com/cplieger/web-terminal-engine/v6 v6.6.0-dev.116
	github.com/creack/pty v1.1.24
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
	pgregory.net/rapid v1.3.0
)

tool github.com/cplieger/toolbelt/v3/cmd/toolcatalog

ignore ./static-src/node_modules
