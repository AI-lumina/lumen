# 构建阶段（需先 cd web && bun run build 使 webdist 就绪，由 CI/脚本保证）
FROM golang:1.27-alpine AS build
ARG VERSION=dev
ARG COMMIT=none
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags "-s -w -X lumen/internal/version.Version=${VERSION} -X lumen/internal/version.Commit=${COMMIT}" -o /out/lumen-server ./cmd/lumen-server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/lumen-server /lumen-server
VOLUME /data
ENV LUMEN_ADDR=0.0.0.0:3000 LUMEN_DATA=/data
EXPOSE 3000
ENTRYPOINT ["/lumen-server"]
