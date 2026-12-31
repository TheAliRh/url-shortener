FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# A static binary; the SQL migrations are embedded in it.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/url-shortener .

FROM alpine:3.22
RUN adduser -D -H -u 10001 app
COPY --from=build /out/url-shortener /usr/local/bin/url-shortener
USER 10001
EXPOSE 8080
ENTRYPOINT ["url-shortener"]
