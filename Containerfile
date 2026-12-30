# Two images from one tree. The last stage, the default, is video-rip's:
# MakeMKV's command-line tool built from its own Linux tarballs (makemkv-oss
# from source, makemkv-bin's prebuilt makemkvcon - a glibc binary, so a
# Debian base; each tarball checked against its SHA-256, read 2026-12-22),
# mkvtoolnix's mkvmerge, 7-Zip (a DVD's file list, read from its UDF
# directory), udfls and udfcat (a Blu-ray's, which 7-Zip can't read), and disc-rip. --target page is video-import's, with
# no MakeMKV in it: ffmpeg (the page's stills and clips), mkvmerge (the
# tracks not kept cut from a file), git (TheDiscDB's
# data, fetched weekly by disc-rip thediscdb refresh), and disc-rip.
# apt reaches Debian over HTTPS alone - the service's network allows the
# internet on 443, never 80 - with the CA bundle from the Go stage, as
# Debian's slim image has none until ca-certificates is installed (named
# to apt, whose OpenSSL doesn't look there by itself); apt
# still checks every index against Debian's own signing keys.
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
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN sed -i 's|http://|https://|g' /etc/apt/sources.list.d/debian.sources && \
    echo 'Acquire::https::CAInfo "/etc/ssl/certs/ca-certificates.crt";' > /etc/apt/apt.conf.d/90https-ca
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

# VideoLAN's two example programs for its UDF reader, from Debian's own
# package. udfls ends with 1 when all went well, and goes on past a file it
# can't open: made 0, and a stop, so a list that is short is never hashed.
FROM docker.io/library/debian:trixie-20261218-slim AS udf
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN sed -i 's|http://|https://|g' /etc/apt/sources.list.d/debian.sources && \
    echo 'Acquire::https::CAInfo "/etc/ssl/certs/ca-certificates.crt";' > /etc/apt/apt.conf.d/90https-ca
WORKDIR /build
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev libudfread-dev && \
    apt-get download libudfread-dev && dpkg -x libudfread-dev_*.deb package && \
    cp package/usr/share/doc/libudfread-dev/examples/udfls.c package/usr/share/doc/libudfread-dev/examples/udfcat.c . && \
    test "$(grep -c '^ *continue;$' udfls.c)" = 3 && test "$(grep -c '^    return 1;$' udfls.c)" = 1 && \
    sed -i 's/^ *continue;$/exit(2);/; s/^    return 1;$/    return 0;/' udfls.c && \
    mkdir /out && for t in udfls udfcat; do \
      gcc -O2 -Wall -I/usr/include/udfread -o /out/$t $t.c -ludfread || exit 1; done

FROM docker.io/library/debian:trixie-20261218-slim AS page
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN sed -i 's|http://|https://|g' /etc/apt/sources.list.d/debian.sources && \
    echo 'Acquire::https::CAInfo "/etc/ssl/certs/ca-certificates.crt";' > /etc/apt/apt.conf.d/90https-ca && \
    apt-get update && apt-get install -y --no-install-recommends \
      ffmpeg git mkvtoolnix ca-certificates && \
    rm -rf /var/lib/apt/lists/*
COPY --from=go /out/disc-rip /usr/local/bin/disc-rip
RUN for t in ffmpeg git mkvmerge mkvextract disc-rip; do command -v "$t" || exit 1; done
ENTRYPOINT ["/usr/local/bin/disc-rip"]

FROM docker.io/library/debian:trixie-20261218-slim AS rip
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN sed -i 's|http://|https://|g' /etc/apt/sources.list.d/debian.sources && \
    echo 'Acquire::https::CAInfo "/etc/ssl/certs/ca-certificates.crt";' > /etc/apt/apt.conf.d/90https-ca && \
    apt-get update && apt-get install -y --no-install-recommends \
      libssl3t64 libexpat1 zlib1g libavcodec61 mkvtoolnix 7zip libudfread0 ca-certificates && \
    rm -rf /var/lib/apt/lists/*
COPY --from=makemkv /out/usr/ /usr/
COPY --from=udf /out/ /usr/local/bin/
COPY --from=go /out/disc-rip /usr/local/bin/disc-rip
RUN ldconfig && makemkvcon -r info disc:9999 >/dev/null 2>&1; \
    for t in makemkvcon mkvmerge 7z udfls udfcat disc-rip; do command -v "$t" || exit 1; done
ENTRYPOINT ["/usr/local/bin/disc-rip"]
