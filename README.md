# 小型培训课程考勤服务（纯后端 API）

> 本 README 开头先给出**完整题目正文**，随后是接口说明、curl 示例与报名签到流程。

## 完整题目正文

14｜【纯后端API】小型培训课程考勤服务

实现一套轻量纯 API 系统，为培训机构的教务、讲师和签到设备提供课程安排、学员报名与考勤登记能力。服务使用 Go 编写，SQLite 负责数据持久化，程序固定监听 8119 端口。设计学员、讲师、课程、课次、报名单、考勤记录和审计日志模型，提供 RESTful 风格的创建、详情、修改、软归档与分页列表接口；课程和课次可按讲师、日期、状态筛选，报名可按学员与课程查询。创建课程时校验标题必填、人数上限在一至二百之间、开始日期不晚于结束日期，讲师必须启用；课次时间需落在课程范围内，同一讲师的时间段不得重叠。报名要求学员有效且课程未满，同一学员不能重复报名，取消仅允许在首个课次开始前完成。签到记录正常、迟到、请假或缺席，签到时间不得早于课次开始前一小时；已结课考勤只能通过更正接口修改并填写原因。课程结束后可批量把未签到学员标记为缺席，处理过程使用事务并避免重复记录。提供今日课次、待签到人数、课程出勤率及讲师课时统计。学员和课程使用软删除，报名与考勤历史长期保留，状态变化和考勤更正记录操作者。统一响应、错误码和校验信息，提供健康检查、结构化日志、自动建表、示例数据及核心测试。代码总量不超过 3000 行。交付独立多阶段 Dockerfile，以官方多架构镜像按目标平台编译，支持 linux/arm64 与 linux/amd64；通过 EXPOSE 暴露 8119，数据库放在可挂载的 /data 目录，README 给出报名签到、curl、双架构构建和数据卷启动示例。

---

## 技术栈

- **语言**：Go 1.22（无 CGO，纯静态编译，支持双架构）
- **数据库**：SQLite，驱动使用 `modernc.org/sqlite`（纯 Go 实现，**无 CGO**，因此同时支持 linux/arm64 与 linux/amd64）
- **监听端口**：8119
- **数据目录**：`/data`（容器内可挂载），默认数据库文件 `/data/app.db`

## 运行

```bash
# 本地直接运行（数据库落在 ./data/app.db）
go run ./cmd/app

# 或编译后运行
go build -o app ./cmd/app && ./app

# 测试
go test ./...
```

服务启动后访问 `http://localhost:8119`。环境变量：
- `PORT`：监听端口，默认 `8119`
- `DATA_DIR`：数据库目录，默认容器内 `/data`；本地无该目录时回退到 `./data`
- `CERT_ATTENDANCE_THRESHOLD`：结业证书出勤率阈值（分数，`0.0~1.0`），默认 `0.8`（80%）。非法值回退默认并记录日志。例如 `CERT_ATTENDANCE_THRESHOLD=0.7` 表示出勤率达 70% 即可签发证书。

## 统一响应结构

所有接口返回统一 JSON 信封：

```json
{ "code": 0, "message": "ok", "data": { ... } }
```

字段校验失败时附带 `errors` 字段：

```json
{ "code": 1001, "message": "字段校验失败", "errors": { "capacity": "人数上限需在1至200之间" } }
```

### 错误码

| code | 含义 | HTTP |
|------|------|------|
| 0    | 成功 | 200/201 |
| 1001 | 字段校验失败 | 400 |
| 1002 | 资源不存在 | 404 |
| 1003 | 冲突（重复/满员/时段重叠） | 409 |
| 1004 | 业务规则违反 | 400 |
| 1005 | 日期范围参数不完整或非法 | 400 |
| 5000 | 内部错误 | 500 |

> 操作者通过请求头 `X-Operator` 标识（签到设备、教务、讲师等），未提供时默认 `system`。状态变化与考勤更正会写入审计日志并记录操作者和时间。

