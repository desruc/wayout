FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS network-owners

WORKDIR /network-owners
# DB-IP publishes each month's file on the first of the month, so early on the
# first this month's may not exist yet, and last month's is still served.
RUN set -eu; \
    this_month=$(date -u +%Y-%m); \
    last_month=$(date -u -d "$this_month-01 -1 month" +%Y-%m); \
    for month in "$this_month" "$last_month"; do \
      source_url="https://download.db-ip.com/free/dbip-asn-lite-$month.csv.gz"; \
      if curl --fail --silent --show-error --proto '=https' --retry 3 --output dbip-asn-lite.csv.gz "$source_url"; then \
        break; \
      fi; \
      echo "Couldn't download $source_url" >&2; \
      rm -f dbip-asn-lite.csv.gz; \
      if [ "$month" = "$last_month" ]; then \
        echo "Couldn't download DB-IP's IP to ASN Lite for $this_month or $last_month." >&2; \
        exit 1; \
      fi; \
    done; \
    gzip --test dbip-asn-lite.csv.gz; \
    printf '%s\n' \
      "IP to ASN Lite by DB-IP (https://db-ip.com), licensed under CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)" \
      "Release: $month" \
      "Downloaded from: $source_url" \
      "Downloaded at: $(date -u +%Y-%m-%dT%H:%M:%SZ)" \
      "SHA-256: $(sha256sum dbip-asn-lite.csv.gz | cut -d ' ' -f 1)" \
      > dbip-asn-lite-source.txt; \
    cat dbip-asn-lite-source.txt

FROM --platform=$BUILDPLATFORM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build

ARG VERSION
RUN test -n "$VERSION" || { echo "Set the version the binary reports with --build-arg VERSION=<version>." >&2; exit 1; }

WORKDIR /src
COPY . .

COPY --from=network-owners /network-owners/dbip-asn-lite.csv.gz /network-owners/dbip-asn-lite.csv.gz
RUN go run ./cmd/check-dbip /network-owners/dbip-asn-lite.csv.gz

ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-X main.stampedVersion=$VERSION" -o /out/wayout ./cmd/wayout

FROM gcr.io/distroless/static-debian13:latest@sha256:4c2cd1dee442c9a99924a378c7c126fac8fef14771579ef567c3f2bdd7a5122a

COPY --from=network-owners /network-owners/dbip-asn-lite.csv.gz /usr/share/wayout/dbip-asn-lite.csv.gz
COPY --from=network-owners /network-owners/dbip-asn-lite-source.txt /usr/share/wayout/dbip-asn-lite-source.txt
COPY --from=build /out/wayout /wayout

ENTRYPOINT ["/wayout"]
CMD ["run"]
