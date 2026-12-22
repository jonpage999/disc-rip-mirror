# video-rip's image: MakeMKV's command-line tool built from its own Linux
# tarballs (makemkv-oss from source, makemkv-bin's prebuilt makemkvcon - a
# glibc binary, so a Debian base), mkvtoolnix's mkvmerge, eject, ffmpeg
# (the page's stills and clips), git (TheDiscDB's data, fetched weekly by
# disc-rip thediscdb refresh), and disc-rip. Each tarball is checked
# against its SHA-256, read 2026-12-22.
# Building accepts MakeMKV's EULA (makemkv-bin's install asks for it): the
# operator holds a purchased licence, and the key itself comes from the
# service's secrets at run time, never this image.
FROM docker.io/library/golang:1.27.5-alpine3.24 AS go
WORKDIR /src
COPY go.mod ./
COPY cmd/ cmd/
COPY internal/ internal/
RUN --network=none CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath -o /out/disc-rip ./cmd/disc-rip

FROM docker.io/library/debian:trixie-20261218-slim AS makemkv
ARG MAKEMKV_OSS=2.1.1
ARG MAKEMKV_OSS_SHA256=96b9ff3a4695544ec420b3b92da188d2e5e12724d287f7a0e5d6fba6f0e2efe5
ARG MAKEMKV_BIN=2.1.0
ARG MAKEMKV_BIN_SHA256=4f8b9d23bca6721193faf65be88acfa02513a7a683cb4deaf87cf17170c51b79
RUN apt-get update && apt-get install -y --no-install-recommends \
      build-essential pkg-config curl ca-certificates \
      libssl-dev libexpat1-dev zlib1g-dev libavcodec-dev
WORKDIR /build
RUN curl -fsSLo oss.tar.gz https://www.makemkv.com/download/makemkv-oss-${MAKEMKV_OSS}.tar.gz && \
    curl -fsSLo bin.tar.gz https://www.makemkv.com/download/makemkv-bin-${MAKEMKV_BIN}.tar.gz && \
    echo "${MAKEMKV_OSS_SHA256}  oss.tar.gz" | sha256sum -c && \
    echo "${MAKEMKV_BIN_SHA256}  bin.tar.gz" | sha256sum -c && \
    tar xzf oss.tar.gz && tar xzf bin.tar.gz
RUN cd makemkv-oss-${MAKEMKV_OSS} && ./configure --disable-gui --prefix=/usr && \
    make -j"$(nproc)" && make install DESTDIR=/out
RUN cd makemkv-bin-${MAKEMKV_BIN} && mkdir -p tmp && echo accepted > tmp/eula_accepted && \
    make install DESTDIR=/out PREFIX=/usr

FROM docker.io/library/debian:trixie-20261218-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
      libssl3t64 libexpat1 zlib1g libavcodec61 mkvtoolnix eject ffmpeg git ca-certificates && \
    rm -rf /var/lib/apt/lists/*
COPY --from=makemkv /out/usr/ /usr/
COPY --from=go /out/disc-rip /usr/local/bin/disc-rip
RUN ldconfig && makemkvcon -r info disc:9999 >/dev/null 2>&1; command -v makemkvcon mkvmerge eject ffmpeg git disc-rip
ENTRYPOINT ["/usr/local/bin/disc-rip"]
