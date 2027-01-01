# SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
# SPDX-License-Identifier: Apache-2.0

# Builds on the host's platform and cross-compiles for the target one.
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build \
    -ldflags "-s -w -X github.com/DanielBlei/rabbithole/cmd.version=$VERSION" \
    -o /out/rabbithole . \
    && mkdir /out/data

# Debian's CA certificates and time zones (set TZ) and a non-root user; no shell.
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/rabbithole /rabbithole
# The store and the .env that Settings writes live here, so mount a volume on it.
COPY --from=build --chown=65532:65532 /out/data /data
ENV XDG_DATA_HOME=/data
WORKDIR /data
EXPOSE 8080
ENTRYPOINT ["/rabbithole"]
# Serves plain HTTP: HTTPS is the job of whatever runs in front of the container.
# serve requires --insecure-http to listen on all interfaces without a certificate.
# It answers only to localhost: name any other host with --allowed-hosts.
CMD ["serve", "--addr", ":8080", "--insecure-http", "--allowed-hosts", "localhost"]
