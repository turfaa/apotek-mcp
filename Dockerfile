FROM --platform=${BUILDPLATFORM:-linux/amd64} golang:1.27 AS build

ARG TARGETOS
ARG TARGETARCH

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . ./
RUN GOOS=${TARGETOS} GOARCH=${TARGETARCH} CGO_ENABLED=0 go build -ldflags "-s -w" -trimpath -o /apotek-mcp

FROM gcr.io/distroless/static-debian13 AS release

COPY --from=build /apotek-mcp /

USER nonroot:nonroot

# 8080: public (MCP, OAuth). 8081: internal (dashboard), cluster only.
EXPOSE 8080 8081

ENTRYPOINT ["/apotek-mcp"]
CMD ["serve"]
