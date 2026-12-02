# syntax=docker/dockerfile:1

# ---- dev ----
FROM golang:1.27-alpine AS dev
WORKDIR /app
# ffmpeg は受け入れた動画の作り直しに使う（usecase/video/process.go・infra/ffmpeg）。
# prlimit（util-linux-misc）は ffmpeg にメモリ・CPU 時間などの上限を付けるのに使う。
RUN apk add --no-cache curl ffmpeg util-linux-misc
RUN go install github.com/air-verse/air@v1.67.4
EXPOSE 8080
CMD ["air", "-c", ".air.toml"]

# ---- builder ----
FROM golang:1.27-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o server ./cmd/server

# ---- prod ----
FROM alpine:3.21 AS prod
WORKDIR /app
# ffmpeg が無い・H.264（libx264）で書き出せないと、本番ではサーバーが起動しない
# （cmd/server の newVideoProcessor）。上の dev と同じものを入れる。
RUN apk add --no-cache curl ffmpeg util-linux-misc
COPY --from=builder /app/server .
EXPOSE 8080
CMD ["./server"]
