# Multi-stage non-root production image for simulsys-panel
# Stage 1: Build offline SPA (embedded into Go binary) and plugin.oi_coding web assets
FROM node:22-alpine@sha256:83d923b3c7447fd998cbada9d918d67f64efc7375a104f4ce681f0e8cd496400 AS web-builder

WORKDIR /src
RUN corepack enable && corepack prepare pnpm@12.14.0 --activate

COPY package.json pnpm-workspace.yaml pnpm-lock.yaml ./
COPY web/plugin-bridge-sdk/package.json web/plugin-bridge-sdk/
COPY web/spa/package.json web/spa/
COPY web/plugin-slots/oi-coding-report-viewer/package.json web/plugin-slots/oi-coding-report-viewer/
COPY web/plugin-slots/reference-all-slots/package.json web/plugin-slots/reference-all-slots/

ARG TARGETARCH
ENV PNPM_HOME=/pnpm
RUN --mount=type=cache,id=simulsys-pnpm-${TARGETARCH},target=/pnpm/store \
    pnpm install --frozen-lockfile \
    --filter @simulsys/spa... \
    --filter @simulsys/slot-oi-coding-report-viewer...

COPY web/plugin-bridge-sdk web/plugin-bridge-sdk
COPY web/spa web/spa
COPY web/plugin-slots/oi-coding-report-viewer web/plugin-slots/oi-coding-report-viewer
COPY internal/panel/webui/dist internal/panel/webui/dist

RUN pnpm --filter @simulsys/plugin-bridge-sdk build \
    && pnpm --filter @simulsys/spa build \
    && pnpm --filter @simulsys/slot-oi-coding-report-viewer build

# Stage 2: Build static simulsys-panel binary with embedded SPA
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
COPY --from=web-builder /src/internal/panel/webui/dist ./internal/panel/webui/dist

ARG TARGETARCH
RUN --mount=type=cache,id=simulsys-go-${TARGETARCH},target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/simulsys-panel ./cmd/simulsys-deploy

# Stage 3: Minimal non-root runtime image
FROM alpine:3.21@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 -S simulsys \
    && adduser -u 10001 -G simulsys -S -D -H simulsys \
    && mkdir -p \
        /var/lib/simulsys/storage/blobs \
        /var/lib/simulsys/storage/datasets \
        /var/lib/simulsys/storage/staging \
        /var/lib/simulsys/storage/tmp \
        /opt/simulsys/plugins \
    && chown -R 10001:10001 /var/lib/simulsys /opt/simulsys/plugins

COPY --from=go-builder --chown=10001:10001 /out/simulsys-panel /usr/local/bin/simulsys-panel
COPY --from=go-builder --chmod=0755 /out/simulsys-deploy /usr/local/bin/simulsys-deploy
ENV SIMULSYS_BUNDLED_PLUGINS_DIR=/opt/simulsys/bundled-plugins
COPY plugins/oi_coding/manifest.json ${SIMULSYS_BUNDLED_PLUGINS_DIR}/plugin.oi_coding/1.0.0/manifest.json
COPY --from=web-builder /src/plugins/oi_coding/web ${SIMULSYS_BUNDLED_PLUGINS_DIR}/plugin.oi_coding/1.0.0/web

USER 10001:10001
WORKDIR /var/lib/simulsys

EXPOSE 2077 2078 2079

ENTRYPOINT ["/usr/local/bin/simulsys-panel"]
