# syntax=docker/dockerfile:1

# Build: static binary (CGO disabled, stdlib only, UI embedded).
FROM docker.io/library/golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/metronome ./cmd/metronome

# Runtime: small base with ssh tooling for key generation / login tests and the
# Compose client used by the Containers module. The plugin binary also runs
# standalone, so expose it on PATH as docker-compose.
FROM docker.io/library/alpine:3.20
RUN apk add --no-cache openssh-client ca-certificates sshpass tini docker-cli-compose \
 && compose_bin="$(find /usr/libexec/docker/cli-plugins -type f -name docker-compose | head -n 1)" \
 && test -n "$compose_bin" \
 && ln -sf "$compose_bin" /usr/local/bin/docker-compose \
 && adduser -D -u 10001 metronome \
 && mkdir -p /data /home/metronome/.ssh \
 && chown -R metronome:metronome /data /home/metronome

COPY --from=build /out/metronome /usr/local/bin/metronome

ENV METRONOME_BIND=0.0.0.0 \
    METRONOME_DB=/data/state.json \
    HOME=/home/metronome

USER metronome
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/metronome"]
