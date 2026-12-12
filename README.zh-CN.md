# Pit Officer

[English](README.md)

[![CI](https://github.com/openpitkit/officer/actions/workflows/ci.yml/badge.svg)](https://github.com/openpitkit/officer/actions/workflows/ci.yml) [![Release](https://img.shields.io/github/v/release/openpitkit/officer)](https://github.com/openpitkit/officer/releases) [![openpitkit/officer MCP server](https://glama.ai/mcp/servers/openpitkit/officer/badges/score.svg)](https://glama.ai/mcp/servers/openpitkit/officer) [![License](https://img.shields.io/badge/license-Apache%202.0-blue)](https://github.com/openpitkit/officer/blob/main/LICENSE)

网站：[officer.openpit.dev](https://officer.openpit.dev)

联系方式：[info@openpit.dev](mailto:info@openpit.dev)。

Pit Officer 可让您通过 Web 面板管理交易账户、设置风险限额、连接经纪商并发送订单。
Officer 通过交易连接发送每笔订单之前，[OpenPit](https://openpit.dev) 风险引擎都会对其进行检查。
您也可以通过交易软件或 AI 智能体使用 Officer。
观看介绍视频[《什么是 Pit Officer？》](https://youtu.be/AILRFZbGxJs)可了解它的用途。

要限制您的 AI 交易智能体可以向经纪商发送哪些订单，请让它通过 Pit Officer 下单。
例如，设置单笔订单数量上限后，超过上限的订单可以在送达经纪商之前被拒绝。
请确保智能体无法访问经纪商凭据、操作员凭据和 Officer 文件，也无法通过其他途径下单。
您可以[试用 Execution 连接](docs/test_trading.md)，或[了解如何配置限额](https://officer.openpit.dev/policies)。

## 运行

观看[视频指南](https://officer.openpit.dev/video-guides/#quickstart)，或按照以下步骤操作。[快速入门](docs/quickstart.md)介绍了如何停止运行，也涵盖端口和故障排查。

安装 [Docker](https://docs.docker.com/get-started/get-docker/)，然后运行：

```sh
docker run -d --name pit-officer --restart unless-stopped -p 127.0.0.1:8787:8787 -v pit-officer-data:/data ghcr.io/openpitkit/officer:latest
```

打开 <http://127.0.0.1:8787>。`latest` 是最新的发布版本，您的数据保存在 `pit-officer-data` 卷中。请定期备份，并在每次升级前备份。备份时，在面板中依次选择 Service > Database > Database backup > Export。

要升级已安装的 Officer，请参阅[升级 Officer](docs/quickstart.md#upgrade-officer)。

`edge` 是当前的开发构建版本，仅供快速测试使用，其中的数据可随时丢弃。先停止发布版容器，再使用同一个数据卷启动开发版容器：

```sh
docker stop pit-officer
docker run -d --name pit-officer-edge --restart unless-stopped -p 127.0.0.1:8787:8787 -v pit-officer-data:/data ghcr.io/openpitkit/officer:edge
```

首次启动时，面板会询问您是复制发布版的数据，还是从空数据库开始。开发版不会更改发布版数据库。请参阅[试用开发版](docs/quickstart.md#trying-the-development-build)。

## 构建

构建需要 Go 和 C 工具链（OpenPit 的 Go 绑定通过 cgo 使用该工具链），以及用于打包面板前端资源的 Node 和 npm。各工具的版本固定在 `.github/ci-versions.env` 中。运行 `just ensure-node` 可将指定版本的 Node 安装到 `.tmp/node`。

在仓库根目录下，先构建面板，再构建可执行文件，以便 Go 将编译好的前端资源嵌入其中：

```bash
npm --prefix web ci
npm --prefix web run build
CGO_ENABLED=1 go build -ldflags "-X go.openpit.dev/officer/framework/backend.buildCommit=$(git rev-parse HEAD)" -o pit-officer ./cmd/pit-officer
```

在 Windows 上使用 PowerShell 时，先在当前 shell 中设置 `CGO_ENABLED=1`，再使用 `go build -ldflags "-X go.openpit.dev/officer/framework/backend.buildCommit=$(git rev-parse HEAD)" -o pit-officer.exe ./cmd/pit-officer` 构建，然后运行 `./pit-officer.exe`。

### 从源码运行

本地构建的可执行文件与 `edge` 的行为相同。首次运行时会询问要使用哪个数据库，发布版数据库保持不变。

Pit Officer 提供三个子命令。构建完成后，在仓库根目录下运行以下命令。使用 `healthcheck` 检查服务状态。

```bash
./pit-officer serve       # serve the dashboard, REST API, and HTTP MCP
./pit-officer dashboard   # in another terminal, open the running instance
```

有关子命令、环境变量、命令行标志和授权模型，请参阅[配置参考](docs/configuration.md)。有关 REST 和 MCP 集成，请参阅 [API 说明](docs/api.md)。
在使用真实资金交易之前，请阅读 [Officer 不了解的内容](docs/limitations.md)。
要在不连接交易场所的情况下进行交易，请参阅 [Execution 指南](docs/test_trading.md)。

### 在本地构建容器镜像

要使用 `docker-compose.yml` 中的设置构建并运行本地容器镜像，请执行：

```bash
. ./.github/ci-versions.env
docker build --build-arg GO_VERSION="$CI_GO" --build-arg OFFICER_COMMIT="$(git rev-parse HEAD)" -t pit-officer:local .
docker compose up
```

### 可选的 Just 快捷命令

使用 [Just](https://just.systems/) 可以更快捷地完成上述手动步骤。运行这些任务还需要 Python 3。完整检查还会用到 golangci-lint 和 Semgrep，详见[开发说明](docs/development.md#gates)。

```bash
just install-python-tools # bootstrap the project-local Python environment
just frontend-ci-install  # npm ci in web/ from the lockfile, skipped when already installed from it
just build                # build the SPA, then the pit-officer binary
just run-serve            # build and serve
just dashboard            # open the running instance in the browser
just docker-build         # build the pit-officer:local container image
just check                # format checks, linters, Semgrep, tests, frontend bundles
```

[开发说明](docs/development.md)还介绍了如何用可导入的包组装自己的 Officer、如何使用本地检出的 Pit 源码进行构建，以及有哪些调试版本。

## 社区

欢迎在[讨论区](https://github.com/openpitkit/officer/discussions)提问，
或在 [Issues](https://github.com/openpitkit/officer/issues) 报告错误。
请[私下报告安全漏洞](SECURITY.md)。参与前请先阅读
[贡献与评审指南](CONTRIBUTING.md)和[行为准则](CODE_OF_CONDUCT.md)。

## 许可证

Apache 许可证 2.0。请参阅 [LICENSE](LICENSE)。
