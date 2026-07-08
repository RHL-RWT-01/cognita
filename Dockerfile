# syntax=docker/dockerfile:1

# ---- build stage --------------------------------------------------------------
# Compile the pure-Go server. No CGo, so the binary is self-contained; Tesseract
# is a separate runtime binary Cognita shells out to (see internal/ocr).
FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server

# ---- runtime stage ------------------------------------------------------------
# Debian slim + Tesseract and the language packs. apt installs the traineddata
# into /usr/share/tesseract-ocr/*/tessdata, which Tesseract finds automatically,
# so no TESSDATA_PREFIX is needed. Add more languages here as needed
# (e.g. tesseract-ocr-jpn, tesseract-ocr-chi-sim).
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends \
        tesseract-ocr \
        tesseract-ocr-eng \
        tesseract-ocr-tha \
        ca-certificates \
        curl \
    && rm -rf /var/lib/apt/lists/*

# Upgrade to the high-accuracy tessdata_best LSTM models. The apt packages ship
# the smaller integer ("fast") models, which are markedly worse on scans and
# especially on Thai. These float models are the single biggest quality lever.
# Add more languages by fetching their <lang>.traineddata here.
RUN TDIR="$(dirname "$(find /usr/share -name eng.traineddata | head -1)")" \
    && for L in tha eng; do \
         curl -fsSL -o "$TDIR/$L.traineddata" \
           "https://github.com/tesseract-ocr/tessdata_best/raw/main/$L.traineddata"; \
       done \
    && apt-get purge -y curl && apt-get autoremove -y

COPY --from=build /out/server /usr/local/bin/cognita-server

# OCR defaults. Everything here can be overridden by Railway service variables.
ENV COGNITA_OCR_ENGINE=auto \
    COGNITA_OCR_LANGUAGES=tha+eng

# Railway injects $PORT; bind to it, falling back to 8080 for local `docker run`.
# `exec` replaces the shell with the server so it receives SIGTERM directly and
# Cognita's graceful shutdown runs on redeploy.
CMD ["sh", "-c", "COGNITA_ADDR=\":${PORT:-8080}\" exec cognita-server"]
