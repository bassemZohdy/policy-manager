# pmdemo, the demo loader: seeds the demo policies into Studio and tries them
# on Verdict. Build from the repository root:
#   docker build -f deploy/demo/Dockerfile -t policy-manager/demo .
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY spec ./spec
COPY deploy/demo ./deploy/demo
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/pmdemo ./deploy/demo/cmd/pmdemo

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/pmdemo /pmdemo
COPY deploy/demo/policies /demo/policies
COPY deploy/demo/requests.yaml /demo/requests.yaml
USER 65532:65532
ENV DEMO_DIR=/demo
ENTRYPOINT ["/pmdemo"]
