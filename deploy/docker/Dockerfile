# Seki, sekictl and seki-probe. Build it from the root of the repository:
#
#   docker build -f deploy/docker/Dockerfile -t seki .
#
# The same commit gives the same programs, byte for byte.
FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum sdk/go/
# One module needs the other at a commit; go.work would hide it.
ENV GOWORK=off CGO_ENABLED=0
RUN go mod download
COPY . .
RUN mkdir -p /out/state && for c in seki sekictl seki-probe; do \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o /out/$c ./cmd/$c || exit; done

# Nothing else is inside: no shell, no package that could need an update.
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/seki /out/sekictl /out/seki-probe /usr/local/bin/
COPY --from=build --chown=65532:65532 /out/state /var/lib/seki
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/seki"]
CMD ["-config", "/etc/seki/seki.json"]
