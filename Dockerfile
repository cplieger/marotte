# check=error=true

FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS ripgrep

SHELL ["/bin/bash", "-o", "pipefail", "-c"]

# hadolint ignore=DL3008
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates curl && rm -rf /var/lib/apt/lists/*

# marotte's search starts rg in the folder a pattern names, which matches a
# whole-root walk only from ripgrep 15.0.0: 14.x drops an ancestor .gitignore's
# anchored rules when the walk starts in a subfolder (BurntSushi/ripgrep#829,
# fixed in 15.0.0). Debian trixie ships 14.1.1.
# renovate: datasource=github-releases depName=BurntSushi/ripgrep
ARG RIPGREP_VERSION=16.0.0
# repin: dep=BurntSushi/ripgrep url=https://github.com/BurntSushi/ripgrep/releases/download/{version}/ripgrep-{version}-x86_64-unknown-linux-musl.tar.gz
ARG RIPGREP_AMD64_SHA256=54268ab4643c00a290a29b0086066d64b3f56236dd805ec64629a86f9bd29fd0
# repin: dep=BurntSushi/ripgrep url=https://github.com/BurntSushi/ripgrep/releases/download/{version}/ripgrep-{version}-aarch64-unknown-linux-gnu.tar.gz
ARG RIPGREP_ARM64_SHA256=0b0bddcfaf42be1f3c56bf929d70defd1a2d96f2577aecbd7029a3734ddb4740
# The release tarballs ship ripgrep's own licence only; the texts of everything the binaries
# link are committed, for the version the MANIFEST's first line names.
COPY licenses/crates/ /licenses/crates/
RUN set -e; \
    if [ "$(head -n 1 /licenses/crates/MANIFEST)" != "ripgrep ${RIPGREP_VERSION}" ]; then \
      echo "ERROR ripgrep-licenses: licenses/crates/MANIFEST is for $(head -n 1 /licenses/crates/MANIFEST), not ripgrep ${RIPGREP_VERSION}; run sh scripts/vendor-crate-licenses.sh and commit the result" >&2; \
      exit 1; \
    fi; \
    case "$(dpkg --print-architecture)" in \
      amd64) rg_target=x86_64-unknown-linux-musl; rg_sha="$RIPGREP_AMD64_SHA256" ;; \
      arm64) rg_target=aarch64-unknown-linux-gnu; rg_sha="$RIPGREP_ARM64_SHA256" ;; \
      *) echo "ERROR ripgrep-arch: no ripgrep build for $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac; \
    name="ripgrep-${RIPGREP_VERSION}-${rg_target}"; \
    url="https://github.com/BurntSushi/ripgrep/releases/download/${RIPGREP_VERSION}/${name}.tar.gz"; \
    curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 --retry-all-errors -fsSL \
      -o /tmp/rg.tar.gz "$url"; \
    printf '%s  /tmp/rg.tar.gz\n' "$rg_sha" | sha256sum -c -; \
    tar -xzf /tmp/rg.tar.gz -C /tmp; \
    mkdir -p /out/usr/bin /out/usr/share/licenses/ripgrep /out/usr/share/sbom; \
    install -m 755 "/tmp/${name}/rg" /out/usr/bin/rg; \
    /out/usr/bin/rg --version; \
    cp "/tmp/${name}/LICENSE-MIT" "/tmp/${name}/UNLICENSE" "/tmp/${name}/COPYING" /out/usr/share/licenses/ripgrep/; \
    for dir in /licenses/crates/*/; do cp -R "$dir" /out/usr/share/licenses/; done; \
    printf '{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"components":[{"bom-ref":"ripgrep@%s","type":"application","name":"ripgrep","version":"%s","purl":"pkg:cargo/ripgrep@%s?download_url=%s&checksum=sha256:%s"}]}\n' \
      "$RIPGREP_VERSION" "$RIPGREP_VERSION" "$RIPGREP_VERSION" "$url" "$rg_sha" > /out/usr/share/sbom/ripgrep.cdx.json

FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS go

SHELL ["/bin/bash", "-o", "pipefail", "-c"]

