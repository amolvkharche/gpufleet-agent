FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod main.go dcgm.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /agent .
FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.version="0.2.4"
COPY --from=build /agent /agent
USER 65532:65532
ENTRYPOINT ["/agent"]
