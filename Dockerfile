# syntax=docker/dockerfile:1

# The server and the command line in one small image. Both programs are static
# (CGO_ENABLED=0), so the final stage holds nothing but them and the system's
# certificate authorities. The final stage has no shell: use the exec form of
# every command, and run administration with "docker exec CONTAINER nopacs ...".
#
#   docker buildx build --build-arg VERSION=v1.0.0 --build-arg COMMIT=$(git rev-parse --short=12 HEAD) .

# Both images are named by digest: a tag can be moved to other content, a digest
# cannot, so the same commit always builds on what was tested. Dependabot moves
# each tag and digest together. The release workflow reads the Go patch release
# from this line and builds the downloadable programs with it too.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

# The build runs on the builder's own architecture and cross-compiles, so an
# arm64 image built on an amd64 machine does not run the compiler under
# emulation. The two -X values are what "nopacs version" and the server's
# version report show; without them a build outside a git checkout reports
# "unknown".
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=
ARG COMMIT=
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath \
      -ldflags "-s -w \
        $([ -n "${VERSION}" ] && echo "-X github.com/amrshadid/nopacs/internal/version.Version=${VERSION}") \
        $([ -n "${COMMIT}" ] && echo "-X github.com/amrshadid/nopacs/internal/version.Commit=${COMMIT}")" \
      -o /out/ ./cmd/nopacs ./cmd/nopacs-server \
  && mkdir /out/data /out/archive

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

ARG VERSION=
ARG COMMIT=
ARG BUILD_TIME=
LABEL org.opencontainers.image.title="nopacs" \
      org.opencontainers.image.description="medical imaging archive" \
      org.opencontainers.image.source="https://github.com/amrshadid/nopacs" \
      org.opencontainers.image.url="https://github.com/amrshadid/nopacs" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.created="${BUILD_TIME}"

COPY --from=build /out/nopacs /out/nopacs-server /usr/local/bin/

# The image's user is "nonroot" (id 65532). A named volume mounted here takes
# the directory's owner from the image, so the server can write to it.
COPY --from=build --chown=65532:65532 --chmod=0700 /out/data /var/lib/nopacs
# A directory storage root must exist before the server will take it, and this
# image has no shell to make one: /srv/archive is made here, owned by the same
# user, so a volume mounted on it is writable and the setting
# storage.directory-roots can name it. It is not a VOLUME on purpose: an
# anonymous volume would be made, and left behind, by every "docker run".
COPY --from=build --chown=65532:65532 --chmod=0700 /out/archive /srv/archive
ENV NOPACS_DATA_DIR=/var/lib/nopacs
VOLUME /var/lib/nopacs

# 8443 is the conventional API port (the server listens on the network only
# when given --listen) and 11112 is the DICOM port receivers are made on by
# the documentation. Each receiver has its own port; publish the ones in use.
EXPOSE 8443 11112

# nopacs health asks the server's health service on its local socket, with no
# shell and no key.
HEALTHCHECK --interval=30s --timeout=10s --start-period=20s --retries=3 \
  CMD ["/usr/local/bin/nopacs", "health"]

USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/nopacs-server"]
CMD ["serve"]
