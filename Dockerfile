# The Go version of knoten as a server. compose.yaml shows how to run it, and next/install.md how to start.
# Both build stages run on the computer that builds, also for another processor, so nothing is emulated.

FROM --platform=$BUILDPLATFORM node:24.24.0-alpine@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS pages
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine3.25@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS program
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY LICENSE ./
COPY cmd/ cmd/
COPY internal/ internal/
COPY release/ release/
COPY --from=pages /src/internal/web/dist/ internal/web/dist/
COPY --from=pages /src/web/build/ web/build/
RUN go run ./release/notices
ARG TARGETOS TARGETARCH VERSION=unknown
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false -o /out/knoten \
    -ldflags "-s -w -X github.com/vcoeur/knoten/internal/cli.builtVersion=$VERSION" ./cmd/knoten
RUN mkdir /out/empty

# This has certificates, time zones, /tmp and the user 65532, and no shell. No command runs in this stage.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG VERSION=unknown
LABEL org.opencontainers.image.title="knoten" \
      org.opencontainers.image.source="https://github.com/vcoeur/knoten" \
      org.opencontainers.image.version="$VERSION"
COPY --from=program /out/knoten /usr/local/bin/knoten
COPY --from=program /src/LICENSE /src/internal/licenses/notices/licenses.txt /usr/share/doc/knoten/
# A new volume takes over the owner and the mode of these folders. The key has its own, so that a copy of the data never has it.
COPY --from=program --chown=65532:65532 --chmod=700 /out/empty /data
COPY --from=program --chown=65532:65532 --chmod=700 /out/empty /key
ENV KNOTEN_DATABASE=/data/knoten.db KNOTEN_KEY_FILE=/key/knoten.key
VOLUME ["/data", "/key"]
WORKDIR /data
USER 65532:65532
EXPOSE 7979
HEALTHCHECK --interval=1m --timeout=10s --start-period=30s CMD ["knoten", "status", "--server"]
ENTRYPOINT ["knoten"]
CMD ["serve", "--listen", "0.0.0.0:7979"]
