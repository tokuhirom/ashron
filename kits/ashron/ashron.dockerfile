# Only downloads, so it runs on the build machine also for other platforms.
FROM --platform=$BUILDPLATFORM docker/sandbox-templates:shell AS download
ARG ASHRON_VERSION=latest
ARG TARGETARCH
WORKDIR /tmp/ashron
RUN set -eu; \
    repo=https://github.com/tokuhirom/ashron/releases; \
    version="$ASHRON_VERSION"; \
    if [ "$version" = latest ]; then \
        version="$(curl -fsSL -o /dev/null -w '%{url_effective}' "$repo/latest")"; \
        version="${version##*/v}"; \
    fi; \
    archive="ashron_${version}_linux_${TARGETARCH}.tar.gz"; \
    curl -fsSLO "$repo/download/v$version/$archive"; \
    curl -fsSLO "$repo/download/v$version/ashron_${version}_checksums.txt"; \
    sha256sum --check --strict --ignore-missing "ashron_${version}_checksums.txt"; \
    tar -xzf "$archive" ashron

FROM docker/sandbox-templates:shell
# Links the published image to the repository.
LABEL org.opencontainers.image.source=https://github.com/tokuhirom/ashron
COPY --from=download --chown=root:root /tmp/ashron/ashron /usr/local/bin/ashron

# The microVM is the sandbox: commands do not need another one inside it, and
# tools do not need approval. "--no-yolo" brings the approvals back.
ENV ASHRON_SANDBOX_MODE=external ASHRON_YOLO=true IS_SANDBOX=1

USER agent
WORKDIR /home/agent/workspace
ENTRYPOINT ["ashron"]
CMD []
