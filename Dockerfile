# The builder runs on the build host's platform and cross-compiles, so the
# arm64 image does not run the Go compiler under emulation.
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS builder

ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /acr-pull-secret-sync .

FROM gcr.io/distroless/static:nonroot
COPY --from=builder /acr-pull-secret-sync /acr-pull-secret-sync
USER 65532:65532
ENTRYPOINT ["/acr-pull-secret-sync"]
