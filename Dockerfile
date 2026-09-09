FROM node:24-alpine AS frontend-builder
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build -- --outDir /out

FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend-builder /out/ ./cmd/gateway/web/
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/gateway ./cmd/gateway

FROM crpi-hk86f0gagnu724n6.cn-shenzhen.personal.cr.aliyuncs.com/nik123/alpine:latest
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=go-builder /out/gateway ./gateway
COPY config/config.yaml ./config/config.yaml
EXPOSE 7819
CMD ["./gateway"]
