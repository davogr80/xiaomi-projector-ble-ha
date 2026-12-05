ARG BUILD_FROM
FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY wake.go ./
RUN GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -o /wake wake.go

FROM $BUILD_FROM
RUN apk add --no-cache bluez bluez-deprecated dbus curl jq

COPY --from=builder /wake /wake
COPY run.sh /run-1.0.4.sh
RUN chmod +x /wake /run-1.0.4.sh && cp /run-1.0.4.sh /run.sh

CMD [ "/usr/bin/with-contenv", "/run.sh" ]