# hadolint ignore=DL3008
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates curl && rm -rf /var/lib/apt/lists/*

# The digests come from go.dev's release index, so Renovate's custom datasources
# rewrite the version and both shas as one group.
# renovate: datasource=golang-version depName=golang
ARG GO_VERSION=1.27.5
# renovate: datasource=custom.golang-amd64 depName=golang-amd64
ARG GO_SHA256_AMD64=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91  # go1.27.5
# renovate: datasource=custom.golang-arm64 depName=golang-arm64
ARG GO_SHA256_ARM64=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb  # go1.27.5
RUN ARCH=$(dpkg --print-architecture) && \
    case "$ARCH" in \
      amd64) GO_SHA256="$GO_SHA256_AMD64" ;; \
      arm64) GO_SHA256="$GO_SHA256_ARM64" ;; \
      *) echo "ERROR unsupported-arch: no Go digest pinned for $ARCH" >&2; exit 1 ;; \
    esac && \
    curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 --retry-all-errors -fsSL \
      -o /tmp/go.tar.gz "https://go.dev/dl/go${GO_VERSION}.linux-${ARCH}.tar.gz" && \
    printf '%s  /tmp/go.tar.gz\n' "$GO_SHA256" | sha256sum -c - && \
    tar -C /usr/local -xzf /tmp/go.tar.gz && rm /tmp/go.tar.gz
ENV PATH="/usr/local/go/bin:${PATH}"

FROM go AS ssm

# AWS's Session Manager plugin is the Shell panel's child for a sandbox shell (internal/agent/shell_remote.go). It is
# built from the release tag with this image's Go, because AWS's prebuilt binary carries an older Go's stdlib CVEs.
# The tag's build is GOPATH-mode (makefile: GO111MODULE=auto, GOPATH=$(GO_SPACE)/vendor), with no go.mod.
# A GOPATH-mode build stamps Go 1.20's GODEBUG defaults, whose tlsmlkem=0 drops the X25519MLKEM768 hybrid
# (cmd/go/internal/load/godebug.go), so main.go gets a //go:debug default for this toolchain and the build fails if
# tlsmlkem=0 survives.
# renovate: datasource=github-releases depName=aws/session-manager-plugin
ARG SSM_PLUGIN_VERSION=1.2.896.0
# repin: dep=aws/session-manager-plugin url=https://github.com/aws/session-manager-plugin/archive/refs/tags/{version}.tar.gz
ARG SSM_PLUGIN_SHA256=c44bcbd15736a63d513cc1c1d967f67641bd43bd9bc59f22f4c0e4af222b2afa
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
# The tag's VERSION file (1.3.0.0 at 1.2.896.0) is not its release number, and the plugin sends this version in the
# data channel handshake, so it is rewritten from the tag before upstream's own generator runs (makefile pre-build).
WORKDIR /tmp/gopath/src/github.com/aws/session-manager-plugin
# hadolint ignore=DL3062
RUN set -e; \
    url="https://github.com/aws/session-manager-plugin/archive/refs/tags/${SSM_PLUGIN_VERSION}.tar.gz"; \
    curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 --retry-all-errors -fsSL \
      -o /tmp/ssm.tar.gz "$url"; \
    printf '%s  /tmp/ssm.tar.gz\n' "$SSM_PLUGIN_SHA256" | sha256sum -c -; \
    mkdir -p /out/usr/bin /out/usr/share/licenses/session-manager-plugin /out/usr/share/sbom; \
    tar -xzf /tmp/ssm.tar.gz --strip-components=1; \
    printf '%s' "$SSM_PLUGIN_VERSION" > VERSION; \
    GO111MODULE=off GOPATH=/tmp/gopath go run src/version/versiongenerator/version-gen.go; \
    main=src/sessionmanagerplugin-main/main.go; \
    printf '//go:debug default=%s\n\n' "$(go env GOVERSION)" | cat - "$main" > /tmp/main.go; \
    mv /tmp/main.go "$main"; \
    GO111MODULE=off GOPATH="/tmp/gopath:$PWD/vendor" CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" \
      -o /out/usr/bin/session-manager-plugin github.com/aws/session-manager-plugin/src/sessionmanagerplugin-main; \
    buildinfo=$(go version -m /out/usr/bin/session-manager-plugin); \
    case "$buildinfo" in *tlsmlkem=0*) \
      echo "ERROR ssm-plugin-godebug: the built plugin still defaults to tlsmlkem=0" >&2; exit 1 ;; \
    esac; \
    if [ "$(/out/usr/bin/session-manager-plugin --version)" != "$SSM_PLUGIN_VERSION" ]; then \
      echo "ERROR ssm-plugin-version: the built plugin does not report ${SSM_PLUGIN_VERSION}" >&2; exit 1; \
    fi; \
    cp LICENSE NOTICE THIRD-PARTY /out/usr/share/licenses/session-manager-plugin/; \
    printf '{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"components":[{"bom-ref":"session-manager-plugin@%s","type":"application","name":"session-manager-plugin","version":"%s","licenses":[{"license":{"id":"Apache-2.0"}}],"purl":"pkg:github/aws/session-manager-plugin@%s?download_url=%s&checksum=sha256:%s"}]}\n' \
      "$SSM_PLUGIN_VERSION" "$SSM_PLUGIN_VERSION" "$SSM_PLUGIN_VERSION" "$url" "$SSM_PLUGIN_SHA256" > /out/usr/share/sbom/session-manager-plugin.cdx.json

FROM go AS builder

COPY --from=ripgrep /out/usr/bin/rg /usr/bin/rg

# tsc is TypeScript 7's native compiler, shipped per platform as
# @typescript/typescript-linux-<arch>; only that tarball is fetched.
# renovate: datasource=npm depName=typescript
ARG TS_VERSION=7.0.2
# scripts/repin-sha.sh recomputes each sha from the marker above it on a bump.
# repin: dep=typescript url=https://registry.npmjs.org/@typescript/typescript-linux-x64/-/typescript-linux-x64-{version}.tgz
ARG TS_SHA256_X64=7ecad6f67377e831856367ab062ef394f21506a611405bf8ac0ff039348637d3
# repin: dep=typescript url=https://registry.npmjs.org/@typescript/typescript-linux-arm64/-/typescript-linux-arm64-{version}.tgz
ARG TS_SHA256_ARM64=c83d931ac9dd7549cde6e71246aa9d6a9812843023df3e277fe3b5dcf41dd0ea
# dpkg says amd64/arm64, the npm package says x64/arm64; defaulting to x64
# fails the native arm64 build with "Exec format error".
RUN case "$(dpkg --print-architecture)" in \
      amd64) TS_ARCH=x64; TS_SHA256="$TS_SHA256_X64" ;; \
      arm64) TS_ARCH=arm64; TS_SHA256="$TS_SHA256_ARM64" ;; \
      *) echo "ERROR unsupported-arch: no tsc digest pinned for $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac && \
    curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 --retry-all-errors -fsSL -o /tmp/tsc.tgz \
      "https://registry.npmjs.org/@typescript/typescript-linux-${TS_ARCH}/-/typescript-linux-${TS_ARCH}-${TS_VERSION}.tgz" && \
    printf '%s  /tmp/tsc.tgz\n' "$TS_SHA256" | sha256sum -c - && \
    tar -xzf /tmp/tsc.tgz -C /tmp && rm /tmp/tsc.tgz

WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY . ./

# The real-ripgrep search tests run here against the rg the final stage ships: the
# CI test runner has no rg and skips them.
RUN CGO_ENABLED=0 KIROSEARCH_REQUIRE_RG=1 GOPROXY=off \
    go test -count=1 -run RealRG ./internal/kirosearch/

# The engine starts from the baked tool catalog unless its refresh cache
# holds a valid catalog at least as new, and refreshes at boot and daily. The
# verify pass fails the build unless every required-tools.txt name resolves
# for linux amd64 and arm64.
ARG TOOL_CATALOG_URL=https://github.com/cplieger/tool-catalog/releases/latest/download/tool-catalog.json
# `go tool`, not `go run <pkg>@<version>`: the latter resolves outside the
# module and can fall through to GOPROXY=direct, which needs git this stage lacks.
# GOPROXY=off keeps the step offline.
RUN curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 --retry-all-errors -fsSL -o /tmp/tool-catalog.json "${TOOL_CATALOG_URL}" && \
    GOFLAGS=-mod=readonly GOPROXY=off go tool toolcatalog \
      verify -catalog /tmp/tool-catalog.json -require required-tools.txt \
      -overlay bundled-tools.json

# static-src/package-lock.json pins every npm package tsc and cmd/bundle resolve; the script
# owns which entries it unpacks. The @cplieger libraries publish TS source only. pele draws the
# chat's Mermaid diagrams from built JS, which cmd/bundle splits into chunks the page fetches on
# its first diagram. MIT: its licence travels with the served copy and the image's licence tree.
RUN sh scripts/fetch-npm-deps.sh static-src/package-lock.json && \
    mkdir -p static/vendor/pele && \
    cp static-src/node_modules/pele/LICENSE static/vendor/pele/LICENSE

# Every font URL is tag-pinned: releases/latest/download is mutable, so a sha
# gate over it would break on every upstream release.
#
# Monaspace Neon NF's SIL OFL 1.1 requires its licence to travel with every copy,
# and serving the woff2 files is a copy.
# renovate: datasource=github-tags depName=githubnext/monaspace
ARG MONASPACE_VERSION=v1.400
# repin: dep=githubnext/monaspace url=https://raw.githubusercontent.com/githubnext/monaspace/{version}/LICENSE dest=MonaspaceNeonNF-LICENSE
ARG MONASPACE_LICENSE_SHA256=0e84e5f7dd6f05e74a00f2fb828ca43e489d954f5509ff0fa439ea18c0d35fe9
# repin: dep=githubnext/monaspace url=https://raw.githubusercontent.com/githubnext/monaspace/{version}/fonts/Web%20Fonts/NerdFonts%20Web%20Fonts/Monaspace%20Neon/MonaspaceNeonNF-Regular.woff2
ARG MONASPACE_REGULAR_SHA256=8063ea45b6997c658035a4d876f996ecfa306c88fd0541d35d533fb1f9400c84
# repin: dep=githubnext/monaspace url=https://raw.githubusercontent.com/githubnext/monaspace/{version}/fonts/Web%20Fonts/NerdFonts%20Web%20Fonts/Monaspace%20Neon/MonaspaceNeonNF-Bold.woff2
ARG MONASPACE_BOLD_SHA256=45f56dceff8e569d61b6e3168fe208432e7bf0bc3e56e41b4d754cc575a063bd
# repin: dep=githubnext/monaspace url=https://raw.githubusercontent.com/githubnext/monaspace/{version}/fonts/Web%20Fonts/NerdFonts%20Web%20Fonts/Monaspace%20Neon/MonaspaceNeonNF-Italic.woff2
ARG MONASPACE_ITALIC_SHA256=3d77eb9a5ec9e32c5ac7ea49c4325e5d6c8e5fefda7317527de905130a88f3cf
# repin: dep=githubnext/monaspace url=https://raw.githubusercontent.com/githubnext/monaspace/{version}/fonts/Web%20Fonts/NerdFonts%20Web%20Fonts/Monaspace%20Neon/MonaspaceNeonNF-BoldItalic.woff2
ARG MONASPACE_BOLDITALIC_SHA256=5dffc9465be18eb63263671f1f3ba266ede49043cb6b3edcd65ea993c909b3aa

# web-terminal-glyphs carries no letters, digits or space, so 00-fonts.css lists
# it first and the text face keeps its metrics. Apache-2.0 section 4 requires its
# LICENSE and NOTICE to travel with it; each licence file is named for its family.
# renovate: datasource=github-releases depName=cplieger/web-terminal-glyphs
ARG WEB_TERMINAL_GLYPHS_VERSION=v1.1.10
# repin: dep=cplieger/web-terminal-glyphs url=https://github.com/cplieger/web-terminal-glyphs/releases/download/{version}/WebTerminalGlyphs.woff2
ARG WEB_TERMINAL_GLYPHS_SHA256=8f4720fa37eed4cdb3ca070d24fbbce85a5266b63c63e754d78a359509aeb94c
# repin: dep=cplieger/web-terminal-glyphs url=https://github.com/cplieger/web-terminal-glyphs/releases/download/{version}/LICENSE dest=WebTerminalGlyphs-LICENSE
ARG WEB_TERMINAL_GLYPHS_LICENSE_SHA256=c95bae1d1ce0235ecccd3560b772ec1efb97f348a79f0fbe0a634f0c2ccefe2c
# repin: dep=cplieger/web-terminal-glyphs url=https://github.com/cplieger/web-terminal-glyphs/releases/download/{version}/NOTICE dest=WebTerminalGlyphs-NOTICE
ARG WEB_TERMINAL_GLYPHS_NOTICE_SHA256=a5ac4badcc25b16fd3faed99e48caa48113a491cef3dbdd79d650243afefb4cb

# A for-loop's exit status is only its last iteration's, so each face is
# verified inside the loop. The `*)` arm fails the build for a face with no sha
# ARG.
RUN set -e; mkdir -p static/vendor/fonts; \
    for face in Regular Bold Italic BoldItalic; do \
      case "$face" in \
        Regular) face_sha="$MONASPACE_REGULAR_SHA256" ;; \
        Bold) face_sha="$MONASPACE_BOLD_SHA256" ;; \
        Italic) face_sha="$MONASPACE_ITALIC_SHA256" ;; \
        BoldItalic) face_sha="$MONASPACE_BOLDITALIC_SHA256" ;; \
        *) echo "ERROR font-sha-missing: no sha256 ARG for Monaspace face $face" >&2; exit 1 ;; \
      esac; \
      curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 --retry-all-errors -fsSL \
        -o "static/vendor/fonts/MonaspaceNeonNF-${face}.woff2" \
        "https://raw.githubusercontent.com/githubnext/monaspace/${MONASPACE_VERSION}/fonts/Web%20Fonts/NerdFonts%20Web%20Fonts/Monaspace%20Neon/MonaspaceNeonNF-${face}.woff2"; \
      printf '%s  static/vendor/fonts/MonaspaceNeonNF-%s.woff2\n' "$face_sha" "$face" | sha256sum -c -; \
    done; \
    curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 --retry-all-errors -fsSL \
      -o static/vendor/fonts/MonaspaceNeonNF-LICENSE \
      "https://raw.githubusercontent.com/githubnext/monaspace/${MONASPACE_VERSION}/LICENSE"; \
    printf '%s  static/vendor/fonts/MonaspaceNeonNF-LICENSE\n' "$MONASPACE_LICENSE_SHA256" | sha256sum -c -; \
    for asset in WebTerminalGlyphs.woff2 LICENSE NOTICE; do \
      case "$asset" in \
        WebTerminalGlyphs.woff2) asset_sha="$WEB_TERMINAL_GLYPHS_SHA256"; dest=WebTerminalGlyphs.woff2 ;; \
        LICENSE) asset_sha="$WEB_TERMINAL_GLYPHS_LICENSE_SHA256"; dest=WebTerminalGlyphs-LICENSE ;; \
        NOTICE) asset_sha="$WEB_TERMINAL_GLYPHS_NOTICE_SHA256"; dest=WebTerminalGlyphs-NOTICE ;; \
        *) echo "ERROR font-sha-missing: no sha256 ARG for glyph asset $asset" >&2; exit 1 ;; \
      esac; \
      curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 --retry-all-errors -fsSL \
        -o "static/vendor/fonts/${dest}" \
        "https://github.com/cplieger/web-terminal-glyphs/releases/download/${WEB_TERMINAL_GLYPHS_VERSION}/${asset}"; \
      printf '%s  static/vendor/fonts/%s\n' "$asset_sha" "$dest" | sha256sum -c -; \
    done

# BUILD_VERSION is stamped into internal/version.Build; the release workflow
# passes the tag. tsc --noEmit is the type gate (esbuild does not typecheck), then
# cmd/bundle bundles through esbuild's Go API.
ARG BUILD_VERSION=dev
# Wire-floor gate: go.mod's engine module and the npm client pin move
# independently, so assert both directional compatibility floors here. A mismatched
# pair closes every shell with code 4002 while /healthz stays green. The client
# floors come from the vendored wire-compatibility.json, the server's from
# scripts/wirecheck. Built, not `go run`: the exit code is the contract (0 ok,
# 1 floor violated, 2 gate broken), and `go run` collapses it to 1.
RUN --mount=type=cache,target=/root/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=tmpfs,target=/tmp/wirecheck-bin \
    WIRE_MANIFEST=static-src/node_modules/@cplieger/web-terminal-engine/wire-compatibility.json && \
    test -f "$WIRE_MANIFEST" || { echo "wire-floor-gate: $WIRE_MANIFEST missing from the vendored engine artifact (fix the gate, do not bump a pin)" >&2; exit 2; } && \
    go build -o /tmp/wirecheck-bin/wirecheck ./scripts/wirecheck && \
    /tmp/wirecheck-bin/wirecheck -manifest "$WIRE_MANIFEST"

# hadolint ignore=DL3062
RUN /tmp/package/lib/tsc --project static-src/tsconfig.build.json --noEmit && \
    /tmp/package/lib/tsc --project static-src/tsconfig.sw.json --noEmit && \
    go run ./cmd/bundle

# The -X path must be go.mod's full module path: a wrong one is discarded
# silently and ships the "dev" fallback.
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags="-s -w -X github.com/cplieger/marotte/internal/version.Build=${BUILD_VERSION}" \
    -o /app/marotte .

COPY scripts/collect-licenses.sh scripts/
# Every npm package fetch-npm-deps.sh unpacked is bundled, so each one's licence files ship under
# /usr/share/licenses/<scope>-<name>/; a package with no LICENSE fails the build. cmd/bundle serves
# @cplieger/ui's fonts and icons, so their licences ship too.
RUN sh scripts/collect-licenses.sh --name marotte . && \
    find static-src/node_modules -regextype posix-extended \
      -regex '.*/node_modules/(@[^/]+/)?[^@/][^/]*/package\.json' -printf '%h\n' | \
    while read -r pkg; do \
      dest=/out/usr/share/licenses/$(printf '%s' "${pkg##*/node_modules/}" | tr -d @ | tr / -); \
      mkdir -p "$dest" && cp "$pkg/LICENSE" "$dest/" || exit 1; \
      for notice in NOTICE THIRD_PARTY_NOTICES.md; do \
        [ ! -f "$pkg/$notice" ] || cp "$pkg/$notice" "$dest/" || exit 1; \
      done; \
    done && \
    cp static-src/node_modules/@cplieger/ui/fonts/LICENSE-* static-src/node_modules/@cplieger/ui/icons/LICENSE-* \
      /out/usr/share/licenses/cplieger-ui/

FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979

ENV DEBIAN_FRONTEND=noninteractive
SHELL ["/bin/bash", "-o", "pipefail", "-c"]

# Only the minimal runtime surface is baked; everything else (Node, Python, Go,
# Java, Rust, LSPs) is installed on demand by the tools engine into its tools
# folder (/config/tools unless MAROTTE_TOOLS_DIR moves it).
# git serves gitexec, file history and forges; unzip is for agents;
# xz-utils .tar.xz tool archives; jq entrypoint.sh. kiro-cli is downloaded at first
# boot because its licence forbids baking it. PKG_REFRESH busts this layer's cache, or `apt-get upgrade` never reruns and the
# image ships stale packages. The `echo` is required: BuildKit keys a RUN only on
# build args it consumes.
ARG PKG_REFRESH=static
# Re-declared because hadolint >= 2.15.0 drops the SHELL dialect at the next ARG.
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
# libatomic1 is a runtime dependency of the Node.js the tools engine installs
# (official linux-x64 binaries link it from v25); without it every npm-sourced tool
# fails with exit status 127.
# hadolint ignore=DL3008
RUN echo "OS package refresh: ${PKG_REFRESH}" \
    && apt-get update && apt-get upgrade -y && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    git \
    jq \
    libatomic1 \
    libnss-wrapper \
    openssh-client \
    tini \
    unzip \
    xz-utils \
    && rm -rf /var/lib/apt/lists/*

# KIRO_HOME is kiro-cli's own default spelled out. KAS and the TUI honour it, so a
# child that swaps HOME must also unset it, or it opens this tree.
# GOROOT is unset: the toolchain derives it from its resolved location.
# tools/bin is the engine's only PATH dir; npm/ and python/ link their binaries into
# it, so their own bin dirs stay off PATH (they would sit ahead of /usr/bin as a
# plant target). tools/go/bin stays: it is GOPATH/bin for a hand-run `go install`.
ENV PATH="/config/tools/bin:/config/tools/go/bin:/config/home/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
ENV GOPATH="/config/tools/go"
ENV GOBIN="/config/tools/bin"
ENV HOME="/config/home"
ENV KIRO_HOME="/config/home/.kiro"
# pin never rewrites a version directory, so kiro-cli's per-session binary copy protects nothing.
ENV KIRO_SKIP_BINARY_PINNING=1
# kiro-cli's self-updater rewrites the executable it ran from on exit, and app.disableAutoupdates
# covers one HOME only, so any process here running the pinned binary under another HOME would
# replace it. The server sets this on its own kiro-cli spawns too, for a parent that clears the env.
ENV KIRO_NO_AUTO_UPDATE=1
# Unset, glibc's C locale makes git octal-escape non-ASCII paths. C.UTF-8 is a
# glibc built-in, so no locales package is needed.
ENV LANG="C.UTF-8"
RUN mkdir -p /config/home/.kiro && chmod 777 /config/home /config/home/.kiro

# The composer upload directory (marotte.DefaultUploadDir), created at build
# time because a non-root runtime uid cannot create it at /. Sticky 1777 because
# the runtime uid is unknown. Not on a volume: mount one owned by the runtime uid to
# keep uploads across recreates.
RUN mkdir -p /uploads && chmod 1777 /uploads

# OpenSSH resolves "~" via getpwuid, not $HOME, and exits 255 for a uid with no row, so root and
# compose's default uid 1000 get the persisted home. /etc/passwd stays root-owned 0644: a writable
# one would let the runtime uid give root a password for the setuid su. Any other uid or home is
# mapped at boot by identity.sh through nss_wrapper.
RUN sed -i 's|^root:x:0:0:root:/root:|root:x:0:0:root:/config/home:|' /etc/passwd \
    && printf 'marotte:x:1000:1000:marotte:/config/home:/bin/bash\n' >>/etc/passwd \
    && printf 'marotte:x:1000:\n' >>/etc/group \
    && mkdir -p /opt/marotte \
    && ln -s "$(find /usr/lib -name libnss_wrapper.so -print -quit)" /opt/marotte/libnss_wrapper.so \
    && test -e /opt/marotte/libnss_wrapper.so

COPY --from=builder /app /app
COPY --from=builder /out/usr/share/licenses /usr/share/licenses
COPY --from=ripgrep /out/ /
COPY --from=ssm /out/ /

# kiro-cli's TUI in the Shell panel reports a copy only when a clipboard tool succeeds; this
# one writes it to the terminal as OSC 52, which the browser puts on its clipboard.
# dpkg overwrites a path no package owns, so installing the real xclip (apt:xclip) replaces this link.
RUN ln -s /app/marotte /usr/bin/xclip

# SHELL for the agent's commands (internal/agentshell): this binary lowers their CPU priority and out-of-memory
# rank, then execs bash.
RUN mkdir -p /opt/marotte/agent-shell && ln -s /app/marotte /opt/marotte/agent-shell/bash
# "marotte calls" and "marotte call", for agents and scripts in the container (docs/calls.md).
RUN ln -s /app/marotte /usr/local/bin/marotte

# /opt is hidden from the file browser (internal/filebrowse/paths.go).
COPY --chmod=755 entrypoint.sh /opt/marotte/entrypoint.sh
COPY --chmod=644 identity.sh /opt/marotte/identity.sh
COPY --chmod=755 marotte-env /usr/local/bin/marotte-env
COPY login-path.sh /etc/profile.d/10-marotte-path.sh
COPY --from=builder /tmp/tool-catalog.json /opt/marotte/tool-catalog.json
COPY bundled-tools.json /opt/marotte/bundled-tools.json

WORKDIR /workspace
EXPOSE 9847

# start-period=300s: a first boot downloads and verifies kiro-cli (~528 MB), and
# /healthz answers 503 until the pinned version is installed. An absolute path,
# because PATH starts with the user-writable /config/tools/bin.
HEALTHCHECK --interval=30s --timeout=5s --retries=3 --start-period=300s \
    CMD ["/app/marotte", "health"]
# tini is PID 1 so orphans are reaped: marotte waits only the children it
# started, and its git and kiro-cli grandchildren otherwise piled up as zombies
# (1,172 of 1,246 processes measured). entrypoint.sh keeps its `exec`, so the
# server stays tini's direct child and receives signals.
ENTRYPOINT ["/usr/bin/tini", "--", "/opt/marotte/entrypoint.sh"]