## 接口列表

### 通用
- `GET /health` 健康检查
- `GET /api/categories` 课程类别列表（启动时自动播种示例数据）
- `GET /api/audit-logs?page=1&size=20` 审计日志分页

### 学员（软删除）
- `POST /api/students` 创建
- `GET /api/students?page=1&size=20&keyword=李` 分页列表
- `GET /api/students/{id}` 详情
- `PUT /api/students/{id}` 修改
- `DELETE /api/students/{id}` 软删除（历史报名/考勤保留）

### 讲师
- `POST /api/instructors` 创建（`enabled` 控制启用）
- `GET /api/instructors?page=1&size=20&keyword=张` 分页列表
- `GET /api/instructors/{id}` 详情
- `PUT /api/instructors/{id}` 修改
- `DELETE /api/instructors/{id}` 删除

### 课程（软删除/归档）
- `POST /api/courses` 创建（校验：标题必填、容量 1-200、开始≤结束、讲师启用）
- `GET /api/courses?keyword=Go&instructor_id=1&start_date=2026-09-01&end_date=2026-09-30&status=planned&page=1&size=20` 分页列表（筛选：关键词/讲师/日期/状态）
- `GET /api/courses/{id}` 详情
- `PUT /api/courses/{id}` 修改
- `POST /api/courses/{id}/archive` 归档
- `DELETE /api/courses/{id}` 软删除（历史数据保留）

### 课次
- `POST /api/courses/{id}/sessions` 生成课次（校验：时间落在课程日期范围内、同一讲师时段不重叠）
- `GET /api/sessions?keyword=&instructor_id=1&course_id=1&start_date=&end_date=&status=&page=1&size=20` 分页列表
- `GET /api/sessions/{id}` 详情
- `PUT /api/sessions/{id}` 修改（重新校验范围与重叠）
- `POST /api/sessions/{id}/complete` 标记结课

### 报名单
- `POST /api/enrollments` 报名（校验：学员有效、课程未满、不重复报名）
- `GET /api/enrollments?student_id=1&course_id=1&status=enrolled&page=1&size=20` 分页列表（按学员/课程查询）
- `GET /api/enrollments/{id}` 详情
- `POST /api/enrollments/{id}/cancel` 取消报名（仅允许在首个课次开始前）

### 考勤
- `POST /api/sessions/{id}/attendance` 签到（状态 normal/late/leave/absent；签到时间不得早于课次开始前一小时）
- `PUT /api/sessions/{id}/attendance/{student_id}/correct` 考勤更正（已结课课次必须填写原因）
- `POST /api/courses/{id}/batch-absent` 课程结束后批量将未签到学员标记为缺席（事务内完成、避免重复）
- `GET /api/sessions/{id}/attendance` 课次考勤列表

### 统计
- `GET /api/stats/today-sessions` 今日课次
- `GET /api/stats/pending-checkin` 待签到人数
- `GET /api/stats/courses/{id}/attendance-rate` 课程出勤率
- `GET /api/stats/instructors/{id}/hours?start_date=2026-07-01&end_date=2026-07-31` 讲师课时统计（日期范围参数必须完整合法）
- `GET /api/stats/courses/{id}/certificate-eligibility` 结业证书资格统计（符合/未符合/已签发/已作废 + 学员明细）

### 结业证书（迭代三）
- `POST /api/certificates` 生成单张证书（校验签发资格；同一学员同一课程仅保留一张有效证书，冲突返回 1003）
- `POST /api/courses/{id}/certificates/batch` 批量生成（为课程内所有符合资格且未签发的学员生成证书，已签发/未符合者跳过；请求体可选 `{"grade":"合格"}`）
- `GET /api/certificates/{id}` 证书详情
- `GET /api/certificates?course_id=1&student_id=1&status=active&page=1&size=20` 证书分页列表（按课程/学员/状态筛选）
- `POST /api/certificates/{id}/revoke` 作废证书（请求体 `{"reason":"..."}`，原因必填；记录作废者、时间与审计日志，旧记录永久保留）
- `GET /api/certificates/verify/{serial_no}` 公开验真（按证书编号查询，仅返回课程标题、学员姓名、签发日期、成绩说明、状态；不暴露手机/邮箱等隐私）

