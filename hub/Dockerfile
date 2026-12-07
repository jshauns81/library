FROM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY adapters/*.go ./adapters/
COPY match/*.go ./match/
COPY poll/*.go ./poll/
COPY store/*.go ./store/
COPY app/*.go app/page.html app/series.html app/case.html app/trial.html app/readers.html app/setup.html app/sharing.html app/services.example.json ./app/
COPY app/assets/ ./app/assets/
COPY cmd/ ./cmd/
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=${VERSION}" -o /library-hub ./cmd/library-hub \
    && install -d -o 99 -g 100 -m 0700 /data

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /library-hub /library-hub
COPY --from=build --chown=99:100 --chmod=0700 /data /data
USER 99:100
EXPOSE 8080
HEALTHCHECK --interval=60s --timeout=5s CMD ["/library-hub", "healthcheck"]
ENTRYPOINT ["/library-hub"]
