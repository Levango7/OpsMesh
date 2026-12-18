# OpsMesh Makefile - 一键构建和运维
# 用法：make <target>

# 变量
GOCMD = go
GOBUILD = $(GOCMD) build
GOTEST = $(GOCMD) test
GOVET = $(GOCMD) vet
GOFLAGS = -timeout 120s
BINARY = opsmesh
BINARY_WIN = opsmesh.exe
MAIN = ./cmd/opsmesh

# 环境变量配置（生产环境必须设置 OPSMESH_JWT_SECRET）
# 安全基线（P2 修复）：不再内置 demo 默认密钥。未设置 OPSMESH_JWT_SECRET 时
# 二进制自动生成随机密钥（重启后会话失效），杜绝弱密钥被误带入生产。
ALLOW_PUBLIC_REGISTER ?= false

# 前端
WEB_ENTERPRISE = web/enterprise
EMBED_ENTERPRISE = internal/controlplane/embed/enterprise

# 默认目标
.PHONY: all
all: build

# 完整构建：前端 + 后端
.PHONY: build
build: frontend backend
	@echo "✓ Build complete: $(BINARY_WIN)"

# 仅构建后端（强制重新编译，确保 go:embed 前端更新）
.PHONY: backend
backend:
	$(GOBUILD) -a -o $(BINARY_WIN) $(MAIN)

# 仅构建前端（企业版 Vue3）：构建 + 组装进 go:embed 目录（P0-3）
# 只跑 `npm run build` 是不够的——go:embed 不能跨目录，必须把 web/enterprise/dist/
# 拷到 internal/controlplane/embed/enterprise/ 才能真正打进二进制（否则 /enterprise/ 只有占位页）。
.PHONY: frontend
frontend:
	@bash deploy/docker/scripts/build-enterprise-web.sh

# 运行测试
.PHONY: test
test:
	$(GOTEST) $(GOFLAGS) ./...

# 运行 vet
.PHONY: vet
vet:
	$(GOVET) ./...

# 构建 services/ 下全部独立子模块（18 个，每个都是独立 go.mod + func main）
.PHONY: services-build
services-build:
	@set -e; for d in services/*/; do \
		echo "== build $$d =="; \
		(cd "$$d" && go build ./...) || exit 1; \
	done
	@echo "✓ services build complete (18 modules)"

# 测试 services/ 下全部独立子模块（依赖环境的用例有 Skip 机制的自行跳过）
.PHONY: services-test
services-test:
	@set -e; for d in services/*/; do \
		echo "== test $$d =="; \
		(cd "$$d" && go test -timeout 300s ./...) || exit 1; \
	done
	@echo "✓ services test complete (18 modules)"

# A1 多架构构建（标书准入 A1，docs/p0-bid-access-estimate-2026-11-10.md §2.1）：
# linux/amd64 + linux/arm64 交叉编译，与 .goreleaser.yml goarch 矩阵及
# release.yml 的 buildx --platform linux/amd64,linux/arm64 同口径。
# 产物落 dist/multiarch/linux-<arch>/，供 ARM64 网段设备分发与离线打包使用。
GOARCHES = amd64 arm64
MULTIARCH_OUT = dist/multiarch

# 主二进制（双模式：controlplane / agent，--mode 切换）多架构交叉编译。
# 纯 Go：CGO_ENABLED=0（同 .goreleaser.yml env）。不带 -tags kafka——
# 与 make backend / .goreleaser.yml 口径一致；发布镜像（Dockerfile*）才带 kafka tag。
.PHONY: build-multiarch
build-multiarch:
	@set -e; for arch in $(GOARCHES); do \
		echo "== build linux/$$arch (opsmesh) =="; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GOBUILD) -trimpath \
			-o $(MULTIARCH_OUT)/linux-$$arch/opsmesh $(MAIN) || exit 1; \
	done

