# check=error=true

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS ripgrep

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
    curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 -fsSL \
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

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS ssm

SHELL ["/bin/bash", "-o", "pipefail", "-c"]

# hadolint ignore=DL3008
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates curl && rm -rf /var/lib/apt/lists/*

# AWS's Session Manager plugin is the Shell panel's child for a sandbox shell (internal/agent/shell_remote.go). The
# .deb is unpacked rather than installed: its maintainer scripts only register a service this image never runs.
# renovate: datasource=github-releases depName=aws/session-manager-plugin
ARG SSM_PLUGIN_VERSION=1.2.896.0
# repin: dep=aws/session-manager-plugin url=https://s3.amazonaws.com/session-manager-downloads/plugin/{version}/ubuntu_64bit/session-manager-plugin.deb
ARG SSM_PLUGIN_AMD64_SHA256=53f51fcc67314a4bf85888a38a3967cd41f8d0f28a60a9469a63acf935ba713e
# repin: dep=aws/session-manager-plugin url=https://s3.amazonaws.com/session-manager-downloads/plugin/{version}/ubuntu_arm64/session-manager-plugin.deb
ARG SSM_PLUGIN_ARM64_SHA256=914eeca87b18b55356c58be197080f73742b3ca60d3823f0a45670dc9056aa9c
RUN set -e; \
    case "$(dpkg --print-architecture)" in \
      amd64) ssm_dir=ubuntu_64bit; ssm_sha="$SSM_PLUGIN_AMD64_SHA256" ;; \
      arm64) ssm_dir=ubuntu_arm64; ssm_sha="$SSM_PLUGIN_ARM64_SHA256" ;; \
      *) echo "ERROR ssm-plugin-arch: no Session Manager plugin build for $(dpkg --print-architecture)" >&2; exit 1 ;; \
    esac; \
    url="https://s3.amazonaws.com/session-manager-downloads/plugin/${SSM_PLUGIN_VERSION}/${ssm_dir}/session-manager-plugin.deb"; \
    curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 -fsSL \
      -o /tmp/ssm.deb "$url"; \
    printf '%s  /tmp/ssm.deb\n' "$ssm_sha" | sha256sum -c -; \
    dpkg-deb -x /tmp/ssm.deb /tmp/ssm; \
    src=/tmp/ssm/usr/local/sessionmanagerplugin; \
    mkdir -p /out/usr/bin /out/usr/share/licenses/session-manager-plugin /out/usr/share/sbom; \
    install -m 755 "$src/bin/session-manager-plugin" /out/usr/bin/session-manager-plugin; \
    /out/usr/bin/session-manager-plugin --version; \
    cp "$src/LICENSE" "$src/NOTICE" "$src/THIRD-PARTY" /out/usr/share/licenses/session-manager-plugin/; \
    printf '{"bomFormat":"CycloneDX","specVersion":"1.5","version":1,"components":[{"bom-ref":"session-manager-plugin@%s","type":"application","name":"session-manager-plugin","version":"%s","licenses":[{"license":{"id":"Apache-2.0"}}],"purl":"pkg:generic/session-manager-plugin@%s?download_url=%s&checksum=sha256:%s"}]}\n' \
      "$SSM_PLUGIN_VERSION" "$SSM_PLUGIN_VERSION" "$SSM_PLUGIN_VERSION" "$url" "$ssm_sha" > /out/usr/share/sbom/session-manager-plugin.cdx.json

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS builder

SHELL ["/bin/bash", "-o", "pipefail", "-c"]

# hadolint ignore=DL3008
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates curl && rm -rf /var/lib/apt/lists/*
COPY --from=ripgrep /out/usr/bin/rg /usr/bin/rg

# renovate: datasource=golang-version depName=golang
ARG GO_VERSION=1.27.4
RUN ARCH=$(dpkg --print-architecture) && \
    curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-${ARCH}.tar.gz" \
    | tar -C /usr/local -xz
ENV PATH="/usr/local/go/bin:${PATH}"

# tsc is TypeScript 7's native compiler, shipped per platform as
# @typescript/typescript-linux-<arch>; only that tarball is fetched.
# renovate: datasource=npm depName=typescript
ARG TS_VERSION=7.0.2
# dpkg says amd64/arm64, the npm package says x64/arm64; a hardcoded x64
# fails the native arm64 build with "Exec format error".
RUN TS_ARCH=$([ "$(dpkg --print-architecture)" = "arm64" ] && echo "arm64" || echo "x64") && \
    curl -fsSL \
    "https://registry.npmjs.org/@typescript/typescript-linux-${TS_ARCH}/-/typescript-linux-${TS_ARCH}-${TS_VERSION}.tgz" \
    | tar -xz -C /tmp

WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY . ./

# The real-ripgrep search tests run here against the rg the final stage ships: the
# CI test runner has no rg and skips them.
RUN CGO_ENABLED=0 KIROSEARCH_REQUIRE_RG=1 GOPROXY=off \
    go test -count=1 -run RealRG ./internal/kirosearch/

# The baked tool catalog is the first-boot/offline fallback; the engine
# refreshes it at boot and daily. The verify pass fails the build unless every
# required-tools.txt name resolves for linux amd64 and arm64.
ARG TOOL_CATALOG_URL=https://github.com/cplieger/tool-catalog/releases/latest/download/tool-catalog.json
# `go tool`, not `go run <pkg>@<version>`: the latter resolves outside the
# module and can fall through to GOPROXY=direct, which needs git this stage lacks.
# GOPROXY=off keeps the step offline.
RUN curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 -fsSL -o /tmp/tool-catalog.json "${TOOL_CATALOG_URL}" && \
    GOFLAGS=-mod=readonly GOPROXY=off go tool toolcatalog \
      verify -catalog /tmp/tool-catalog.json -require required-tools.txt \
      -overlay bundled-tools.json

# The @cplieger libraries publish TS source only; each is extracted into
# static-src/node_modules/@cplieger/<lib>/ for tsc and cmd/bundle to resolve.
# This pin and static-src/package.json's track the same exact version.
# renovate: datasource=npm depName=@cplieger/reactive
ARG CPLIEGER_REACTIVE_VERSION=2.5.0-dev.3
RUN mkdir -p static-src/node_modules/@cplieger/reactive && \
    curl -fsSL "https://registry.npmjs.org/@cplieger/reactive/-/reactive-${CPLIEGER_REACTIVE_VERSION}.tgz" \
      | tar -xz -C static-src/node_modules/@cplieger/reactive --strip-components=1

# Only ./markdown, ./highlight and css/system.css are used; cmd/bundle copies the
# fonts and icons the stylesheet names, with their notices, into static/vendor/ui/.
# This pin and static-src/package.json's track the same exact version.
# renovate: datasource=npm depName=@cplieger/ui
ARG CPLIEGER_UI_VERSION=1.3.0-dev.70
RUN mkdir -p static-src/node_modules/@cplieger/ui && \
    curl -fsSL "https://registry.npmjs.org/@cplieger/ui/-/ui-${CPLIEGER_UI_VERSION}.tgz" \
      | tar -xz -C static-src/node_modules/@cplieger/ui --strip-components=1

# renovate: datasource=npm depName=@cplieger/web-terminal-engine
ARG CPLIEGER_WEB_TERMINAL_ENGINE_VERSION=6.6.0-dev.19
RUN mkdir -p static-src/node_modules/@cplieger/web-terminal-engine && \
    curl -fsSL "https://registry.npmjs.org/@cplieger/web-terminal-engine/-/web-terminal-engine-${CPLIEGER_WEB_TERMINAL_ENGINE_VERSION}.tgz" \
      | tar -xz -C static-src/node_modules/@cplieger/web-terminal-engine --strip-components=1

# renovate: datasource=npm depName=@cplieger/web-terminal-ui
ARG CPLIEGER_WEB_TERMINAL_UI_VERSION=9.1.0-dev.6
RUN mkdir -p static-src/node_modules/@cplieger/web-terminal-ui && \
    curl -fsSL "https://registry.npmjs.org/@cplieger/web-terminal-ui/-/web-terminal-ui-${CPLIEGER_WEB_TERMINAL_UI_VERSION}.tgz" \
      | tar -xz -C static-src/node_modules/@cplieger/web-terminal-ui --strip-components=1

# This pin and static-src/package.json's track the same exact version.
# renovate: datasource=npm depName=@cplieger/keyenc
ARG CPLIEGER_KEYENC_VERSION=1.3.0
RUN mkdir -p static-src/node_modules/@cplieger/keyenc && \
    curl -fsSL "https://registry.npmjs.org/@cplieger/keyenc/-/keyenc-${CPLIEGER_KEYENC_VERSION}.tgz" \
      | tar -xz -C static-src/node_modules/@cplieger/keyenc --strip-components=1

# This pin and static-src/package.json's track the same exact version.
# renovate: datasource=npm depName=@cplieger/sse
ARG CPLIEGER_SSE_VERSION=2.3.0-dev.9
RUN mkdir -p static-src/node_modules/@cplieger/sse && \
    curl -fsSL "https://registry.npmjs.org/@cplieger/sse/-/sse-${CPLIEGER_SSE_VERSION}.tgz" \
      | tar -xz -C static-src/node_modules/@cplieger/sse --strip-components=1

# pele draws the chat's Mermaid diagrams; it publishes built JS, which cmd/bundle
# splits into chunks the page fetches on its first diagram. MIT: its licence
# travels with the served copy and the image's licence tree.
# This pin and static-src/package.json's track the same exact version.
# renovate: datasource=npm depName=pele
ARG PELE_VERSION=1.13.0
RUN mkdir -p static-src/node_modules/pele static/vendor/pele && \
    curl -fsSL "https://registry.npmjs.org/pele/-/pele-${PELE_VERSION}.tgz" \
      | tar -xz -C static-src/node_modules/pele --strip-components=1 && \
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
      curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 -fsSL \
        -o "static/vendor/fonts/MonaspaceNeonNF-${face}.woff2" \
        "https://raw.githubusercontent.com/githubnext/monaspace/${MONASPACE_VERSION}/fonts/Web%20Fonts/NerdFonts%20Web%20Fonts/Monaspace%20Neon/MonaspaceNeonNF-${face}.woff2"; \
      printf '%s  static/vendor/fonts/MonaspaceNeonNF-%s.woff2\n' "$face_sha" "$face" | sha256sum -c -; \
    done; \
    curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 -fsSL \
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
      curl --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 20 --max-time 300 --retry 3 --retry-delay 5 -fsSL \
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
RUN CGO_ENABLED=0 go build \
    -ldflags="-s -w -X github.com/cplieger/marotte/internal/version.Build=${BUILD_VERSION}" \
    -o /app/marotte .

COPY scripts/collect-licenses.sh scripts/
RUN sh scripts/collect-licenses.sh --name marotte . && \
    mkdir -p /out/usr/share/licenses/pele && \
    cp static-src/node_modules/pele/LICENSE /out/usr/share/licenses/pele/LICENSE && \
    mkdir -p /out/usr/share/licenses/cplieger-ui && \
    cp static-src/node_modules/@cplieger/ui/LICENSE static-src/node_modules/@cplieger/ui/NOTICE \
      static-src/node_modules/@cplieger/ui/THIRD_PARTY_NOTICES.md \
      static-src/node_modules/@cplieger/ui/fonts/LICENSE-* static-src/node_modules/@cplieger/ui/icons/LICENSE-* \
      /out/usr/share/licenses/cplieger-ui/

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0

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
# kiro-cli unpacks node, the agent server and the terminal UI here and deletes every
# other version's copy at each start, so a child running another kiro-cli version
# unsets it.
ENV KIRO_RUNTIME_DIR="/config/home/.cache/kiro-cli-runtime"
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
