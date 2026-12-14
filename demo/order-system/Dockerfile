FROM golang:1.27-alpine AS build

ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
WORKDIR /src
RUN apk add --no-cache ca-certificates git
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/order-web-api ./cmd/web-api \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/order-worker ./cmd/order-worker \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/order-loadgen ./cmd/loadgen \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/order-init ./cmd/init

FROM alpine:3.23

RUN apk upgrade --no-cache && apk add --no-cache ca-certificates tzdata
COPY --from=build /out/order-web-api /usr/local/bin/order-web-api
COPY --from=build /out/order-worker /usr/local/bin/order-worker
COPY --from=build /out/order-loadgen /usr/local/bin/order-loadgen
COPY --from=build /out/order-init /usr/local/bin/order-init
USER 65532:65532
EXPOSE 8080 9090
