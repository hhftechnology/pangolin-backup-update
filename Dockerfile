FROM --platform=$BUILDPLATFORM node:24.24.0-alpine@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS web
WORKDIR /src/ui
ENV COREPACK_ENABLE_DOWNLOAD_PROMPT=0
COPY ui/package.json ui/pnpm-lock.yaml ./
RUN --mount=type=cache,id=pabu-pnpm,target=/pnpm/store corepack pnpm install --store-dir=/pnpm/store --frozen-lockfile --ignore-scripts
COPY ui/ ./
RUN corepack pnpm run build

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:5f45016684b61f62471a0fb44e9f5db16a4583df2cd2897c8e601123415c124d AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
RUN mkdir -p /rootfs/data && chmod 0700 /rootfs/data
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
RUN --mount=type=cache,id=pabu-go,target=/root/.cache/go-build CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" GOTOOLCHAIN=local go build -mod=readonly -buildvcs=false -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /rootfs/pangolin-backup ./cmd/pangolin-backup

FROM scratch
ARG VERSION=dev
ARG REVISION=unknown
LABEL org.opencontainers.image.source="https://github.com/hhftechnology/pangolin-backup-update" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.revision="$REVISION"
COPY --from=backend /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=web /src/ui/dist /app/ui
COPY --from=backend --chown=65532:65532 /rootfs/ /
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/pangolin-backup", "healthcheck"]
ENTRYPOINT ["/pangolin-backup"]
