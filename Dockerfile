FROM golang:1.25-alpine AS build
# Certificados de CA: o painel busca as skins na Mojang por HTTPS.
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/portalframe ./cmd/portalframe

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/portalframe /portalframe
USER 65534:65534
# Assim `docker exec -it portalframe /portalframe users ...` já acha a configuração.
ENV PORTALFRAME_CONFIG=/config/config.yaml
EXPOSE 25565 8080
ENTRYPOINT ["/portalframe"]
