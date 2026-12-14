# Docker 样例

此样例使用预编译的 Linux 二进制；已验证的范围仅为 Linux amd64、纯 Go mock 容器冒烟，未验证 Linux native provider。默认不启用 mock。操作者须自行提供真实模型及匹配的、经过验证的 native 二进制和运行时依赖；不会自动下载模型。

从仓库根目录运行下面的命令。临时构建目录只包含两个二进制和 catalog。

```sh
(
  set -eu
  stage=$(mktemp -d)
  trap 'rm -rf -- "$stage"' EXIT
  (cd voxkite && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o "$stage/" ./cmd/voxkite ./cmd/voxkite-worker)
  cp voxkite/models/catalog.json "$stage/catalog.json"
  docker build --platform=linux/amd64 --pull=false --network=none \
    -f voxkite/deployments/docker/Dockerfile -t voxkite-local "$stage"
)
```

默认 `scratch` 没有系统信任库。真实 HTTPS 下载需要运维提供可信 CA 证书；native 部署还需要与二进制匹配的运行时库和适配基底。可通过 `--build-arg BASE_IMAGE=<本地已有的适配基底>` 显式选择基底；本样例不下载基底、库或模型，也未验证该部署。

准备宿主机上的私有绝对路径 `STATE_DIR` 和 `TLS_DIR`。状态目录由容器 UID/GID 10001:10001 拥有且权限为 0700；其中包含模型缓存和自动生成的 0600 凭据。TLS 目录中的 `cert.pem` 和 `key.pem` 必须可被该 UID 读取，私钥及其目录应仅向必要用户开放。按 Docker 主机的 UID 映射设置所有权和权限；不要将私钥放入镜像、配置或日志。模型由操作者预先放入私有状态目录并遵守模型管理规则。

```sh
docker run --name voxkite-local --read-only \
  --mount "type=bind,src=$STATE_DIR,dst=/state" \
  --mount "type=bind,src=$TLS_DIR,dst=/tls,readonly" \
  -p 127.0.0.1:18080:18080 voxkite-local
```

容器监听 `0.0.0.0:18080`，只向宿主 loopback 发布，不挂载 Docker socket。TLS 证书应匹配客户端连接的主机名，并由客户端信任。默认 Host 校验使用服务端口：宿主映射端口须与服务端口一致；若更改映射，须通过配置显式允许对应 Host。用 `docker stop voxkite-local` 停止，按需删除容器；状态目录保留凭据和模型，须由操作者安全管理。

仅用于测试时，可在镜像名后显式追加 `--asr-provider mock --vad-provider mock`。这不是 native 或真实模型验收。
