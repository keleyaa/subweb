# syntax=docker/dockerfile:1.7

FROM --platform=$BUILDPLATFORM node:24-alpine@sha256:0b019592717d952c939500c73f855a8441f7b6d0b9ad4b4cdcaf086c7de477c4 AS web-builder
WORKDIR /src
COPY package.json package-lock.json vite.config.mjs ./
RUN npm ci
COPY web ./web
RUN npm run typecheck && npm test && npm run build && test -s internal/webui/dist/frontend.1.zip

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY --from=web-builder /src/internal/webui/dist ./internal/webui/dist
# Keep dependency downloads common to all versions and target platforms.
ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH
RUN mkdir -p /out/data && chmod 0700 /out/data && \
    build_arch="${TARGETARCH:-$(go env GOARCH)}" && \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH="${build_arch}" go build -trimpath \
      -ldflags="-s -w -X main.buildVersion=${VERSION}" -o /out/subweb ./cmd/subweb

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=go-builder --chown=65532:65532 /out/data /data
COPY --from=go-builder /out/subweb /subweb
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD ["/subweb", "--healthcheck"]
ENTRYPOINT ["/subweb"]
CMD ["serve"]
