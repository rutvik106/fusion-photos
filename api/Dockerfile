FROM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY api/go.mod api/go.sum ./
RUN go mod download
COPY api/ ./
COPY --from=web /web/dist ./cmd/server/webdist
RUN CGO_ENABLED=0 go build -ldflags="-s -w" -o /out/fusion-api ./cmd/server

FROM alpine:3.20
RUN adduser -D -u 10001 fusion && mkdir -p /data /storage && chown -R 10001:10001 /data /storage
USER fusion
COPY --from=build /out/fusion-api /usr/local/bin/fusion-api
EXPOSE 8080
ENV DATA_DIR=/data
ENTRYPOINT ["fusion-api"]
