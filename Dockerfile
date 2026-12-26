# Two images from one version of the code:
#   docker build --target operator  -t ffkube/operator:dev .
#   docker build --target converter -t ffkube/converter:dev .

# Dependabot proposes newer images, see .github/dependabot.yml.
FROM golang:1.27-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY api api
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags=-s -o /out/ ./cmd/...
# The licenses of all modules in the programs must be passed on with them.
COPY LICENSE /licenses/ffkube.txt
RUN set -eu; \
    cp "$(go env GOROOT)/LICENSE" /licenses/go.txt; \
    for m in $(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}={{.Dir}}{{end}}{{end}}' ./cmd/... | sort -u); do \
      mkdir -p "/licenses/${m%%=*}"; \
      find "${m#*=}" -maxdepth 1 -type f \( -iname 'licen[sc]e*' -o -iname 'copying*' -o -iname 'notice*' \) \
        -exec cp {} "/licenses/${m%%=*}/" \;; \
      if [ -z "$(ls -A "/licenses/${m%%=*}")" ]; then echo "no license found for $m" >&2; exit 1; fi; \
    done

# The only place that sets the ffmpeg version. The tests use it too. ffmpeg
# reads downloaded files, so keep it up to date.
FROM mwader/static-ffmpeg:9.1-1@sha256:52d9dd0ea1d6521e6205634f27bb187860b1c5a4bb8f7f1279aded27184ae138 AS ffmpeg

# Debian instead of an empty image, so that a shell is there for a closer look.
FROM debian:trixie-slim@sha256:faa19aad47c2bab02ff384beff2e98af8a452d6a089015a639b502e123d48979 AS converter
COPY --from=ffmpeg /ffmpeg /ffprobe /usr/local/bin/
COPY --from=build /out/ffkube-converter /usr/local/bin/
COPY --from=build /licenses /licenses
COPY --from=ffmpeg /versions.json /licenses/ffmpeg/
COPY NOTICE-ffmpeg.txt /licenses/ffmpeg/
USER 1000:1000
ENTRYPOINT ["ffkube-converter"]

# Has access to the cluster, so it contains nothing but the program.
FROM scratch AS operator
COPY --from=build /out/ffkube-operator /
COPY --from=build /licenses /licenses
USER 1000:1000
ENTRYPOINT ["/ffkube-operator"]
