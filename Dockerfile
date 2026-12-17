# QuasarACS — imagem única (papéis cwmp, api e worker escolhidos por QACS_ROLE no docker-compose).
# Build oficial (GitHub Actions): LICENSE_ENFORCE=true → sem chave de licença o painel fica bloqueado.
FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG GIT_COMMIT=
ARG BUILD_TIME=
ARG LICENSE_ENFORCE=
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
    -ldflags "-s -w \
      -X github.com/Kallebe-Assis/ServerACS/internal/buildinfo.Version=${VERSION} \
      -X github.com/Kallebe-Assis/ServerACS/internal/buildinfo.Commit=${GIT_COMMIT} \
      -X github.com/Kallebe-Assis/ServerACS/internal/buildinfo.BuildDate=${BUILD_TIME} \
      -X github.com/Kallebe-Assis/ServerACS/internal/license.Enforce=${LICENSE_ENFORCE}" \
    -o /out/quasaracs ./cmd/quasaracs

FROM alpine:3.20
LABEL org.opencontainers.image.source="https://github.com/Kallebe-Assis/ServerACS" \
      org.opencontainers.image.title="QuasarACS"
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -H -u 10001 -s /sbin/nologin quasaracs \
 && mkdir -p /var/lib/quasaracs && chown quasaracs /var/lib/quasaracs
COPY --from=build /out/quasaracs /usr/local/bin/quasaracs
USER quasaracs
ENV QACS_DATA_DIR=/var/lib/quasaracs TZ=America/Sao_Paulo
EXPOSE 7547 8090
HEALTHCHECK --interval=30s --timeout=5s --start-period=40s --retries=3 CMD ["quasaracs", "healthcheck"]
ENTRYPOINT ["quasaracs"]
CMD ["serve"]
