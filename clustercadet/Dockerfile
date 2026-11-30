# syntax=docker/dockerfile:1

# ---- build the Go server with the page embedded ----
# The build stage runs on the building host's own architecture ($BUILDPLATFORM) and
# cross-compiles for the image's ($TARGETOS/$TARGETARCH), so building the other
# architecture's image costs about as much as a native build.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
# The app uses the standard library only, so there is no go.sum and nothing to download.
COPY go.mod ./
COPY main.go ./
COPY internal ./internal
COPY web ./web
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /clustercadet .
# The GPL text and the licence of every Go module linked in, staged by images/apps.sh.
COPY .dbcanvas-build/ /lic/
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH sh /lic/go-third-party-licenses.sh "clustercadet" . > /lic/THIRD_PARTY_LICENSES.txt

# ---- minimal runtime (single static binary, no shell needed) ----
FROM gcr.io/distroless/static-debian12
COPY --from=build /clustercadet /clustercadet
COPY --from=build /lic/LICENSE /lic/THIRD_PARTY_LICENSES.txt /usr/share/doc/clustercadet/
ENV PORT=8098
EXPOSE 8098
ENTRYPOINT ["/clustercadet"]
