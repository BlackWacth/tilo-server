FROM golang:1.24-alpine AS build
WORKDIR /src
ENV GOPROXY=https://goproxy.cn,direct
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /tilo-server ./cmd/server

FROM alpine:3.20
COPY --from=build /tilo-server /usr/local/bin/tilo-server
EXPOSE 8080
ENTRYPOINT ["tilo-server"]
