FROM golang:1.23-alpine AS build

ARG MC_RELEASE=RELEASE.2025-02-08T19-14-21Z

RUN apk add --no-cache ca-certificates git
RUN git clone --depth 1 --branch "${MC_RELEASE}" https://github.com/minio/mc.git /src
WORKDIR /src
RUN CGO_ENABLED=0 go build -p=2 -trimpath -ldflags="-s -w" -o /mc .

FROM alpine:3.21

RUN apk add --no-cache ca-certificates
COPY --from=build /mc /usr/bin/mc

ENTRYPOINT ["mc"]
