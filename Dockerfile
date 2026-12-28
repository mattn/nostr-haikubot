# syntax=docker/dockerfile:1.4

FROM golang:1.25 AS build-dev
WORKDIR /go/src/app
RUN apt-get update && apt-get install -y --no-install-recommends mecab-utils mecab-ipadic
COPY --link go.mod go.sum ./
RUN go mod download
# the dictionary takes long to build and changes less often than the bot
COPY --link cmd ./cmd
COPY --link userdic.txt ./
RUN go run ./cmd/mecabdict -out /dic.zip
COPY --link . .
RUN CGO_ENABLED=0 go install -buildvcs=false -trimpath -ldflags '-w -s' .
FROM scratch
COPY --link --from=build-dev /dic.zip /usr/share/nostr-haikubot/dic.zip
COPY --link --from=build-dev /go/bin/nostr-haikubot /go/bin/nostr-haikubot
COPY --from=build-dev /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --link --from=build-dev /go/src/app/excluded_npubs.txt /etc/nostr-haikubot/excluded_npubs.txt
CMD ["/go/bin/nostr-haikubot", "-dict", "/usr/share/nostr-haikubot/dic.zip", "-excluded-npubs", "/etc/nostr-haikubot/excluded_npubs.txt"]
