# syntax=docker/dockerfile:1

FROM golang:1.22 AS builder
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o fire-ems-alerts-webhook ./...

FROM gcr.io/distroless/static:nonroot
WORKDIR /app
COPY --from=builder /app/fire-ems-alerts-webhook /app/fire-ems-alerts-webhook
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

EXPOSE 8000
USER nonroot:nonroot

ENTRYPOINT ["/app/fire-ems-alerts-webhook"]
