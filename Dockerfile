FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /tilo-server ./cmd/server

FROM alpine:3.20
COPY --from=build /tilo-server /usr/local/bin/tilo-server
EXPOSE 8080
ENTRYPOINT ["tilo-server"]
