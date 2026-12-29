# Multi-stage non-root production image for simulsys-node with bundled plugin.oi_coding@1.0.0
# Stage 1: Build plugin.oi_coding web assets
FROM node:22-alpine AS web-builder

WORKDIR /src
RUN corepack enable && corepack prepare pnpm@12.14.0 --activate

COPY package.json pnpm-workspace.yaml pnpm-lock.yaml ./
COPY web/plugin-bridge-sdk/package.json web/plugin-bridge-sdk/
COPY web/spa/package.json web/spa/
COPY web/plugin-slots/oi-coding-report-viewer/package.json web/plugin-slots/oi-coding-report-viewer/
COPY web/plugin-slots/reference-all-slots/package.json web/plugin-slots/reference-all-slots/

RUN pnpm install --frozen-lockfile --filter @simulsys/slot-oi-coding-report-viewer...

COPY web/plugin-bridge-sdk web/plugin-bridge-sdk
COPY web/plugin-slots/oi-coding-report-viewer web/plugin-slots/oi-coding-report-viewer

RUN pnpm --filter @simulsys/plugin-bridge-sdk build \
    && pnpm --filter @simulsys/slot-oi-coding-report-viewer build

# Stage 2: Build static simulsys-node and simulsys-plugin-oi-coding binaries
FROM golang:1.27-alpine AS go-builder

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

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/simulsys-node ./cmd/simulsys-node \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/simulsys-plugin-oi-coding ./cmd/simulsys-plugin-oi-coding

# Stage 3: Minimal non-root runtime image
FROM alpine:3.21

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
COPY --from=web-builder --chown=10001:10001 /src/plugins/oi_coding/web /opt/simulsys/bundled-plugins/plugin.oi_coding/1.0.0/web
USER 10001:10001
WORKDIR /var/lib/simulsys

EXPOSE 2080

ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
