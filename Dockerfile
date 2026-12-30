FROM golang:1.24-alpine AS build
WORKDIR /src
ENV GOPROXY=https://goproxy.cn,direct
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /tilo-server ./cmd/server

FROM alpine:3.20
# ca-certificates：内置内容更新要访问 GitHub HTTPS；tzdata：TILO_CONTENT_UPDATE_AT 用本地时区
RUN apk add --no-cache ca-certificates tzdata
# 工作目录固定为 /app：TILO_DB_PATH 默认相对路径 data/tilo.db，
# 必须落在挂载卷 /app/data 内，否则容器会在 /data 下另建空库。
WORKDIR /app
COPY --from=build /tilo-server /usr/local/bin/tilo-server
EXPOSE 8080
ENTRYPOINT ["tilo-server"]
