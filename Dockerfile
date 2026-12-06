ARG BUILD_FROM=alpine:3.21

FROM --platform=$BUILDPLATFORM golang:alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG TARGETVARIANT=""

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN GOARM="${TARGETVARIANT#v}" CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" \
    go build -trimpath -ldflags="-s -w" -o /out/hasapp ./cmd/hasapp

FROM ${BUILD_FROM}
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /out/hasapp /usr/local/bin/hasapp

VOLUME ["/data"]
EXPOSE 8099

ENTRYPOINT ["/usr/local/bin/hasapp"]