## curl 示例

下面演示从建讲师到出勤率的完整流程。设服务运行在 `http://localhost:8119`。

```bash
BASE=http://localhost:8119

# 1. 创建讲师（必须 enabled 才能创建课程）
curl -s -X POST $BASE/api/instructors -H 'Content-Type: application/json' -d '{
  "name":"张老师","phone":"13800000001","email":"zhang@school.com","enabled":true
}'

# 2. 创建学员
curl -s -X POST $BASE/api/students -H 'Content-Type: application/json' -d '{
  "name":"李同学","phone":"13900000001","email":"li@school.com"
}'

# 3. 创建课程（标题必填、容量 1-200、开始≤结束、讲师启用）
curl -s -X POST $BASE/api/courses -H 'Content-Type: application/json' -H 'X-Operator: alice' -d '{
  "title":"Go语言基础","instructor_id":1,"capacity":30,
  "start_date":"2026-09-01","end_date":"2026-09-30","description":"Go入门"
}'

# 校验失败示例：容量超 200
curl -s -X POST $BASE/api/courses -H 'Content-Type: application/json' -d '{
  "title":"x","instructor_id":1,"capacity":250,"start_date":"2026-09-01","end_date":"2026-09-30"
}'
# => {"code":1001,"message":"字段校验失败","errors":{"capacity":"人数上限需在1至200之间"}}

# 4. 生成课次（时间需落在 9/1~9/30 内；同一讲师时段不得重叠）
curl -s -X POST $BASE/api/courses/1/sessions -H 'Content-Type: application/json' -H 'X-Operator: alice' -d '{
  "title":"第一课","start_time":"2026-09-10T09:00:00Z","end_time":"2026-09-10T11:00:00Z","location":"A教室"
}'

# 5. 报名
curl -s -X POST $BASE/api/enrollments -H 'Content-Type: application/json' -d '{"student_id":1,"course_id":1}'

# 重复报名会被拒绝
curl -s -X POST $BASE/api/enrollments -H 'Content-Type: application/json' -d '{"student_id":1,"course_id":1}'
# => {"code":1003,"message":"重复操作"}

# 6. 签到（正常）。注意：签到时间不得早于课次开始前一小时。
#    若课次在 9/10 09:00 开始，则 9/10 08:00 之后才允许签到。
curl -s -X POST $BASE/api/sessions/1/attendance -H 'Content-Type: application/json' -H 'X-Operator: device-1' -d '{
  "student_id":1,"status":"normal"
}'

# 7. 结课
curl -s -X POST $BASE/api/sessions/1/complete -H 'X-Operator: alice'

# 8. 考勤更正（已结课课次必须填写原因，并记录操作者和时间到审计日志）
curl -s -X PUT $BASE/api/sessions/1/attendance/1/correct -H 'Content-Type: application/json' -H 'X-Operator: alice' -d '{
  "status":"late","reason":"学员实际迟到5分钟"
}'

# 9. 查询审计日志（可见更正记录：操作者 alice、时间、详情）
curl -s "$BASE/api/audit-logs?page=1&size=5"

# 10. 课程出勤率
curl -s $BASE/api/stats/courses/1/attendance-rate

# 11. 课程结束后批量将未签到学员标记为缺席（事务内、避免重复）
curl -s -X POST $BASE/api/courses/1/batch-absent -H 'X-Operator: admin'

# 12. 讲师课时统计（日期范围必须完整：同时给 start_date 和 end_date）
curl -s "$BASE/api/stats/instructors/1/hours?start_date=2026-09-01&end_date=2026-09-30"

# 日期范围不完整会被拒绝
curl -s "$BASE/api/courses?start_date=2026-09-01"
# => {"code":1005,"message":"日期范围参数必须完整合法"}

# 13. 生成结业证书（需先结课且出勤率达阈值；同一学员同一课程仅一张有效）
curl -s -X POST $BASE/api/certificates -H 'Content-Type: application/json' -H 'X-Operator: alice' -d '{
  "student_id":1,"course_id":1,"grade":"优秀"
}'

# 14. 批量生成证书（为课程内所有符合资格且未签发的学员生成；请求体可选）
curl -s -X POST $BASE/api/courses/1/certificates/batch -H 'Content-Type: application/json' -H 'X-Operator: alice' -d '{"grade":"合格"}'

# 15. 证书详情
curl -s $BASE/api/certificates/1

# 16. 公开验真（按证书编号，不暴露手机/邮箱）
curl -s $BASE/api/certificates/verify/CRT-XXXXXXXXXXXXXXXX

# 17. 作废证书（原因必填，记录作废者与时间；旧记录永久保留）
curl -s -X POST $BASE/api/certificates/1/revoke -H 'Content-Type: application/json' -H 'X-Operator: bob' -d '{
  "reason":"成绩造假"
}'

# 18. 证书资格统计（符合/未符合/已签发/已作废 + 学员明细）
curl -s $BASE/api/stats/courses/1/certificate-eligibility
```

