FROM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /penpot-git ./cmd/penpot-git

FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates git openssh-client tzdata \
    && adduser -D -u 10001 app \
    && install -d -o app -g app /data
COPY --from=build /penpot-git /usr/local/bin/penpot-git
USER app
ENV DATA_DIR=/data HOME=/tmp
VOLUME /data
EXPOSE 8090
ENTRYPOINT ["penpot-git"]
CMD ["serve"]
