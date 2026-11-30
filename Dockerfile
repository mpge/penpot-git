FROM golang:1.25-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /penpot-git ./cmd/penpot-git

FROM alpine:3.22
RUN apk add --no-cache ca-certificates git openssh-client tzdata \
    && adduser -D -u 10001 app \
    && install -d -o app -g app /data
COPY --from=build /penpot-git /usr/local/bin/penpot-git
USER app
ENV DATA_DIR=/data HOME=/tmp
VOLUME /data
EXPOSE 8090
ENTRYPOINT ["penpot-git"]
CMD ["serve"]