## 报名签到流程

1. **准备基础数据**：教务创建讲师（`enabled:true`）→ 创建学员 → 创建课程（校验标题/容量/日期/讲师启用）。
2. **排课**：为课程生成课次，系统校验上课时间落在课程日期范围内、且与该讲师其他课次时段不重叠。
3. **报名**：学员报名课程，系统校验学员有效（active）、课程未满、未重复报名；如需取消，必须在首个课次开始之前。
4. **签到**：课次开始前 1 小时起，签到设备调用签到接口记录 normal/late/leave/absent。每个学员对同一课次只能签到一次（重复返回冲突）。
5. **结课与更正**：课次结束后标记 `completed`；此时考勤只能通过更正接口修改并填写原因，操作者和时间写入审计日志。
6. **批量缺席**：课程整体结束后，调用批量缺席接口，系统在单个事务中将所有未签到学员标记为 absent，并避免重复记录。
7. **统计**：随时查询今日课次、待签到人数、课程出勤率、讲师课时；日期范围统计要求起止日期同时提供且合法。
8. **结业证书**：课程全部非取消课次均已结课（`completed`）后，教务可为出勤率达阈值的学员生成证书。证书编号由 `crypto/rand` 生成且由数据库唯一约束保证全局唯一；同一学员同一课程仅保留一张有效证书（部分唯一索引 + 事务保证并发安全）。考勤更正后可重新计算资格，旧证书作废后可重新签发一张新证书，旧记录永久保留。公开验真仅按证书编号返回必要信息，不暴露学员手机/邮箱。

## 核心规则与校验小结

