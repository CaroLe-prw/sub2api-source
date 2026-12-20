# Sub2API 安装包和镜像更新

## Docker

公开镜像地址为 `ghcr.io/carole-prw/sub2api:latest`，支持 Linux amd64 和 arm64，拉取无需 GitHub 令牌。已使用这个地址的镜像更新工具可以继续使用。Compose 单独运行时不会自动轮询，手动升级可在部署目录执行以下命令。

```sh
docker compose pull sub2api
docker compose up -d sub2api
```

过渡版 v0.3.21.16 只提供私有安装包，没有对应的镜像。容器请使用镜像升级，避免在运行中替换容器里的可执行文件。

## Linux 二进制安装

[安装包](https://github.com/CaroLe-prw/sub2api-source/releases)只对有权限的账号开放。旧程序无法自动切换到私有下载接口，需要用新版安装脚本升级一次。

1. 在 GitHub 生成细粒度个人访问令牌，只选择 `CaroLe-prw/sub2api-source` 仓库，授予 Contents 只读权限。此权限也允许读取该仓库源码，令牌限可信服务器使用。到期前更换令牌。
2. 在部署服务器上用 `sudoedit /etc/sub2api-update.env` 写入一行 `UPDATE_GITHUB_TOKEN=令牌值`，不加引号。运行 `sudo chown root:root /etc/sub2api-update.env` 和 `sudo chmod 600 /etc/sub2api-update.env`。不要把真实令牌发在聊天中、写进命令行或提交到 Git。
3. 下载发布站的更新脚本，检查后执行。需要 Bash 4+、Python 3、curl、tar、sha256sum 和 systemd。以下命令适用于已安装的实例。

```sh
curl -fsSL https://raw.githubusercontent.com/CaroLe-prw/sub2api/main/deploy/install.sh -o sub2api-update.sh
sudo bash sub2api-update.sh upgrade
```

脚本在停止服务之前下载并核验安装包，成功后为原服务添加环境文件配置。以后可用后台检查、更新和回滚。命令行可用 `sudo bash sub2api-update.sh list-versions` 查询版本。回滚到 v0.3.21.15 或更早版本后，该版本仍使用旧更新地址，重新升级需要再次使用新版脚本。更换令牌后重启服务。

其他平台可以登录 GitHub 下载对应的安装包和 checksums.txt。后台程序须在启动环境中设置同一变量。未配置令牌时私有更新无法工作。
