# One Dockerfile for every Go service. Build one with:
#   docker build -f deploy/docker/go.Dockerfile --build-arg CMD=services/relay/cmd/relay -t tollgate/relay .
# The final image is distroless and runs as a non-root user. Compose also makes its root file system read-only.
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG CMD
RUN test -n "$CMD" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/app ./$CMD
# A directory the non-root user can write to, for a signing key or a bundle cache. Mount a volume on it.
RUN mkdir /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/app /app
COPY --from=build --chown=65532:65532 /data /data
USER nonroot:nonroot
ENTRYPOINT ["/app"]
