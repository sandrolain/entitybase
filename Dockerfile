# The build stages run on the architecture of the computer; Go compiles for the
# requested one, so no emulation is needed.
# BuildKit sets BUILDPLATFORM; the classic builder needs it declared and passed.
ARG BUILDPLATFORM
FROM --platform=$BUILDPLATFORM oven/bun:1.5.0 AS ui-builder
WORKDIR /src/ui
COPY ui/package.json ui/bun.lock ./
RUN bun install --frozen-lockfile --ignore-scripts
COPY ui/ ./
RUN bun run build

FROM --platform=$BUILDPLATFORM golang:1.27.5 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui-builder /src/internal/adminui/dist /src/internal/adminui/dist
COPY --from=ui-builder /src/internal/adminui/dist-app /src/internal/adminui/dist-app
ENV CGO_ENABLED=0
RUN mkdir -p /out/data /out/licenses \
    && go run ./tools/release -licenses /out/licenses/THIRD_PARTY_LICENSES.txt \
    && cp LICENSE /out/licenses/LICENSE
ARG VERSION=dev
ARG TARGETOS TARGETARCH
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/entitybase ./cmd/entitybase

FROM gcr.io/distroless/static-debian12:nonroot
ARG VERSION=dev
ARG REVISION=unknown
LABEL org.opencontainers.image.title="Entitybase" \
      org.opencontainers.image.description="A single-binary backend on SQLite for applications and AI agents" \
      org.opencontainers.image.source="https://github.com/sandrolain/entitybase" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}"
COPY --from=builder /out/entitybase /entitybase
COPY --from=builder /out/licenses /licenses
# The volume inherits the ownership of this directory.
COPY --from=builder --chown=nonroot:nonroot /out/data /data
USER nonroot:nonroot
VOLUME ["/data"]
ENV ENTITYBASE_DATA_DIR=/data \
    ENTITYBASE_DATA_ADDRESS=0.0.0.0:8080
ENTRYPOINT ["/entitybase"]
CMD ["serve"]
