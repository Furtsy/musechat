# Build a static musechat and run it as an MCP server (or any other command).
FROM golang:1.27.5-alpine AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/Furtsy/musechat/internal/cli.Version=${VERSION}" -o /out/musechat ./cmd/musechat && mkdir /out/state

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/musechat /usr/local/bin/musechat
COPY LICENSE THIRD_PARTY_NOTICES.md /licenses/
COPY LICENSES/ /licenses/LICENSES/
# Sessions live here; mount a volume so the sign-in survives container restarts.
COPY --from=build --chown=65532:65532 /out/state /state
ENV MUSE_STATE_DIR=/state
VOLUME /state
ENTRYPOINT ["/usr/local/bin/musechat"]
CMD ["mcp"]
