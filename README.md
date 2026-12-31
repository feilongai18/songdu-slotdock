# Songdu SlotDock

**Songdu SlotDock** 是松渡 AI 的多节点容器管理平台。管理员为每个获授权的 AI 账号创建独立的 Docker 实例，选择运行节点和 HTTP 或 SOCKS5 出口。客户端只需配置一个 API 地址，用调用密钥选择固定实例或授权分组。

![Songdu SlotDock 运行概览，使用演练数据](docs/console.png)

## 主要功能

| 功能 | 说明 |
| --- | --- |
| 实例与模板 | 内置 CLIProxyAPI v8.1.42，支持自定义 Docker 模板、隔离试运行和按架构锁定镜像摘要 |
| 节点与出口 | 在多台主机间按标签和容量分配实例。每个实例使用独立代理，代理故障时禁止直连 |
| 统一网关 | 支持 Chat Completions、Responses、Messages 和 SSE，按密钥限制模型、协议与并发 |
| 运维与审计 | 追踪请求、用量和变更记录，支持实例快照、停机迁移、升级与回退 |

## 快速开始

从源码运行需要 **Go 1.26 或更新版本** 和 Make。演练模式不依赖 Docker 或真实账号，网页随 Go 程序编译，无须单独安装 Node.js。

```sh
git clone https://github.com/Feilong18AI/songdu-slotdock.git
cd songdu-slotdock
make lab
```

如果已经下载了适配当前系统的程序包，可在解压目录直接启动。

```sh
./bin/slotdock serve --lab --listen 127.0.0.1:18417
```

