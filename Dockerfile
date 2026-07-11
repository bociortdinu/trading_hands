FROM golang:1.26-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o trading_hands .

FROM alpine:3.24.1

WORKDIR /app

RUN apk add --no-cache ca-certificates \
    && addgroup -S trading_hands \
    && adduser -S -G trading_hands trading_hands

COPY --from=builder --chown=trading_hands:trading_hands /app/trading_hands .

EXPOSE 4000

USER trading_hands

CMD ["./trading_hands"]
