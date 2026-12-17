# CITtok all-in-one image: CITtok + ffmpeg + Caddy (optional HTTPS) + nightly
# backups, in one container. Build from the repository root:
#   docker build -f deploy/aio/Dockerfile -t cittok-aio .
# Add --build-arg SCREENING=1 to include the optional NudeNet screening model
# (about 150 MB more to download; see docs/SCREENING.md).

FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/cittok ./cmd/cittok

FROM caddy:2 AS caddy

FROM debian:trixie-slim
ARG SCREENING=0
RUN apt-get update \
 && apt-get install -y --no-install-recommends ffmpeg ca-certificates tzdata tini gosu curl \
 && if [ "$SCREENING" = "1" ]; then \
      apt-get install -y --no-install-recommends python3 python3-venv \
      && python3 -m venv /opt/cittok-screen \
      && /opt/cittok-screen/bin/pip install --no-cache-dir nudenet; \
    fi \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --system --uid 10001 --home-dir /var/lib/cittok --shell /usr/sbin/nologin cittok
COPY --from=caddy /usr/bin/caddy /usr/local/bin/caddy
COPY --from=build /out/cittok /usr/local/lib/cittok/cittok
COPY deploy/cittok.toml /usr/local/share/cittok/cittok.toml
COPY deploy/screen/nudenet_screen.py /opt/cittok-screen/nudenet_screen.py
COPY deploy/aio/cittok-wrapper.sh /usr/local/bin/cittok
COPY deploy/aio/entrypoint.sh /usr/local/bin/cittok-aio
RUN chmod 755 /usr/local/bin/cittok /usr/local/bin/cittok-aio \
 && mkdir -p /var/lib/cittok /backups \
 && echo "$SCREENING" > /usr/local/share/cittok/screening

# All settings are optional; see docs/DOCKER.md.
ENV CITTOK_DATA_DIR=/var/lib/cittok \
    CITTOK_BACKUP_DIR=/backups \
    CITTOK_HTTPS_HOSTS="" \
    CITTOK_HTTPS_PORT=443 \
    CITTOK_BACKUP_TIME=02:30 \
    CITTOK_SCREENING=off \
    TZ=Etc/UTC

VOLUME ["/var/lib/cittok", "/backups"]
# 8080 = plain HTTP (or the redirect to HTTPS), 8443 = HTTPS.
EXPOSE 8080 8443
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s \
  CMD curl -fsS http://127.0.0.1:3000/healthz >/dev/null || exit 1
ENTRYPOINT ["/usr/bin/tini", "-g", "--", "/usr/local/bin/cittok-aio"]
