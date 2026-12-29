# syntax=docker/dockerfile:1.29
# Ref: https://docs.docker.com/build/buildkit/dockerfile-release-notes

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY main.go ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -o /server-read-probe .

FROM gcr.io/distroless/static:nonroot AS production
WORKDIR /
COPY --from=builder /server-read-probe .
USER 65532:65532

ENTRYPOINT ["/server-read-probe"]
