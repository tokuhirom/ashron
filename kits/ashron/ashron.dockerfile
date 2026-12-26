FROM docker/sandbox-templates:shell

USER root
ARG ASHRON_VERSION=latest
RUN set -eu; \
    repo=https://github.com/tokuhirom/ashron/releases; \
    version="$ASHRON_VERSION"; \
    if [ "$version" = latest ]; then \
        version="$(curl -fsSL -o /dev/null -w '%{url_effective}' "$repo/latest")"; \
        version="${version##*/v}"; \
    fi; \
    archive="ashron_${version}_linux_$(dpkg --print-architecture).tar.gz"; \
    dir="$(mktemp -d)"; \
    cd "$dir"; \
    curl -fsSLO "$repo/download/v$version/$archive"; \
    curl -fsSLO "$repo/download/v$version/ashron_${version}_checksums.txt"; \
    sha256sum --check --strict --ignore-missing "ashron_${version}_checksums.txt"; \
    tar -xzf "$archive" -C /usr/local/bin ashron; \
    cd /; \
    rm -rf "$dir"; \
    ashron --version

# The microVM is the sandbox: commands do not need another one inside it, and
# tools do not need approval. "--no-yolo" brings the approvals back.
ENV ASHRON_SANDBOX_MODE=external ASHRON_YOLO=true IS_SANDBOX=1

USER agent
WORKDIR /home/agent/workspace
ENTRYPOINT ["ashron"]
CMD []