# services/ 独立子模块多架构交叉编译（有 cmd/<svc> 入口的才编，tf-provider 跳过）。
# 二进制名 = 服务目录名，同 Dockerfile.service 的 ./cmd/<SERVICE> 口径。
.PHONY: services-build-multiarch
services-build-multiarch:
	@set -e; for arch in $(GOARCHES); do \
		for d in services/*/; do \
			svc=$$(basename "$$d"); \
			[ -d "$$d/cmd/$$svc" ] || continue; \
			echo "== build linux/$$arch ($$svc) =="; \
			(cd "$$d" && CGO_ENABLED=0 GOOS=linux GOARCH=$$arch \
				go build -trimpath -o "../../$(MULTIARCH_OUT)/linux-$$arch/$$svc" ./cmd/$$svc) || exit 1; \
		done; \
	done
	@echo "✓ multiarch services build complete"

# 多架构全量构建：主二进制 + 全部 services
.PHONY: multiarch
multiarch: build-multiarch services-build-multiarch
	@echo "✓ multiarch build complete: $(MULTIARCH_OUT)/linux-{amd64,arm64}/"

# 多架构产物校验：重新交叉编译并用 go version -m 核对 GOOS/GOARCH/CGO_ENABLED
# （不依赖 file 命令，纯 go tool；用法与判据见 scripts/verify-multiarch.sh 头注释）
.PHONY: verify-multiarch
verify-multiarch:
	@bash scripts/verify-multiarch.sh

# TD-60 三域（task/device/auth）双轨一致性静态门禁：
# 对比 internal/controlplane 与 services/*-svc 的路由/信封/状态词表；
# 现有已知差异在 scripts/td60-consistency-baseline.json，新增 P0 时返回非 0。
PYTHON ?= python3
.PHONY: td60-consistency
td60-consistency:
	$(PYTHON) scripts/td60-consistency.py --baseline scripts/td60-consistency-baseline.json

# 构建 + 测试 + vet
.PHONY: ci
ci: vet test build
	@echo "✓ CI checks passed"

# 启动控制面（demo 模式）
.PHONY: run
run: build
	# JWT 密钥从环境变量 OPSMESH_JWT_SECRET 读取（config 内置 env 兜底）；
	# 未设置时自动生成随机密钥（重启后旧 token 失效），不再内置 demo 默认值。
	./$(BINARY_WIN) --mode=controlplane --store=memory --demo --allow-public-register=$(ALLOW_PUBLIC_REGISTER) --http-port=8080 --grpc-port=9090

# 启动 agent（task 97：修正 flag 名称 --controlplane → --control-addr）
.PHONY: run-agent
run-agent: build
	./$(BINARY_WIN) --mode=agent --control-addr=http://127.0.0.1:8080

# 清理构建产物
.PHONY: clean
clean:
	rm -f $(BINARY) $(BINARY_WIN) $(BINARY_WIN)~
	rm -rf $(WEB_ENTERPRISE)/dist/
	# 复位 go:embed 目录：清掉组装进来的企业版产物（保留入库的 placeholder.html 与 .gitignore），
	# 使「clean 后的二进制」回到明确的「未内置企业版前端」状态，避免陈旧产物被误嵌入。
	@find $(EMBED_ENTERPRISE) -mindepth 1 -maxdepth 1 \
		! -name 'placeholder.html' ! -name '.gitignore' -exec rm -rf {} +

# Docker 构建
.PHONY: docker
docker:
	docker build -t opsmesh:latest .

# Helm lint
.PHONY: helm
helm:
	helm lint deploy/helm/opsmesh/

# 生成 protobuf（只生成注册通道 stub；task canonical 的 stub 生成见 proto/README.md）
.PHONY: proto
proto:
	cd proto && buf generate --path opsmesh/v1

# 帮助
.PHONY: help
help:
	@echo "OpsMesh Makefile targets:"
	@echo "  make build      - 完整构建（前端+后端）"
	@echo "  make backend    - 仅构建后端（go build -a）"
	@echo "  make frontend   - 构建企业版前端并组装进 go:embed 目录（需 Node）"
	@echo "  make test       - 运行测试"
	@echo "  make vet        - 运行 vet"
	@echo "  make services-build - 构建 services/ 全部 18 个子模块"
	@echo "  make services-test  - 测试 services/ 全部 18 个子模块"
	@echo "  make multiarch  - A1 多架构构建：linux/amd64+arm64（主二进制+services，落 dist/multiarch/）"
	@echo "  make verify-multiarch - 交叉编译并用 go version -m 校验多架构产物"
	@echo "  make td60-consistency - TD-60 三域双轨一致性静态门禁（新增 P0 时失败）"
	@echo "  make ci         - vet + test + build"
	@echo "  make run        - 构建并启动控制面"
	@echo "  make run-agent  - 构建并启动 agent"
	@echo "  make clean      - 清理构建产物"
	@echo "  make docker     - Docker 构建"
	@echo "  make helm       - Helm lint"
	@echo "  make proto      - 生成 protobuf"
	@echo "  make help       - 显示帮助"
