# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/articlesvc-api ./cmd/api
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/articlesvc-migrate ./cmd/migrate
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/articlesvc-seed ./cmd/seed

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app

COPY --from=builder /out/articlesvc-api /app/articlesvc-api
COPY --from=builder /out/articlesvc-migrate /app/articlesvc-migrate
COPY --from=builder /out/articlesvc-seed /app/articlesvc-seed

EXPOSE 8080
ENTRYPOINT ["/app/articlesvc-api"]
