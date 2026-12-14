# Build stage
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/cittok ./cmd/cittok

# Runtime stage: ffmpeg is the only extra tool CITtok needs.
FROM alpine:3.21
RUN apk add --no-cache ffmpeg ca-certificates tzdata \
 && adduser -D -H -u 10001 cittok \
 && mkdir -p /var/lib/cittok && chown cittok /var/lib/cittok
COPY --from=build /out/cittok /usr/local/bin/cittok
USER cittok
ENV CITTOK_DATA_DIR=/var/lib/cittok CITTOK_LISTEN=:8080
VOLUME /var/lib/cittok
EXPOSE 8080
ENTRYPOINT ["cittok", "-config", "/etc/cittok/cittok.toml"]
CMD ["serve"]
