FROM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
# Only what the three binaries need; tools/, parity/ and docs/ stay out of the image context.
COPY cmd cmd
COPY internal internal
COPY db db
ARG COMMIT=dev
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X github.com/perspective-team/fms-be/internal/version.Commit=${COMMIT}" \
      -o /out/ ./cmd/api ./cmd/fmsctl ./cmd/worker

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/api /out/fmsctl /out/worker /app/
# `fmsctl seed` and the worker's site profile switch read db/fixtures relative to the working directory.
COPY --from=build /src/db/fixtures /app/db/fixtures
WORKDIR /app
USER nonroot
EXPOSE 4000
# CMD, not ENTRYPOINT, so `docker run IMAGE /app/fmsctl migrate up` (or /app/worker) runs another binary from the same image.
CMD ["/app/api"]
