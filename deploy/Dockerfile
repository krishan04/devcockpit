FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/devcockpit-relay ./cmd/devcockpit-relay
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /devcockpit-relay ./cmd/devcockpit-relay

FROM gcr.io/distroless/static-debian12
COPY --from=builder /devcockpit-relay /devcockpit-relay
EXPOSE 8443
ENTRYPOINT ["/devcockpit-relay"]
