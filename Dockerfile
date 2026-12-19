FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c AS build

ARG VERSION
RUN test -n "$VERSION" || { echo "Set the version the binary reports with --build-arg VERSION=<version>." >&2; exit 1; }

WORKDIR /src
COPY . .

ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-X main.stampedVersion=$VERSION" -o /out/wayout ./cmd/wayout

FROM gcr.io/distroless/static-debian13:latest@sha256:4c2cd1dee442c9a99924a378c7c126fac8fef14771579ef567c3f2bdd7a5122a

COPY --from=build /out/wayout /wayout

ENTRYPOINT ["/wayout"]
CMD ["run"]
