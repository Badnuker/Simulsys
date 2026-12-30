# Multi-stage non-root production image for simulsys-node with bundled plugin.oi_coding@1.0.0
# Stage 1: Build the node and plugin executors. Only Panel serves the web assets.
FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS go-builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY gen ./gen
COPY internal ./internal
COPY oicases ./oicases
COPY answertext ./answertext
COPY manualgrading ./manualgrading
COPY answerfiles ./answerfiles
COPY sdk/go ./sdk/go
COPY plugins ./plugins

ARG TARGETARCH
RUN --mount=type=cache,id=simulsys-go-${TARGETARCH},target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/simulsys-node ./cmd/simulsys-plugin-oi-coding

# Stage 2: Minimal non-root runtime image
FROM alpine:3.21@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 -S simulsys \
    && adduser -u 10001 -G simulsys -S -D -H simulsys \
    && mkdir -p \
        /var/lib/simulsys/node-work \
        /var/lib/simulsys/storage/blobs \
        /var/lib/simulsys/storage/datasets \
        /var/lib/simulsys/storage/staging \
        /opt/simulsys/plugins \
        /opt/simulsys/bundled-plugins/plugin.oi_coding/1.0.0 \
    && chown -R 10001:10001 /var/lib/simulsys /opt/simulsys

COPY --from=go-builder --chown=10001:10001 /out/simulsys-node /usr/local/bin/simulsys-node
COPY --chown=10001:10001 --chmod=0755 docker/judge-node/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
COPY --from=go-builder --chown=10001:10001 --chmod=0755 /out/simulsys-plugin-oi-coding /opt/simulsys/bundled-plugins/plugin.oi_coding/1.0.0/simulsys-plugin-oi-coding
COPY --chown=10001:10001 plugins/oi_coding/manifest.json /opt/simulsys/bundled-plugins/plugin.oi_coding/1.0.0/manifest.json
COPY --chown=10001:10001 plugins/oi_coding/runtime.json /opt/simulsys/bundled-plugins/plugin.oi_coding/1.0.0/runtime.json
USER 10001:10001
WORKDIR /var/lib/simulsys

EXPOSE 2080

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
