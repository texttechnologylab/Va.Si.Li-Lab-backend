FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /logging-api ./cmd/logging-api

FROM alpine:3.22
RUN adduser -D -H logging
USER logging
COPY --from=build /logging-api /usr/local/bin/logging-api
EXPOSE 8020
HEALTHCHECK --interval=10s --timeout=3s CMD wget --spider -q http://localhost:8020/v1/health || exit 1
ENTRYPOINT ["/usr/local/bin/logging-api"]
