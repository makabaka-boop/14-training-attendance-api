# BENZHI_README —— 评测说明

本项目是「小型培训课程考勤服务」纯后端 API，使用 Go + SQLite 实现，监听 8119 端口。

## 项目是做什么的

为培训机构提供课程安排、学员报名与考勤登记能力的轻量 RESTful API。包含学员、讲师、课程、课次、报名单、考勤记录、审计日志等模型，提供创建/详情/修改/归档/分页列表接口，并实现课程校验、课次时段不重叠、报名校验、签到与考勤更正、批量缺席、软删除及各类统计等核心业务规则。

## 标准命令

```bash
# 编译
go build ./...

# 启动（监听 8119，数据库默认 ./data/app.db）
go run ./cmd/app

# 测试（核心规则单元测试 + 接口测试）
go test ./...
```

## 依赖

- 唯一外部依赖 `modernc.org/sqlite`（纯 Go、无 CGO 的 SQLite 驱动），已在 `go.mod`/`go.sum` 中声明，镜像构建时 `go mod download` 离线可用。

## 运行环境变量

- `PORT`：监听端口，默认 `8119`
- `DATA_DIR`：数据库目录，默认 `/data`；本地无 `/data` 时回退到 `./data`

## 评测镜像

`benzhi.Dockerfile` 基于官方多架构镜像 `golang:1.22`，保留完整 Go 工具链，预编译缓存已留在镜像中。

```bash
chmod +x build_benzhi_docker.sh
./build_benzhi_docker.sh training-attendance linux/arm64
./build_benzhi_docker.sh training-attendance linux/amd64
docker run -it training-attendance:latest
```

容器内验证：

```bash
go build ./...     # 编译
go run ./cmd/app    # 启动（监听 8119）
go test ./...      # 测试
```

## 项目自带文件

- `Dockerfile`：生产用多阶段多架构 Dockerfile（无 CGO，alpine 运行镜像，EXPOSE 8119，/data 数据卷）。
- `README.md`：完整题目正文、接口与 curl 示例、报名签到流程、双架构构建与数据卷启动命令。
- `benzhi.Dockerfile` / `build_benzhi_docker.sh` / `BENZHI_README.md`：评测专用三件套。
