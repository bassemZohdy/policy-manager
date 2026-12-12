# The Kubernetes operator. Build from the repository root:
#   docker build -f operator/Dockerfile -t policy-manager/operator .
# The image holds one static binary, runs as a non-root user and has no
# shell. All configuration comes from outside (docs/configuration.md,
# docs/kubernetes.md).
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY config ./config
COPY core ./core
COPY spec ./spec
COPY studioclient ./studioclient
COPY operator ./operator
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/operator ./operator/cmd/operator

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/operator /operator
USER 65532:65532
# PM_OPERATOR_STUDIO_URL is required. In a pod the API server, the service
# account token and its certificate authority are found by themselves.
ENV PM_OPERATOR_INTERFACES_LISTEN=0.0.0.0:8084
EXPOSE 8084
ENTRYPOINT ["/operator"]
