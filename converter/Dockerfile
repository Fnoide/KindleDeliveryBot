FROM debian:trixie-slim
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    calibre calibre-bin fonts-dejavu-core qt6-image-formats-plugins libarchive-tools 7zip \
    && rm -rf /var/lib/apt/lists/*
ENV QT_QPA_PLATFORM=offscreen LANG=C.UTF-8
USER 65534:65534
ENTRYPOINT ["/usr/bin/ebook-convert"]