打开 [本机演练控制台](http://127.0.0.1:18417/)。演练仅监听回环地址、免登录、使用独立数据库、模拟节点与模型响应。请勿在演练环境填入真实上游密钥、代理密码或登录回调。

- 查看「实例管理」中一个绿色可调用实例，记下模型名。在「调用密钥」里选择该实例创建密钥。复制一次显示的明文，点右上角「调用测试」，先查询模型，再尝试模型请求。
- 查看「调用记录」中的请求编号、实际实例、节点、模板与出口。暂停实例后重试，固定密钥应返回不可用，不能自动改用其他账号。
- 在「模板中心」复制版本或新建自定义模板，选择空闲代理试运行后发布。在「实例管理」创建实例，选择运行节点或自动分配。普通演练密钥使用任意虚构值。
- 选择内置模板和 Codex OAuth 时，先部署，后从详情进入「账号授权」。演练会填入假回调。核验身份后运行验证，再手动启用。
- 从实例详情创建快照、调整资源、升级或计划迁移。去「操作任务」查状态，去「实例快照」查历史。从「管理备份」创建的快照只覆盖管理数据库。

项目的命令行名称保留为 `slotdock` 和 `slotdock-relay`。已有 `SLOTDOCK_*` 环境变量、数据目录、Docker 资源标识与节点协议保持兼容。

## 使用真实 Docker

本项目面向单个管理团队和可信节点。使用真实账号前，请先查看 [V1 验收记录](V1-验收对照.md)，核对尚待验证的服务商能力和环境条件。仅使用你有权在该场景接入的账号与凭据。

### 启动管理中心

从源码部署时，请先在项目目录执行 `make all`。在可信的单用户主机启动管理中心后，首次登录时设置 12 至 72 字节的管理密码。演练模式和真实模式的目录分别为 data 目录下的 lab 和 center，不能互相作为生产数据库使用。

```sh
./bin/slotdock serve --listen 127.0.0.1:8787 --data ./state
```

打开 [本机管理中心](http://127.0.0.1:8787/)。建议先用回环地址初始化，再在可信专网启用 HTTPS。非回环监听需要 --cert 与 --key。节点使用系统信任的服务端证书，管理中心通过一次性邀请和人工核对固定节点证书公钥。原生双向 TLS 场景请将 TLS 直通管理中心，不能在普通反向代理上终止后丢失客户端证书。管理中心不会自动打开防火墙端口。

### 登记节点

从「节点管理」创建一个 10 分钟有效的邀请。第一次运行前通过安全的进程环境设置 SLOTDOCK_JOIN，避免写入命令历史或项目文件。节点主机需 Docker CLI、可访问的 Docker Engine 和系统根证书。先核对节点控制台中的标识与日志打印的指纹，再批准节点。建议独立部署到可信的 Linux Docker 主机。

```sh
./bin/slotdock agent --center http://127.0.0.1:8787 --data ./state/agent --relay ./bin/slotdock-relay
```

以上为本机 Docker ARM64 环境示例。远程节点使用管理中心的 HTTPS 地址。Linux 主机从 bin/linux-amd64 或 bin/linux-arm64 选择对应程序，slotdock-relay 的架构必须匹配 Docker 引擎。每个节点单独保留 node.key 和 client.pem。首次运行会导入专属转发镜像并维持主动 WebSocket 通道。节点不需要向外暴露 Docker 管理套接字或实例端口。

### 网络、授权和模板

1. 登记 SOCKS5 或 HTTP CONNECT 代理，选择目标节点检测并确认观测到的公网 IPv4。探针经代理访问 api.ipify.org。这个结果仅代表该目标和检测时刻。代理测试不证明模型可调用。
2. 在「模板中心」试运行目标版本。在每种实际部署架构上分别核验，确认后发布。发布记录锁定架构对应的镜像 ID。已验证的镜像若本地缺失，节点会拉取后复核摘要，不匹配时停止。
3. 内置模板的试运行检查镜像、内网、出口与健康探针。上游账号在正式实例内单独核验。自定义网关模板须使用专用测试密钥和测试模型，模拟回包不能替代经代理访问上游的证据。试运行结束后只清理对应临时资源。
4. 创建实例时选择模板、节点、代理、CPU、内存、磁盘预算和并发。自动分配只考虑通过相应出口与架构检查的在线节点。磁盘预算用于准入计算，不是 Docker 存储驱动的硬配额。逻辑实例编号与容器编号分开，升级和迁移保留逻辑编号。
5. API Key 方式先绑定合法的上游密钥，再部署、验证推理并启用。只有通过验证的模型和协议可访问。工具验证可单独勾选。每个模型可能产生多次调用和真实费用，先缩小模型与接口集合。
6. OAuth 方式仅向明确允许该接入方式的本人账号开放。默认关闭。获准后由中心运行环境设置 SLOTDOCK_OAUTH_CODEX=approved。浏览器登录使用浏览器所在网络，实例侧的换令牌及刷新走专属出口。只把官方回调提交到自己的管理后台，不要粘贴到聊天或日志。无法验证身份时保持暂停。其他渠道使用获准 API Key。本版本没有开放 Claude 订阅 OAuth 转发。
7. 创建固定或分组调用密钥。固定密钥只绑定一个实例。分组只在获准成员内分配未绑定请求，已有会话不会自动跨账号续聊。X-Session-ID 建议使用独立随机值，闲置 60 分钟后应开启新编号。客户端需自行处理重试，不要重放结果不明的收费请求。

### 自定义模板

先登记并批准镜像仓库域名，例如 registry.example.org。仅允许该域名下的受信镜像。私库用户名和令牌在拉取时经临时 Docker 配置提供给节点，模板本身只引用仓库标识。禁止任意宿主目录、特权模式、宿主网络和 Docker 套接字挂载。

支持模板名称、固定标签或摘要、架构、入口程序、逐项参数、健康检查、内部端口和一个实例专属持久目录。支持文本、数字、布尔、枚举和密钥引用。例如在环境参数栏按行填写下列字段。

```text
MODEL:text:required
WORKERS:number:required
DEBUG:boolean
QUALITY:enum:required:fast|quality
PRIVATE_KEY:secret:required
```

非敏感参数可以在启动参数中按 ${MODEL} 引用，不进行 Shell 求值。自定义镜像应接收 SLOTDOCK_KEY 作为内部请求凭证、UPSTREAM_API_KEY 作为上游密钥，读取 HTTP_PROXY 和 HTTPS_PROXY，并按模板允许的域名通过 HTTPS CONNECT 发出请求。不要将密钥写在模板默认值或启动参数中。仅运行模式不签发网关调用密钥，不开放通用终端。

## 调用、升级与恢复

统一入口为 GET /v1/models 和 POST /v1/chat/completions、/v1/responses、/v1/messages、/v1/messages/count_tokens。使用 Bearer 或 x-api-key。调用密钥不能访问管理接口。实际可用能力由版本、渠道、验证记录与密钥授权共同决定。SSE 中断不切换实例。未知用量不会补零，统计不承诺账单精度。

### 计划迁移、重建与回退

- 默认等待在途请求排空，120 秒未完成则停止本次变更。强制中断需再次确认。节点失联不代表源容器已经停止。
- 切换前预检目标、停源、保存配置和分片加密卷备份，在独立新容器与卷上还原。单卷上限 2 GiB，仅支持普通文件和目录。请先排除符号链接、设备节点及依赖特殊权限的数据。迁移要求源、目标均能使用已验证版本。
- 回退不恢复旧调用密钥。内置 CPA 的持久目录是授权材料，版本切换保留当前已核验的身份。自定义程序如还在卷内保存可变密钥，需要另行验证自身的恢复行为。
- 切换失败先确认目标停止，再恢复原版。两端任一状态不明时保持隔离，使用「操作任务 → 核对两端」。原容器和旧数据不会自动销毁。归档后支持恢复，须重新核验并手动授权。
- 发生主机重启时，开启自动恢复的实例只在原属节点确认对应容器已停止后恢复。手动停止优先。安全隔离需人工复核。

### 节点服务升级与证书

单节点进入维护，等待任务与请求结束。需要在线切换时，节点管理员先在该节点本地放置经过审核的候选可执行文件，提供独立核实的 SHA-256，然后以 supervise-agent 运行。管理中心只能确认已登记的候选版本，不能下发远程脚本或下载链接。

```sh
./slotdock supervise-agent --data ./node-state --center "$CENTER_URL" --relay ./slotdock-relay --candidate "$ABSOLUTE_CANDIDATE_PATH" --sha256 "$VERIFIED_SHA256"
```

更新前检查控制协议，60 秒内未完成回报则尝试恢复旧版并暂停新增。更新完成后核对实际状态再开放。轮换节点证书时，普通 agent 需要按提示重启，受监督模式会重启节点服务。主机目录和候选文件不得允许不可信人员写入。

### 备份命令

每天和运行版本变更前创建加密的管理数据备份。保存 center/master.key、revocations.log、backups 和 volumes，备份副本中将主密钥与密文分开保管。恢复前停止原中心的对外流量，避免双主。以下命令只允许新目录。

```sh
./bin/slotdock restore --data ./state --snapshot "$BACKUP_ID" --out ./restore-new
```

恢复副本校验后，旧调用密钥和节点登记默认封存。恢复数据卷时还需要备份的 volumes 目录。先离线核查归属，再重新登记原节点并签发新密钥。不要同时让两个中心操作同一个节点。

## 安全配置

| 配置 | 行为 |
| --- | --- |
| SLOTDOCK_DISABLE_PUBLISH=1 | 关闭该管理中心的模板发布权限 |
| SLOTDOCK_TOTP_SECRET | 可选，在可信环境预先提供至少 20 字节随机种子的 Base32 编码。使用六位、30 秒 TOTP，开启后初始化与登录均需验证码 |
| SLOTDOCK_PRIVATE_PROXIES | 默认不接受内网代理。中心和相应节点须同时显式配置批准范围，格式为 IPv4 网段与端口，例如 192.168.20.0/24:1080。多项用英文逗号隔开。环回和链路本地地址仍禁止 |
| SLOTDOCK_OAUTH_CODEX | 仅在服务商与组织明确允许时设为 approved。此开关不赋予任何额外账号权限 |

后台使用独立会话。管理密码使用 bcrypt，平台密钥只保留校验值，代理和上游密钥加密保存。主机管理员与 Docker 管理权限持有人仍能读取运行环境，故仅适用于受信任节点和镜像。容器是共享内核隔离，不能保证独享公网 IP。系统设置中的记录归档是可撤销视图，不会物理清除历史记录。

## 构建与回归

Go 1.26 以上。回环和 Docker 测试显式开启，日常测试不要求 Docker。

```sh
make test
make all
make linux ARCH=amd64
make linux ARCH=arm64
SD_SOCKET_TEST=1 go test -race -count=1 ./...
SD_SOAK=30m go test -run '^TestSoak$' -count=1 -timeout 35m -v .
```

在隔离的测试 Docker 中，用 make docker-test 验证容器、临时代理、卷传输、发布门槛及本地升级回退。需预先缓存 eceasy/cli-proxy-api:v8.1.42，ARCH 要匹配 Docker 架构。测试创建临时资源并按标识清理，镜像缓存会保留。不要指向生产节点。跨主机测试辅助程序只参与 go test 构建，不包含在发布二进制中。图标许可见 web/lucide-LICENSE.txt。

参考 [CLIProxyAPI 管理接口](https://help.router-for.me/cn/management/apiv8.html)、[Docker 数据卷](https://docs.docker.com/engine/storage/volumes/)、[镜像摘要](https://docs.docker.com/reference/cli/docker/image/pull/)、[Anthropic 授权范围](https://code.claude.com/docs/en/legal-and-compliance) 和 [TOTP 标准](https://www.rfc-editor.org/rfc/rfc6238)。
