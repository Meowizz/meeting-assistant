FROM golang:1.27.1 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -o /out/meeting-assistant ./cmd/meeting-assistant

FROM scratch
COPY --from=build /out/meeting-assistant /meeting-assistant
COPY examples/ /examples/
USER 65532:65532
ENTRYPOINT ["/meeting-assistant"]
CMD ["worker"]
