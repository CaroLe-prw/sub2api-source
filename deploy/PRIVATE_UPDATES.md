# Sub2API 安装包和镜像更新

## Docker

私有镜像为 `ghcr.io/carole-prw/sub2api-private:latest`，支持 Linux amd64 和 arm64。首次切换后，后续正式版会更新同一个 `latest` 标签。

1. 在有权读取镜像的 GitHub 账号下生成仅含 `read:packages` 的 personal access token (classic)。使用负责拉取镜像的系统用户执行 `docker login ghcr.io -u 你的GitHub用户名`，在密码提示中粘贴令牌。使用 Docker 凭据存储或限制 Docker 配置文件的访问权限。不要把令牌写入 Compose、镜像或仓库。
2. 在原有 Compose 文件里只改 `sub2api` 的镜像，保留现有端口、数据卷和环境变量。将 `image` 改为 `ghcr.io/carole-prw/sub2api-private:latest`。固定版本时使用不含 v 的版本号，例如 `0.3.21.15`。
3. 从原部署目录执行以下命令。确认新镜像拉取成功后才重建服务。

```sh
docker compose pull sub2api && docker compose up -d --no-deps sub2api
docker compose ps sub2api
```

4. 如使用自动更新器，改用新镜像，并为执行拉取的服务配置相同的只读 GHCR 权限。使用定时任务的安装可定期从部署目录运行上面的第一条命令。Compose 单独运行时不会自动轮询。令牌到期前请更换并重新登录。镜像拉取权限与下面的安装包读取权限相互独立。

过渡版 v0.3.21.16 只提供安装包，没有对应的镜像。容器请使用镜像升级，避免在运行中替换容器里的可执行文件。

## Linux 二进制安装

[安装包](https://github.com/CaroLe-prw/sub2api-source/releases)和 `checksums.txt` 可公开下载。使用安装脚本或后台自动更新时，仍需按以下步骤配置 GitHub 只读令牌。

1. 在 GitHub 生成细粒度个人访问令牌，只选择 `CaroLe-prw/sub2api-source` 仓库，授予 Contents 只读权限。此权限也允许读取该仓库源码，令牌限可信服务器使用。到期前更换令牌。
2. 在部署服务器上用 `sudoedit /etc/sub2api-update.env` 写入一行 `UPDATE_GITHUB_TOKEN=令牌值`，不加引号。运行 `sudo chown root:root /etc/sub2api-update.env` 和 `sudo chmod 600 /etc/sub2api-update.env`。不要把真实令牌发在聊天中、写进命令行或提交到 Git。
3. 下载并检查更新脚本。可以用已登录的 GitHub CLI 下载，或在可信电脑上下载后复制到服务器。需要 Bash 4+、Python 3、curl、tar、sha256sum 和 systemd。以下命令适用于已安装的实例。

```sh
gh api -H "Accept: application/vnd.github.raw+json" "repos/CaroLe-prw/sub2api-source/contents/deploy/install.sh?ref=main" > sub2api-update.sh && sudo bash sub2api-update.sh upgrade
```

脚本在停止服务之前下载并核验安装包，成功后为原服务添加环境文件配置。以后可用后台检查、更新和回滚。命令行可用 `sudo bash sub2api-update.sh list-versions` 查询版本。回滚到 v0.3.21.15 或更早版本后，该版本仍使用旧更新地址，重新升级需要再次使用新版脚本。更换令牌后重启服务。

其他平台可以登录 GitHub 下载对应的安装包和 checksums.txt。后台程序须在启动环境中设置同一变量。未配置令牌时私有更新无法工作。
