#!/usr/bin/env bash
#
# Filebox 一键部署脚本
#
# 用法:
#   1. 把本项目目录复制到目标服务器 (scp -r / git clone)
#   2. 在目标服务器上执行:  bash deploy.sh [部署目录, 默认当前目录]
#
# 脚本会: 检查 Docker -> 同步文件 -> 生成配置(无配置时, 随机密码)
#         -> 构建镜像 -> 启动 -> 健康检查 -> 输出访问地址
set -euo pipefail

SRC_DIR="$(cd "$(dirname "$0")" && pwd)"
DEST_DIR="${1:-$SRC_DIR}"

echo "== Filebox 一键部署 =="
echo "项目目录: $SRC_DIR"
echo "部署目录: $DEST_DIR"

# 1. 检查依赖
command -v docker >/dev/null 2>&1 || { echo "错误: 未安装 Docker"; exit 1; }
if docker compose version >/dev/null 2>&1; then
  COMPOSE=(docker compose)
elif command -v docker-compose >/dev/null 2>&1; then
  COMPOSE=(docker-compose)
else
  echo "错误: 未安装 Docker Compose"; exit 1
fi

# 2. 同步项目文件到部署目录 (若从其他位置运行)
if [ "$SRC_DIR" != "$DEST_DIR" ]; then
  mkdir -p "$DEST_DIR"
  for item in "$SRC_DIR"/*; do
    base="$(basename "$item")"
    [ "$base" = "data" ] && continue
    cp -r "$item" "$DEST_DIR/"
  done
  [ -f "$SRC_DIR/.gitignore" ] && cp "$SRC_DIR/.gitignore" "$DEST_DIR/"
fi
cd "$DEST_DIR"

# 3. 配置: 不存在则生成 (随机密码); 已存在则保留不动
if [ ! -f config.yaml ]; then
  PASS="$(head -c 32 /dev/urandom | base64 | tr -dc 'a-zA-Z0-9' | head -c 12)"
  cat > config.yaml <<EOF
server:
  port: 8080
  session_hours: 72
trash:
  retention_days: 30
index:
  enabled: false
users:
  - username: admin
    password: "${PASS}"
    root: /data/admin
EOF
  echo ""
  echo "已生成 config.yaml —— 账号: admin  密码: ${PASS}"
  echo "请妥善保存该密码, 登录后建议尽快修改"
  echo ""
fi
chmod 600 config.yaml

# 4. 数据目录与权限 (容器内以 uid 1000 运行)
mkdir -p data/admin
if [ "$(id -u)" = "0" ]; then
  chown -R 1000:1000 data config.yaml
else
  echo "提示: 当前非 root 运行, 请确保 uid 1000 可读写 data/ 并可读 config.yaml"
fi

# 5. 构建并启动
"${COMPOSE[@]}" build
"${COMPOSE[@]}" up -d

# 6. 健康检查 (未登录访问 /api/me 应返回 401)
echo "等待服务就绪..."
for i in $(seq 1 15); do
  sleep 2
  CODE="$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/api/me || true)"
  if [ "$CODE" = "401" ] || [ "$CODE" = "200" ]; then
    # 取默认路由出口 IP, 避免误取 docker 网桥地址
    IP="$(ip route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") print $(i+1); exit}')"
    [ -z "$IP" ] && IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
    echo ""
    echo "== 部署成功 =="
    echo "访问地址: http://${IP:-127.0.0.1}:8080"
    echo "数据目录: $DEST_DIR/data/admin"
    echo "常用命令: cd $DEST_DIR && docker compose ps | logs -f | restart"
    exit 0
  fi
done

echo "错误: 健康检查失败, 最近日志如下:"
"${COMPOSE[@]}" logs --tail 20
exit 1