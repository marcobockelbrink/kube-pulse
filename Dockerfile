# kube-pulse-Agent: statisches Go-Binary auf distroless (nonroot, ohne Shell).
# Basis-Images per Digest gepinnt; Dependabot (docker) hält sie aktuell.

FROM --platform=$BUILDPLATFORM golang:1.26.11-bookworm@sha256:ea47ee45f1284d60f9cc09cb2c3bb4f508c256b640bd8bb30342ff13d1adcb52 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY gen ./gen
ARG TARGETOS TARGETARCH
# Build-Version des Agenten (image.yml setzt sie aus dem Git-Tag bzw. sha-…)
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X github.com/kubemobadmin/kube-pulse/internal/version.Version=${VERSION}" -o /out/kube-pulse-agent ./cmd/agent

# Relay-Server (Feedback, später Push): eigenes Image, Ziel `relay`.
#   docker build --target relay -t kube-pulse-relay .
FROM build AS relay-build
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X github.com/kubemobadmin/kube-pulse/internal/version.Version=${VERSION}" -o /out/relay ./cmd/relay

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS relay
LABEL org.opencontainers.image.source="https://github.com/marcobockelbrink/kube-pulse" \
      org.opencontainers.image.description="kube-pulse relay: feedback (and later push) for the Kube Puls app" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=relay-build --chown=65532:65532 /out/relay /relay
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/relay"]
CMD ["serve"]

# Agent: letzte Stage, damit `docker build .` weiter das Agent-Image baut.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
LABEL org.opencontainers.image.source="https://github.com/marcobockelbrink/kube-pulse" \
      org.opencontainers.image.description="kube-pulse agent: read-only cluster pulse over mTLS gRPC" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build --chown=65532:65532 /out/kube-pulse-agent /kube-pulse-agent
USER 65532:65532
EXPOSE 9090 9443
ENTRYPOINT ["/kube-pulse-agent"]
