# Dev image for working on jailbox itself (inside jailbox — no nested podman).
FROM debian:trixie

# ShellCheck: lints every shell script (scripts/lint.sh and the dev gate).
COPY --from=docker.io/koalaman/shellcheck:v0.11.0 /bin/shellcheck /usr/local/bin/shellcheck
# Go: builds the helper programs; includes gofmt and go vet. Use the latest
# patch of the Go series named in src/go.mod; scripts/apply-updates.sh
# updates this line together with src/go.mod.
COPY --from=docker.io/library/golang:1.27-trixie /usr/local/go /usr/local/go

# Ruff: lints every Python file (the lint gate and the dev gate).
COPY --from=ghcr.io/astral-sh/ruff:0.17.6 /ruff /usr/local/bin/ruff

# Use the installed Go toolchain and build static programs without a C compiler.
ENV PATH="/usr/local/go/bin:${PATH}" GOTOOLCHAIN=local CGO_ENABLED=0

RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        # Bash 4.4 or newer: host modules, scripts, and tests.
        bash \
        # TLS root certificates for curl and git over HTTPS.
        ca-certificates \
        # Dependency version lookups and downloads (scripts/plan-updates.sh).
        curl \
        # Tests and repository tooling.
        python3 \
        # Everyday work and the Git-based test fixtures.
        git \
        # JSON parsing in the dependency version lookups.
        jq \
        # Runs `just update` (justfile).
        just \
        # SSH client for everyday work.
        openssh-client \
    && rm -rf /var/lib/apt/lists/*