- **课程校验**：标题必填；容量 1~200；开始日期 ≤ 结束日期；讲师必须存在且 `enabled`。
- **课次校验**：上课时间落在课程日期范围内；同一讲师的课次时段不得重叠（已取消课次不参与重叠判断；相邻不重叠）。
- **报名**：学员有效且 active；课程未满；同一学员不重复；取消仅限首个课次开始前。
- **签到**：状态四选一；签到时间不得早于课次开始前一小时；同一课次+学员唯一。
- **考勤更正**：已结课课次必须通过更正接口并填写原因；记录操作者和时间。
- **批量缺席**：课程结束后事务内批量补缺席，跳过已有记录，避免重复。
- **日期范围**：作为筛选或统计参数时必须成对出现且 start ≤ end，否则 1005。
- **软删除**：学员和课程软删除后从列表/详情隐藏，但历史报名与考勤长期保留。
- **操作审计**：考勤更正等关键状态变化写入审计日志，记录操作者和时间。
- **结业证书**：
  - 签发资格：报名状态有效；课程至少有一个非取消课次且全部非取消课次均已 `completed`；`normal`/`late` 出勤率 ≥ 阈值；`leave`/`absent` 及缺勤不计有效出勤；无课次课程不得签发。
  - 出勤率阈值默认 `0.8`（80%），合法范围 `0.0~1.0`，可通过环境变量 `CERT_ATTENDANCE_THRESHOLD` 配置（填写分数，如 `0.8`）；非法值回退默认并记录日志。
  - 证书编号：`CRT-` + 16 位无歧义 base32（`crypto/rand`），由 `serial_no` 唯一约束保证全局唯一，生成冲突自动重试，不依赖 `MAX(id)+1`。
  - 唯一性：同一学员同一课程至多一张 `active` 证书，由部分唯一索引 `WHERE status='active'` + 事务保证并发安全（单次/批量均适用）。
  - 作废：必须填写原因，记录作废者、时间和审计日志；作废后旧记录永久保留，重新符合资格可签发新证书（编号不同）。
  - 公开验真：按证书编号查询，仅返回课程标题、学员姓名、签发日期、成绩说明、状态，不返回手机/邮箱等隐私字段。

## 目录结构

```
.
├── cmd/app/main.go              # 入口，监听 8119
├── internal/
│   ├── model/models.go          # 领域模型
│   ├── store/store.go           # SQLite 持久化、自动建表、示例数据
│   ├── service/                 # 业务规则（service/course/stats.go + service_test.go）
│   └── transport/http/          # HTTP 路由/中间件/handler/dto + api_test.go
├── pkg/response/response.go     # 统一响应与错误码
├── Dockerfile                   # 生产多阶段 Dockerfile（多架构、无 CGO）
├── benzhi.Dockerfile            # 评测专用（保留完整 Go 工具链）
├── build_benzhi_docker.sh       # 评测构建脚本
├── BENZHI_README.md             # 评测说明
├── go.mod / go.sum
└── README.md
```

## Docker

### 生产镜像（多阶段、多架构、无 CGO）

`Dockerfile` 采用官方多架构基础镜像 `golang:1.22`（构建）与 `alpine:3.20`（运行），按 `TARGETOS`/`TARGETARCH` 编译，`CGO_ENABLED=0` 产出静态二进制，完整支持 `linux/arm64` 与 `linux/amd64`。

```bash
# 双架构构建并推送（或本地加载）
docker buildx build --platform linux/amd64,linux/arm64 -t training-attendance:latest -f Dockerfile --push .

# 单架构本地构建
docker buildx build --platform linux/arm64 -t training-attendance:arm64 -f Dockerfile --load .
docker buildx build --platform linux/amd64 -t training-attendance:amd64 -f Dockerfile --load .
```

### 运行（任意宿主端口映射 + 数据卷）

```bash
# 任意宿主端口映射到容器 8119；/data 挂载为数据卷持久化数据库
docker run -d --name attendance \
  -p 8080:8119 \
  -v attendance-data:/data \
  training-attendance:latest

# 健康检查
curl http://localhost:8080/health
```

数据库文件位于容器内 `/data/app.db`，通过 `-v` 挂载到宿主卷后可持久化与备份。

### 评测镜像（保留完整 Go 工具链）

```bash
chmod +x build_benzhi_docker.sh
./build_benzhi_docker.sh training-attendance linux/arm64
./build_benzhi_docker.sh training-attendance linux/amd64
docker run -it training-attendance:latest
# 容器内：go build ./... && go run ./cmd/app && go test ./...
```

详见 `BENZHI_README.md`。
