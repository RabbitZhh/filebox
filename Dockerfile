# 构建阶段
FROM golang:1.23-alpine AS build
WORKDIR /src
COPY . .
# vendor 已随仓库提供, 构建无需联网
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /filebox .

# 运行阶段
FROM alpine:3.20
RUN adduser -D -u 1000 appuser
COPY --from=build /filebox /usr/local/bin/filebox
USER appuser
EXPOSE 8080
VOLUME ["/config", "/data"]
ENTRYPOINT ["filebox", "-config", "/config/config.yaml"]