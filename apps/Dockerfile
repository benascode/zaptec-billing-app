# zaptecctl: a static binary on distroless, running as non-root. Built from
# this directory for linux/amd64 and linux/arm64 (Raspberry Pi, Apple
# silicon); the build stage runs on the build host's architecture and
# cross-compiles.
FROM --platform=$BUILDPLATFORM golang:1.27.4-trixie@sha256:0265811751813d84b20ece57dc7af6c2f9832595c5e8dc3d138f05aca9f9bf28 AS build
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
