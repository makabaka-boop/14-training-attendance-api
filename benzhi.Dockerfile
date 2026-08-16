# 评测专用 Dockerfile（依据 Go 项目打包规范）
# 与生产 Dockerfile 不同：保留完整 Go 工具链，便于评测时改代码/编译/跑测试。
# 基于官方多架构镜像 golang:1.22，arm64 与 amd64 均可直接构建。

FROM golang:1.22

WORKDIR /app

# 先复制依赖文件并下载（利用 Docker 缓存，保证容器内离线可用）
COPY go.mod go.sum ./
RUN go mod download

# 复制所有项目文件
COPY . .

# 预编译一次，把编译缓存留在镜像里（不影响源码，模型仍可自由修改）
RUN go build ./...

# 容器启动后进入 shell，方便操作
CMD ["bash"]
