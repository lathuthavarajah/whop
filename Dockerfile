FROM golang:alpine AS builder

WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=auto

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/whop-ledger ./cmd/whop-ledger

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -H -u 10001 appuser

COPY --from=builder /out/whop-ledger /usr/local/bin/whop-ledger

USER appuser
EXPOSE 8080

ENTRYPOINT ["whop-ledger"]
CMD ["serve"]
