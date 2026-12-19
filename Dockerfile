# Build Stage
FROM golang:alpine AS builder

WORKDIR /app

# Copy dependency files
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build lightweight signaling server binary
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /signaling ./cmd/signaling

# Cross-compile Windows client executable for direct web download
RUN CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-H=windowsgui -s -w" -o /RemoteAccess.exe ./cmd/remoteaccess

# Final Minimal Stage
FROM alpine:latest

RUN apk --no-cache add ca-certificates

WORKDIR /root/
COPY --from=builder /signaling /signaling
COPY --from=builder /RemoteAccess.exe /RemoteAccess.exe

EXPOSE 8080

CMD ["/signaling"]
