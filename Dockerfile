FROM --platform=$BUILDPLATFORM node:24-alpine AS dashboard
WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund
COPY vite.config.js tsconfig.json ./
COPY web ./web
RUN npm run build

FROM golang:1.21-alpine AS builder

WORKDIR /app

RUN apk add --no-cache gcc musl-dev

COPY go.mod go.sum ./
RUN go mod download

COPY main.go ./
COPY internal ./internal
COPY LICENSE ./
COPY --from=dashboard /app/web/dist ./web/dist

RUN CGO_ENABLED=1 GOOS=linux go build -o traffic-monitor-enhanced .

FROM alpine:latest

RUN apk --no-cache add ca-certificates

WORKDIR /root/

COPY --from=builder /app/traffic-monitor-enhanced .

EXPOSE 8080

CMD ["./traffic-monitor-enhanced"]
