# monbooru and ffmpeg on the monworker image, which tags on CPU.
ARG MONWORKER_VERSION=1.1.1

FROM golang:1.27.5-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN . ./packaging/release-env.sh && \
    CGO_ENABLED=1 go build -tags "$STATIC_TAGS" \
    -ldflags="-s -w $STATIC_LDFLAGS $LDFLAGS -X '$MOD.Package=docker'" \
    -o /monbooru ./cmd/monbooru

FROM debian:trixie-slim AS assets
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl tar xz-utils \
    && rm -rf /var/lib/apt/lists/* && \
    install -d -o 1000 -g 1000 /idsrc/home

# ffmpeg + ffprobe: the project's trimmed fully-static builds.
ARG FFMPEG_BUILD=v8.1.3-mb5
ARG FFMPEG_NAME=ffmpeg-8.1.3-mb5
ARG FFMPEG_SHA256_LINUX64=47bbaa718a8884b62233abac73042bae4ede81620a5912e2754ddb3198c21a10
ARG FFMPEG_SHA256_LINUXARM64=16172ad2aaa9135f25cb4ff08181c3e138213da9ab04778dedd03dbb20bf508f
RUN ARCH=$(dpkg --print-architecture) && \
    case "$ARCH" in \
      amd64) FF_ARCH="linux64";    FF_SHA="${FFMPEG_SHA256_LINUX64}" ;; \
      arm64) FF_ARCH="linuxarm64"; FF_SHA="${FFMPEG_SHA256_LINUXARM64}" ;; \
      *) echo "Unsupported arch: $ARCH" && exit 1 ;; \
    esac && \
    curl -fsSL "https://github.com/monbooru/ffmpeg-builds/releases/download/${FFMPEG_BUILD}/${FFMPEG_NAME}-${FF_ARCH}.tar.xz" -o /tmp/ffmpeg.tar.xz && \
    echo "${FF_SHA}  /tmp/ffmpeg.tar.xz" | sha256sum -c - && \
    mkdir -p /tmp/ff /opt/ffmpeg /opt/licenses/ffmpeg && \
    tar -xJf /tmp/ffmpeg.tar.xz -C /tmp/ff --strip-components=1 && \
    cp /tmp/ff/bin/ffmpeg /tmp/ff/bin/ffprobe /opt/ffmpeg/ && \
    cp /tmp/ff/licenses/* /opt/licenses/ffmpeg/

FROM ghcr.io/monbooru/monworker:v${MONWORKER_VERSION}

COPY --from=assets --chown=1000:1000 /idsrc/home /home/monbooru
COPY --from=assets /opt/ffmpeg/ffmpeg /opt/ffmpeg/ffprobe /usr/local/bin/
COPY --from=assets /opt/licenses                     /usr/share/doc/
COPY --from=build  /monbooru                         /usr/local/bin/monbooru

ENV MONBOORU_SERVER_BIND_ADDRESS=0.0.0.0:8455 \
    MONBOORU_CONTAINER=1 \
    HOME=/home/monbooru

EXPOSE 8455

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["/usr/local/bin/monbooru", "healthcheck", "-config", "/config/monbooru.toml"]

USER 1000:1000

ENTRYPOINT ["/usr/local/bin/monbooru", "-config", "/config/monbooru.toml"]
