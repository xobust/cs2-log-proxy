# syntax=docker/dockerfile:1

FROM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/proxy ./cmd/proxy \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/cs2sim ./cmd/cs2sim \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mockreceiver ./cmd/mockreceiver

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/ /app/
COPY --from=web /web/dist /app/web
ENV WEB_DIR=/app/web LISTEN_ADDR=:8081
EXPOSE 8081
ENTRYPOINT ["/app/proxy"]
