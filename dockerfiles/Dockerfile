# zaptecctl: a static binary on distroless, running as non-root. Built from
# this directory for linux/amd64 and linux/arm64 (Raspberry Pi, Apple
# silicon); the build stage runs on the build host's architecture and
# cross-compiles.
FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /zaptecctl ./cmd/zaptecctl

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /zaptecctl /zaptecctl
# The binary embeds Liberation Sans; its license travels with the image.
COPY internal/document/fonts/LICENSE /licenses/LiberationSans-OFL.txt
# The image's nonroot user, explicit (65532 = nonroot in distroless).
USER 65532:65532
WORKDIR /data
ENTRYPOINT ["/zaptecctl"]
CMD ["run"]
