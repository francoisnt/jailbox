# Test dev images for the jailbox integration test suite.
# Each stage is a plain OS base that tests/integration/wrapper_images.py wraps with
# cmd/jailcore/Containerfile.wrapper and exercises a distinct scenario.

# Base image pins live only in versions.env; wrapper_images.py passes them as
# build args. There are no defaults, so a missing pin fails the build.
ARG BASE_IMAGE_DEBIAN
ARG BASE_IMAGE_ALPINE
ARG BASE_IMAGE_FEDORA

# ── OS matrix ────────────────────────────────────────────────────────────────
# These three stages verify that wrapper setup works across all supported
# package managers (apt-get, apk, dnf). No user is pre-created; the wrapper creates
# one.

FROM ${BASE_IMAGE_DEBIAN} AS debian
# The runtime network checks exercise both GNU Wget and the wrapper's curl.
# Python serves isolated destinations for the proxy checks.
RUN apt-get update && apt-get install -y --no-install-recommends wget python3 && rm -rf /var/lib/apt/lists/*
ENV TZ=UTC+7
RUN mkdir -p /opt/tools/bin && printf '#!/bin/sh\nexec /bin/sh "$@"\n' > /opt/tools/bin/image-shell && chmod 755 /opt/tools/bin/image-shell
ENV PATH="/opt/tools/bin:${PATH}" TOOLCHAIN_ROOT=/opt/tools

FROM ${BASE_IMAGE_ALPINE} AS alpine
RUN mkdir -p /opt/tools/bin && printf '#!/bin/sh\nexec /bin/sh "$@"\n' > /opt/tools/bin/image-shell && chmod 755 /opt/tools/bin/image-shell
ENV PATH="/opt/tools/bin:${PATH}" TOOLCHAIN_ROOT=/opt/tools

FROM ${BASE_IMAGE_FEDORA} AS fedora
RUN mkdir -p /opt/tools/bin && printf '#!/bin/sh\nexec /bin/sh "$@"\n' > /opt/tools/bin/image-shell && chmod 755 /opt/tools/bin/image-shell
ENV PATH="/opt/tools/bin:${PATH}" TOOLCHAIN_ROOT=/opt/tools
# Keep the usual global file for Fedora sessions. The relay fixture supplies
# its own contents and checks that only the global selector reaches Git.
ENV GIT_CONFIG_GLOBAL=/home/jailbox/.gitconfig GIT_DIR=/wrong GIT_COMMON_DIR=/wrong GIT_WORK_TREE=/wrong GIT_INDEX_FILE=/wrong GIT_OBJECT_DIRECTORY=/wrong GIT_CONFIG=/wrong

# ── Arbitrary existing user conflict ──────────────────────────────────────────
# The host UID already belongs to a non-managed image user. Wrapper setup
# must allocate another ID without renaming, reusing, or chowning that user's files.
FROM node:26-bookworm AS uid-owned-by-other-user
ARG HOST_UID=1000
RUN if [ "${HOST_UID}" != 1000 ]; then useradd -m -u "${HOST_UID}" -s /bin/bash appuser; fi
USER node
# The wrapper and image probes must use their own commands on this base image.
ENTRYPOINT ["/bin/sh", "-c", "exit 24"]

# ── Managed user conflict ────────────────────────────────────────────────────
# jailbox pre-exists. Wrapper setup must fail clearly instead of reusing
# or mutating that user.
FROM ${BASE_IMAGE_DEBIAN} AS user-conflict
RUN useradd -m -u 1234 -s /bin/sh jailbox

FROM ${BASE_IMAGE_DEBIAN} AS portal-file
RUN touch /portal

FROM ${BASE_IMAGE_DEBIAN} AS portal-link
RUN ln -s /tmp /portal
