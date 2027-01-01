FROM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
# Only what the four binaries need; tools/, parity/ and docs/ stay out of the image context.
COPY cmd cmd
COPY internal internal
COPY db db
ARG COMMIT=dev
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X github.com/perspective-team/fms-be/internal/version.Commit=${COMMIT}" \
      -o /out/ ./cmd/api ./cmd/fmsctl ./cmd/ingest ./cmd/worker

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=build /out/api /out/fmsctl /out/ingest /out/worker /app/
# `fmsctl seed` and `fmsctl site add` read db/fixtures relative to the working directory.
COPY --from=build /src/db/fixtures /app/db/fixtures
WORKDIR /app
USER nonroot
EXPOSE 4000
# CMD, not ENTRYPOINT, so `docker run IMAGE /app/fmsctl migrate up` (or /app/worker, /app/ingest) runs another binary from the same image.
CMD ["/app/api"]
