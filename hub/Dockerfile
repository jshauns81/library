FROM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS build
WORKDIR /src
COPY go.mod ./
COPY app/*.go app/page.html app/services.example.json ./app/
COPY cmd/ ./cmd/
RUN CGO_ENABLED=0 go build -trimpath -o /library-hub ./cmd/library-hub

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /library-hub /library-hub
USER 99:100
EXPOSE 8080
HEALTHCHECK --interval=60s --timeout=5s CMD ["/library-hub", "healthcheck"]
ENTRYPOINT ["/library-hub"]
