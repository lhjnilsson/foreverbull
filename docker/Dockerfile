FROM node:26-alpine AS web

WORKDIR /web

COPY web/package.json web/package-lock.json ./
RUN npm ci

# Repo-relative paths. The docs build reads FOREVERBULL_DOCS_ROOT.
COPY README.md SECURITY.md /docs-src/
COPY docs/ /docs-src/docs/
COPY client/README.md /docs-src/client/README.md
COPY client/cli/README.md /docs-src/client/cli/README.md
COPY client/zipline/README.md /docs-src/client/zipline/README.md
COPY client/testing/README.md /docs-src/client/testing/README.md
COPY client/templates/README.md /docs-src/client/templates/README.md
COPY deploy/README.md /docs-src/deploy/README.md
COPY deploy/helm/foreverbull/README.md /docs-src/deploy/helm/foreverbull/README.md
COPY pkg/backtest/universe.md pkg/backtest/reproducibility.md /docs-src/pkg/backtest/
COPY pkg/finance/profiles.md pkg/finance/trading.md /docs-src/pkg/finance/
COPY pkg/strategy/implementation.md pkg/strategy/research-to-paper.md /docs-src/pkg/strategy/

COPY web/ ./
ENV FOREVERBULL_DOCS_ROOT=/docs-src
RUN npm run build

FROM golang:1.27.5-alpine AS build

WORKDIR /app

COPY . /app
# go:embed reads internal/web/page at compile time. The stub is replaced by the Vite build.
COPY --from=web /web/dist /app/internal/web/page

RUN echo "" > .env

# Static binary so the runtime image needs no Go toolchain or C library from the builder.
RUN CGO_ENABLED=0 go build -o /foreverbull ./cmd/server

ARG TARGETARCH
RUN wget -qO/bin/grpc_health_probe https://github.com/grpc-ecosystem/grpc-health-probe/releases/download/v0.4.34/grpc_health_probe-linux-${TARGETARCH} \
 && chmod +x /bin/grpc_health_probe

# Runtime only: binary, probe, and CA certs. Matches the builder's Alpine major.
FROM alpine:3.25

RUN apk add --no-cache ca-certificates \
 && addgroup -S -g 10001 foreverbull \
 && adduser -S -D -u 10001 -G foreverbull -h /home/foreverbull -s /sbin/nologin foreverbull \
 && chmod 1777 /tmp

COPY --from=build /foreverbull /foreverbull
COPY --from=build /bin/grpc_health_probe /bin/grpc_health_probe
RUN chown foreverbull:foreverbull /foreverbull /bin/grpc_health_probe

USER foreverbull

EXPOSE 50055
EXPOSE 8080

HEALTHCHECK --interval=5s --timeout=3s CMD grpc_health_probe -addr=:50055

CMD [ "/foreverbull" ]
