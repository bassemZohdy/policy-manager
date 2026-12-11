# Verdict, the decision runtime. Build from the repository root:
#   docker build -f verdict/Dockerfile -t policy-manager/verdict .
# The image holds one static binary, runs as a non-root user and has no
# shell. All configuration comes from outside (docs/configuration.md).
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY config ./config
COPY core ./core
COPY evaluators ./evaluators
COPY spec ./spec
COPY verdict ./verdict
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/verdict ./verdict/cmd/verdict

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/verdict /verdict
USER 65532:65532
# Inside a container the listeners must leave loopback; publish only what
# callers need and keep 9090 for probes and scraping. Because the decision
# interface then listens beyond loopback, startup requires an authentication
# mode (PM_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey with a key) or the explicit
# acknowledgment option (FR-8.6).
ENV PM_VERDICT_INTERFACES_HTTP_LISTEN=0.0.0.0:8080 \
    PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=0.0.0.0:9090
EXPOSE 8080 9000 9090
ENTRYPOINT ["/verdict"]
