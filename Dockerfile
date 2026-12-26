FROM oven/bun:1.5.0 AS ui-builder
WORKDIR /src/ui
COPY ui/package.json ui/bun.lock ./
RUN bun install --frozen-lockfile --ignore-scripts
COPY ui/ ./
RUN bun run build

FROM golang:1.27.5 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui-builder /src/internal/adminui/dist /src/internal/adminui/dist
ENV CGO_ENABLED=0
ARG VERSION=dev
RUN go build -trimpath -ldflags "-X main.version=${VERSION}" -o /out/entitybase ./cmd/entitybase \
    && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/entitybase /entitybase
# The volume inherits the ownership of this directory.
COPY --from=builder --chown=nonroot:nonroot /out/data /data
USER nonroot:nonroot
VOLUME ["/data"]
ENV ENTITYBASE_DATA_DIR=/data \
    ENTITYBASE_DATA_ADDRESS=0.0.0.0:8080
ENTRYPOINT ["/entitybase"]
CMD ["serve"]
