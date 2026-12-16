# hadolint global ignore=DL3006

ARG BUILD_IMAGE=golang:1.26-alpine
ARG RUNTIME_IMAGE=alpine:3.22

FROM ${BUILD_IMAGE} AS build

WORKDIR /build

COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/...


FROM ${RUNTIME_IMAGE} AS runtime

RUN apk add --no-cache ca-certificates

COPY --from=build /out/ /usr/local/bin/

USER nobody

ENTRYPOINT ["/usr/local/bin/indexer"]
